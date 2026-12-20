package resource

import (
	"testing"

	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/models"
)

// A resource's poster URL carries its match: the picture behind
// /lib/poster/<resource> is cached for a day, and a re-enrichment that
// matched another title must show the new poster at once, not the next day.
func TestPosterURLFollowsMatch(t *testing.T) {
	h := NewHelper("")
	res := &ExtendedResource{ResourceResponse: &ra.ResourceResponse{ID: "abc"}}
	series := func(id string) *models.Series {
		return &models.Series{SeriesMetadata: &models.SeriesMetadata{VideoMetadata: &models.VideoMetadata{VideoID: id}}}
	}
	cases := []struct {
		name     string
		d        *GetData
		page, og string
	}{
		{"no match", &GetData{Resource: res}, "/lib/poster/abc/480.jpg", "/lib/poster/abc/og.jpg"},
		{"a series", &GetData{Resource: res, Series: series("tt2")}, "/lib/poster/abc/480.jpg?v=tt2", "/lib/poster/abc/og.jpg?v=tt2"},
		{"rematched", &GetData{Resource: res, Series: series("tt3")}, "/lib/poster/abc/480.jpg?v=tt3", "/lib/poster/abc/og.jpg?v=tt3"},
		{"a film", &GetData{Resource: res, Movie: creditsMovie("tt1")}, "/lib/poster/abc/480.jpg?v=tt1", "/lib/poster/abc/og.jpg?v=tt1"},
	}
	for _, c := range cases {
		if got := h.GetResourcePosterURL(c.d, 480, nil); got != c.page {
			t.Errorf("%s: page poster %q, want %q", c.name, got, c.page)
		}
		if got := h.GetOGImageURL(c.d); got != c.og {
			t.Errorf("%s: og image %q, want %q", c.name, got, c.og)
		}
	}
}
