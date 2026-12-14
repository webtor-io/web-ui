package common

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/platforms"
)

// repoRoot is two levels up from handlers/common.
const repoRoot = "../.."

func locales(t *testing.T) map[string]map[string]string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(repoRoot, "locales/??.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no locales found: %v", err)
	}
	out := map[string]map[string]string{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		// Plain strings only: pluralised keys are objects of CLDR forms and
		// belong to the i18n parity test, not to the copy checks here.
		var raw map[string]any
		if err := json.Unmarshal(b, &raw); err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		d := make(map[string]string, len(raw))
		for k, v := range raw {
			if s, ok := v.(string); ok {
				d[k] = s
			}
		}
		out[strings.TrimSuffix(filepath.Base(p), ".json")] = d
	}
	return out
}

// TestEveryToolDeclaresItsBody guards the failure mode that shipped once: a
// tool registered here without a body renders a URL with nothing between the
// hero and the footer. It used to be possible because the body was a partial
// looked up by name at render time; now it is this list, and an empty one is
// the same blank page.
func TestEveryToolDeclaresItsBody(t *testing.T) {
	for _, tool := range Tools {
		if len(tool.Sections) == 0 {
			t.Errorf("/%s declares no sections — that page renders blank", tool.Url)
			continue
		}
		if tool.Sections[0].Kind != AboutSteps {
			t.Errorf("/%s opens with %q — every tool page opens with the steps section, which carries the #how anchor", tool.Url, tool.Sections[0].Kind)
		}
		for _, s := range tool.Sections {
			if s.Prefix != tool.AboutKey() {
				t.Errorf("/%s: section %q has prefix %q, want %q — the init stamp did not run", tool.Url, s.Key, s.Prefix, tool.AboutKey())
			}
			switch s.Kind {
			case AboutCompare:
				if len(s.Cols) != 2 {
					t.Errorf("/%s: comparison %q has %d columns, want 2", tool.Url, s.Key, len(s.Cols))
				}
			case AboutChecklist:
				if s.Items == 0 {
					t.Errorf("/%s: checklist %q lists no items", tool.Url, s.Key)
				}
			case AboutProse:
				if len(s.Paras) == 0 {
					t.Errorf("/%s: prose section %q has no paragraphs", tool.Url, s.Key)
				}
			}
		}
	}
}

// TestEveryToolHasItsCopyInEveryLocale covers the tool's own labels — the
// footer link, the tools grid, the meta description — and its FAQ pairs,
// which FaqSchema silently drops when a translation is missing. The page
// body's keys are checked against the rendered markup in services/template,
// which is exact rather than a guess at what the template asks for.
func TestEveryToolHasItsCopyInEveryLocale(t *testing.T) {
	locs := locales(t)
	for _, tool := range Tools {
		keys := []string{tool.Title, tool.Benefit, tool.Description}
		for _, p := range tool.FaqPairs() {
			keys = append(keys, p[0], p[1])
		}
		for lang, d := range locs {
			for _, k := range keys {
				if strings.TrimSpace(d[k]) == "" {
					t.Errorf("/%s: %s missing in locales/%s.json", tool.Url, k, lang)
				}
			}
		}
	}
}

// TestAboutKeyFollowsTheURL pins the kebab-URL/camel-key convention every
// locale key on these pages is built from.
func TestAboutKeyFollowsTheURL(t *testing.T) {
	for _, tool := range Tools {
		want := "tool." + camelName(tool.Url) + ".about"
		if got := tool.AboutKey(); got != want {
			t.Errorf("/%s: AboutKey() = %q, want %q", tool.Url, got, want)
		}
		// The title key is written out by hand; if it disagrees with the
		// derived prefix, the page body reads another tool's copy.
		if !strings.HasPrefix(tool.Title, "tool."+camelName(tool.Url)+".") {
			t.Errorf("/%s: title key %q does not match the URL", tool.Url, tool.Title)
		}
	}
}

// camelName mirrors the i18n key prefix: torrent-to-mp4 → torrentToMp4.
func camelName(url string) string {
	parts := strings.Split(url, "-")
	out := parts[0]
	for _, p := range parts[1:] {
		if p == "" {
			continue
		}
		out += strings.ToUpper(p[:1]) + p[1:]
	}
	return out
}

