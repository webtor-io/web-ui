package library

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

// The library is an account's: without one its page is the sign-in and nothing
// is saved or removed. The handler has no api and no database to ask.
func TestLibraryNeedsAnAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &Handler{}
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test secret"))))
	r.GET("/lib/", h.index)
	r.GET("/lib/:type", h.index)
	r.POST("/lib/add", h.add)
	r.POST("/lib/remove", h.remove)
	for _, path := range []string{"/lib/", "/lib/movies", "/lib/uploads"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if loc := w.Header().Get("Location"); w.Code != http.StatusFound || !strings.HasPrefix(loc, "/login?from=library") || !strings.Contains(loc, url.QueryEscape(path)) {
			t.Errorf("GET %s: %d to %q, want the sign-in and back", path, w.Code, loc)
		}
	}
	for _, path := range []string{"/lib/add", "/lib/remove"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("resource_id=0123456789abcdef0123456789abcdef01234567"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("POST %s: %d, want 403", path, w.Code)
		}
	}
}
