package library

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/handlers/library/shared"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/web"
)

// imgTail is the rest of a row picture's tag after its src: a picture that
// fails removes itself and its 18+.
var imgTail = regexp.QuoteMeta(`alt="" loading="lazy" onerror="this.parentElement.querySelector('.w-adult-badge')?.remove();this.remove()" class="absolute inset-0 size-full object-cover object-top">`)

// slotRe finds a row's leading slot and the kind_icon in it.
var slotRe = regexp.MustCompile(`(?s)<span class="relative size-10 [^"]*">\s*<span class="size-5">(<svg.*?</svg>)</span>`)

// rowIcons names the kind_icon of each row's slot, in order, by its path.
func rowIcons(t *testing.T, out string) (kinds []string) {
	t.Helper()
	paths := map[string]string{"torrent": `<path d="m6 15-4-4`, "upload": `d="M3 16.5v2.25`, "link": `d="M13.19 8.688`, "post": `d="m15.75 10.5 4.72-4.72`}
	for _, m := range slotRe.FindAllStringSubmatch(out, -1) {
		kind := "?"
		for k, p := range paths {
			if strings.Contains(m[1], p) {
				kind = k
			}
		}
		kinds = append(kinds, kind)
	}
	return
}

// A clip's row: its frame over the video camera, its name without the file's
// extension, and its host; a direct link's: the chain and the name as it
// is. The host goes on a line of its own on a phone, so no " ·" ends a line.
func TestLibraryClipAndLinkRows(t *testing.T) {
	added := time.Now().Add(-time.Hour)
	clip := &models.Library{ResourceID: testClip, CreatedAt: added, HasPicture: true, Torrent: &models.TorrentResource{Name: "A walk in the park.mp4", SizeBytes: 1 << 20, FileCount: 1, LinkKind: models.LinkKindClip, LinkHost: "video.example"}}
	link := &models.Library{ResourceID: testLink, CreatedAt: added, Torrent: &models.TorrentResource{Name: "notes.v2.pdf", SizeBytes: 1 << 20, FileCount: 1, LinkKind: "direct", LinkHost: "files.example"}}
	// The frame lies over the video camera in the slot: a frame that fails
	// to load removes itself and leaves the icon, not an empty slab.
	frame := regexp.MustCompile(`(?s)<span class="relative size-10 [^"]*">\s*<span class="size-5"><svg[^>]*>.{0,80}d="m15\.75 10\.5 4\.72-4\.72.*?</svg></span>\s*<img src="/lib/poster/` + testClip + `/96.jpg" ` + imgTail + `\s*</span>`)
	host := func(h string) string {
		return `<span class="max-sm:hidden"> · </span><span class="max-sm:block max-sm:truncate">` + h + `</span></div>`
	}

	out := libraryPage(t, shared.SectionTypeClips, models.LibraryCounts{All: 1, Links: 1, Clips: 1}, clip)
	if !frame.MatchString(out) {
		t.Error("clips: no frame over the video camera in the slot")
	}
	for _, want := range []string{`title="A walk in the park">A walk in the park</div>`, `aria-label="A walk in the park"`, host("video.example")} {
		if !strings.Contains(out, want) {
			t.Errorf("clips: no %s", want)
		}
	}
	if strings.Contains(out, "A walk in the park.mp4") {
		t.Error("clips: the clip's name keeps the file's extension")
	}

	out = libraryPage(t, shared.SectionTypeLinks, models.LibraryCounts{All: 2, Links: 2, Clips: 1}, clip, link)
	if !frame.MatchString(out) {
		t.Error("links: no frame over the video camera in the clip's slot")
	}
	for _, want := range []string{`>notes.<wbr>v2.<wbr>pdf</div>`, host("files.example"), host("video.example")} {
		if !strings.Contains(out, want) {
			t.Errorf("links: no %s", want)
		}
	}
	if got := rowIcons(t, out); strings.Join(got, " ") != "post link" {
		t.Errorf("links: slot icons %v, want [post link]", got)
	}
	if n := strings.Count(out, "<img "); n != 1 {
		t.Errorf("links: %d images, want the clip's alone", n)
	}
	if strings.Contains(out, " 1 file") {
		t.Error("links: a link says it has 1 file")
	}
	// A torrent has no host: its word after the time, but not in its own
	// tab, where every row would say it.
	tor := &models.Library{ResourceID: testTorrent, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Film", SizeBytes: 1 << 20}}
	if out := libraryPage(t, shared.SectionTypeAll, models.LibraryCounts{All: 1, Torrents: 1}, tor); strings.Count(out, " · ") != 2 || !strings.Contains(out, host("torrent")) {
		t.Errorf("torrent row: want size · time · torrent, got %d separators", strings.Count(out, " · "))
	}
	if out := libraryPage(t, shared.SectionTypeTorrents, models.LibraryCounts{All: 1, Torrents: 1}, tor); strings.Count(out, " · ") != 1 || strings.Contains(out, host("torrent")) {
		t.Errorf("torrent row in Torrents: want size · time, got %d separators", strings.Count(out, " · "))
	}
	// A pack says how many files it has.
	tor.Torrent.FileCount = 3
	if out := libraryPage(t, shared.SectionTypeTorrents, models.LibraryCounts{All: 1, Torrents: 1}, tor); !strings.Contains(out, " · 3 files · ") {
		t.Error("torrent row: no \" · 3 files · \"")
	}
	// ...in the form its count asks for: Russian said "2 файлов".
	for n, want := range map[int]string{2: "2 файла", 5: "5 файлов", 12: "12 файлов", 21: "21 файл", 22: "22 файла"} {
		tor.Torrent.FileCount = n
		data := &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeTorrents}, Items: []any{tor}, Counts: models.LibraryCounts{All: 1, Torrents: 1}}
		if out := render(t, withUploads(parseLibrary(t), true), `{{ template "main" . }}`, &web.Context{Lang: "ru", Path: "/lib/torrents", Data: data}); !strings.Contains(out, " · "+want+" · ") {
			t.Errorf("ru torrent row: no \" · %s · \"", want)
		}
	}
}

