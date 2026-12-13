package library

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/webtor-io/web-ui/handlers/library/shared"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/web"
)

const (
	testClip = "a71016d624820000000000000000000000000001"
	testLink = "a71016d624820000000000000000000000000002"
)

// /lib/ is All now; a named section is itself.
func TestBindIndexArgsSection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for param, want := range map[string]shared.SectionType{
		"":         shared.SectionTypeAll,
		"torrents": shared.SectionTypeTorrents,
		"clips":    shared.SectionTypeClips,
		"other":    shared.SectionTypeOther,
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/lib/"+param, nil)
		if param != "" {
			c.Params = gin.Params{{Key: "type", Value: param}}
		}
		if got := (&Handler{}).bindIndexArgs(c).Section; got != want {
			t.Errorf("/lib/%s: %q, want %q", param, got, want)
		}
	}
}

func TestEmptyKey(t *testing.T) {
	nonEmpty := models.LibraryCounts{All: 2, Torrents: 2, Other: 2}
	for _, c := range []struct {
		section shared.SectionType
		counts  models.LibraryCounts
		want    string
	}{
		{shared.SectionTypeAll, models.LibraryCounts{}, "library.noTorrents"},
		{shared.SectionTypeTorrents, models.LibraryCounts{All: 1, Links: 1}, "library.noTorrents"},
		{shared.SectionTypeUploads, nonEmpty, "library.uploads.empty"},
		{shared.SectionTypeLinks, nonEmpty, "library.links.empty"},
		{shared.SectionTypeClips, nonEmpty, "library.clips.empty"},
		{shared.SectionTypeOther, nonEmpty, "library.other.empty"},
		// Other of an empty library: not "everything is a movie…".
		{shared.SectionTypeOther, models.LibraryCounts{}, "library.noTorrents"},
		// Movies and Series of a library with rows: nothing recognised, not
		// "no torrents".
		{shared.SectionTypeMovies, nonEmpty, "library.media.empty"},
		{shared.SectionTypeSeries, nonEmpty, "library.media.empty"},
		{shared.SectionTypeMovies, models.LibraryCounts{}, "library.noTorrents"},
	} {
		d := &IndexData{Args: &shared.IndexArgs{Section: c.section}, Counts: c.counts}
		if got := d.EmptyKey(); got != c.want {
			t.Errorf("%s %+v: %q, want %q", c.section, c.counts, got, c.want)
		}
	}
}

func renderMenu(t *testing.T, section shared.SectionType, counts models.LibraryCounts) string {
	t.Helper()
	data := &IndexData{Args: &shared.IndexArgs{Section: section}, Counts: counts}
	return render(t, withUploads(parseLibrary(t), true), `{{ template "library/groups" . }}{{ template "library/menu" . }}`, &web.Context{Lang: "en", Path: "/lib/", Data: data})
}

var (
	groupRe = regexp.MustCompile(`<a class="btn join-item [^"]*" href="([^"]*)"( aria-current="true")?[^>]*>([^<]*)</a>`)
	tabRe   = regexp.MustCompile(`<a class="btn btn-sm [^"]*" href="([^"]*)"( aria-current="page")?[^>]*>\s*(\S[^<]*?)\s*<span[^>]*>(\d+)</span>`)
)

