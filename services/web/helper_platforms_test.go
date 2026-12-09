package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/platforms"
)

// platformNames joins the labels the site names by the language's
// separator; a helper without a list (LINKS off, no file, the zero Helper
// of the template tests) names none.
func TestPlatformNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "platforms.json")
	if err := os.WriteFile(path, []byte(`{"platforms":[`+
		`{"name":"example","enabled":true,"site":{"label":"Example","slug":"example-video-downloader"}},`+
		`{"name":"other","enabled":true,"site":{"label":"Other","slug":"other-video-downloader"}}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &Helper{sites: platforms.NewList(path, "webtor.example", nil)}
	if got := h.PlatformNames(", "); got != "Example, Other" {
		t.Fatalf(`PlatformNames(", ") = %q`, got)
	}
	if got := h.PlatformNames("、"); got != "Example、Other" {
		t.Fatalf(`PlatformNames("、") = %q`, got)
	}
	if got := len(h.PlatformSites()); got != 2 {
		t.Fatalf("PlatformSites: %d sites", got)
	}
	zero := &Helper{}
	if got := zero.PlatformNames(", "); got != "" {
		t.Fatalf("no list: PlatformNames = %q", got)
	}
	if got := zero.PlatformSites(); got != nil {
		t.Fatalf("no list: PlatformSites = %v", got)
	}
}

// The demo menu shows what this instance opens: a torrent always, a page or
// a file only with links on, a post only with links on and while the site
// names its platform (the list, read again every Reload), labelled from the
// list. With nothing to show it is the DEMO_MAGNET torrent, as before.
func TestDemoItemsFollowLinksAndPlatforms(t *testing.T) {
	const site = `{"name":"example","enabled":true,"site":{"label":"Example","slug":"example-video-downloader"}}`
	path := filepath.Join(t.TempDir(), "platforms.json")
	write := func(rules string) {
		if err := os.WriteFile(path, []byte(`{"platforms":[`+rules+`]}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(site)
	clock := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	sites := platforms.NewList(path, "webtor.example", func() time.Time { return clock })
	demo := common.ParseDemoExamples(`[{"kind":"torrent","url":"magnet:?xt=urn:btih:08ada5a7a6183aae1e09d831df6748d566095a10"},` +
		`{"kind":"page","url":"https://example.org/p"},{"kind":"file","url":"https://example.org/f.mp4"},` +
		`{"kind":"post","platform":"example","url":"https://example.org/x"},` +
		`{"kind":"post","platform":"other","url":"https://example.net/y"}]`)
	if len(demo) != 5 {
		t.Fatalf("%d examples", len(demo))
	}
	kinds := func(items []common.DemoExample) string {
		var s []string
		for _, e := range items {
			k := e.Kind
			if e.Platform != "" {
				k += "(" + e.Platform + " " + e.Label + ")"
			}
			s = append(s, k)
		}
		return strings.Join(s, ", ")
	}
	h := &Helper{demo: demo, sites: sites, demoMagnet: "magnet:?xt=urn:btih:demo"}
	if got := kinds(h.DemoExamples()); got != "torrent" {
		t.Errorf("links off: page shown: %s", got)
	}
	h.linksEnabled = true
	if got := kinds(h.DemoExamples()); got != "torrent, page, file, post(example Example)" {
		t.Errorf("links on: %s (other shown, or a post without its label)", got)
	}
	if demo[3].Label != "" {
		t.Error("DemoExamples wrote the label into the configured list")
	}
	write("")
	clock = clock.Add(platforms.Reload)
	if got := kinds(h.DemoExamples()); got != "torrent, page, file" {
		t.Errorf("platform off the list: %s", got)
	}
	for name, h := range map[string]*Helper{
		"empty config":                 {linksEnabled: true, sites: sites, demoMagnet: "magnet:?xt=urn:btih:demo"},
		"links off, no torrent listed": {demo: demo[1:], sites: sites, demoMagnet: "magnet:?xt=urn:btih:demo"},
	} {
		if got := h.DemoExamples(); len(got) != 1 || got[0] != (common.DemoExample{Kind: "torrent", URL: "magnet:?xt=urn:btih:demo"}) {
			t.Errorf("%s: %+v, want the DEMO_MAGNET torrent alone", name, got)
		}
	}
	if got := (&Helper{}).DemoExamples(); len(got) != 1 || got[0].Kind != "torrent" {
		t.Errorf("zero Helper: %+v", got)
	}
}
