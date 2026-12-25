package profile

import (
	"bytes"
	"html/template"
	"os"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/i18n"
)

type stremioTestCtx struct {
	Ctx struct {
		Lang string
		CSRF string
	}
	Data string
}

func newStremioRenderer(t *testing.T) *template.Template {
	t.Helper()
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	tmpl, err := template.New("stremio.html").Funcs(template.FuncMap{
		"t":                     h.T,
		"tp":                    h.Tp,
		"langPath":              func(lang, p string) string { return "[" + lang + "]" + p },
		"domain":                func() string { return "https://webtor.io" },
		"domainWithoutProtocol": func() string { return "webtor.io" },
		"json":                  func(v any) template.JS { return template.JS(`"` + strings.ReplaceAll(v.(string), `"`, `\"`) + `"`) },
		"asset":                 func(name string) template.HTML { return template.HTML("<!-- asset " + name + " -->") },
	}).ParseFiles("../../templates/partials/profile/stremio.html")
	if err != nil {
		t.Fatal(err)
	}
	return tmpl
}

func renderStremio(t *testing.T, tmpl *template.Template, lang, token string) string {
	t.Helper()
	d := &stremioTestCtx{Data: token}
	d.Ctx.Lang = lang
	d.Ctx.CSRF = "csrf-tok"
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "profile/stremio", d); err != nil {
		t.Fatalf("lang=%s: %v", lang, err)
	}
	return buf.String()
}

// Fresh account: Install is the primary action and mints the token through
// the generate form; the link-only path stays available; every locale resolves.
func TestStremioBlockFreshOffersOneClickInstall(t *testing.T) {
	tmpl := newStremioRenderer(t)
	for _, lang := range i18n.SupportedLangs {
		out := renderStremio(t, tmpl, lang, "")
		for _, want := range []string{
			`data-stremio-generate`, `data-stremio-install`,
			`data-umami-event="stremio-install-addon" data-umami-event-stage="fresh"`,
			`data-umami-event="stremio-generate-addon-url"`,
			`https://www.stremio.com/downloads`,
			`/stremio/url/generate`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("lang=%s: fresh block lacks %s", lang, want)
			}
		}
		if strings.Contains(out, "profile.stremio.") {
			t.Errorf("lang=%s: unresolved translation key:\n%s", lang, out)
		}
		if strings.Contains(out, "data-stremio-deeplink") {
			t.Errorf("lang=%s: no token, no deep link", lang)
		}
	}
}

// Token state: the deep link is the primary action and carries the marker the
// module uses to auto-open it; copy and rotation remain.
func TestStremioBlockTokenLeadsWithDeepLink(t *testing.T) {
	tmpl := newStremioRenderer(t)
	out := renderStremio(t, tmpl, "en", "/s/abc/manifest.json")
	for _, want := range []string{
		`href="stremio://webtor.io/s/abc/manifest.json" data-stremio-deeplink`,
		`data-umami-event-stage="token"`,
		`value="https://webtor.io/s/abc/manifest.json"`,
		`/stremio/url/regenerate`,
		`stremio-copy-addon-url`,
		`https://www.stremio.com/downloads`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("token block lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, "data-stremio-generate") {
		t.Error("token state must not offer the generate form")
	}
}

// The block without a word about a trial title, in both its states: what the
// control group and an account on a plan see, byte for byte as it was before
// there was one. The golden is not recorded again.
func TestStremioBlockWithoutATrialIsUnchanged(t *testing.T) {
	tmpl := newStremioRenderer(t)
	var got strings.Builder
	for _, lang := range []string{"en", "ru"} {
		for _, token := range []string{"", "/s/abc/manifest.json"} {
			got.WriteString("=== " + lang + ", addon URL: " + token + "\n" + renderStremio(t, tmpl, lang, token))
		}
	}
	const golden = "testdata/stremio_block.golden.html"
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != string(want) {
		t.Errorf("the block changed from %s:\n%s", golden, got.String())
	}
}

// Both forms post on their own without JS too, so each carries the page's
// CSRF token: without it the POST is a 400 (the async path adds a header).
func TestStremioFormsCarryCSRF(t *testing.T) {
	tmpl := newStremioRenderer(t)
	for _, token := range []string{"", "/s/abc/manifest.json"} {
		out := renderStremio(t, tmpl, "en", token)
		if n := strings.Count(out, `<input type="hidden" name="_csrf" value="csrf-tok" />`); n != 1 || strings.Count(out, "<form") != 1 {
			t.Errorf("token %q: %d CSRF fields for %d forms, want one in the one form", token, n, strings.Count(out, "<form"))
		}
	}
}
