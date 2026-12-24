package watch_history

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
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

// The player asks and reports for a visitor without an account too: nothing is
// kept for them, and that is not an error.
func TestPositionsNeedAnAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterHandler(r, nil, nil)
	const id = "0123456789abcdef0123456789abcdef01234567"
	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodPut, "/watch/position", strings.NewReader(`{"resource_id":"`+id+`","path":"/a.mkv","position":40,"duration":100}`)),
		httptest.NewRequest(http.MethodGet, "/watch/position?resource-id="+id+"&path=/a.mkv", nil),
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
			t.Errorf("%s: %d %q, want 204", req.Method, w.Code, w.Body)
		}
	}
}
