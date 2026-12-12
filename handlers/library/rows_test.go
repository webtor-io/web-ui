package library

import (
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/handlers/library/shared"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/web"
)

// A clip's row: its frame, its name without the file's extension, and its
// host; a direct link's: the name as it is and the host, no frame.
func TestLibraryClipAndLinkRows(t *testing.T) {
	added := time.Now().Add(-time.Hour)
	clip := &models.Library{ResourceID: testClip, CreatedAt: added, Torrent: &models.TorrentResource{Name: "A walk in the park.mp4", SizeBytes: 1 << 20, FileCount: 1, LinkKind: models.LinkKindClip, LinkHost: "video.example"}}
	link := &models.Library{ResourceID: testLink, CreatedAt: added, Torrent: &models.TorrentResource{Name: "notes.v2.pdf", SizeBytes: 1 << 20, FileCount: 1, LinkKind: "direct", LinkHost: "files.example"}}
	// The frame's slot outlives the image: without a frame the name stays in
	// place and the select box covers the slot, not the name.
	frame := `<div class="w-16 aspect-video rounded bg-base-300 shrink-0 group-data-[bulk-on]/bulk:invisible"><img src="/lib/poster/` + testClip + `/96.jpg" alt="" loading="lazy" onerror="this.remove()"`

	out := libraryPage(t, shared.SectionTypeClips, models.LibraryCounts{All: 1, Links: 1, Clips: 1}, clip)
	for _, want := range []string{frame, `>A walk in the park</div>`, `aria-label="A walk in the park"`, ` · video.example</div>`} {
		if !strings.Contains(out, want) {
			t.Errorf("clips: no %s", want)
		}
	}
	if strings.Contains(out, "A walk in the park.mp4") {
		t.Error("clips: the clip's name keeps the file's extension")
	}

	out = libraryPage(t, shared.SectionTypeLinks, models.LibraryCounts{All: 2, Links: 2, Clips: 1}, clip, link)
	for _, want := range []string{frame, `>notes.v2.pdf</div>`, ` · files.example</div>`, ` · video.example</div>`} {
		if !strings.Contains(out, want) {
			t.Errorf("links: no %s", want)
		}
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
