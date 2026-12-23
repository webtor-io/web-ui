package models

import "testing"

// A card of Continue watching is never without a name: a position merged from a
// guest library may belong to a torrent that has no torrent_resource row.
func TestWatchHistoryDisplayName(t *testing.T) {
	const path = "/Sample/Sample.S01E01.mkv"
	torrent := &TorrentResource{Name: "Sample torrent"}
	for _, c := range []struct {
		name string
		wh   WatchHistory
		want string
	}{
		{"the recognised title", WatchHistory{Title: "Sample title", Torrent: torrent, Path: path}, "Sample title"},
		{"the torrent's name", WatchHistory{Torrent: torrent, Path: path}, "Sample torrent"},
		{"the file's name", WatchHistory{Path: path}, "Sample.S01E01.mkv"},
		{"a torrent without a name", WatchHistory{Torrent: &TorrentResource{}, Path: path}, "Sample.S01E01.mkv"},
	} {
		if got := c.wh.DisplayName(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
