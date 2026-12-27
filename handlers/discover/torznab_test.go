package discover

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/stremio"
	"github.com/webtor-io/web-ui/services/torznab"
)

// An account gets searchBurst searches of its indexers in a row, then a 429
// that says when to come back, before anything is searched; a request that
// searches nothing costs nothing, and the other accounts are not touched.
// Without a database a search that starts answers 500, which is how the test
// tells it from one that does not.
func TestTorznabSearchesAreLimitedPerAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	noFlags := cli.NewContext(cli.NewApp(), flag.NewFlagSet("test", flag.ContinueOnError), nil)
	h := &Handler{pg: &cs.PG{}, searches: libapi.NewRateLimiterWith(searchRPS, searchBurst),
		sb: stremio.NewBuilder(noFlags, &cs.PG{}, nil, nil, nil, torznab.NewWithOptions(torznab.Options{}), nil)}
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
	const film, started = `{"type":"movie","id":"tt1"}`, http.StatusInternalServerError
	script, viewer := uuid.NewV4().String(), uuid.NewV4().String()
	for i := range searchBurst {
		if w := search(script, film); w.Code != started {
			t.Fatalf("search %d of the burst: %d %s", i+1, w.Code, w.Body)
		}
		if w := search(script, `{"type":"music","id":"tt1"}`); w.Code != http.StatusBadRequest {
			t.Fatalf("a bad type: %d, want 400", w.Code)
		}
	}
	w := search(script, film)
	// Less than the full wait on a slow machine: a part of a token is back.
	retry, _ := strconv.Atoi(w.Header().Get("Retry-After"))
	if w.Code != http.StatusTooManyRequests || retry < 1 || retry > 20 || !strings.Contains(w.Body.String(), `"error"`) {
		t.Errorf("past the burst: %d, Retry-After %q, body %s; want 429, up to 20 and an error", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	if w := search(viewer, film); w.Code != started {
		t.Errorf("another account: %d %s, want its search started", w.Code, w.Body)
	}
}
