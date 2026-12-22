package donate

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	np "github.com/webtor-io/web-ui/services/payments"
)

// TestPaymentsSignInNamesPayments: an anonymous visit goes to sign in, named, and the way back is kept
// (every sign-in entry names its source, so sign-ins can be attributed).
func TestPaymentsSignInNamesPayments(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/profile/payments", nil)
	(&Handler{np: &np.Client{}}).payments(c)
	if got := rec.Header().Get("Location"); rec.Code != http.StatusFound || got != "/login?from=payments&return-url=%2Fprofile%2Fpayments" {
		t.Errorf("%d %q", rec.Code, got)
	}
}