// TestToolByURL: every registered page resolves to itself, and nothing else
// resolves at all — the lookup is the whitelist for request values that name
// a tool, so near-misses (a leading slash, other case, a path) must not pass.
func TestToolByURL(t *testing.T) {
	for _, tool := range Tools {
		got := ToolByURL(tool.Url)
		if got == nil || got.Url != tool.Url {
			t.Errorf("ToolByURL(%q) = %v, want the /%s entry", tool.Url, got, tool.Url)
		}
	}
	for _, v := range []string{"", "/magnet-to-torrent", "Magnet-To-Torrent", "magnet-to-torrent/", "magnet-to-torrent?x=1", "../magnet-to-torrent", "home"} {
		if got := ToolByURL(v); got != nil {
			t.Errorf("ToolByURL(%q) = /%s, want nil", v, got.Url)
		}
	}
}

// TestDropUploadPages: where uploads are off, the page about uploading one's
// own files leaves the list every route, the sitemap, the footer and the
// related cards read; the other pages stay, in their order.
func TestDropUploadPages(t *testing.T) {
	saved := slices.Clone(Tools)
	t.Cleanup(func() { Tools = saved })
	const url = "private-cloud-media-server"
	if tool := ToolByURL(url); tool == nil || !tool.Uploads {
		t.Fatalf("ToolByURL(%q) = %v, want the uploads page", url, tool)
	}
	DropUploadPages()
	if tool := ToolByURL(url); tool != nil {
		t.Errorf("ToolByURL(%q) = /%s after DropUploadPages, want nil", url, tool.Url)
	}
	if len(Tools) != len(saved)-1 {
		t.Errorf("%d pages after DropUploadPages, want %d", len(Tools), len(saved)-1)
	}
	var want, got []string
	for _, tool := range saved {
		if tool.Url != url {
			want = append(want, tool.Url)
		}
	}
	for _, tool := range Tools {
		got = append(got, tool.Url)
	}
	if !slices.Equal(got, want) {
		t.Errorf("pages after DropUploadPages:\n got %v\nwant %v", got, want)
	}
}

// The Stremio addon landing must not read as free: streams through Webtor's
// servers need a paid plan (handlers/stremio, requiresPayment), and "no
// debrid subscription is needed" said the opposite. The description (meta,
// og and the lead under the H1) and the benefit line say so in every locale;
// by the owner's decision no key of the page names a debrid service.
func TestStremioAddonLandingSaysThePlanIsPaid(t *testing.T) {
	paid := map[string]string{
		"en": "paid", "ru": "платн", "es": "de pago", "de": "bezahlt", "fr": "payante", "pt": "pago",
		"it": "a pagamento", "pl": "płatn", "tr": "ücretli", "nl": "betaald", "cs": "placen", "zh": "付费",
	}
	for lang, d := range locales(t) {
		stem, ok := paid[lang]
		if !ok {
			t.Errorf("%s: no word for \"paid\" in this test", lang)
			continue
		}
		for _, k := range []string{"tool.webtorStremioAddon.description", "tool.webtorStremioAddon.about.benefits.item3"} {
			if !strings.Contains(strings.ToLower(d[k]), stem) {
				t.Errorf("%s: %s does not say the plan is paid: %q", lang, k, d[k])
			}
		}
		for k, v := range d {
			if !strings.HasPrefix(k, "tool.webtorStremioAddon.") {
				continue
			}
			for _, banned := range []string{"debrid", "torbox"} {
				if strings.Contains(strings.ToLower(v), banned) {
					t.Errorf("%s: %s names %q: %q", lang, k, banned, v)
				}
			}
		}
	}
}

// /watch-torrents-ios says only what its sources say. Safari's compact layout
// hides Share behind ••• (Apple Support, 2026-09), so every locale names both
// taps. uTorrent Lite's own page lists iPadOS, not iPhone, among the
// platforms it supports; the comparison quotes that list instead of offering
// Lite as an iPhone app.
func TestIOSGuideKeepsToItsSources(t *testing.T) {
	const p = "tool.watchTorrentsIos.about."
	for lang, d := range locales(t) {
		if v := d[p+"explained.p3"]; !strings.Contains(v, "•••") {
			t.Errorf("%s: explained.p3 does not mention the ••• button: %q", lang, v)
		}
		if v := d[p+"utorrent.subtitle"]; !strings.Contains(v, "iPadOS") || !strings.Contains(v, "Edge") {
			t.Errorf("%s: utorrent.subtitle does not quote Lite's platform list: %q", lang, v)
		}
	}
}