// Every row of every tab has the one slot, so the names line up, and its
// icon says what the row is: a torrent's magnet, an upload, a link, a
// clip's video camera. A long dotted name wraps inside the clamp, and the whole of
// it is in the title.
func TestLibraryRowSlots(t *testing.T) {
	added := time.Now().Add(-time.Hour)
	long := "Some.Very.Long.Release.Name.2026.1080p.WEB-DL.DDP5.1.H.264-GROUP.mkv"
	rows := []any{
		&models.Library{ResourceID: testTorrent, CreatedAt: added, Torrent: &models.TorrentResource{Name: long}},
		&models.Library{ResourceID: testUpload, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Photos"}},
		&models.Library{ResourceID: testLink, CreatedAt: added, Torrent: &models.TorrentResource{Name: "notes.pdf", LinkKind: "direct"}},
		&models.Library{ResourceID: testClip, CreatedAt: added, Torrent: &models.TorrentResource{Name: "c.mp4", LinkKind: models.LinkKindClip}},
	}
	out := libraryPage(t, shared.SectionTypeAll, models.LibraryCounts{All: 4, Torrents: 1, Uploads: 1, Links: 2, Clips: 1}, rows...)
	if got := rowIcons(t, out); strings.Join(got, " ") != "torrent upload link post" {
		t.Errorf("slot icons %v, want [torrent upload link post]", got)
	}
	// It wraps at its dots, not mid-word; the title keeps it whole.
	soft := strings.ReplaceAll(long, ".", ".<wbr>")
	if want := `<div class="font-medium text-sm line-clamp-2 break-words group-hover:text-w-purpleL transition-colors" title="` + long + `">` + soft + `</div>`; !strings.Contains(out, want) {
		t.Errorf("no %s", want)
	}
	// Select mode: the box sits on the slot, the chevron goes.
	if n := strings.Count(out, `<span class="size-10 grid place-items-center"><input type="checkbox" class="js-bulk-box`); n != 4 {
		t.Errorf("%d boxes on a slot, want 4", n)
	}
	if n := strings.Count(out, `shrink-0 transition-colors group-data-[bulk-on]/bulk:invisible"`); n != 4 {
		t.Errorf("%d chevrons hidden in select mode, want 4", n)
	}
}

// The picture of any row covers its slot where the list query found one, and
// a row without one asks for none: a torrent's poster or frame, an upload's
// cover, a clip's frame alike; a clip without a frame has no image. The
// kind_icon is under every picture, for one that fails all the same. A gone
// upload's picture has nothing to serve it.
func TestLibraryRowPictures(t *testing.T) {
	added := time.Now().Add(-time.Hour)
	const (
		torrent2 = "0123456789abcdef0123456789abcdef01234568"
		upload2  = "9c5db5752b7c0123456789abcdef0123456789ac"
	)
	rows := []any{
		&models.Library{ResourceID: testTorrent, CreatedAt: added, HasPicture: true, Torrent: &models.TorrentResource{Name: "Poster"}},
		&models.Library{ResourceID: torrent2, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Nothing"}},
		&models.Library{ResourceID: testUpload, CreatedAt: added, HasPicture: true, Torrent: &models.TorrentResource{Name: "Cover"}},
		&models.Library{ResourceID: upload2, CreatedAt: added, HasPicture: true, Gone: true, Torrent: &models.TorrentResource{Name: "Gone"}},
		&models.Library{ResourceID: testLink, CreatedAt: added, Torrent: &models.TorrentResource{Name: "c.mp4", LinkKind: models.LinkKindClip}},
		&models.Library{ResourceID: testClip, CreatedAt: added, HasPicture: true, Torrent: &models.TorrentResource{Name: "d.mp4", LinkKind: models.LinkKindClip}},
	}
	out := libraryPage(t, shared.SectionTypeAll, models.LibraryCounts{All: 6, Torrents: 2, Uploads: 2, Links: 2, Clips: 2}, rows...)
	var got []string
	for _, m := range regexp.MustCompile(`<img src="/lib/poster/([^/]+)/96.jpg" `+imgTail+`\s*</span>`).FindAllStringSubmatch(out, -1) {
		got = append(got, m[1])
	}
	if want := []string{testTorrent, testUpload, testClip}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("pictures of %v, want %v", got, want)
	}
	if n := strings.Count(out, "<img "); n != 3 {
		t.Errorf("%d images, want 3", n)
	}
	if got := rowIcons(t, out); strings.Join(got, " ") != "torrent torrent upload upload post post" {
		t.Errorf("slot icons %v, want one under every picture", got)
	}
}

// metaRe finds a row's meta line; sourceRe the source at its end.
var (
	metaRe   = regexp.MustCompile(`<div class="text-xs text-w-muted mt-0.5">(.*?)</div>`)
	sourceRe = regexp.MustCompile(`<span class="max-sm:hidden"> · </span><span class="max-sm:block max-sm:truncate">([^<]*)</span>$`)
)

// rowSources names the source at the end of each row's meta line, "" for
// none.
func rowSources(out string) (srcs []string) {
	for _, m := range metaRe.FindAllStringSubmatch(out, -1) {
		src := ""
		if s := sourceRe.FindStringSubmatch(m[1]); s != nil {
			src = s[1]
		}
		srcs = append(srcs, src)
	}
	return
}

// Every row says where it comes from at the end of its meta line, since a
// picture may cover its icon: a torrent and an upload by a word, a link and
// a clip by their host, a link whose host is not known yet by nothing. On a
// phone the source takes a line of its own (max-sm:block) and its " · "
// goes (max-sm:hidden); from sm it follows the time. A row without its
// torrent_resource has no meta line (TestLibraryRowWithoutTorrent).
func TestLibraryRowSource(t *testing.T) {
	added := time.Now().Add(-time.Hour)
	rows := []any{
		&models.Library{ResourceID: testTorrent, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Film", SizeBytes: 1 << 20, FileCount: 3}},
		&models.Library{ResourceID: testUpload, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Photos"}},
		&models.Library{ResourceID: testLink, CreatedAt: added, Torrent: &models.TorrentResource{Name: "notes.pdf", LinkKind: "direct", LinkHost: "files.example"}},
		&models.Library{ResourceID: testClip, CreatedAt: added, Torrent: &models.TorrentResource{Name: "c.mp4", LinkKind: models.LinkKindClip, LinkHost: "video.example"}},
		&models.Library{ResourceID: "a71016d624820000000000000000000000000003", CreatedAt: added, Torrent: &models.TorrentResource{Name: "old.pdf"}},
	}
	counts := models.LibraryCounts{All: 5, Torrents: 1, Uploads: 1, Links: 3, Clips: 1}
	for lang, want := range map[string][]string{
		"en": {"torrent", "my files", "files.example", "video.example", ""},
		"ru": {"торрент", "мои файлы", "files.example", "video.example", ""},
	} {
		data := &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeAll}, Items: rows, Counts: counts}
		out := render(t, withUploads(parseLibrary(t), true), `{{ template "main" . }}`, &web.Context{Lang: lang, Path: "/lib/", Data: data})
		if got := rowSources(out); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: sources %q, want %q", lang, got, want)
		}
	}
	// In the tabs: a torrent's and an upload's word only outside their
	// own tab (Torrents, My files), where every row would say it; a link's
	// and a clip's host in theirs too, since it differs row to row. After a
	// gone upload's line as after any other.
	gone := &models.Library{ResourceID: testUpload, CreatedAt: added, Gone: true, Torrent: &models.TorrentResource{Name: "Photos"}}
	for _, c := range []struct {
		section shared.SectionType
		row     any
		want    string
	}{
		{shared.SectionTypeTorrents, rows[0], ""},
		{shared.SectionTypeUploads, rows[1], ""},
		{shared.SectionTypeUploads, gone, ""},
		{shared.SectionTypeLinks, rows[2], "files.example"},
		{shared.SectionTypeLinks, rows[3], "video.example"},
		{shared.SectionTypeClips, rows[3], "video.example"},
		{shared.SectionTypeOther, rows[0], "torrent"},
		{shared.SectionTypeOther, rows[1], "my files"},
		{shared.SectionTypeOther, gone, "my files"},
	} {
		out := libraryPage(t, c.section, counts, c.row)
		if got := rowSources(out); len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: sources %q, want [%s]", c.section, got, c.want)
		}
	}
}

