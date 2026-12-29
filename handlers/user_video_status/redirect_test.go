package user_video_status

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// The redirect of a manual mark, like web.RedirectWithSuccess, stays on this
// site whatever address the page the button was on has.
func TestRatePromptRedirectStaysOnThisSite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/mark", func(c *gin.Context) { redirectWithRatePrompt(c, "m") })
	for ret, want := range map[string]string{"/ru/lib/": "/ru/lib/?", "//example.org/x": "/?"} {
		req := httptest.NewRequest(http.MethodPost, "/mark", nil)
		req.Header.Set("X-Return-Url", ret)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if got := w.Header().Get("Location"); !strings.HasPrefix(got, want) {
			t.Errorf("%q: Location %q, want %q…", ret, got, want)
		}
	}
}
