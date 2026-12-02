package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/webtor-io/web-ui/services/i18n"
)

// The library and resource pages send a visitor to sign in and back: the
// return path keeps the language prefix and the whole query, and from names
// the card.
func TestRedirectToSignIn(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(i18n.GinMiddleware(i18n.New(os.DirFS("../../locales"))))
	r.GET("/*path", func(c *gin.Context) { RedirectToSignIn(c, "library") })
	for _, tc := range []struct{ lang, uri, want string }{
		{"", "/lib/movies?sort=2&genre=drama", "/login?from=library&return-url=%2Flib%2Fmovies%3Fsort%3D2%26genre%3Ddrama"},
		{"ru", "/lib", "/ru/login?from=library&return-url=%2Fru%2Flib"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.uri, nil)
		if tc.lang != "" {
			req.Header.Set(i18n.LangHeader, tc.lang)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusFound || w.Header().Get("Location") != tc.want {
			t.Errorf("%s %s: %d %q, want 302 %q", tc.lang, tc.uri, w.Code, w.Header().Get("Location"), tc.want)
		}
	}
}

func TestRedirectNonCanonical(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RedirectNonCanonical("https://stage-x7q.webtor.cc", "https://webtor.io"))
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "home") })
	r.GET("/foo", func(c *gin.Context) { c.String(http.StatusOK, "foo") })

	cases := []struct {
		host         string
		uri          string
		wantStatus   int
		wantLocation string
	}{
		{"stage-x7q.webtor.cc", "/", http.StatusOK, ""},
		{"STAGE-X7Q.webtor.cc", "/foo", http.StatusOK, ""},
		{"stage-x7q.webtor.cc:443", "/foo", http.StatusOK, ""},
		{"webtor.cc", "/", http.StatusFound, "https://webtor.io/"},
		{"webtor.cc", "/foo?bar=1&baz=2", http.StatusFound, "https://webtor.io/foo?bar=1&baz=2"},
		{"anything.webtor.cc", "/foo", http.StatusFound, "https://webtor.io/foo"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.uri, nil)
		req.Host = tc.host
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.wantStatus {
			t.Errorf("host %q uri %q: status = %d, want %d", tc.host, tc.uri, w.Code, tc.wantStatus)
		}
		if got := w.Header().Get("Location"); got != tc.wantLocation {
			t.Errorf("host %q uri %q: Location = %q, want %q", tc.host, tc.uri, got, tc.wantLocation)
		}
	}
}

func TestRedirectNonCanonicalDisabled(t *testing.T) {
	if RedirectNonCanonical("https://webtor.io", "") != nil {
		t.Error("expected nil middleware when redirect domain is empty")
	}
}
