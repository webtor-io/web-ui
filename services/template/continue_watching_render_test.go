package template

import (
	"bytes"
	"encoding/json"
	"html"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/models"
)

// The home page's ribbon in every locale: the cross is a form of its own beside
// the card's link (a form inside it would open the card), and the fragment the
// form asks for renders the ribbon, and nothing once the last card is gone.
func TestContinueWatchingRibbon(t *testing.T) {
	const partial = "../../templates/partials/continue_watching.html"
	index, err := os.ReadFile("../../templates/views/index.html")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("<div id=\"continue-watching\"[^>]*data-async-layout=\"\\{\\{`(.*?)`\\}\\}\"").FindSubmatch(index)
	if m == nil {
		t.Fatal("index.html has no #continue-watching with a layout of its own")
	}
	type data struct{ ContinueWatching []*models.WatchHistory }
	card := &models.WatchHistory{ResourceID: strings.Repeat("a", 40), Path: "/a.mkv", Position: 40, Duration: 100, UpdatedAt: time.Now()}
	card.Title = `A "quoted" name`
	for _, lang := range []string{"en", "ru", "es", "de", "fr", "pt", "it", "pl", "tr", "nl", "cs", "zh"} {
		tpl, err := template.New("x").Funcs(stubFuncs(t, template.FuncMap{
			"t":           i18nT(t),
			"langPath":    func(lang, p string) string { return "/" + lang + p },
			"timeAgoLang": func(string, time.Time) string { return "now" },
			"posterURL":   func(...any) string { return "/poster.jpg" },
			"json": func(v any) template.JS {
				b, _ := json.Marshal(v)
				return template.JS(b)
			},
			"withContext": func(ctx, d any) any { return map[string]any{"Ctx": ctx, "Data": d} },
		}, partial)).ParseFiles(partial)
		if err != nil {
			t.Fatal(err)
		}
		if tpl, err = tpl.New("layout").Parse(string(m[1])); err != nil {
			t.Fatal(err)
		}
		render := func(d data) string {
			t.Helper()
			var b bytes.Buffer
			if err := tpl.Execute(&b, map[string]any{"Lang": lang, "CSRF": "the-token", "Data": d}); err != nil {
				t.Fatalf("%s: %v", lang, err)
			}
			return b.String()
		}
		got := render(data{[]*models.WatchHistory{card}})
		link, form := strings.Index(got, "</a>"), strings.Index(got, "<form")
		if link < 0 || form < link || strings.Count(got, "<form") != 1 {
			t.Errorf("%s: the form is not one, after the link (link ends at %d, form at %d)", lang, link, form)
		}
		for _, want := range []string{
			`action="/` + lang + `/watch/remove"`, `data-async-target="#continue-watching"`,
			`name="_csrf" value="the-token"`, `name="resource_id" value="` + card.ResourceID + `"`,
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: no %s", lang, want)
			}
		}
		if text := html.UnescapeString(got); strings.Contains(text, "library.continueWatching") || !strings.Contains(text, `return confirm("`) {
			t.Errorf("%s: a bare key, or no question before the removal:\n%s", lang, text[strings.Index(text, "<form"):])
		}
		if got := strings.TrimSpace(render(data{})); got != "" {
			t.Errorf("%s: with no cards left: %q, want nothing", lang, got)
		}
	}
}