// The first row has a button per group, the open tab's group marked; the
// second row the tabs of that group alone, the open one marked. Collections
// is a group of its own, after Source and Media.
func TestLibraryMenuGroupFromSection(t *testing.T) {
	all := models.LibraryCounts{All: 9, Torrents: 3, Uploads: 1, Links: 2, Movies: 4, Series: 1, Clips: 1, Other: 2}
	source := []string{"/lib/", "/lib/torrents", "/lib/uploads", "/lib/links"}
	media := []string{"/lib/movies", "/lib/series", "/lib/clips", "/lib/other"}
	for _, c := range []struct {
		section shared.SectionType
		group   string
		tabs    []string
		active  string
	}{
		{shared.SectionTypeAll, "/lib/", source, "/lib/"},
		{shared.SectionTypeLinks, "/lib/", source, "/lib/links"},
		{shared.SectionTypeMovies, "/lib/movies", media, "/lib/movies"},
		{shared.SectionTypeClips, "/lib/movies", media, "/lib/clips"},
		{shared.SectionTypeOther, "/lib/movies", media, "/lib/other"},
		{shared.SectionTypeCollections, "/lib/collections", []string{"/lib/collections"}, "/lib/collections"},
	} {
		out := renderMenu(t, c.section, all)
		groups := groupRe.FindAllStringSubmatch(out, -1)
		if len(groups) != 3 || groups[0][1] != "/lib/" || groups[0][3] != "Source" || groups[1][1] != "/lib/movies" || groups[1][3] != "Media" || groups[2][1] != "/lib/collections" || groups[2][3] != "Collections" {
			t.Fatalf("%s: groups %q, want Source → /lib/, Media → /lib/movies, Collections → /lib/collections", c.section, groups)
		}
		for _, g := range groups {
			if (g[2] != "") != (g[1] == c.group) {
				t.Errorf("%s: group %s marked %v", c.section, g[3], g[2] != "")
			}
		}
		var tabs []string
		for _, m := range tabRe.FindAllStringSubmatch(out, -1) {
			tabs = append(tabs, m[1])
			if (m[2] != "") != (m[1] == c.active) {
				t.Errorf("%s: tab %s aria-current %v", c.section, m[1], m[2] != "")
			}
		}
		if strings.Join(tabs, " ") != strings.Join(c.tabs, " ") {
			t.Errorf("%s: tabs %v, want %v", c.section, tabs, c.tabs)
		}
	}
	// The counts of the tabs, each from its own field.
	out := renderMenu(t, shared.SectionTypeClips, all)
	got := map[string]string{}
	for _, m := range tabRe.FindAllStringSubmatch(out, -1) {
		got[m[3]] = m[4]
	}
	for name, want := range map[string]string{"movies": "4", "series": "1", "clips": "1", "other": "2"} {
		if got[name] != want {
			t.Errorf("%s counts %q, want %s", name, got[name], want)
		}
	}
	if ru := render(t, withUploads(parseLibrary(t), true), `{{ template "library/groups" . }}`, &web.Context{Lang: "ru", Path: "/ru/lib/", Data: &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeAll}}}); !strings.Contains(ru, ">Источник</a>") || !strings.Contains(ru, ">Медиа</a>") || !strings.Contains(ru, ">Коллекции</a>") || !strings.Contains(ru, `href="/ru/lib/movies"`) || !strings.Contains(ru, `href="/ru/lib/collections"`) {
		t.Errorf("ru groups: %s", ru)
	}
}

// All, Torrents, Movies and Series are always there; Links, Clips and Other
// only with rows or while open.
func TestLibraryHiddenTabs(t *testing.T) {
	shown := func(section shared.SectionType, counts models.LibraryCounts, href string) bool {
		out := renderMenu(t, section, counts)
		for _, m := range tabRe.FindAllStringSubmatch(out, -1) {
			if m[1] == href {
				return true
			}
		}
		return false
	}
	empty := models.LibraryCounts{}
	for _, c := range []struct {
		section shared.SectionType
		counts  models.LibraryCounts
		href    string
		want    bool
	}{
		{shared.SectionTypeTorrents, empty, "/lib/", true},
		{shared.SectionTypeAll, empty, "/lib/torrents", true},
		{shared.SectionTypeSeries, empty, "/lib/movies", true},
		{shared.SectionTypeMovies, empty, "/lib/series", true},
		{shared.SectionTypeAll, empty, "/lib/links", false},
		{shared.SectionTypeAll, models.LibraryCounts{Links: 1}, "/lib/links", true},
		{shared.SectionTypeLinks, empty, "/lib/links", true},
		{shared.SectionTypeMovies, empty, "/lib/clips", false},
		{shared.SectionTypeMovies, models.LibraryCounts{Clips: 1}, "/lib/clips", true},
		{shared.SectionTypeClips, empty, "/lib/clips", true},
		{shared.SectionTypeMovies, empty, "/lib/other", false},
		{shared.SectionTypeMovies, models.LibraryCounts{Other: 1}, "/lib/other", true},
		{shared.SectionTypeOther, empty, "/lib/other", true},
	} {
		if got := shown(c.section, c.counts, c.href); got != c.want {
			t.Errorf("on %s with %+v: %s shown %v, want %v", c.section, c.counts, c.href, got, c.want)
		}
	}
}

