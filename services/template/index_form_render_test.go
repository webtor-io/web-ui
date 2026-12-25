package template

import (
	"bytes"
	"fmt"
	"html/template"
	"maps"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	hc "github.com/webtor-io/web-ui/handlers/common"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/platforms"
)

// indexData mirrors handlers/index.Data (importing it would be a cycle): the
// fields views/index.html reads on the page a visitor lands on.
type indexData struct {
	Instruction string
	Tool        *hc.Tool
	// Job, Args and Onboarding are read through `has`; nil pointers keep
	// the job log and the checklist out of the render.
	Job              *struct{}
	Args             *struct{ Query string }
	Onboarding       *struct{}
	ContinueWatching []struct{}
}

// renderIndexMain executes views/index.html's "main" with the translation
// funcs echoing their key, and the sub-templates it pulls in stubbed out.
func renderIndexMain(t *testing.T, tool *hc.Tool, extra ...map[string]interface{}) string {
	t.Helper()
	return renderIndexMainWith(t, tool, nil, extra...)
}

// renderIndexMainWith is renderIndexMain with funcs put over its stubs.
func renderIndexMainWith(t *testing.T, tool *hc.Tool, over template.FuncMap, extra ...map[string]interface{}) string {
	t.Helper()
	echo := func(lang, key string, args ...interface{}) string { return key }
	funcs := template.FuncMap{
		"t": echo,
		"tn": func(lang, key string, count int, args ...interface{}) string {
			return fmt.Sprintf("tn(%s,%d,%v)", key, count, args)
		},
		"langPath": func(lang, p string) string { return p },
		// Same semantics as web.Helper.Has.
		"has": func(obj any, field string) bool {
			f := reflect.Indirect(reflect.ValueOf(obj)).FieldByName(field)
			return f.IsValid() && !f.IsNil()
		},
		"asset": func(p string) template.HTML { return "" },
		"demoExamples": func() []common.DemoExample {
			return []common.DemoExample{{Kind: "torrent", URL: "magnet:?xt=urn:btih:demo"}}
		},
		"seoFriendly":    func(s string) string { return s },
		"canonicalURL":   func(lang, p string) string { return p },
		"domain":         func() string { return "" },
		"isPaid":         func(any) bool { return true },
		"promoOffer":     func() bool { return false },
		"giftStrip":      func(any) any { return nil },
		"rewardEndStrip": func(u, d any) any { return nil },
		"withContext": func(ctx, data interface{}) interface{} {
			return map[string]interface{}{"Ctx": ctx, "Data": data}
		},
		// Uploads are off here: their markup is TestDropzoneUploads' subject.
		"uploadsEnabled": func() bool { return false },
		"linksEnabled":   func() bool { return false },
		"newYear":        func() bool { return false },
		"platformSites":  func() []platforms.Site { return nil },
		"platformNames":  func(string) string { return "" },
		"hasAuth":        func(any) bool { return false },
		"tp":             func(lang, key string, args ...interface{}) string { return key },
		"uploadCap":      func(any) string { return "" },
	}
	maps.Copy(funcs, over)
	b, err := os.ReadFile("../../templates/views/index.html")
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := template.New("index").Funcs(funcs).Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tpl.ParseFiles("../../templates/partials/about/heading.html"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"hero_backdrop", "hero_wave", "load/progress", "promo", "onboarding_checklist", "continue_watching", "discover", "about", "private/refusal", "upload/log"} {
		if _, err := tpl.Parse(`{{ define "` + name + `" }}{{ end }}`); err != nil {
			t.Fatal(err)
		}
	}
	// The strips leave a mark: where they render is TestGiftStripsOnlyOnTheHomePage's subject.
	if _, err := tpl.Parse(`{{ define "gift/strips" }}` + giftStripsMark + `{{ end }}{{ define "reward/strip" }}[reward/strip {{ .Data }}]{{ end }}{{ define "hero_snow" }}[hero_snow]{{ end }}`); err != nil {
		t.Fatal(err)
	}
	ctx := map[string]interface{}{
		"Lang": "en",
		"Data": &indexData{Tool: tool},
	}
	for _, e := range extra {
		for k, v := range e {
			ctx[k] = v
		}
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", ctx); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

// The New Year look is on the home and the tool pages, only in season
// (web.Helper.NewYear; its dates are web.TestIsNewYear's subject). Snow and the class that turns
// dust into toys come and go together.
func TestNewYearHero(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tool   *hc.Tool
		season bool
	}{
		{"home in season", nil, true},
		{"home out of season", nil, false},
		{"tool page in season", &hc.Tools[0], true},
		{"tool page out of season", &hc.Tools[0], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := renderIndexMainWith(t, tc.tool, template.FuncMap{"newYear": func() bool { return tc.season }})
			if got := strings.Contains(page, "[hero_snow]"); got != tc.season {
				t.Errorf("snow = %v, want %v", got, tc.season)
			}
			if got := strings.Contains(page, `<section class="hero-ny flex`); got != tc.season {
				t.Errorf("hero-ny = %v, want %v", got, tc.season)
			}
		})
	}
}

