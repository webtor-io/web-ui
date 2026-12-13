package models

import "testing"

// A row's icon names what it is by its source, as the tabs sort it: a clip
// before a link (a clip is a link), a link or an upload by its prefix also
// without its torrent_resource, anything else a torrent.
func TestLibraryIconKind(t *testing.T) {
	const (
		link    = "a71016d624820000000000000000000000000002"
		upload  = UploadPrefix + "0123456789abcdef0123456789ab"
		torrent = "0123456789abcdef0123456789abcdef01234567"
	)
	for _, c := range []struct {
		name string
		row  Library
		want string
	}{
		{"clip", Library{ResourceID: link, Torrent: &TorrentResource{LinkKind: LinkKindClip}}, "post"},
		{"direct link", Library{ResourceID: link, Torrent: &TorrentResource{LinkKind: "direct"}}, "link"},
		{"link without its resource", Library{ResourceID: link}, "link"},
		{"upload", Library{ResourceID: upload, Torrent: &TorrentResource{}}, "upload"},
		{"torrent", Library{ResourceID: torrent, Torrent: &TorrentResource{}}, "torrent"},
		{"torrent without its resource", Library{ResourceID: torrent}, "torrent"},
	} {
		if got := c.row.IconKind(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
