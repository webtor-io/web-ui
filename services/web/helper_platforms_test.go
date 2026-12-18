package web

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	hc "github.com/webtor-io/web-ui/handlers/common"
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
	demo := common.ParseDemoExamples(`[{"kind":"torrent","url":"magnet:?xt=urn:btih:13579bdf02468ace13579bdf02468ace13579bdf"},` +
		`{"kind":"page","url":"https://example.org/p","hash":"0123456789abcdef0123456789abcdef01234567"},{"kind":"file","url":"https://example.org/f.mp4"},` +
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
	// No DEMO_EXAMPLES and no DEMO_MAGNET (a self-hosted instance that sets
	// neither): no demo, not a button posting an empty address.
	if got := (&Helper{}).DemoExamples(); len(got) != 0 {
		t.Errorf("zero Helper: %+v, want none", got)
	}
	if got := (&Helper{demo: demo[1:], sites: sites}).DemoExamples(); len(got) != 0 {
		t.Errorf("links off, no torrent listed, no DEMO_MAGNET: %+v, want none", got)
	}
}

// The footer (tools) and the related cards (relatedTools) follow the list the
// way serve.go wires it: a platform turned off in the file leaves them on the
// next read, and comes back when it is turned on again.
func TestToolsFollowThePlatformList(t *testing.T) {
	saved := slices.Clone(hc.Tools)
	t.Cleanup(func() { hc.Tools = saved })
	path := filepath.Join(t.TempDir(), "platforms.json")
	write := func(enabled string) {
		if err := os.WriteFile(path, []byte(`{"platforms":[`+
			`{"name":"example","enabled":`+enabled+`,"site":{"label":"Example","slug":"example-video-downloader"}},`+
			`{"name":"other","enabled":true,"site":{"label":"Other","slug":"other-video-downloader"}}]}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("true")
	now := time.Unix(0, 0)
	sites := platforms.NewList(path, "webtor.example", func() time.Time { return now })
	hc.AddPlatformPages(sites.Sites(), sites.On, func(string, string, map[string]any) error { return nil })
	h := &Helper{sites: sites}
	listed := func(url string) bool {
		return slices.ContainsFunc(h.Tools(), func(tool hc.Tool) bool { return tool.Url == url })
	}
	related := func() []hc.Tool { return h.RelatedTools(&hc.Tool{Url: "other-video-downloader", Platform: "other"}) }
	for _, enabled := range []bool{true, false, true} {
		write(strconv.FormatBool(enabled))
		now = now.Add(platforms.Reload)
		if got := listed("example-video-downloader"); got != enabled {
			t.Errorf("enabled=%v: tools lists the page: %v", enabled, got)
		}
		if got := len(related()) == 1; got != enabled {
			t.Errorf("enabled=%v: related %v", enabled, related())
		}
		if !listed("magnet-to-torrent") || !listed("other-video-downloader") {
			t.Errorf("enabled=%v: the other pages left the list", enabled)
		}
	}
}