func libraryPage(t *testing.T, section shared.SectionType, counts models.LibraryCounts, items ...any) string {
	t.Helper()
	data := &IndexData{Args: &shared.IndexArgs{Section: section}, Items: items, Counts: counts}
	return render(t, withUploads(parseLibrary(t), true), `{{ template "main" . }}`, &web.Context{Lang: "en", Path: "/lib/" + string(section), Data: data})
}

// Clips (cards, TestLibraryClipCards) and Other (rows like Torrents) have
// the Stremio line, the sorts of a row tab and each its question for
// "Remove selected".
func TestLibraryClipsAndOtherRender(t *testing.T) {
	added := time.Now().Add(-time.Hour)
	clip := &models.Library{ResourceID: testClip, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Clip.mp4", LinkKind: models.LinkKindClip}}
	album := &models.Library{ResourceID: testTorrent, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Album"}}
	line := `<p class="text-xs text-w-muted mb-3">Stremio shows only the movies and series of your library.</p>`
	for _, c := range []struct {
		section shared.SectionType
		row     *models.Library
		list    string
		confirm string
	}{
		{shared.SectionTypeClips, clip, "clip_list", "Remove the selection from the library? The pages stay available by their links."},
		{shared.SectionTypeOther, album, "torrent_list", "Remove the selected items from your library? The torrents themselves stay available."},
	} {
		out := libraryPage(t, c.section, models.LibraryCounts{All: 1, Clips: 1, Other: 1}, c.row)
		for _, want := range []string{
			line,
			`id="list" data-async-layout="{{ template &#34;library/` + c.list + `&#34;`,
			`href="/` + c.row.ResourceID + `"`,
			`data-bulk-confirm="` + c.confirm + `"`,
			`>Recently added</option>`, `>Name (A-Z)</option>`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %s", c.section, want)
			}
		}
		if strings.Contains(out, ">Year</option>") {
			t.Errorf("%s: sorts by year", c.section)
		}
	}
	for _, s := range []shared.SectionType{shared.SectionTypeAll, shared.SectionTypeTorrents, shared.SectionTypeLinks} {
		if out := libraryPage(t, s, models.LibraryCounts{All: 1, Torrents: 1, Links: 1}, album); strings.Contains(out, "Stremio shows only") || !strings.Contains(out, `>Album</div>`) {
			t.Errorf("%s: want the row and no Stremio line", s)
		}
	}
}

// Each empty section says what it lacks, in Vault's card: a title, and for
// Movies, Series and Other a line saying why; All, Torrents, Movies, Series
// and Other of an empty library offer the torrent and Stremio buttons.
func TestLibraryEmptyStates(t *testing.T) {
	some := models.LibraryCounts{All: 2, Torrents: 2, Other: 2}
	const card = `<div class="bg-base-200/50 rounded-xl p-10 text-center max-sm:mt-3">`
	title := func(s string) string { return `<p class="text-base font-semibold text-w-text">` + s + `</p>` }
	hint := func(s string) string {
		return `<p class="text-sm text-w-muted max-w-sm mx-auto leading-relaxed mt-2">` + s + `</p>`
	}
	for _, c := range []struct {
		section shared.SectionType
		counts  models.LibraryCounts
		want    []string
		buttons bool
	}{
		{shared.SectionTypeAll, models.LibraryCounts{}, []string{"No torrents yet"}, true},
		{shared.SectionTypeClips, some, []string{title("No clips yet")}, false},
		{shared.SectionTypeOther, models.LibraryCounts{All: 1, Torrents: 1, Movies: 1}, []string{title("Nothing else here"), hint("Everything in your library is a movie, a series or a clip.")}, false},
		{shared.SectionTypeOther, models.LibraryCounts{}, []string{"No torrents yet"}, true},
		{shared.SectionTypeMovies, some, []string{title("Nothing here yet"), hint("Movies and series show up once they are recognized in your library.")}, false},
		{shared.SectionTypeSeries, models.LibraryCounts{}, []string{"No torrents yet"}, true},
	} {
		out := libraryPage(t, c.section, c.counts)
		for _, want := range append(c.want, card) {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q", c.section, want)
			}
		}
		if got := strings.Contains(out, "/profile#stremio"); got != c.buttons {
			t.Errorf("%s: Stremio button %v, want %v", c.section, got, c.buttons)
		}
		if strings.Contains(out, `id="list"`) || strings.Contains(out, "Stremio shows only") {
			t.Errorf("%s: an empty section has a list or the Stremio line", c.section)
		}
		// Only the two tabs whose emptiness needs saying why have a hint.
		if n := strings.Count(out, "leading-relaxed mt-2"); n != map[bool]int{true: 1, false: 0}[len(c.want) == 2] {
			t.Errorf("%s: %d hints", c.section, n)
		}
	}
}

