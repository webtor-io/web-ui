package template

import (
	"bytes"
	"html/template"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/vault"
)

// The Vault line a gift recipient reads in the tier card, the end strip and
// the letter: what is saved, when it goes, and that own files live only
// there. The partial is the sentence alone; the caller wraps it.
func TestGiftVaultSavedLine(t *testing.T) {
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatalf("locales: %v", err)
	}
	defer locales.Close()
	h := i18n.NewHelper(i18n.New(locales.FS()))
	tpl, err := template.New("vault_saved.html").Funcs(template.FuncMap{
		"t":  h.T,
		"tp": h.Tp,
		"tn": h.Tn,
	}).ParseFiles("../../templates/partials/gift/vault_saved.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	render := func(lang string, s *vault.VaultSaved) string {
		t.Helper()
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, "gift/vault_saved", map[string]any{
			"Ctx":  map[string]any{"Lang": lang},
			"Data": s,
		}); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		return buf.String()
	}
	saved := &vault.VaultSaved{Count: 2, Bytes: 12 << 30, DeleteAfter: 7 * 24 * time.Hour}

	out := render("ru", saved)
	for _, want := range []string{
		"В Vault сохранено 2 (12 GB).",
		"Через 7 дней после конца подарка",
		"Ваши собственные файлы в Vault хранятся только там.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("ru: no %q in %q", want, out)
		}
	}
	if out := render("ru", &vault.VaultSaved{Count: 1, Bytes: 1 << 30, DeleteAfter: 24 * time.Hour}); !strings.Contains(out, "Через 1 день после") {
		t.Errorf("ru, one day: %q", out)
	}
	if out := render("en", saved); !strings.Contains(out, "Saved in your Vault: 2 (12 GB). 7 days after the gift ends") {
		t.Errorf("en: %q", out)
	}

	if len(i18n.SupportedLangs) != 12 {
		t.Fatalf("locales %q, want all 12", i18n.SupportedLangs)
	}
	for _, lang := range i18n.SupportedLangs {
		out := render(lang, saved)
		for _, want := range []string{"12 GB", "7 "} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q in %q", lang, want, out)
			}
		}
		for _, bad := range []string{"gift.vault.", "{{", "<no value>", "<p"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: %q in %q", lang, bad, out)
			}
		}
	}

	if out := render("en", nil); strings.TrimSpace(out) != "" {
		t.Errorf("nothing saved, yet %q", out)
	}
}