// A blurred picture carries the cards' 18+ (showAdultBadge), and only a
// blurred one: an adult row with no picture, or a gone upload's, has
// nothing blurred to label, and a user who opted in sees it unblurred. The
// label is no button (no pointer-events-auto): the whole row opens the
// resource. It is .w-adult-badge with the row's id, so a reveal made on a
// card (lib/adultReveal.js) unblurs the row too.
func TestLibraryRowAdultLabel(t *testing.T) {
	added := time.Now().Add(-time.Hour)
	adult := func() *models.ResourceMetadata { return &models.ResourceMetadata{IsAdult: true} }
	const (
		noPicture = "0123456789abcdef0123456789abcdef01234568"
		gone      = "9c5db5752b7c0123456789abcdef0123456789ac"
	)
	rows := []any{
		&models.Library{ResourceID: testTorrent, CreatedAt: added, HasPicture: true, ResourceMetadata: adult(), Torrent: &models.TorrentResource{Name: "Adult"}},
		&models.Library{ResourceID: noPicture, CreatedAt: added, ResourceMetadata: adult(), Torrent: &models.TorrentResource{Name: "No picture"}},
		&models.Library{ResourceID: gone, CreatedAt: added, HasPicture: true, Gone: true, ResourceMetadata: adult(), Torrent: &models.TorrentResource{Name: "Gone"}},
		&models.Library{ResourceID: testClip, CreatedAt: added, HasPicture: true, Torrent: &models.TorrentResource{Name: "d.mp4", LinkKind: models.LinkKindClip}},
	}
	label := regexp.MustCompile(`(?s)<img src="(/lib/poster/[^"]+)"[^>]*>\s*<span class="w-adult-badge absolute inset-0 grid place-items-center pointer-events-none" data-resource-id="([^"]+)"><span class="([^"]*)">18\+</span></span>\s*</span>`)
	for _, c := range []struct {
		showAdult bool
		want      []string
	}{
		{false, []string{testTorrent}},
		{true, nil},
	} {
		data := &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeAll}, Items: rows, Counts: models.LibraryCounts{All: 4, Torrents: 2, Uploads: 1, Links: 1, Clips: 1}}
		out := render(t, withUploads(parseLibrary(t), true), `{{ template "main" . }}`, &web.Context{Lang: "en", Path: "/lib/", Data: data, UserSettings: &models.UserSettings{ShowAdult: c.showAdult}})
		var got []string
		for _, m := range label.FindAllStringSubmatch(out, -1) {
			got = append(got, m[2])
			if m[1] != "/lib/poster/"+m[2]+"/96.jpg" {
				t.Errorf("show adult %v: 18+ over %s, not over its blurred picture", c.showAdult, m[1])
			}
			if strings.Contains(m[3], "pointer-events-auto") {
				t.Errorf("show adult %v: the 18+ is a button", c.showAdult)
			}
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") || strings.Count(out, ">18+<") != len(c.want) {
			t.Errorf("show adult %v: 18+ on %v (%d in all), want %v", c.showAdult, got, strings.Count(out, ">18+<"), c.want)
		}
	}
}