// TestAddPlatformPages: a page per platform the list names, after the static
// pages, each with its own keys derived from the shared copy and its own
// section prefixes. A slug a page already has, or copy that does not derive,
// adds no page. The pages are listed and served while the list has their
// platform, and a platform page relates only to the other platform pages.
func TestAddPlatformPages(t *testing.T) {
	saved, savedOn := slices.Clone(Tools), platformOn
	t.Cleanup(func() { Tools, platformOn = saved, savedOn })
	on := map[string]bool{"example": true, "other": true}
	type call struct {
		from, to string
		data     map[string]any
	}
	var calls []call
	derive := func(from, to string, data map[string]any) error {
		calls = append(calls, call{from, to, data})
		if to == "tool.brokenVideoDownloader" {
			return errors.New("no key under tool.platform")
		}
		return nil
	}
	added := AddPlatformPages([]platforms.Site{
		{Name: "example", Label: "Example", Slug: "example-video-downloader"},
		{Name: "other", Label: "Other", Slug: "other-video-downloader"},
		{Name: "taken", Label: "Taken", Slug: "online-torrent-downloader"},
		{Name: "broken", Label: "Broken", Slug: "broken-video-downloader"},
	}, func(name string) bool { return on[name] }, derive)

	for _, u := range added {
		if u == "online-torrent-downloader" {
			t.Errorf("added online-torrent-downloader: a static page's slug")
		}
	}
	if want := []string{"example-video-downloader", "other-video-downloader"}; !slices.Equal(added, want) {
		t.Fatalf("added %v, want %v", added, want)
	}
	// The taken slug is refused before its copy is derived.
	if len(calls) != 3 || !reflect.DeepEqual(calls[0], call{"tool.platform", "tool.exampleVideoDownloader", map[string]any{"Platform": "Example"}}) ||
		calls[1].to != "tool.otherVideoDownloader" || calls[2].to != "tool.brokenVideoDownloader" {
		t.Errorf("derive calls %v", calls)
	}

	var urls, want []string
	for _, tool := range Tools {
		urls = append(urls, tool.Url)
	}
	for _, tool := range saved {
		want = append(want, tool.Url)
	}
	want = append(want, added...)
	if !slices.Equal(urls, want) {
		t.Fatalf("Tools after AddPlatformPages:\n got %v\nwant %v", urls, want)
	}

	example, other := &Tools[len(saved)], &Tools[len(saved)+1]
	if example.Title != "tool.exampleVideoDownloader.title" || example.Benefit != "tool.exampleVideoDownloader.benefit" ||
		example.Description != "tool.exampleVideoDownloader.description" || example.Platform != "example" {
		t.Errorf("example page %+v", *example)
	}
	for _, tc := range []struct {
		tool   *Tool
		prefix string
	}{{example, "tool.exampleVideoDownloader.about"}, {other, "tool.otherVideoDownloader.about"}} {
		if len(tc.tool.Sections) == 0 {
			t.Fatalf("%s has no sections", tc.tool.Url)
		}
		for _, s := range tc.tool.Sections {
			if s.Prefix != tc.prefix {
				t.Errorf("%s prefix %s, want %s", tc.tool.Platform, s.Prefix, tc.prefix)
			}
		}
	}

	listed := func() (out []string) {
		for _, tool := range ListedTools() {
			out = append(out, tool.Url)
		}
		return
	}
	related := func(url string) (out []string) {
		tool := ToolByURL(url)
		if tool == nil {
			t.Fatalf("ToolByURL(%q) = nil", url)
		}
		for _, r := range Related(tool) {
			out = append(out, r.Url)
		}
		return
	}
	if got := listed(); !slices.Equal(got, want) {
		t.Errorf("listed with both on: %v", got)
	}
	if got := related("example-video-downloader"); !slices.Equal(got, []string{"other-video-downloader"}) {
		t.Errorf("related to example with other on: %v", got)
	}
	// A static page's related cards are the static pages, as before.
	if got, wantStatic := related("magnet-to-torrent"), without(want[:len(saved)], "magnet-to-torrent"); !slices.Equal(got, wantStatic) {
		t.Errorf("related to magnet-to-torrent:\n got %v\nwant %v", got, wantStatic)
	}

	on["other"] = false
	if got := listed(); slices.Contains(got, "other-video-downloader") || !slices.Contains(got, "example-video-downloader") {
		t.Errorf("listed with other off: %v", got)
	}
	if ToolByURL("other-video-downloader") != nil {
		t.Error("ToolByURL(other-video-downloader) with other off: not nil")
	}
	if ToolByURL("example-video-downloader") == nil {
		t.Error("ToolByURL(example-video-downloader) with example on: nil")
	}
	if got := related("example-video-downloader"); len(got) != 0 {
		t.Errorf("related to example with other off: %v, want none", got)
	}
}

