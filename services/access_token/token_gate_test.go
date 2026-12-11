package access_token

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	cs "github.com/webtor-io/common-services"
)

// With a PG that has no host, getToken fails with "database not initialized":
// the gate answers 401 exactly when it tries to resolve the token, and passes
// the request on untouched when the path is not a token surface.
func TestTokenGateOnRewrittenPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.UseRawPath = true
	New(&cs.PG{}).RegisterHandler(r)
	ok := func(c *gin.Context) { c.String(200, "handler:"+c.FullPath()) }
	any := []string{"GET", "HEAD", "POST", "PUT", "DELETE", "PROPFIND", "MKCOL", "MOVE", "COPY", "OPTIONS"}
	r.GET("/stremio/manifest.json", ok)
	r.GET("/stremio/configure", ok)
	r.POST("/stremio/url/generate", ok)
	r.POST("/stremio/url/regenerate", ok)
	r.GET("/stremio/catalog/:type/*id", ok)
	r.GET("/stremio/stream/:type/*id", ok)
	r.GET("/stremio/meta/:type/*id", ok)
	r.Match([]string{"GET", "HEAD"}, "/stremio/resolve/*data", ok)
	r.POST("/stremio/addon-url/add", ok)
	r.POST("/stremio/addon-url/:id/refresh-snapshot", ok)
	r.POST("/stremio/settings/update", ok)
	r.POST("/webdav/url/generate", ok)
	r.POST("/webdav/url/regenerate", ok)
	r.Match(any, "/webdav/fs/*rest", ok)

	tok := "6ba7b810-9dad-11d1-80b4-00c04fd430c8"
	for _, tt := range []struct {
		method, url string
		want        int
	}{
		{"GET", "/token/" + tok + "/stremio/manifest.json", 401},
		{"GET", "/stremio/manifest.json?token=" + tok, 401},
		{"GET", "/token/" + tok + "/stremio/catalog/movie/webtor/search=a%20b.json", 401},
		{"GET", "/token/" + tok + "/stremio/stream/series/tt1%3A1%3A2.json", 401},
		{"GET", "/token/" + tok + "/stremio/meta/series/tt1.json", 401},
		{"HEAD", "/token/" + tok + "/stremio/resolve/eyJ.x.y", 401},
		{"GET", "/token/" + tok + "/stremio/resolve/eyJ.x.y", 401},
		{"PROPFIND", "/token/" + tok + "/webdav/fs/webdav/", 401},
		{"PUT", "/token/" + tok + "/webdav/fs/webdav/a.txt", 401},
		{"GET", "/token/" + tok + "/stremio/configure", 200},
		{"POST", "/token/" + tok + "/stremio/url/regenerate", 200},
		{"POST", "/token/" + tok + "/stremio/addon-url/add", 200},
		{"POST", "/token/" + tok + "/stremio/addon-url/1/refresh-snapshot", 200},
		{"POST", "/token/" + tok + "/stremio/settings/update", 200},
		{"POST", "/token/" + tok + "/webdav/url/regenerate", 200},
		{"POST", "/webdav/url/generate?token=" + tok, 200},
		// traversal / encoding: must never reach an account route with identity
		{"POST", "/token/" + tok + "/stremio/catalog/../addon-url/add", 401},
		{"POST", "/token/" + tok + "/stremio/catalog%2F..%2Faddon-url%2Fadd", 401},
		{"POST", "/stremio/catalog%2F..%2Faddon-url%2Fadd?token=" + tok, 401},
		{"POST", "/stremio/addon-url%2Fadd?token=" + tok, 404},
		{"POST", "/stremio/catalog/../addon-url/add", 404},
		{"POST", "/stremio/catalog%2F..%2Faddon-url%2Fadd", 404},
		// Matches no route; the gate still runs (global middleware) on the 404.
		{"POST", "/s3/../stremio/addon-url/add?token=" + tok, 401},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tt.method, tt.url, nil))
		if w.Code != tt.want {
			t.Errorf("%s %s = %d, want %d", tt.method, tt.url, w.Code, tt.want)
		}
	}
}
