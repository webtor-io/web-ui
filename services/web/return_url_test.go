package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
)

// The redirect after a form follows the address of the page the form was on,
// and lib/async.js puts the answer into the page: it must stay on this site.
func TestReturnURLStaysOnThisSite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redirects := map[string]gin.HandlerFunc{
		"error":   func(c *gin.Context) { RedirectWithError(c, errors.New("x")) },
		"success": func(c *gin.Context) { RedirectWithSuccessAndMessage(c, "m") },
	}
	site, _ := url.Parse("https://webtor.io/lib/add")
	for name, h := range redirects {
		r := gin.New()
		r.POST("/lib/add", h)
		for ret, path := range map[string]string{
			"/lib/?sort=name":       "/lib/",
			"/ru/discover":          "/ru/discover",
			"/magnet:?tr=http://a/": "/magnet:",
			"//example.org/x":       "/",
			"//example.org/%zz":     "/",
			"///example.org/x":      "/",
			`/\example.org/x`:       "/",
			"https://example.org/x": "/",
			"example.org":           "/",
		} {
			req := httptest.NewRequest(http.MethodPost, "/lib/add", nil)
			req.Header.Set("X-Return-Url", ret)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			to, err := site.Parse(w.Header().Get("Location"))
			if err != nil || w.Code != http.StatusFound {
				t.Fatalf("%s, %q: %d, %v", name, ret, w.Code, err)
			}
			if to.Host != site.Host || to.Path != path {
				t.Errorf("%s, %q: went to %s, want %s", name, ret, to, path)
			}
		}
	}
}
