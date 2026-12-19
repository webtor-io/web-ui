package profile

import (
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	proto "github.com/webtor-io/claims-provider/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/webtor-io/web-ui/handlers/gift"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/vault"
	web "github.com/webtor-io/web-ui/services/web"
)

// newProfileView renders the profile view with its sections as empty
// partials: only what the view itself prints is under test.
func newProfileView(t *testing.T) func(lang string, u *auth.User, d *Data) string {
	t.Helper()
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
	// The sections are their own partials, each a [[name]] marker: only what
	// the view prints and the sections' order are under test.
	for _, m := range regexp.MustCompile(`\{\{ *template "([^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		if tpl.Lookup(m[1]) == nil {
			if _, err := tpl.New(m[1]).Parse("[[" + m[1] + "]]"); err != nil {
				t.Fatal(err)
			}
		}
	}
	return func(lang string, u *auth.User, d *Data) string {
		var sb strings.Builder
		if err := tpl.ExecuteTemplate(&sb, "main", map[string]any{"Lang": lang, "User": u, "Data": d}); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		return sb.String()
	}
}

// The profile names the account it acts on, under the heading, where a
// phone shows it too (the nav hides the email below lg). An account with no
// name to show gets no line rather than "Signed in as profile".
func TestProfileHeadingNamesTheAccount(t *testing.T) {
	view := newProfileView(t)
	render := func(lang string, u *auth.User) string { return view(lang, u, &Data{}) }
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

// After the gift the files may take more than the free plan allows: the
// profile says they stay, under the upload quota.
func TestProfileSaysUploadsStayAfterTheGift(t *testing.T) {
	view := newProfileView(t)
	const over = "Подарок закончился, а файлов больше"
	if out := view("ru", &auth.User{}, &Data{GiftUploadsOver: true}); !strings.Contains(out, over) {
		t.Errorf("GiftUploadsOver: the line is missing:\n%s", out)
	}
	if out := view("ru", &auth.User{}, &Data{}); strings.Contains(out, over) || strings.Contains(out, "-mt-3") {
		t.Errorf("no quota, no GiftUploadsOver: neither the line nor its wrapper must render:\n%s", out)
	}
}

// The upload quota and its line stay right under Vault, where they have been
// since 2026-11-20; Friends Pass comes after them, not between, or the quota
// reads as part of the gift block.
func TestProfileGiftComesAfterTheUploadQuota(t *testing.T) {
	view := newProfileView(t)
	out := view("ru", &auth.User{}, &Data{VaultStats: &vault.UserStats{}, GiftGiver: &gift.GiftGiver{State: "active"}, GiftUploadsOver: true})
	order := []string{"[[profile/vault]]", "[[profile/uploads_quota]]", "Подарок закончился, а файлов больше", `id="gift"`, "[[profile/gift]]", "[[profile/stremio]]"}
	at := -1
	for _, s := range order {
		i := strings.Index(out, s)
		if i < 0 || i < at {
			t.Errorf("%q out of order (want %q):\n%s", s, order, out)
		}
		at = i
	}
}

// The line needs both: a gift that ended (the end strip's Ended) and more
// used than the quota now allows.
func TestGiftUploadsOver(t *testing.T) {
	now := time.Date(2027, 1, 7, 12, 0, 0, 0, time.UTC)
	pass := func(p *proto.Pass) *claims.Data {
		return &proto.GetResponse{Context: &proto.Context{Tier: &proto.Tier{Name: "free"}, Pass: p}}
	}
	ended := pass(&proto.Pass{EndedAt: timestamppb.New(now.Add(-5 * 24 * time.Hour))})
	over := &uploads.Usage{Used: 11, Cap: 10}
	for name, c := range map[string]struct {
		d    *claims.Data
		q    *uploads.Usage
		want bool
	}{
		"ended, over":                   {ended, over, true},
		"ended, at the cap":             {ended, &uploads.Usage{Used: 10, Cap: 10}, false},
		"ended, no quota":               {ended, nil, false},
		"ended long ago, over":          {pass(&proto.Pass{EndedAt: timestamppb.New(now.Add(-15 * 24 * time.Hour))}), over, false},
		"the gift is on, over":          {pass(&proto.Pass{ExpiresAt: timestamppb.New(now.Add(time.Hour))}), over, false},
		"claims-provider older than FP": {pass(nil), over, false},
		"no claims":                     {nil, over, false},
	} {
		if got := giftUploadsOver(c.d, c.q, now); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
