package watch_history

import (
	"encoding/json"
	"testing"

	"github.com/webtor-io/web-ui/models"
)

// Nothing saved answers {} with the 200, not a 404: the first watch of every
// file is not an error. A saved position keeps its three fields.
func TestPositionBody(t *testing.T) {
	for _, c := range []struct {
		name string
		wh   *models.WatchHistory
		want string
	}{
		{"nothing saved", nil, `{}`},
		{"saved", &models.WatchHistory{Position: 61, Duration: 600, Watched: true}, `{"position":61,"duration":600,"watched":true}`},
	} {
		b, err := json.Marshal(positionBody(c.wh))
		if err != nil || string(b) != c.want {
			t.Errorf("%s: %s, %v; want %s", c.name, b, err, c.want)
		}
	}
}