// A group leads to its first tab with rows: Media of a library without
// movies to Series, Clips or Other, not to an empty Movies. While no tab of
// the group has rows, to its first tab.
func TestLibraryGroupLeadsToFirstTabWithRows(t *testing.T) {
	for _, c := range []struct {
		counts models.LibraryCounts
		media  string
	}{
		{models.LibraryCounts{All: 3, Torrents: 3, Movies: 1, Clips: 2}, "/lib/movies"},
		{models.LibraryCounts{All: 3, Torrents: 1, Links: 2, Series: 1, Clips: 2}, "/lib/series"},
		{models.LibraryCounts{All: 2, Links: 2, Clips: 2}, "/lib/clips"},
		{models.LibraryCounts{All: 1, Torrents: 1, Other: 1}, "/lib/other"},
		{models.LibraryCounts{}, "/lib/movies"},
	} {
		for _, section := range []shared.SectionType{shared.SectionTypeAll, shared.SectionTypeClips} {
			groups := groupRe.FindAllStringSubmatch(renderMenu(t, section, c.counts), -1)
			if len(groups) != 3 || groups[0][1] != "/lib/" || groups[1][1] != c.media || groups[2][1] != "/lib/collections" {
				t.Errorf("%s %+v: groups %q, want Source → /lib/ and Media → %s", section, c.counts, groups, c.media)
			}
		}
	}
}

// An empty library has the h1 and its card, no menu: every tab would say 0.
// One row brings both rows back, also on an empty tab.
func TestLibraryEmptyHasNoMenu(t *testing.T) {
	menu := func(out string) bool {
		return strings.Contains(out, `<nav class="join`) || tabRe.MatchString(out) || strings.Contains(out, `<div class="sticky top-[72px]`)
	}
	for _, section := range []shared.SectionType{shared.SectionTypeAll, shared.SectionTypeMovies, shared.SectionTypeUploads} {
		out := libraryPage(t, section, models.LibraryCounts{})
		if menu(out) {
			t.Errorf("%s of an empty library has a menu", section)
		}
		if !strings.Contains(out, ">Your Library</h1>") || !strings.Contains(out, `rounded-xl p-10 text-center`) {
			t.Errorf("%s of an empty library: no h1 or no card", section)
		}
	}
	for _, section := range []shared.SectionType{shared.SectionTypeAll, shared.SectionTypeMovies} {
		row := &models.Library{ResourceID: testTorrent, CreatedAt: time.Now(), Torrent: &models.TorrentResource{Name: "Album"}}
		var items []any
		if section == shared.SectionTypeAll {
			items = append(items, row)
		}
		out := libraryPage(t, section, models.LibraryCounts{All: 1, Torrents: 1, Other: 1}, items...)
		if !strings.Contains(out, `<nav class="join`) || !tabRe.MatchString(out) || !strings.Contains(out, `<div class="sticky top-[72px]`) {
			t.Errorf("%s of a library with a row: no menu", section)
		}
	}
}

