package libapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/webtor-io/torrent-store/links"
	"github.com/webtor-io/web-ui/models"
)

// An item's source is its id's prefix, as the sections' LIKE patterns read
// it; a row the labels query did not see (gone in between) reads as other,
// in no collection — an empty list on the wire, never null.
func TestNewLibraryItemSourceAndFallback(t *testing.T) {
	for id, want := range map[string]string{
		"08ada5a7a6183aae1e09d831df6748d566095a10":           SourceTorrent,
		models.UploadPrefix + "0123456789abcdef0123456789ab": SourceUpload,
		links.Prefix + "0123456789abcdef0123456789ab":        SourceLink,
	} {
		it := NewLibraryItem(&models.Library{ResourceID: id}, nil)
		if it.Source != want || it.Media != models.MediaOther {
			t.Errorf("%s: source %q media %q, want %q other", id, it.Source, it.Media, want)
		}
		b, err := json.Marshal(it)
		if err != nil || !strings.Contains(string(b), `"collections":[]`) {
			t.Errorf("%s: %s %v", id, b, err)
		}
	}
	it := NewLibraryItem(&models.Library{ResourceID: "x"}, &models.LibraryLabels{Media: models.MediaClip, Collections: []string{"c"}})
	if it.Media != models.MediaClip || len(it.Collections) != 1 {
		t.Errorf("labelled: %+v", it)
	}
}