// An adult clip's frame comes unblurred (/raw/) to a user who opted in, and
// blurred to everyone else; a clip not classified adult never goes through
// /raw/.
func TestLibraryClipAdultFrame(t *testing.T) {
	adult := &models.Library{ResourceID: testClip, CreatedAt: time.Now(), HasPicture: true, Torrent: &models.TorrentResource{Name: "c.mp4", LinkKind: models.LinkKindClip}, ResourceMetadata: &models.ResourceMetadata{IsAdult: true}}
	plain := &models.Library{ResourceID: testLink, CreatedAt: time.Now(), HasPicture: true, Torrent: &models.TorrentResource{Name: "d.mp4", LinkKind: models.LinkKindClip}}
	for _, c := range []struct {
		showAdult bool
		want      []string
	}{
		{true, []string{`src="/lib/poster/raw/` + testClip + `/96.jpg"`, `src="/lib/poster/` + testLink + `/96.jpg"`}},
		{false, []string{`src="/lib/poster/` + testClip + `/96.jpg"`, `src="/lib/poster/` + testLink + `/96.jpg"`}},
	} {
		data := &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeClips}, Items: []any{adult, plain}, Counts: models.LibraryCounts{All: 2, Links: 2, Clips: 2}}
		out := render(t, withUploads(parseLibrary(t), true), `{{ template "main" . }}`, &web.Context{Lang: "en", Path: "/lib/clips", Data: data, UserSettings: &models.UserSettings{ShowAdult: c.showAdult}})
		for _, want := range c.want {
			if !strings.Contains(out, want) {
				t.Errorf("show adult %v: no %s", c.showAdult, want)
			}
		}
	}
}

// library has no foreign key to torrent_resource, and go-pg leaves Torrent
// nil without one: the row shows the library's own name instead of failing
// the page.
func TestLibraryRowWithoutTorrent(t *testing.T) {
	row := &models.Library{ResourceID: testTorrent, CreatedAt: time.Now(), Name: "Album"}
	out := libraryPage(t, shared.SectionTypeOther, models.LibraryCounts{All: 1, Torrents: 1, Other: 1}, row)
	for _, want := range []string{`>Album</div>`, `aria-label="Album"`, `href="/` + testTorrent + `"`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s", want)
		}
	}
	if strings.Contains(out, `<div class="text-xs text-w-muted mt-0.5">`) {
		t.Error("a meta line without a torrent_resource")
	}
}
