package profile

import (
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	web "github.com/webtor-io/web-ui/services/web"
)

// The profile names the account it acts on, under the heading, where a
// phone shows it too (the nav hides the email below lg). An account with no
// name to show gets no line rather than "Signed in as profile".
func TestProfileHeadingNamesTheAccount(t *testing.T) {
	const path = "../../templates/views/profile/get.html"
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	tpl, err := template.New("get.html").Funcs(template.FuncMap{
		"t":           h.T,
		"tp":          h.Tp,
		"langPath":    func(_, p string) string { return p },
		"accountName": (&web.Helper{}).AccountName,
		"withContext": func(ctx, data any) any { return nil },
	}).Parse(string(src))
	if err != nil {
		t.Fatal(err)
	}
	// The sections are their own partials; only the heading is under test.
	for _, m := range regexp.MustCompile(`\{\{ *template "([^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		if tpl.Lookup(m[1]) == nil {
			if _, err := tpl.New(m[1]).Parse(""); err != nil {
				t.Fatal(err)
			}
		}
	}
	render := func(lang string, u *auth.User) string {
		var sb strings.Builder
		if err := tpl.ExecuteTemplate(&sb, "main", map[string]any{"Lang": lang, "User": u, "Data": &Data{}}); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		return sb.String()
	}

	for lang, want := range map[string]string{
		"en": "Signed in as viewer@example.com",
		"ru": "Вы вошли как viewer@example.com",
	} {
		if out := render(lang, &auth.User{Email: "viewer@example.com"}); !strings.Contains(out, want) {
			t.Errorf("%s: the profile does not say %q", lang, want)
		}
	}
	for _, u := range []*auth.User{nil, {}, {Email: "x@privaterelay.appleid.com"}} {
		if out := render("en", u); strings.Contains(out, "Signed in as") {
			t.Errorf("user %+v: a line with no account to name:\n%s", u, out)
		}
	}
}