// submitButton cuts the magnet form's submit button out of the page.
func submitButton(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `<button type="submit" class="btn join-item btn-pink`)
	if i < 0 {
		t.Fatal("no submit button in the magnet form")
	}
	j := strings.Index(page[i:], "</button>")
	return page[i : i+j]
}

const loupePath = `M21 21l-4.35-4.35`

// The field opens a magnet, an infohash or a link; it searches nothing. Tool
// pages say so since 2026-09-23, the home page since 2026-12-09 (owner). The
// "search" event name stays so the Umami series does not break; tool pages
// add the page prop.
func TestIndexFormSaysOpen(t *testing.T) {
	home := renderIndexMain(t, nil)
	homeButton := submitButton(t, home)
	if !strings.Contains(homeButton, "home.open") || strings.Contains(homeButton, "home.search") {
		t.Errorf("home page button does not say Open: %s", homeButton)
	}
	if !strings.Contains(homeButton, `data-umami-event="search"`) {
		t.Errorf("home page event name changed: %s", homeButton)
	}
	if strings.Contains(home, loupePath) {
		t.Error("home page still shows the loupe")
	}
	if strings.Contains(homeButton, "data-umami-event-page") {
		t.Error("home page button gained an event prop")
	}

	for _, tool := range hc.Tools {
		// No magnet field there at all: TestUploadsPageHeroIsAboutOwnFiles.
		if tool.Uploads {
			continue
		}
		t.Run(tool.Url, func(t *testing.T) {
			page := renderIndexMain(t, &tool)
			button := submitButton(t, page)
			if !strings.Contains(button, "home.open") || strings.Contains(button, "home.search") {
				t.Errorf("tool page button does not say Open: %s", button)
			}
			if !strings.Contains(button, `data-umami-event="search"`) {
				t.Errorf("event name changed: %s", button)
			}
			if !strings.Contains(button, `data-umami-event-page="`+tool.Url+`"`) {
				t.Errorf("no page prop: %s", button)
			}
			if strings.Contains(page, loupePath) {
				t.Error("tool page still shows the loupe")
			}
		})
	}
}

// The page about uploading one's own files (Tool.Uploads) opens with the drop
// zone alone: no magnet field, no "or", no demo magnet and no speed test. The
// zone says own files or a folder, not .torrent (a dropped .torrent still
// opens, lib/drop.js, it is just not offered). Every other page keeps all of
// it as it was. "Upload a folder" is the first link of the row under the zone
// on every page, the only one on that page (TestFolderLinkLeadsTheRowUnderTheZone).
func TestUploadsPageHeroIsAboutOwnFiles(t *testing.T) {
	torrentBits := []string{
		`placeholder="home.placeholder"`, `class="btn join-item btn-pink`, ">home.or<",
		`data-umami-event="try-demo"`, "magnet:?xt=urn:btih:demo", `data-umami-event="speedtest-hero"`,
		`>home.dropzoneUploads</span> home.dropzoneUploadsHint`,
	}
	const ownZone = `>home.dropzoneOwnFiles</span> home.dropzoneUploadsHint`
	pages := map[string]*hc.Tool{"home": nil}
	for i := range hc.Tools {
		pages[hc.Tools[i].Url] = &hc.Tools[i]
	}
	own := 0
	for name, tool := range pages {
		uploads := tool != nil && tool.Uploads
		if uploads {
			own++
		}
		t.Run(name, func(t *testing.T) {
			// Signed in: the guest's sign-in card needs the real context
			// (TestDropzoneUploads, which also reads the real copy).
			page := renderIndexMainWith(t, tool, template.FuncMap{
				"uploadsEnabled": func() bool { return true },
				"hasAuth":        func(any) bool { return true },
			})
			for _, s := range torrentBits {
				if got := strings.Contains(page, s); got == uploads {
					t.Errorf("%q rendered: %v, want %v", s, got, !uploads)
				}
			}
			if got := strings.Contains(page, ownZone); got != uploads || strings.Contains(page, "home.dropzoneOwnFiles") != uploads {
				t.Errorf("the own-files text of the zone rendered: %v, want %v", got, uploads)
			}
		})
	}
	if own == 0 {
		t.Fatal("no tool is marked Uploads — the test ran against nothing")
	}
}

