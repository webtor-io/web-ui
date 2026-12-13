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
	clip := &models.Library{ResourceID: testClip, CreatedAt: added, Torrent: &models.TorrentResource{Name: "A walk in the park.mp4", SizeBytes: 1 << 20, FileCount: 1, LinkKind: models.LinkKindClip, LinkHost: "video.example"}}
	link := &models.Library{ResourceID: testLink, CreatedAt: added, Torrent: &models.TorrentResource{Name: "notes.v2.pdf", SizeBytes: 1 << 20, FileCount: 1, LinkKind: "direct", LinkHost: "files.example"}}
	// The frame lies over the video camera in the slot: a frame that fails
	// to load removes itself and leaves the icon, not an empty slab.
	frame := regexp.MustCompile(`(?s)<span class="relative size-10 [^"]*">\s*<span class="size-5"><svg[^>]*>.{0,80}d="m15\.75 10\.5 4\.72-4\.72.*?</svg></span>\s*<img src="/lib/poster/` + testClip + `/96.jpg" alt="" loading="lazy" onerror="this.remove\(\)" class="absolute inset-0 size-full object-cover">\s*</span>`)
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
	if strings.Contains(out, " 1 files") {
		t.Error("links: a link says it has 1 files")
	}
	// A torrent has no host: nothing after the time.
	tor := &models.Library{ResourceID: testTorrent, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Film", SizeBytes: 1 << 20}}
	if out := libraryPage(t, shared.SectionTypeTorrents, models.LibraryCounts{All: 1, Torrents: 1}, tor); strings.Count(out, " · ") != 1 {
		t.Errorf("torrent row: want one separator (size · time), got %d", strings.Count(out, " · "))
	}
	// A pack says how many files it has.
	tor.Torrent.FileCount = 3
	if out := libraryPage(t, shared.SectionTypeTorrents, models.LibraryCounts{All: 1, Torrents: 1}, tor); !strings.Contains(out, " · 3 files · ") {
		t.Error("torrent row: no \" · 3 files · \"")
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

// An adult clip's frame comes unblurred (/raw/) to a user who opted in, and
// blurred to everyone else; a clip not classified adult never goes through
// /raw/.
func TestLibraryClipAdultFrame(t *testing.T) {
	adult := &models.Library{ResourceID: testClip, CreatedAt: time.Now(), Torrent: &models.TorrentResource{Name: "c.mp4", LinkKind: models.LinkKindClip}, ResourceMetadata: &models.ResourceMetadata{IsAdult: true}}
	plain := &models.Library{ResourceID: testLink, CreatedAt: time.Now(), Torrent: &models.TorrentResource{Name: "d.mp4", LinkKind: models.LinkKindClip}}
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