// The group switch is neutral and a size up from the tabs: purple marks the
// open tab alone. Its segments share a phone's width and keep their words
// whole.
func TestLibraryGroupSwitchNeutral(t *testing.T) {
	out := renderMenu(t, shared.SectionTypeClips, models.LibraryCounts{All: 2, Movies: 1, Clips: 1})
	if !strings.Contains(out, `<nav class="join flex sm:w-fit mt-2 sm:mt-0"`) {
		t.Error("the group switch is not a full-width join on a phone")
	}
	segs := regexp.MustCompile(`<a class="(btn join-item [^"]*)" href="[^"]*"( aria-current="true")?`).FindAllStringSubmatch(out, -1)
	if len(segs) != 3 {
		t.Fatalf("%d group segments", len(segs))
	}
	for _, s := range segs {
		if !strings.Contains(s[1], "flex-1 sm:flex-none whitespace-nowrap") || strings.Contains(s[1], "btn-sm") || strings.Contains(s[1], "purple") {
			t.Errorf("group segment %q: want md, flex-1 and nowrap, no purple", s[1])
		}
		if active := s[2] != ""; active != strings.Contains(s[1], "bg-w-card") {
			t.Errorf("group segment %q: filled %v, open %v", s[1], !active, active)
		}
	}
	if n := strings.Count(out, "bg-w-purple/15"); n != 1 || !regexp.MustCompile(`<a class="btn btn-sm bg-w-purple/15 [^"]*" href="/lib/clips" aria-current="page"`).MatchString(out) {
		t.Errorf("purple on %d items, want the open tab alone", n)
	}
}

// One sticky bar from sm, tabs and controls kept apart. On a phone the bar
// makes no box: the tabs stick as their own strip and the controls scroll
// away, and in select mode the tabs let go and the controls row, the
// selection's buttons, sticks, with no hairline on the list. An empty
// section has no controls row at all. Without JS the selects do not submit
// themselves: Apply does.
func TestLibraryStickyBarOnPhone(t *testing.T) {
	row := &models.Library{ResourceID: testTorrent, CreatedAt: time.Now(), Torrent: &models.TorrentResource{Name: "Album"}}
	out := libraryPage(t, shared.SectionTypeTorrents, models.LibraryCounts{All: 1, Torrents: 1}, row)
	class := func(re string) string {
		t.Helper()
		m := regexp.MustCompile(re).FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("no %s", re)
		}
		return m[1]
	}
	has := func(what, cls string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(" "+cls+" ", " "+w+" ") {
				t.Errorf("%s: no %s in %q", what, w, cls)
			}
		}
	}
	has("bar", class(`<div class="(sticky top-\[72px\] [^"]*)">`), "max-sm:contents", "min-[59.25rem]:mx-0", "min-[59.25rem]:px-0")
	has("bar row", class(`<div class="(flex flex-wrap items-center justify-between [^"]*)">`), "gap-x-6", "max-sm:contents")
	tabs := class(`<div class="([^"]*)">\s*<div class="flex gap-1.5 `)
	has("tab strip", tabs, "max-sm:sticky", "max-sm:top-[72px]", "max-sm:-mx-3", "max-sm:border-b", "max-sm:group-data-[bulk-on]/bulk:static")
	controls := class(`<div class="([^"]*)">\s*<form action="/lib/torrents"`)
	has("controls", controls, "max-sm:group-data-[bulk-on]/bulk:sticky", "max-sm:group-data-[bulk-on]/bulk:top-[72px]")
	if strings.Contains(" "+controls+" ", " max-sm:sticky ") {
		t.Error("controls: stick outside select mode")
	}
	if strings.Contains(controls, "border") {
		t.Error("controls: a hairline in select mode, on the list's card")
	}
	if i, j := strings.Index(out, `id="bulk-remove"`), strings.Index(out, `<form action="/lib/torrents"`); i < j {
		t.Error("the selection's buttons are not in the controls row")
	}
	forms := filterForms(out)
	if len(forms) != 1 || !strings.Contains(forms[0][2], `<noscript><button type="submit" class="btn btn-sm btn-ghost border border-w-line text-w-sub">Apply</button></noscript>`) {
		t.Error("the filter form has no Apply button for a page without JS")
	}
	// The selects fill their line; "Select" keeps its size, also alone on
	// a line.
	for _, sel := range regexp.MustCompile(`<select class="([^"]*)"`).FindAllStringSubmatch(forms[0][2], -1) {
		has("select", sel[1], "max-sm:grow-[999]")
	}
	if toggle := class(`<button type="button" class="(js-bulk-toggle [^"]*)"`); strings.Contains(toggle, "grow") {
		t.Errorf("Select: grows, %q", toggle)
	}
	// The selection's buttons are outlined on a phone only: from sm they
	// share the bar with the tabs.
	for _, b := range []string{"js-bulk-all", "js-bulk-submit", "js-bulk-cancel"} {
		cls := class(`<button type="[a-z]+" class="(` + b + ` [^"]*)"`)
		if !strings.Contains(" "+cls+" ", " max-sm:border ") || strings.Contains(" "+cls+" ", " border ") {
			t.Errorf("%s: want an outline below sm only, %q", b, cls)
		}
	}
	if empty := libraryPage(t, shared.SectionTypeTorrents, models.LibraryCounts{}); strings.Contains(empty, "bulk:sticky") {
		t.Error("an empty section has a controls row")
	}
}

