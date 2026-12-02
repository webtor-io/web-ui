package action

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-contrib/multitemplate"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	sess "github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
)

const (
	linkHash = "89abcdef0123456789abcdef0123456789abcdef"
	demoHash = "fedcba9876543210fedcba9876543210fedcba98"
)

var jobStarts = []string{"/download-file", "/download-dir", "/preview-image", "/stream-audio", "/stream-video", "/file-info"}

// linksRouter mounts the action routes with RESOURCE_LINKS_REQUIRE_SIGN_IN
// on or off, a Turnstile that refuses everything and no job queue: a start
// that passes both checks would panic. GET /add records linkHash as this
// session's own add, the way POST / does.
func linksRouter(t *testing.T, on bool) (http.Handler, *fakeVerifier) {
	t.Helper()
	dir := t.TempDir()
	post := filepath.Join(dir, "templates/views/action/post.html")
	for _, d := range []string{filepath.Dir(post), filepath.Join(dir, "templates/partials")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(post, []byte(`[refused:{{ .ErrKey }}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test secret"))))
	r.GET("/add", func(c *gin.Context) { sess.AddResource(c, linkHash) })
	re := multitemplate.NewRenderer()
	r.HTMLRender = re
	tm := template.NewManager[*web.Context](re)
	fv := &fakeVerifier{err: errors.New("missing-input-response")}
	RegisterHandler(r, tm, nil, nil, fv, nil, sess.ResourceLinks{RequireSignIn: on, DemoHash: demoHash})
	if err := tm.Init(); err != nil {
		t.Fatal(err)
	}
	return r, fv
}

func send(r http.Handler, method, path, contentType, body, cookie string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func addedCookie(t *testing.T, r http.Handler) string {
	t.Helper()
	w := send(r, http.MethodGet, "/add", "", "", "")
	for _, c := range w.Result().Cookies() {
		if c.Name == "session" {
			return c.Name + "=" + c.Value
		}
	}
	t.Fatal("no session cookie")
	return ""
}

var startForm = url.Values{"resource-id": {linkHash}, "item-id": {"i"}}.Encode()

// With the flag on, an anonymous start on a resource this session did not
// add is refused before Turnstile and before any job: 401, the action card's
// "log in" line.
func TestLinksRequireSignIn_AnonymousJobStartIs401(t *testing.T) {
	r, fv := linksRouter(t, true)
	for _, p := range jobStarts {
		w := send(r, http.MethodPost, p, "application/x-www-form-urlencoded", startForm, "")
		if w.Code != http.StatusUnauthorized || w.Body.String() != "[refused:error.unauthorized]" {
			t.Errorf("%s: status %d, body %q; want 401 [refused:error.unauthorized]", p, w.Code, w.Body.String())
		}
	}
	if fv.calls != 0 {
		t.Errorf("Turnstile asked %d times: the refusal must come first", fv.calls)
	}
}

// The session's own add passes this check and meets the next one (Turnstile
// here); so does any start with the flag off.
func TestLinksRequireSignIn_JobStartPassesOnOwnAddOrFlagOff(t *testing.T) {
	on, _ := linksRouter(t, true)
	cookie := addedCookie(t, on)
	off, _ := linksRouter(t, false)
	for name, c := range map[string]struct {
		r      http.Handler
		cookie string
	}{"own add": {on, cookie}, "flag off": {off, ""}} {
		for _, p := range jobStarts {
			w := send(c.r, http.MethodPost, p, "application/x-www-form-urlencoded", startForm, c.cookie)
			if w.Code != http.StatusBadRequest || w.Body.String() != "[refused:error.turnstile_failed]" {
				t.Errorf("%s %s: status %d, body %q; want the Turnstile refusal", name, p, w.Code, w.Body.String())
			}
		}
	}
}

// The player's track choices for a resource follow the same rule.
func TestLinksRequireSignIn_TrackChoice(t *testing.T) {
	body := `{"resourceID":"` + linkHash + `","itemID":"i","id":"x"}`
	on, _ := linksRouter(t, true)
	cookie := addedCookie(t, on)
	off, _ := linksRouter(t, false)
	for _, p := range []string{"/stream-video/subtitle", "/stream-video/audio"} {
		if w := send(on, http.MethodPut, p, "application/json", body, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("%s anonymous: status %d, want 401", p, w.Code)
		}
		if w := send(on, http.MethodPut, p, "application/json", body, cookie); w.Code != http.StatusOK {
			t.Errorf("%s own add: status %d, want 200", p, w.Code)
		}
		if w := send(off, http.MethodPut, p, "application/json", body, ""); w.Code != http.StatusOK {
			t.Errorf("%s flag off: status %d, want 200", p, w.Code)
		}
	}
}

// The demo torrent (DEMO_MAGNET) plays for anyone: its starts and track
// choices pass this check without a session add.
func TestLinksRequireSignIn_DemoActionsOpenForAnyone(t *testing.T) {
	r, _ := linksRouter(t, true)
	form := url.Values{"resource-id": {demoHash}, "item-id": {"i"}}.Encode()
	for _, p := range jobStarts {
		w := send(r, http.MethodPost, p, "application/x-www-form-urlencoded", form, "")
		if w.Code != http.StatusBadRequest || w.Body.String() != "[refused:error.turnstile_failed]" {
			t.Errorf("%s: status %d, body %q; want the Turnstile refusal", p, w.Code, w.Body.String())
		}
	}
	body := `{"resourceID":"` + strings.ToUpper(demoHash) + `","itemID":"i","id":"x"}`
	if w := send(r, http.MethodPut, "/stream-video/subtitle", "application/json", body, ""); w.Code != http.StatusOK {
		t.Errorf("track choice: status %d, want 200", w.Code)
	}
}
