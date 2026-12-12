package library

import (
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/handlers/library/shared"
	"github.com/webtor-io/web-ui/models"
)

// A clip's row: its frame, its name without the file's extension, and its
// host; a direct link's: the name as it is and the host, no frame.
func TestLibraryClipAndLinkRows(t *testing.T) {
	added := time.Now().Add(-time.Hour)
	clip := &models.Library{ResourceID: testClip, CreatedAt: added, Torrent: &models.TorrentResource{Name: "A walk in the park.mp4", SizeBytes: 1 << 20, FileCount: 1, LinkKind: models.LinkKindClip, LinkHost: "video.example"}}
	link := &models.Library{ResourceID: testLink, CreatedAt: added, Torrent: &models.TorrentResource{Name: "notes.v2.pdf", SizeBytes: 1 << 20, FileCount: 1, LinkKind: "direct", LinkHost: "files.example"}}
	frame := `<img src="/lib/poster/` + testClip + `/96.jpg" alt="" loading="lazy" onerror="this.remove()"`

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
	// A torrent has no host: nothing after the time.
	tor := &models.Library{ResourceID: testTorrent, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Film", SizeBytes: 1 << 20}}
	if out := libraryPage(t, shared.SectionTypeTorrents, models.LibraryCounts{All: 1, Torrents: 1}, tor); strings.Count(out, " · ") != 1 {
		t.Errorf("torrent row: want one separator (size · time), got %d", strings.Count(out, " · "))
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