// "Upload a folder" is the first link of the row under the drop zone, dressed
// as the demo and speed test links beside it; on the page about one's own
// files, which has neither, the row keeps it alone. None of the three fills
// on hover or keyboard focus: btn-ghost's fill read as a grey box, in the
// zone and in the row alike. The text brightens on hover and focus keeps its
// outline. The row wraps centred: three links do not fit a phone's width.
// Where uploads are off there is no link, and the page about own files no
// row at all.
func TestFolderLinkLeadsTheRowUnderTheZone(t *testing.T) {
	const dress = `btn btn-ghost btn-sm text-w-muted gap-1.5 normal-case font-medium hover:bg-transparent hover:border-transparent focus-visible:bg-transparent focus-visible:border-transparent`
	const link = `class="` + dress + `"`
	const folder = `<button type="button" class="dropzone-folder ` + dress + `">`
	pages := map[string]*hc.Tool{"home": nil}
	for i := range hc.Tools {
		pages[hc.Tools[i].Url] = &hc.Tools[i]
	}
	own := 0
	for name, tool := range pages {
		uploads := tool != nil && tool.Uploads
		if uploads {
			own++
		}
		for _, enabled := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, uploads %v", name, enabled), func(t *testing.T) {
				page := renderIndexMainWith(t, tool, template.FuncMap{
					"uploadsEnabled": func() bool { return enabled },
					"hasAuth":        func(any) bool { return true },
				})
				i := strings.Index(page, `class="dropzone"`)
				if i < 0 {
					t.Fatalf("no drop zone:\n%s", page)
				}
				zoneEnd := i + strings.Index(page[i:], "</form>")
				if strings.Contains(page[i:zoneEnd], "dropzone-folder") {
					t.Errorf("the folder link is inside the zone:\n%s", page[i:zoneEnd])
				}
				f := strings.Index(page, "dropzone-folder")
				if f >= 0 != enabled {
					t.Fatalf("the folder link rendered: %v, want %v", f >= 0, enabled)
				}
				if !strings.Contains(page, `<div class="relative flex flex-wrap justify-center items-center gap-x-4 gap-y-1 mt-4">`) != (uploads && !enabled) {
					t.Fatalf("the row under the zone: want it unless the page has nothing for it:\n%s", page[zoneEnd:])
				}
				if !enabled {
					return
				}
				if !strings.Contains(page, folder) || strings.Count(page, "upload.folder") != 1 {
					t.Errorf("the folder link is not dressed as the row's links: %s", page[f-60:f+200])
				}
				rowStart := strings.LastIndex(page[:f], "<div")
				row := page[rowStart : rowStart+strings.Index(page[rowStart:], "</div>")]
				if rowStart < zoneEnd || !strings.HasPrefix(row, `<div class="relative flex flex-wrap justify-center`) {
					t.Fatalf("the folder link is not in the row under the zone:\n%s", page[zoneEnd:])
				}
				if uploads {
					if strings.Count(row, "class=\"btn ") != 0 {
						t.Errorf("the row has more than the folder link:\n%s", row)
					}
					return
				}
				demo, speed := strings.Index(row, `data-umami-event="try-demo"`), strings.Index(row, `data-umami-event="speedtest-hero"`)
				if demo < 0 || speed < 0 || strings.Index(row, "dropzone-folder") > demo || strings.Count(row, link) != 2 {
					t.Errorf("want the folder link, then the demo and speed test links dressed alike:\n%s", row)
				}
			})
		}
	}
	if own == 0 {
		t.Fatal("no tool is marked Uploads — the test ran against nothing")
	}
}

// Elsewhere the hero's bottom padding and the first section's top padding are
// kept apart by the stats and trust strips. A page that does not speak of
// torrents -- one's own files (TestUploadsPageHasNoTorrentBlocks), a
// platform's (TestPlatformPageHasNoTorrentBlocks) -- has neither, and the two
// paddings stacked into 152px of nothing under the drop zone, against 88px at
// most on a torrent tool page. Such a hero has no bottom padding of its own;
// every other hero keeps it.
func TestHeroLeavesNoGapToTheStepsWithoutTheStrips(t *testing.T) {
	pages := map[string]*hc.Tool{"home": nil,
		"platform": {Url: "example-video-downloader", Platform: "example", Title: "tool.exampleVideoDownloader.title"}}
	for i := range hc.Tools {
		pages[hc.Tools[i].Url] = &hc.Tools[i]
	}
	own := 0
	for name, tool := range pages {
		bare := tool != nil && !tool.SpeaksOfTorrents()
		if bare {
			own++
		}
		t.Run(name, func(t *testing.T) {
			page := renderIndexMain(t, tool)
			i := strings.Index(page, "<section ")
			if i < 0 {
				t.Fatal("no hero section")
			}
			hero := page[i : i+strings.Index(page[i:], ">")]
			if got := strings.Contains(hero, " pb-16 "); got == bare {
				t.Errorf("the hero's bottom padding rendered: %v, want %v: %s", got, !bare, hero)
			}
		})
	}
	if own < 2 {
		t.Fatal("no uploads page among the tools — the test ran against the platform page only")
	}
}

// The error above the form quotes its numbers when it has them
// (error.hash_length: how many characters were pasted, how many a full
// infohash has) and is a plain message otherwise.
func TestIndexErrorQuotesItsNumbers(t *testing.T) {
	type errArgs struct{ Count, Full int }
	page := renderIndexMain(t, nil, map[string]interface{}{
		"ErrKey":  "error.hash_length",
		"ErrArgs": &errArgs{Count: 39, Full: 40},
	})
	if !strings.Contains(page, `<pre class="error">tn(error.hash_length,39,[Full 40])</pre>`) {
		t.Errorf("hash_length rendered without its numbers:\n%s", errorBlock(page))
	}
	page = renderIndexMain(t, nil, map[string]interface{}{"ErrKey": "error.free_text"})
	if !strings.Contains(page, `<pre class="error">error.free_text</pre>`) {
		t.Errorf("a plain message changed:\n%s", errorBlock(page))
	}
}

