package profile

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestProfileSignInNamesProfile: an anonymous visit goes to sign in, named, and the way back is kept
// (every sign-in entry names its source, so sign-ins can be attributed).
func TestProfileSignInNamesProfile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/profile", nil)
	(&Handler{}).get(c)
	if got := rec.Header().Get("Location"); rec.Code != http.StatusFound || got != "/login?from=profile&return-url=%2Fprofile" {
		t.Errorf("%d %q", rec.Code, got)
	}
}
