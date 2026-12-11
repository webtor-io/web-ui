package patreonlink

import (
	"bytes"
	"html/template"
	"os"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
)

// The real confirmation view, in every language: it names the signed-in
// account and posts back with the CSRF token. A t-vs-tp mix-up or a lost
// {{.Email}} in a translation only shows at execute time.
func TestConfirmViewRenders(t *testing.T) {
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = locales.Close() })
	h := i18n.NewHelper(i18n.New(locales.FS()))
	tpl, err := template.New("confirm.html").Funcs(template.FuncMap{
		"t":        h.T,
		"tp":       h.Tp,
		"langPath": func(lang, p string) string { return "[" + lang + "]" + p },
	}).ParseFiles("../../templates/views/patreonlink/confirm.html")
	if err != nil {
		t.Fatal(err)
	}
	type ctx struct {
		Lang, CSRF string
		User       *auth.User
	}
	for _, lang := range i18n.SupportedLangs {
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, "main", &ctx{Lang: lang, CSRF: "csrf-token", User: &auth.User{Email: "viewer@example.com"}}); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		out := buf.String()
		for _, want := range []string{
			"viewer@example.com",
			`<form method="post" action="[` + lang + `]/profile/patreon/link">`,
			`name="_csrf" value="csrf-token"`,
			`data-umami-event="patreon-link-confirm"`,
			`href="[` + lang + `]/profile"`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: missing %q:\n%s", lang, want, out)
			}
		}
		for _, bad := range []string{"profile.patreon.", "<no value>", "{{"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: %q in output:\n%s", lang, bad, out)
			}
		}
	}
}