// The size badge under the drop zone is the page about uploading one's own
// files' (Tool.Uploads) alone: there it names the account's upload cap, or
// the upsell to a viewer without a paid plan, and with no cap to name (no
// claims) there is none. The home page and the other tool pages have no badge
// at all, whatever the plan, the claims or the uploads: "no size limit" for
// torrents went with it, by the owner's decision.
func TestIndexBadgeSaysTheUploadCap(t *testing.T) {
	// It wraps on a phone: its texts run to about 60 characters, and a badge
	// is one line high.
	const open = `<span class="badge badge-sm bg-white/5 border-0 text-w-muted mt-3 max-sm:h-auto max-sm:whitespace-normal max-sm:py-1">`
	pages := map[string]*hc.Tool{"home": nil}
	for i := range hc.Tools {
		pages[hc.Tools[i].Url] = &hc.Tools[i]
	}
	own := 0
	for name, tool := range pages {
		uploads := tool != nil && tool.Uploads
		if uploads {
			own++
		}
		for _, tc := range []struct {
			name    string
			enabled bool
			cap     string
			paid    bool
			want    string // on the uploads page; "" is no badge
		}{
			{"paid", true, "50\u00a0GB", true, "home.sizeLimitOwnFiles"},
			{"free", true, "10\u00a0GB", false, "home.sizeLimitOwnFilesUpsell"},
			{"no claims", true, "", true, ""},
			{"uploads off", false, "50\u00a0GB", true, ""},
		} {
			t.Run(name+", "+tc.name, func(t *testing.T) {
				page := renderIndexMainWith(t, tool, template.FuncMap{
					"uploadsEnabled": func() bool { return tc.enabled },
					"uploadCap":      func(any) string { return tc.cap },
					"isPaid":         func(any) bool { return tc.paid },
					// Signed in: the guest's sign-in card is TestDropzoneUploads' subject.
					"hasAuth": func(any) bool { return true },
				})
				want := ""
				if uploads {
					want = tc.want
				}
				i := strings.Index(page, "badge-sm")
				if want == "" {
					if i >= 0 {
						t.Errorf("a badge under the zone: %s", page[i:i+strings.Index(page[i:], "</span>")])
					}
					return
				}
				if i = strings.Index(page, open); i < 0 {
					t.Fatal("no size badge under the drop zone")
				}
				i += len(open)
				if got := page[i : i+strings.Index(page[i:], "</span>")]; got != want {
					t.Errorf("badge says %q, want %q", got, want)
				}
			})
		}
	}
	if own == 0 {
		t.Fatal("no tool is marked Uploads \u2014 the test ran against nothing")
	}
}

func errorBlock(page string) string {
	if i := strings.Index(page, `id="index-error"`); i >= 0 {
		return page[i:min(len(page), i+300)]
	}
	return "(no error block)"
}

// The field names web addresses only where links are on, in both forms.
func TestSearchFieldSaysLinksOnlyWithLinks(t *testing.T) {
	if out := renderIndexMainWith(t, nil, template.FuncMap{"linksEnabled": func() bool { return true }}); !strings.Contains(out, `placeholder="home.placeholder_links"`) {
		t.Error("links on: the home field does not say links")
	}
	if out := renderIndexMain(t, nil); !strings.Contains(out, `placeholder="home.placeholder"`) {
		t.Error("links off: the home field lost its placeholder")
	}
	nav, err := os.ReadFile("../../templates/partials/nav.html")
	if err != nil {
		t.Fatal(err)
	}
	const want = `{{ if linksEnabled }}{{ if platformSites }}{{ t $.Lang "home.placeholder_posts" }}{{ else }}{{ t $.Lang "home.placeholder_links" }}{{ end }}{{ else }}{{ t $.Lang "home.placeholder" }}{{ end }}`
	if !strings.Contains(string(nav), want) {
		t.Errorf("nav.html lacks %s", want)
	}
}

