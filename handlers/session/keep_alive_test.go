package session

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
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
