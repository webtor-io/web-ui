package resource

import (
	"testing"

	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
	sv "github.com/webtor-io/web-ui/services/common"
)

func TestEndKind(t *testing.T) {
	// series is episodes 1, 2, ... of one season at these paths.
	series := func(paths ...string) *models.Series {
		s := &models.Series{}
		for i, p := range paths {
			season, episode := int16(1), int16(i+1)
			s.Episodes = append(s.Episodes, &models.Episode{Season: &season, Episode: &episode, Path: &p})
		}
		return s
	}
	const cur, other = "/Sample/Sample.mp4", "/Sample/Other.mp4" // cur is intentPage's item
	for _, c := range []struct {
		name string
		set  func(*GetData)
		want string
	}{
		{"a film", func(*GetData) {}, "film"},
		{"an episode with a next one", func(d *GetData) { d.Series = series(cur, other) }, "episode"},
		{"the last episode", func(d *GetData) { d.Series = series(other, cur) }, "last-episode"},
		// A demo wins over what the series says.
		{"a demo's video", func(d *GetData) { d.Demo, d.Series = &sv.DemoExample{}, series(cur, other) }, "demo"},
		{"a demo's audio", func(d *GetData) { d.Demo, d.Item.MediaFormat = &sv.DemoExample{}, ra.Audio }, "demo"},
		{"audio", func(d *GetData) { d.Item.MediaFormat = ra.Audio }, ""},
		{"a demo's other file", func(d *GetData) { d.Demo, d.Item.MediaFormat = &sv.DemoExample{}, "" }, ""},
		{"no file", func(d *GetData) { d.Item = nil }, ""},
	} {
		d := intentPage("", false)
		c.set(d)
		if got := d.EndKind(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