// Under the home page's field one line says what the field opens: there only
// with links on (without them pages and files are refused), naming the
// platforms the list puts on the site (LINK_PLATFORMS_FILE) when it has any.
// The field's placeholder follows the same two switches. A tool page keeps
// its own pitch and has no line.
func TestHomeSaysWhatItOpens(t *testing.T) {
	two := []platforms.Site{
		{Name: "example", Label: "Example", Slug: "example-video-downloader"},
		{Name: "other", Label: "Other", Slug: "other-video-downloader"},
	}
	funcs := func(links bool, sites []platforms.Site) template.FuncMap {
		return template.FuncMap{
			"linksEnabled":  func() bool { return links },
			"platformSites": func() []platforms.Site { return sites },
			"platformNames": func(sep string) string {
				var labels []string
				for _, s := range sites {
					labels = append(labels, s.Label)
				}
				return strings.Join(labels, sep)
			},
			"t": func(lang, key string, args ...any) string {
				if key == "home.listSeparator" {
					return ", "
				}
				return key
			},
			"tp": func(lang, key string, args ...any) string { return fmt.Sprintf("%s%v", key, args) },
		}
	}
	line := func(page string) (string, bool) {
		const open = `<p class="mt-3 text-xs text-w-muted/80" data-home-accepts>`
		i := strings.Index(page, open)
		if i < 0 {
			return "", false
		}
		rest := page[i+len(open):]
		return rest[:strings.Index(rest, "</p>")], true
	}
	for _, tc := range []struct {
		name              string
		links             bool
		sites             []platforms.Site
		line, placeholder string
	}{
		{"links off", false, two, "", "home.placeholder"},
		{"links on, no platforms", true, nil, "home.accepts", "home.placeholder_links"},
		{"links on, platforms", true, two, "home.acceptsPosts[Platforms Example, Other]", "home.placeholder_posts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := renderIndexMainWith(t, nil, funcs(tc.links, tc.sites))
			got, ok := line(page)
			if ok != (tc.line != "") || got != tc.line {
				t.Errorf("line %q (shown %v), want %q", got, ok, tc.line)
			}
			if !strings.Contains(page, `placeholder="`+tc.placeholder+`"`) {
				t.Errorf("the field does not say %s", tc.placeholder)
			}
		})
	}
	for i := range hc.Tools {
		tool := &hc.Tools[i]
		if _, ok := line(renderIndexMainWith(t, tool, funcs(true, two))); ok {
			t.Errorf("tool page %s has the line", tool.Url)
		}
	}
}

// "Try the demo" is one button while there is one example, as it always was,
// and a split button otherwise (TestDemoSplitButton): its main part plays one
// example at once, its arrow is a native <details> menu of all of them, each
// item its own form posting to / like the field (async.js posts FormData
// without the submitter), with its kind (and platform) for Umami. A free
// licence's credit is on the example's page
// (TestDemoPageHasNoAdsAndItsCredit), never in the menu, which says the kind
// only. No <div> inside the menu.
func TestDemoMenu(t *testing.T) {
	page := renderIndexMain(t, nil)
	if strings.Contains(page, "<details") || strings.Count(page, `data-umami-event="try-demo"`) != 1 ||
		!strings.Contains(page, `name="resource" value="magnet:?xt=urn:btih:demo"`) ||
		strings.Count(page, `name="autoplay" value="1"`) != 1 || strings.Contains(page, `name="play"`) {
		t.Errorf("one example: want the one demo button, starting to play")
	}
	// The single button as it was: no via (nothing to tell it from), no
	// arrow, no wrapper; the row's links are dressed alike
	// (TestFolderLinkLeadsTheRowUnderTheZone).
	if strings.Contains(page, "data-umami-event-via") || strings.Contains(page, "home.demo.more") ||
		strings.Contains(page, `<div class="flex items-center`) {
		t.Error("one example: the single button changed")
	}
	three := []common.DemoExample{
		{Kind: "torrent", URL: "magnet:?xt=urn:btih:demo", Credit: "Example · CC BY 3.0", License: "https://example.net/by/3.0/",
			Title: "Example film", Poster: "/pub/demo/torrent.jpg", Play: "/Example/example.mp4"},
		{Kind: "file", URL: "https://example.org/f.mp4"},
		{Kind: "post", URL: "https://example.org/x", Platform: "example", Label: "Example", Title: "Example post"},
	}
	page = renderIndexMainWith(t, nil, template.FuncMap{
		"demoExamples": func() []common.DemoExample { return three },
		"tp":           func(lang, key string, args ...any) string { return fmt.Sprintf("%s%v", key, args) },
	}, map[string]interface{}{"Data": &indexData{Instruction: "instr"}})
	if strings.Count(page, "<details") != 1 {
		t.Fatalf("three examples: want one <details>:\n%s", page)
	}
	i := strings.Index(page, "<details")
	// Placed against the row, centred, never wider than it: centred on its
	// button it ran off a phone's right edge (owner, 2026-12-10). Downwards
	// below sm, upwards from it: upwards, five items ran under the navbar on a
	// phone even at the top of the page (2026-12-11 audit).
	// data-umami-open: each opening is counted (demo-menu-opened, lib/demoMenu.js).
	if !strings.HasPrefix(page[i:], `<details class="dropdown dropdown-top max-sm:dropdown-bottom static group" data-demo-menu data-umami-open="demo-menu-opened">`) {
		t.Errorf("the menu is not static, not downwards below sm, not marked for lib/demoMenu.js or not counted when opened: %.120s", page[i:])
	}
	if !strings.Contains(page, `<div class="relative flex flex-wrap justify-center`) {
		t.Error("the row the menu is placed against is not relative")
	}
	// Downwards it runs past the hero's bottom: there the hero clips across
	// only, and the block of the row is over the z-10 ribbons and the promo
	// after it.
	if !regexp.MustCompile(`<section class="[^"]* overflow-hidden max-sm:overflow-x-clip max-sm:overflow-y-visible `).MatchString(page) {
		t.Error("below sm the hero still clips the menu at its bottom")
	}
	if j := strings.LastIndex(page[:i], `<div class="relative z-`); j < 0 || !strings.HasPrefix(page[j:], `<div class="relative z-20 w-full max-w-[680px]">`) {
		t.Error("the block of the row is not z-20: the promo after it covers the menu")
	}
	menu := page[i+1 : i+strings.Index(page[i:], "</details>")]
	for s, n := range map[string]int{
		"<form": 3, `name="resource" value="`: 3, `name="instruction" value="instr"`: 3,
		`data-umami-event="try-demo"`: 3, `data-umami-event-kind="file"`: 1, `data-umami-event-platform="example"`: 1,
		`rel="license noopener"`: 0, `href="https://example.net/by/3.0/"`: 0, "CC BY 3.0": 0,
		"home.demo.torrent": 1, "home.demo.file": 1, "home.demo.post[Platform Example]": 1, "home.tryDemo": 0,
		// The arrow: no text, named for a screen reader.
		`aria-label="home.demo.more"`: 1,
		// Umami tells the menu's choices from the main part's.
		`data-umami-event-via="menu"`: 3, `data-umami-event-via="button"`: 0,
		"<div": 0, "data-demo-menu": 1, "left-1/2 -translate-x-1/2 w-[26rem] max-w-full": 1, "dropdown-center": 0,
		// The gap to the button on either side it opens to.
		"shadow-lg my-2 text-left": 1,
		// A row: the poster (decorative: the title says it), the title, the
		// kind under it; the kind alone without a title.
		`<img src="/pub/demo/torrent.jpg" alt=""`: 1, "<img": 1,
		`<span class="text-sm font-medium text-w-text line-clamp-2">Example film</span>`: 1,
		`<span class="text-sm font-medium text-w-text line-clamp-2">Example post</span>`: 1,
		`<span class="text-xs text-w-muted truncate">home.demo.torrent</span>`:           1,
		`<span class="truncate">home.demo.file</span>`:                                   1,
		// Each item starts playing; the file only where the values name it.
		`name="autoplay" value="1"`: 3, `name="play" value="/Example/example.mp4"`: 1, `name="play"`: 1,
	} {
		if got := strings.Count(menu, s); got != n {
			t.Errorf("%s: %d in the menu, want %d", s, got, n)
		}
	}
	for _, e := range three {
		if !strings.Contains(menu, `name="resource" value="`+e.URL+`"`) {
			t.Errorf("no item for %s", e.Kind)
		}
	}
	if strings.Count(page, `data-umami-event="try-demo"`) != 4 || strings.Count(page, `data-umami-event-via="button"`) != 1 {
		t.Error("try-demo outside the items and the main part: the event is the choice, not the opening of the menu")
	}
}

