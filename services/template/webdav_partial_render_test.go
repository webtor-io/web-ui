package template

import (
	"bytes"
	"encoding/json"
	"html/template"
	"os"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/i18n"
)

// The profile's WebDAV address carries the line that it is a password
// (design library-collections-2026-12-12 §4.5): it alone gives full access,
// collections included. Not before an address exists.
func TestWebDAVPartialSaysTheAddressIsAPassword(t *testing.T) {
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatalf("locales: %v", err)
	}
	defer locales.Close()
	helper := i18n.NewHelper(i18n.New(locales.FS()))
	tpl, err := template.New("webdav.html").Funcs(template.FuncMap{
		"t":        helper.T,
		"langPath": func(lang, p string) string { return p },
		"isPaid":   func(any) bool { return true },
		"domain":   func() string { return "https://example.com" },
		"json": func(s string) template.JS {
			b, _ := json.Marshal(s)
			return template.JS(b)
		},
	}).ParseFiles("../../templates/partials/profile/webdav.html")
	if err != nil {
		t.Fatal(err)
	}
	const line = "This address is your password"
	for url, want := range map[string]bool{"/s/abc/webdav/": true, "": false} {
		var buf bytes.Buffer
		ctx := map[string]any{"Lang": "en", "CSRF": "tok", "Claims": nil, "Data": map[string]any{"WebDAVURL": url}}
		if err := tpl.ExecuteTemplate(&buf, "profile/webdav", ctx); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(buf.String(), line); got != want {
			t.Errorf("address %q: the line %v, want %v", url, got, want)
		}
	}
}
