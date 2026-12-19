package template

import (
	"bytes"
	"html/template"
	"strings"
	"testing"

	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/services/auth"
)

// subscription-started names the tier the account pays for ("user".tier),
// never a friend's gift the claims carry on top of it (Friends Pass, §6.4).
func TestSubscriptionStartedNamesTheRealTier(t *testing.T) {
	f := "../../templates/partials/nav.html"
	// stubFuncs stubs whatever else nav calls (tierSource among them).
	funcs := stubFuncs(t, template.FuncMap{
		"t":        i18nT(t),
		"hasAuth":  func(u *auth.User) bool { return u.HasAuth() },
		"tierName": func(any) string { return "silver" }, // a gift's tier from claims
	}, f)
	tpl, err := template.New("nav").Funcs(funcs).ParseFiles(f)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewV4()
	for _, c := range []struct {
		updated bool
		user    *auth.User
		want    string
	}{
		{true, &auth.User{ID: id, Tier: "bronze"}, `window._subscriptionStarted = "bronze"`},
		{true, &auth.User{ID: id, Tier: "free"}, `window._subscriptionStarted = null`},
		{false, &auth.User{ID: id, Tier: "bronze"}, `window._subscriptionStarted = null`},
		{true, &auth.User{}, `window._subscriptionStarted = null`},
	} {
		var buf bytes.Buffer
		ctx := map[string]any{"Lang": "en", "User": c.user, "TierUpdated": c.updated, "UnreadNotifications": 0}
		if err := tpl.ExecuteTemplate(&buf, "nav", ctx); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if !strings.Contains(out, c.want) {
			t.Errorf("updated=%v tier=%q: no %q in:\n%.400s", c.updated, c.user.Tier, c.want, out)
		}
		if strings.Contains(out, "_tierUpdated") {
			t.Errorf("updated=%v tier=%q: the old _tierUpdated global is still rendered", c.updated, c.user.Tier)
		}
	}
}
