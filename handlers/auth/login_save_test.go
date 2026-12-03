package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	gsessions "github.com/gorilla/sessions"
	"github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
)

// failingStore is a session store whose every save fails, as a session over
// its size bound does.
type failingStore struct{}

func (s failingStore) Get(r *http.Request, name string) (*gsessions.Session, error) {
	return gsessions.GetRegistry(r).Get(s, name)
}
func (s failingStore) New(_ *http.Request, name string) (*gsessions.Session, error) {
	return gsessions.NewSession(s, name), nil
}
func (failingStore) Save(*http.Request, http.ResponseWriter, *gsessions.Session) error {
	return errors.New("the value to store is too big")
}
func (failingStore) Options(sessions.Options) {}

// A return URL /login could not keep is logged, not silently dropped, and
// the log holds nothing of it: a magnet's tracker may carry a key.
func TestLogin_FailedSaveIsLogged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(sessions.Sessions("session", failingStore{}))
	r.GET("/login", (&Handler{identityManagedExternally: true}).login)
	hook := test.NewGlobal()
	defer hook.Reset()
	const secret = "0123456789abcdef0123456789abcdef"
	ru := "/magnet:?xt=urn:btih:08ada5a7a6183aae1e09d831df6748d566095a10&tr=http%3A%2F%2Ft.example%2F" + secret
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/login?"+url.Values{"return-url": {ru}}.Encode(), nil))
	warned := false
	for _, e := range hook.AllEntries() {
		line, _ := e.String()
		if strings.Contains(line, secret) || strings.Contains(line, "08ada5a7") {
			t.Errorf("the log holds the return url: %s", line)
		}
		warned = warned || (e.Level == logrus.WarnLevel && e.Data["error"] != nil)
	}
	if !warned {
		t.Error("the failed save was not logged")
	}
}