// No example (no DEMO_EXAMPLES, no DEMO_MAGNET): no demo at all, the row's
// other links as they are.
func TestNoDemoWithoutExamples(t *testing.T) {
	out := renderIndexMainWith(t, nil, template.FuncMap{
		"demoExamples": func() []common.DemoExample { return nil },
	}, map[string]interface{}{"Data": &indexData{Instruction: "instr"}})
	for _, s := range []string{"try-demo", "home.tryDemo", "data-demo-menu", `name="autoplay"`} {
		if strings.Contains(out, s) {
			t.Errorf("%s rendered without an example", s)
		}
	}
	if !strings.Contains(out, `href="/speedtest"`) {
		t.Error("the speed test link went with the demo")
	}
}

// More than one example is a split button (owner, 2026-12-16): the main part
// plays the torrent example at once -- the first item of kind torrent, else
// the first item -- and the arrow beside it opens the menu of every example,
// that one included. The main part posts exactly what its item in the menu
// posts and sends the same try-demo, via=button against the menu's via=menu.
// The menu alone lost two thirds of those who opened it (15-16.12).
// The two parts share one outline, the outlined ghost's at btn-sm's height,
// and neither has a border of its own: without it the arrow hung in the air
// (owner, 2026-12-16).
func TestDemoSplitButton(t *testing.T) {
	const box = `<div class="flex items-center h-8 border border-w-line rounded-field transition-colors hover:border-w-pink">`
	const parts = `btn btn-ghost btn-sm text-w-sub hover:text-base-content `
	torrent := common.DemoExample{Kind: "torrent", URL: "magnet:?xt=urn:btih:demo", Title: "Example film", Play: "/Example/example.mp4"}
	second := common.DemoExample{Kind: "torrent", URL: "magnet:?xt=urn:btih:other"}
	file := common.DemoExample{Kind: "file", URL: "https://example.org/f.mp4"}
	page := common.DemoExample{Kind: "page", URL: "https://example.org/p", Hash: strings.Repeat("a", 40)}
	post := common.DemoExample{Kind: "post", URL: "https://example.org/x", Platform: "example", Label: "Example"}
	for _, tc := range []struct {
		name  string
		items []common.DemoExample
		main  common.DemoExample
	}{
		{"the torrent first", []common.DemoExample{torrent, file, post}, torrent},
		{"the first of two torrents, after a link", []common.DemoExample{file, torrent, second}, torrent},
		{"no torrent: the first item", []common.DemoExample{post, page, file}, post},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := renderIndexMainWith(t, nil, template.FuncMap{
				"demoExamples": func() []common.DemoExample { return tc.items },
			}, map[string]interface{}{"Data": &indexData{Instruction: "instr"}})
			split := elementHTML(out, box)
			d := strings.Index(split, "<details")
			if d < 0 {
				t.Fatalf("no outlined split button with an arrow:\n%s", out)
			}
			main, menu := split[:d], split[d:]
			if strings.Count(main, "<form") != 1 || !strings.Contains(main, `<span class="w-px h-4 bg-w-muted/40" aria-hidden="true"></span>`) {
				t.Fatalf("want the main part's form, then the divider:\n%s", main)
			}
			summary := menu[:strings.Index(menu, "</summary>")]
			if strings.Count(main, "border-w-line") != 1 || strings.Contains(summary, "border-w-line") ||
				!strings.Contains(main, `class="`+parts) || !strings.Contains(summary, `class="`+parts) {
				t.Errorf("want one outline around both parts, none of their own, the outlined ghost's text:\n%s", main+summary)
			}
			// The arrow: the summary only, named for a screen reader.
			if !regexp.MustCompile(`<summary [^>]*aria-label="home\.demo\.more">\s*<svg [^>]*aria-hidden="true">.*</svg>\s*</summary>`).MatchString(menu) {
				t.Errorf("the arrow is not a bare chevron named home.demo.more:\n%.600s", menu)
			}
			items := regexp.MustCompile(`(?s)<li>\s*(<form .*?</form>)\s*</li>`).FindAllStringSubmatch(menu, -1)
			if len(items) != len(tc.items) {
				t.Fatalf("%d items in the menu, want all %d", len(items), len(tc.items))
			}
			var item string
			for i, e := range tc.items {
				if !strings.Contains(items[i][1], `name="resource" value="`+e.URL+`"`) {
					t.Errorf("item %d is not %s", i, e.URL)
				}
				if item == "" && e == tc.main {
					item = items[i][1]
				}
			}
			// The same form fields (address, instruction, autoplay, play) and
			// the same event, but via.
			inputs := regexp.MustCompile(`<input [^>]*>`)
			if got, want := inputs.FindAllString(main, -1), inputs.FindAllString(item, -1); !reflect.DeepEqual(got, want) {
				t.Errorf("the main part posts %q, its item %q", got, want)
			}
			if !strings.Contains(main, `<form action="/" method="post" enctype="multipart/form-data" data-async-target="main">`) {
				t.Errorf("the main part's form does not post to / as its item does:\n%s", main)
			}
			event := regexp.MustCompile(`data-umami-event[-a-z]*="[^"]*"`)
			got := strings.Join(event.FindAllString(main, -1), " ")
			want := strings.Join(event.FindAllString(item, -1), " ")
			if !strings.HasSuffix(got, ` data-umami-event-via="button"`) || !strings.HasSuffix(want, ` data-umami-event-via="menu"`) ||
				strings.TrimSuffix(got, "button\"") != strings.TrimSuffix(want, "menu\"") {
				t.Errorf("the main part sends %s, its item %s: want the same but via", got, want)
			}
		})
	}
}

