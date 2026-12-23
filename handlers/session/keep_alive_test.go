package session

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/common"
)

// The session outlives the guest library it names: one save a UTC day, so its key and cookie run
// 30 days from the last guest visit, not from the last new torrent (AddResource saves only a new id).
func TestKeepAliveSavesOnceADay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("secret"))))
	r.GET("/", KeepAlive)
	r.GET("/old", func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set(keepAliveKey, "2000-01-01")
		if err := s.Save(); err != nil {
			t.Error(err)
		}
	})
	// get sends in (nil: no cookie) and returns the session cookie of the answer, nil without one.
	get := func(path string, in *http.Cookie) *http.Cookie {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if in != nil {
			req.AddCookie(in)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		for _, ck := range w.Result().Cookies() {
			if ck.Name == "session" {
				return ck
			}
		}
		return nil
	}

	first := get("/", nil)
	if first == nil {
		t.Fatal("the first call did not save the session")
	}
	if get("/", first) != nil {
		t.Error("the session was saved again the same day")
	}
	if get("/", get("/old", nil)) == nil {
		t.Error("the session was not saved on a new day")
	}
}

// A session nobody comes back with is short; the page's request for KeepPath,
// or any save of data, gives it its full life.
func TestNewSessionIsShortUntilKept(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := cli.NewApp()
	app.Flags = RegisterFlags([]cli.Flag{cli.StringFlag{Name: common.SessionSecretFlag}, cli.StringFlag{Name: common.DomainFlag}})
	r := gin.New()
	app.Action = func(c *cli.Context) error { return RegisterHandler(c, r, nil) }
	if err := app.Run([]string{"x", "--" + common.SessionSecretFlag, "0123456789abcdef0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	keep := false
	r.GET("/", func(c *gin.Context) { keep = GetFromContext(c).Keep })
	r.POST("/", func(c *gin.Context) {})
	r.GET("/save", func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set("k", "v")
		if err := s.Save(); err != nil {
			t.Error(err)
		}
	})
	// do returns the session cookie the browser holds after the answer: the last one set.
	do := func(method, path string, in *http.Cookie) (*http.Cookie, int) {
		req := httptest.NewRequest(method, path, nil)
		if in != nil {
			req.AddCookie(in)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var out *http.Cookie
		for _, ck := range w.Result().Cookies() {
			if ck.Name == "session" {
				out = ck
			}
		}
		return out, w.Code
	}

	first, _ := do(http.MethodGet, "/", nil)
	if first == nil || first.MaxAge != firstMaxAge || !keep {
		t.Fatalf("a new session: cookie %v, keep %v", first, keep)
	}
	if ck, _ := do(http.MethodPost, "/", nil); ck == nil || ck.MaxAge != firstMaxAge {
		t.Errorf("a new session from a CSRF 400: %v", ck)
	}
	if ck, _ := do(http.MethodGet, "/", first); ck != nil || !keep {
		t.Errorf("a second page: cookie %v, keep %v; want no save and keep still asked", ck, keep)
	}
	kept, code := do(http.MethodGet, KeepPath, first)
	if code != http.StatusNoContent || kept == nil || kept.MaxAge != maxAge {
		t.Fatalf("%s: %d, cookie %v", KeepPath, code, kept)
	}
	if ck, _ := do(http.MethodGet, "/", kept); ck != nil || keep {
		t.Errorf("a page of a kept session: cookie %v, keep %v", ck, keep)
	}
	if ck, _ := do(http.MethodGet, KeepPath, nil); ck == nil || ck.MaxAge != firstMaxAge {
		t.Errorf("%s from a browser without cookies: %v", KeepPath, ck)
	}
	for _, page := range []string{"layouts/main.html", "views/embed/get.html", "views/embed/post.html"} {
		b, err := os.ReadFile("../../templates/" + page)
		if err != nil || !strings.Contains(string(b), "{{- if .KeepSession }}\n            fetch(\""+KeepPath+"\", {keepalive: true})") {
			t.Errorf("%s does not ask for %s (%v)", page, KeepPath, err)
		}
	}
	for name, in := range map[string]*http.Cookie{"the first request": nil, "a later one": first} {
		if ck, _ := do(http.MethodGet, "/save", in); ck == nil || ck.MaxAge != maxAge {
			t.Errorf("data saved by %s: %v", name, ck)
		}
	}
}
