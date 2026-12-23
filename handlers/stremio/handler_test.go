package stremio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	at "github.com/webtor-io/web-ui/services/access_token"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/onboarding"
	"github.com/webtor-io/web-ui/services/web"
)

// TestResolveRouteAcceptsHEAD guards the binge-watching fix: Stremio validates
// a stream's playback URL with a HEAD request before auto-playing the next
// episode (see docs/stremio.md). Gin does not auto-register HEAD for a GET
// route, so the route MUST be declared for both methods — otherwise the probe
// 404s and Stremio drops to the source-selection screen instead of binge-ing.
//
// The route registration here mirrors RegisterHandler. A bad JWT short-circuits
// the handler at the parse step (401) before LinkResolver is touched, so no DB
// or backend wiring is needed to prove the route is reachable under HEAD.
func TestResolveRouteAcceptsHEAD(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &Handler{secret: "test-secret"}
	r := gin.New()
	r.Match([]string{http.MethodGet, http.MethodHead}, "/stremio/resolve/*data", h.resolve)

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req := httptest.NewRequest(method, "/stremio/resolve/not-a-jwt", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code == http.StatusNotFound {
			t.Fatalf("%s /stremio/resolve returned 404 — route not matched; the binge HEAD probe must reach the handler", method)
		}
		// Bad JWT must be rejected by the handler itself (not the router),
		// proving the request was actually dispatched to h.resolve.
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s /stremio/resolve with invalid JWT = %d, want %d", method, w.Code, http.StatusUnauthorized)
		}
	}
}

// The first addon URL finishes the checklist's Stremio step, a repeat does not.
func TestGenerateURLSaysTheStepIsDoneOnce(t *testing.T) {
	db := pgtest.Start(t)
	var id uuid.UUID
	if _, err := db.QueryOne(pg.Scan(&id), `INSERT INTO "user" (email) VALUES ('s@example.com') RETURNING user_id`); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), auth.UserContext{}, &models.User{UserID: id, Email: "s@example.com"}))
		web.SetUserSettings(c, &models.UserSettings{UserID: id})
	}, web.OnboardingMiddleware(onboarding.New(pgtest.CS(t, db), true, nil, false)))
	r.POST("/stremio/url/generate", (&Handler{at: at.New(pgtest.CS(t, db))}).generateUrl)
	for _, step := range []string{"1", ""} {
		req := httptest.NewRequest(http.MethodPost, "/stremio/url/generate", nil)
		req.Header.Set("X-Return-Url", "/profile")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		loc, _ := url.Parse(w.Header().Get("Location"))
		if q := loc.Query(); q.Get("status") != "success" || q.Get("step_done") != step {
			t.Errorf("%d %q, want success and step_done %q", w.Code, loc, step)
		}
	}
}