// Below sm the tab row is one line that scrolls sideways (owner,
// 2026-12-12): one locale's tab wrapped alone onto a second line and the
// pinned strip grew by 38px. The rail runs from screen edge to screen edge
// with the page's 12px as its own padding, all round, as overflow-x clips at
// the padding box: the strip around it has none. From sm the row wraps in
// the bar, as before. The script that brings the open tab into view is in
// the rail, its view root.
func TestLibraryTabRailOnPhone(t *testing.T) {
	row := &models.Library{ResourceID: testLink, CreatedAt: time.Now(), Torrent: &models.TorrentResource{Name: "notes.pdf", LinkKind: "direct"}}
	out := libraryPage(t, shared.SectionTypeLinks, models.LibraryCounts{All: 60, Torrents: 30, Uploads: 12, Links: 18}, row)
	m := regexp.MustCompile(`(?s)<div class="([^"]*)">\s*<div class="(flex gap-1.5 [^"]*)">(.*?)</div>`).FindStringSubmatch(out)
	if m == nil {
		t.Fatal("no tab rail")
	}
	strip, rail, inner := " "+m[1]+" ", " "+m[2]+" ", m[3]
	for _, c := range []string{"sm:flex-wrap", "sm:gap-2", "max-sm:overflow-x-auto", "max-sm:scrollbar-none", "max-sm:p-3", "max-sm:scroll-px-6", "max-sm:rail-fade"} {
		if !strings.Contains(rail, " "+c+" ") {
			t.Errorf("rail: no %s in %q", c, rail)
		}
	}
	if strings.Contains(rail, " flex-wrap ") {
		t.Errorf("rail: wraps below sm, %q", rail)
	}
	for _, c := range []string{"max-sm:px-3", "max-sm:py-3", "max-sm:p-3"} {
		if strings.Contains(strip, " "+c+" ") {
			t.Errorf("strip: %s, the rail's padding, in %q", c, strip)
		}
	}
	if n := len(tabRe.FindAllString(inner, -1)); n != 4 {
		t.Errorf("rail: %d tabs, want All, Torrents, My files, Links", n)
	}
	if !strings.Contains(inner, "<!--library_tabs.js-->") {
		t.Error("rail: no library_tabs.js")
	}
}
