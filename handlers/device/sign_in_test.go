package device

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestDeviceSignInNamesDevice: an anonymous visit goes to sign in, named, and the way back is kept
// (every sign-in entry names its source, so sign-ins can be attributed).
func TestDeviceSignInNamesDevice(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/device?code=AB12", nil)
	(&Handler{}).get(c)
	if got := rec.Header().Get("Location"); rec.Code != http.StatusFound || got != "/login?from=device&return-url=%2Fdevice%3Fcode%3DAB12" {
		t.Errorf("%d %q", rec.Code, got)
	}
}