func without(list []string, s string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(v string) bool { return v == s })
}

// TestPlatformPageNoun: a platform whose posts are a noun of their own
// (site.noun: clips) gets the shared copy and then that noun's over it,
// tool.platformClips, in that order, so the noun's keys win. A noun without
// copy adds no page, as copy that does not derive. Every other platform gets
// the shared copy alone.
func TestPlatformPageNoun(t *testing.T) {
	saved, savedOn := slices.Clone(Tools), platformOn
	t.Cleanup(func() { Tools, platformOn = saved, savedOn })
	var calls []string
	derive := func(from, to string, data map[string]any) error {
		calls = append(calls, from+" > "+to)
		if from == "tool.platformNone" {
			return errors.New("no key under tool.platformNone")
		}
		return nil
	}
	added := AddPlatformPages([]platforms.Site{
		{Name: "example", Label: "Example", Slug: "example-video-downloader"},
		{Name: "clip", Label: "Clip", Slug: "clip-clip-downloader", Noun: "clips"},
		{Name: "none", Label: "None", Slug: "none-clip-downloader", Noun: "none"},
	}, func(string) bool { return true }, derive)
	if want := []string{"example-video-downloader", "clip-clip-downloader"}; !slices.Equal(added, want) {
		t.Errorf("added %v, want %v", added, want)
	}
	want := []string{
		"tool.platform > tool.exampleVideoDownloader",
		"tool.platform > tool.clipClipDownloader", "tool.platformClips > tool.clipClipDownloader",
		"tool.platform > tool.noneClipDownloader", "tool.platformNone > tool.noneClipDownloader",
	}
	if !slices.Equal(calls, want) {
		t.Errorf("derive calls\n got %v\nwant %v", calls, want)
	}
	if tool := ToolByURL("clip-clip-downloader"); tool == nil || tool.Title != "tool.clipClipDownloader.title" || tool.Platform != "clip" {
		t.Errorf("clip page %+v", tool)
	}
}

// TestPlatformPageChannels: the noun values give a platform whose links open
// posts of public channels, site.noun: channels, reads the real locales'
// tool.platformChannels. The page's H1 says videos of one's own channel, its
// steps no longer offer a choice among a post's several videos, and the keys
// the noun has not are the shared ones. Without the keys the values' noun
// would take the page off (reason=keys): a 404.
func TestPlatformPageChannels(t *testing.T) {
	saved, savedOn, savedLangs := slices.Clone(Tools), platformOn, i18n.SupportedLangs
	t.Cleanup(func() { Tools, platformOn, i18n.SupportedLangs = saved, savedOn, savedLangs })
	svc := i18n.New(os.DirFS(filepath.Join(repoRoot, "locales")))
	added := AddPlatformPages([]platforms.Site{{Name: "example", Label: "Example", Slug: "example-video-downloader", Noun: "channels"}},
		func(string) bool { return true }, svc.Derive)
	tool := ToolByURL("example-video-downloader")
	if len(added) != 1 || tool == nil {
		t.Fatalf("added %v: no page for the noun channels", added)
	}
	h := i18n.NewHelper(svc)
	if got, want := h.T("en", tool.Benefit), "Save Videos from Your Own Example Channel"; got != want {
		t.Errorf("H1 %q, want %q", got, want)
	}
	step := func(n string) string { return h.T("en", tool.Sections[0].Prefix+".steps.step"+n+".text") }
	if s := step("2"); strings.Contains(s, "several") {
		t.Errorf("step 2 offers a choice among several videos: %q", s)
	}
	if s := step("3"); !strings.HasPrefix(s, "The video plays in the browser.") {
		t.Errorf("step 3 is not the shared one: %q", s)
	}
}
