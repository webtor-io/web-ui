package resource

import (
	"crypto/sha256"
	"fmt"
	"testing"

	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/models"
)

// A resource's poster URL carries its match and the match's poster: the
// picture behind /lib/poster/<resource> is cached for a day, and a
// re-enrichment that matched another title, or a provider that changed the
// title's poster, must show the new picture at once, not the next day.
func TestPosterURLFollowsMatch(t *testing.T) {
	h := NewHelper("")
	res := &ExtendedResource{ResourceResponse: &ra.ResourceResponse{ID: "abc"}}
	series := func(id, poster string) *models.Series {
		return &models.Series{SeriesMetadata: &models.SeriesMetadata{VideoMetadata: &models.VideoMetadata{VideoID: id, PosterURL: poster}}}
	}
	cases := []struct {
		name     string
		d        *GetData
		page, og string
	}{
		{"no match", &GetData{Resource: res}, "/lib/poster/abc/480.jpg", "/lib/poster/abc/og.jpg"},
		{"a series", &GetData{Resource: res, Series: series("tt2", "")}, "/lib/poster/abc/480.jpg?v=tt2", "/lib/poster/abc/og.jpg?v=tt2"},
		{"rematched", &GetData{Resource: res, Series: series("tt3", "")}, "/lib/poster/abc/480.jpg?v=tt3", "/lib/poster/abc/og.jpg?v=tt3"},
		{"a film", &GetData{Resource: res, Movie: creditsMovie("tt1")}, "/lib/poster/abc/480.jpg?v=tt1", "/lib/poster/abc/og.jpg?v=tt1"},
		{"a poster", &GetData{Resource: res, Series: series("tt2", "https://p/a.jpg")}, "/lib/poster/abc/480.jpg?v=tt2-" + digest4("https://p/a.jpg"), "/lib/poster/abc/og.jpg?v=tt2-" + digest4("https://p/a.jpg")},
		{"a new poster", &GetData{Resource: res, Series: series("tt2", "https://p/b.jpg")}, "/lib/poster/abc/480.jpg?v=tt2-" + digest4("https://p/b.jpg"), "/lib/poster/abc/og.jpg?v=tt2-" + digest4("https://p/b.jpg")},
	}
	seen := map[string]string{}
	for _, c := range cases {
		got := h.GetResourcePosterURL(c.d, 480, nil)
		if got != c.page {
			t.Errorf("%s: page poster %q, want %q", c.name, got, c.page)
		}
		if prev, ok := seen[got]; ok {
			t.Errorf("%s: same URL as %s: %q", c.name, prev, got)
		}
		seen[got] = c.name
		if got := h.GetOGImageURL(c.d); got != c.og {
			t.Errorf("%s: og image %q, want %q", c.name, got, c.og)
		}
	}
}

func digest4(s string) string {
	sum := sha256.Sum256([]byte(s))
	return fmt.Sprintf("%x", sum[:4])
}