// The markup assets/src/js/lib/demoSplit.test.js runs against: the row under
// the drop zone with three examples, generated because a hand-written copy
// would keep passing after the template changed; committed, because `npm
// test` must not need a Go toolchain.
const demoSplitFixture = "../../assets/src/js/lib/__fixtures__/demo-split.html"

const demoSplitRegen = `UPDATE_FIXTURES=1 GOLANG_PROTOBUF_REGISTRATION_CONFLICT=warn go test ./services/template/ -run TestDemoSplitFixtureIsCurrent`

func TestDemoSplitFixtureIsCurrent(t *testing.T) {
	page := renderIndexMainWith(t, nil, template.FuncMap{
		"demoExamples": func() []common.DemoExample {
			return []common.DemoExample{
				{Kind: "file", URL: "https://example.org/f.mp4", Title: "Example clip"},
				{Kind: "torrent", URL: "magnet:?xt=urn:btih:demo", Title: "Example film", Play: "/Example/example.mp4"},
				{Kind: "post", URL: "https://example.org/x", Platform: "example", Label: "Example"},
			}
		},
	})
	got := "<!-- Generated by services/template TestDemoSplitFixtureIsCurrent — do not edit.\n     " + demoSplitRegen + " -->\n" +
		elementHTML(page, `<div class="relative flex flex-wrap justify-center`) + "\n"
	if os.Getenv("UPDATE_FIXTURES") != "" {
		if err := os.WriteFile(demoSplitFixture, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(demoSplitFixture)
	if err != nil {
		t.Fatalf("%v — generate it with:\n\n    %s", err, demoSplitRegen)
	}
	if string(want) != got {
		t.Errorf("%s is stale. Regenerate it, then run `npm test`:\n\n    %s", demoSplitFixture, demoSplitRegen)
	}
}

const giftStripsMark = "[gift/strips]"

// The Friends Pass strips are the home page's own: not a tool page's (an SEO
// landing with its own CTA) and not the load progress, which POST / renders
// with this same view (`has . "Job"`).
func TestGiftStripsOnlyOnTheHomePage(t *testing.T) {
	if page := renderIndexMain(t, nil); !strings.Contains(page, giftStripsMark) {
		t.Error("home: no strips")
	}
	for i := range hc.Tools {
		if page := renderIndexMain(t, &hc.Tools[i]); strings.Contains(page, giftStripsMark) {
			t.Errorf("tool page %s: the strips", hc.Tools[i].Url)
		}
	}
	for name, tool := range map[string]*hc.Tool{"home": nil, "a tool": &hc.Tools[0]} {
		job := map[string]interface{}{"Data": &indexData{Tool: tool, Job: &struct{}{}}}
		if page := renderIndexMain(t, nil, job); strings.Contains(page, giftStripsMark) {
			t.Errorf("load progress from %s: the strips", name)
		}
	}
}

// Under the gift's end strip, no promo banner: both would offer the same
// plan's trial. Where the strips do not render, the banner stays.
func TestNoPromoBannerUnderTheGiftEndStrip(t *testing.T) {
	const banner = `id="promo-banner"`
	free := func(strip any) template.FuncMap {
		return template.FuncMap{
			"isPaid":     func(any) bool { return false },
			"promoOffer": func() bool { return true },
			"giftStrip":  func(any) any { return strip },
		}
	}
	if page := renderIndexMainWith(t, nil, free(nil)); !strings.Contains(page, banner) {
		t.Error("no gift: no promo banner")
	}
	ended := &struct{ Ended bool }{true}
	if page := renderIndexMainWith(t, nil, free(ended)); strings.Contains(page, banner) || !strings.Contains(page, giftStripsMark) {
		t.Errorf("the gift's end: the promo banner %v, the strips %v; want the strips alone", strings.Contains(page, banner), strings.Contains(page, giftStripsMark))
	}
	if page := renderIndexMainWith(t, &hc.Tools[0], free(ended)); !strings.Contains(page, banner) {
		t.Error("the gift's end on a tool page, no strip there: no promo banner")
	}
	job := map[string]interface{}{"Data": &indexData{Job: &struct{}{}}}
	if page := renderIndexMainWith(t, nil, free(ended), job); !strings.Contains(page, banner) {
		t.Error("the gift's end on the load progress, no strip there: no promo banner")
	}
}

// Under the strip of a free Vault copy whose days are over, no promo banner:
// both would offer the same plan's trial. The strip is the home page's alone,
// and without one the page is what it was.
func TestHomeHidesPromoUnderTheRewardStrip(t *testing.T) {
	const banner, strip = `id="promo-banner"`, "[reward/strip the copy]"
	free := func(end any) template.FuncMap {
		return template.FuncMap{
			"isPaid":         func(any) bool { return false },
			"promoOffer":     func() bool { return true },
			"rewardEndStrip": func(u, d any) any { return end },
		}
	}
	ctx := map[string]interface{}{"User": "the user", "Claims": "the claims"}
	if page := renderIndexMainWith(t, nil, free(nil), ctx); !strings.Contains(page, banner) || strings.Contains(page, "[reward/strip") {
		t.Error("nothing over: want the promo banner alone")
	}
	if page := renderIndexMainWith(t, nil, free("the copy"), ctx); strings.Contains(page, banner) || !strings.Contains(page, strip) {
		t.Errorf("the free days are over: the promo banner %v, the strip %v; want the strip alone", strings.Contains(page, banner), strings.Contains(page, strip))
	}
	job := map[string]interface{}{"Data": &indexData{Job: &struct{}{}}}
	for name, page := range map[string]string{
		"a tool page":       renderIndexMainWith(t, &hc.Tools[0], free("the copy"), ctx),
		"the load progress": renderIndexMainWith(t, nil, free("the copy"), ctx, job),
	} {
		if !strings.Contains(page, banner) || strings.Contains(page, strip) {
			t.Errorf("%s: want the promo banner and no strip", name)
		}
	}
}

// Without a free copy to end, the home page under the checklist is what it was
// before there was one, byte for byte. The tails were recorded then, from the
// same stubs: they are not recorded again.
func TestHomeWithoutTheRewardStripIsUnchanged(t *testing.T) {
	const open = `<div class="mt-6 w-full max-w-[680px]">`
	const start, end = open + "\n    \n    \n    " + giftStripsMark + "\n    \n    \n    ", "</div>\n\n    \n</section>\n\n\n\n"
	const banner = `<div id="promo-banner" class="relative max-w-[680px] mx-auto z-10" data-umami-impression="promo-shown">` + "\n        \n        " +
		`<button data-promo-dismiss data-umami-event="promo-dismiss" class="promo-close" aria-label="Close"><svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round"><path d="M18 6L6 18M6 6l12 12"/></svg></button>` +
		"\n        \n    </div>\n    \n    "
	for paid, want := range map[bool]string{true: start + end, false: start + banner + end} {
		page := renderIndexMainWith(t, nil, template.FuncMap{
			"isPaid":     func(any) bool { return paid },
			"promoOffer": func() bool { return true },
		})
		if got := page[max(strings.Index(page, open), 0):]; got != want {
			t.Errorf("paid %v: the home page changed:\n%q\nwant\n%q", paid, got, want)
		}
	}
}
