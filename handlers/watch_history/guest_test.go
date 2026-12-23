package watch_history

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/nextstep"
)

const guestResource = "0123456789abcdef0123456789abcdef01234567"

// guestRouter: PUT/GET /watch/position as a visitor without an account in
// session sid and next-steps arm ("": none in the context).
func guestRouter(t *testing.T, g *guestlib.Store, sid, arm string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test secret"))), func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), session.Session{}, &session.Session{ID: sid})
		if arm != "" {
			ctx = nextstep.WithAssignment(ctx, nextstep.Assignment{Bucket: 3, Arm: arm})
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	RegisterHandler(r, nil, nil, g)
	return r
}

func put(r *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/watch/position", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func get(r *gin.Engine, path string) *httptest.ResponseRecorder {
	q := url.Values{"resource-id": {guestResource}, "path": {path}}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/watch/position?"+q.Encode(), nil))
	return w
}

func answers(t *testing.T, w *httptest.ResponseRecorder, code int, body string) {
	t.Helper()
	if w.Code != code || w.Body.String() != body {
		t.Errorf("%d %q, want %d %q", w.Code, w.Body.String(), code, body)
	}
}

func guestStore(t *testing.T) (*miniredis.Miniredis, redis.UniversalClient, *guestlib.Store) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return mr, rdb, guestlib.NewForTest(rdb, true)
}

func positionJSON(path, position, duration string) string {
	return `{"resource_id":"` + guestResource + `","path":"` + path + `","position":` + position + `,"duration":` + duration + `}`
}

func TestGuestPositionRoundTrip(t *testing.T) {
	_, _, g := guestStore(t)
	r := guestRouter(t, g, "sid", "")

	w := put(r, positionJSON("/a.mkv", "95", "100"))
	answers(t, w, http.StatusNoContent, "")
	if !strings.Contains(w.Header().Get("Set-Cookie"), "session=") {
		t.Error("the session was not kept alive")
	}
	answers(t, get(r, "/a.mkv"), http.StatusOK, `{"position":95,"duration":100,"watched":true}`)
	answers(t, get(r, "/b.mkv"), http.StatusOK, `{}`)
	answers(t, get(guestRouter(t, g, "sid-b", ""), "/a.mkv"), http.StatusOK, `{}`)
}

func TestGuestPositionsWithTheGateClosed(t *testing.T) {
	mr, rdb, g := guestStore(t)
	for name, r := range map[string]*gin.Engine{
		"no store":   guestRouter(t, nil, "sid", ""),
		"no session": guestRouter(t, g, "", ""),
	} {
		t.Run(name, func(t *testing.T) {
			answers(t, put(r, positionJSON("/a.mkv", "40", "100")), http.StatusNoContent, "")
			answers(t, get(r, "/a.mkv"), http.StatusNoContent, "")
			if keys := mr.Keys(); len(keys) != 0 {
				t.Errorf("keys %v, want none", keys)
			}
		})
	}
	t.Run("writes off", func(t *testing.T) {
		answers(t, put(guestRouter(t, g, "sid", ""), positionJSON("/a.mkv", "40", "100")), http.StatusNoContent, "")
		r := guestRouter(t, guestlib.NewForTest(rdb, false), "sid", "")
		w := put(r, positionJSON("/b.mkv", "10", "100"))
		answers(t, w, http.StatusNoContent, "")
		if c := w.Header().Get("Set-Cookie"); c != "" {
			t.Errorf("the session was written: %q", c)
		}
		answers(t, get(r, "/b.mkv"), http.StatusOK, `{}`)
		answers(t, get(r, "/a.mkv"), http.StatusOK, `{"position":40,"duration":100,"watched":false}`)
	})
}

func TestGuestPositionsRefuseBadInput(t *testing.T) {
	mr, _, g := guestStore(t)
	r := guestRouter(t, g, "sid", "")
	for name, body := range map[string]string{
		"not an id":   `{"resource_id":"x","path":"/a.mkv","position":1,"duration":100}`,
		"long path":   positionJSON("/"+strings.Repeat("a", guestlib.MaxPath), "1", "100"),
		"no duration": positionJSON("/a.mkv", "1", "0"),
	} {
		if w := put(r, body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, w.Code)
		}
	}
	if keys := mr.Keys(); len(keys) != 0 {
		t.Errorf("keys %v, want none", keys)
	}
}

func TestGuestPositionsControlReadsButDoesNotWrite(t *testing.T) {
	_, _, g := guestStore(t)
	// Saved earlier, before this browser fell in the control arm.
	answers(t, put(guestRouter(t, g, "sid", ""), positionJSON("/a.mkv", "40", "100")), http.StatusNoContent, "")

	r := guestRouter(t, g, "sid", nextstep.ArmControl)
	w := put(r, positionJSON("/b.mkv", "10", "100"))
	answers(t, w, http.StatusNoContent, "")
	// Nothing is saved, but the session is renewed as in the treatment: its id
	// is the browser's id for the split, so both groups must keep it as long.
	if c := w.Header().Get("Set-Cookie"); !strings.Contains(c, "session=") {
		t.Errorf("control: the session was not kept alive: %q", c)
	}
	answers(t, get(r, "/b.mkv"), http.StatusOK, `{}`)
	answers(t, get(r, "/a.mkv"), http.StatusOK, `{"position":40,"duration":100,"watched":false}`)

	r = guestRouter(t, g, "sid", nextstep.ArmTreatment)
	answers(t, put(r, positionJSON("/b.mkv", "10", "100")), http.StatusNoContent, "")
	answers(t, get(r, "/b.mkv"), http.StatusOK, `{"position":10,"duration":100,"watched":false}`)
}

// Past the credits is watched, also below 90 %.
func TestGuestPositionWatchedByCredits(t *testing.T) {
	_, _, g := guestStore(t)
	r := guestRouter(t, g, "sid", "")
	body := strings.TrimSuffix(positionJSON("/a.mkv", "75", "100"), "}") + `,"credits_at":70}`
	answers(t, put(r, body), http.StatusNoContent, "")
	answers(t, get(r, "/a.mkv"), http.StatusOK, `{"position":75,"duration":100,"watched":true}`)
}

func TestGuestPositionsWithRedisDown(t *testing.T) {
	mr, _, g := guestStore(t)
	r := guestRouter(t, g, "sid", "")
	mr.Close()
	answers(t, put(r, positionJSON("/a.mkv", "40", "100")), http.StatusInternalServerError, "")
	answers(t, get(r, "/a.mkv"), http.StatusInternalServerError, "")
}
