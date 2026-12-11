package auth

import (
	"html/template"
	"os"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/i18n"
)

// lib/auth/magicLink.js consumes a link requested in another browser only on
// a click, on the button the verify view puts into the shared auth/form
// partial. Without the button that link could not be used at all. Parsed in
// services/template's order: the view, then the partials.
func TestVerifyViewCarriesTheContinueButton(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	for view, want := range map[string]bool{"verify": true, "callback": false} {
		tpl, err := template.New(view+".html").Funcs(template.FuncMap{
			"t":           h.T,
			"langPath":    func(_, p string) string { return p },
			"asset":       func(string) template.HTML { return "" },
			"withContext": func(ctx, data any) any { return map[string]any{"Ctx": ctx, "Data": data} },
		}).ParseFiles("../../templates/views/auth/"+view+".html", "../../templates/partials/auth/form.html")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tpl.New("job/log").Parse(""); err != nil {
			t.Fatal(err)
		}
		var sb strings.Builder
		if err := tpl.ExecuteTemplate(&sb, "main", map[string]any{"Lang": "ru", "Data": &ProcessAuthData{}}); err != nil {
			t.Fatalf("%s: %v", view, err)
		}
		out := sb.String()
		has := strings.Contains(out, `id="magic-link-confirm"`) && strings.Contains(out, "Продолжить вход здесь")
		if has != want {
			t.Errorf("%s: confirm button rendered = %v, want %v:\n%s", view, has, want, out)
		}
		// The ids and data-* are what magicLink.js swaps the "Verifying" header
		// with while it waits for the click.
		swap := strings.Contains(out, `id="auth-title"`) && strings.Contains(out, `id="auth-subtitle"`) &&
			strings.Contains(out, `data-title="Подтвердите вход"`) &&
			strings.Contains(out, `data-subtitle="Прочитайте предупреждение ниже, прежде чем продолжить"`)
		if swap != want {
			t.Errorf("%s: header swap (#auth-title, #auth-subtitle, data-title, data-subtitle) rendered = %v, want %v:\n%s", view, swap, want, out)
		}
	}
}
