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
	groupRe = regexp.MustCompile(`<a class="btn btn-sm join-item [^"]*" href="([^"]*)"( aria-current="true")?[^>]*>([^<]*)</a>`)
	tabRe   = regexp.MustCompile(`<a class="btn btn-sm [^"]*" href="([^"]*)"( aria-current="page")?[^>]*>\s*(\S[^<]*?)\s*<span[^>]*>(\d+)</span>`)
)

// The first row has a button per group, the open tab's group marked; the
// second row the tabs of that group alone, the open one marked.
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
	} {
		out := renderMenu(t, c.section, all)
		groups := groupRe.FindAllStringSubmatch(out, -1)
		if len(groups) != 2 || groups[0][1] != "/lib/" || groups[0][3] != "Source" || groups[1][1] != "/lib/movies" || groups[1][3] != "Media" {
			t.Fatalf("%s: groups %q, want Source → /lib/ and Media → /lib/movies", c.section, groups)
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
	if ru := render(t, withUploads(parseLibrary(t), true), `{{ template "library/groups" . }}`, &web.Context{Lang: "ru", Path: "/ru/lib/", Data: &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeAll}}}); !strings.Contains(ru, ">Источник</a>") || !strings.Contains(ru, ">Медиа</a>") || !strings.Contains(ru, `href="/ru/lib/movies"`) {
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

// Clips and Other list rows like Torrents, with the Stremio line, the sorts
// of a row tab and each its question for "Remove selected".
func TestLibraryClipsAndOtherRender(t *testing.T) {
	added := time.Now().Add(-time.Hour)
	clip := &models.Library{ResourceID: testClip, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Clip.mp4", LinkKind: models.LinkKindClip}}
	album := &models.Library{ResourceID: testTorrent, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Album"}}
	line := `<p class="text-xs text-w-muted mb-3">Stremio shows only the movies and series of your library.</p>`
	for _, c := range []struct {
		section shared.SectionType
		row     *models.Library
		confirm string
	}{
		{shared.SectionTypeClips, clip, "Remove the selection from the library? The pages stay available by their links."},
		{shared.SectionTypeOther, album, "Remove the selected items from your library? The torrents themselves stay available."},
	} {
		out := libraryPage(t, c.section, models.LibraryCounts{All: 1, Clips: 1, Other: 1}, c.row)
		for _, want := range []string{
			line,
			`id="list" data-async-layout="{{ template &#34;library/torrent_list&#34;`,
			`href="/` + c.row.ResourceID + `"`,
			`data-bulk-confirm="` + c.confirm + `"`,
			`>Recently Added</option>`, `>Name (A-Z)</option>`,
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

// Each empty section says what it lacks; All, Torrents, Movies, Series and
// Other of an empty library offer the torrent and Stremio buttons.
func TestLibraryEmptyStates(t *testing.T) {
	some := models.LibraryCounts{All: 2, Torrents: 2, Other: 2}
	for _, c := range []struct {
		section shared.SectionType
		counts  models.LibraryCounts
		want    string
		buttons bool
	}{
		{shared.SectionTypeAll, models.LibraryCounts{}, "No torrents yet", true},
		{shared.SectionTypeClips, some, "No clips yet", false},
		{shared.SectionTypeOther, models.LibraryCounts{All: 1, Torrents: 1, Movies: 1}, "Nothing else here: everything in your library is a movie, a series or a clip.", false},
		{shared.SectionTypeOther, models.LibraryCounts{}, "No torrents yet", true},
		{shared.SectionTypeMovies, some, "Nothing here yet: movies and series show up once they are recognized in your library.", false},
		{shared.SectionTypeSeries, models.LibraryCounts{}, "No torrents yet", true},
	} {
		out := libraryPage(t, c.section, c.counts)
		if !strings.Contains(out, c.want) {
			t.Errorf("%s: no %q", c.section, c.want)
		}
		if got := strings.Contains(out, "/profile#stremio"); got != c.buttons {
			t.Errorf("%s: Stremio button %v, want %v", c.section, got, c.buttons)
		}
		if strings.Contains(out, `id="list"`) || strings.Contains(out, "Stremio shows only") {
			t.Errorf("%s: an empty section has a list or the Stremio line", c.section)
		}
	}
}
