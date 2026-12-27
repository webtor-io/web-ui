package discover

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/stremio"
)

// An account gets searchBurst searches of its indexers in a row, then a 429
// that says when to come back; a request that searches nothing costs nothing,
// and the other accounts are not touched.
func TestTorznabSearchesAreLimitedPerAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := pgtest.Start(t)
	pgc := pgtest.CS(t, db)
	noFlags := cli.NewContext(cli.NewApp(), flag.NewFlagSet("test", flag.ContinueOnError), nil)
	h := &Handler{pg: pgc, sb: stremio.NewBuilder(noFlags, pgc, nil, nil, nil, nil, nil),
		searches: libapi.NewRateLimiterWith(searchRPS, searchBurst)}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		u := &models.User{UserID: uuid.FromStringOrNil(c.GetHeader("X-User"))}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), auth.UserContext{}, u))
	})
	r.POST("/discover/torznab/streams", h.torznabStreams)
	search := func(user, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/discover/torznab/streams", strings.NewReader(body))
		req.Header.Set("X-User", user)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	const film = `{"type":"movie","id":"tt1"}`
	script, viewer := uuid.NewV4().String(), uuid.NewV4().String()
	for i := range searchBurst {
		if w := search(script, film); w.Code != http.StatusOK {
			t.Fatalf("search %d of the burst: %d %s", i+1, w.Code, w.Body)
		}
		if w := search(script, `{"type":"music","id":"tt1"}`); w.Code != http.StatusBadRequest {
			t.Fatalf("a bad type: %d, want 400", w.Code)
		}
	}
	w := search(script, film)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "20" || !strings.Contains(w.Body.String(), `"error"`) {
		t.Errorf("past the burst: %d, Retry-After %q, body %s; want 429, 20 and an error", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	if w := search(viewer, film); w.Code != http.StatusOK {
		t.Errorf("another account: %d, want 200", w.Code)
	}
}
