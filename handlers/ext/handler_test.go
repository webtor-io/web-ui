package ext

import (
	"context"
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
	uuid "github.com/satori/go.uuid"
	"github.com/sirupsen/logrus/hooks/test"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
)

const (
	linkHash = "89abcdef0123456789abcdef0123456789abcdef"
	demoHash = "fedcba9876543210fedcba9876543210fedcba98"
	// linkID is a link-class resource ID (torrent-store links.Prefix).
	linkID = "a71016d624820123456789abcdef0123456789ab"
)

// extRouter serves /ext/magnet under links, for user (nil: anonymous); the
// page shows the magnet it would submit.
func extRouter(t *testing.T, links session.ResourceLinks, user *models.User) http.Handler {
	t.Helper()
	locales, err := filepath.Abs("../../locales")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"templates/layouts/main.html":       `{{ template "main" . }}`,
		"templates/views/ext/magnet.html":   `[ext][magnet={{ .Data.Magnet }}]`,
		"templates/views/ext/download.html": `[download]`,
	} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "templates/partials"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test secret"))))
	r.Use(i18n.GinMiddleware(i18n.New(os.DirFS(locales))))
	if user != nil {
		r.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), auth.UserContext{}, user))
		})
	}
	re := multitemplate.NewRenderer()
	r.HTMLRender = re
	tm := template.NewManager[*web.Context](re)
	RegisterHandler(r, tm, links)
	if err := tm.Init(); err != nil {
		t.Fatal(err)
	}
	return i18n.HTTPMiddleware(nil)(r)
}

func get(h http.Handler, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

var page = map[string]string{"Accept": "text/html", "Sec-Fetch-Mode": "navigate"}

func extURL(magnet string) string {
	return "/ext/magnet?" + url.Values{"url": {magnet}, "utm_source": {"chrome-ext"}, "utm_medium": {"magnet"}}.Encode()
}

// The extension's page is the same magnet link under another prefix: with
// MAGNET_LINKS_REQUIRE_SIGN_IN on, an anonymous visitor is sent to sign in
// and back to the page, query and all; a script gets an empty 401.
func TestExtMagnet_RequiresSignIn(t *testing.T) {
	links := session.ResourceLinks{MagnetRequireSignIn: true, DemoHash: demoHash}
	h := extRouter(t, links, nil)
	target := extURL("magnet:?xt=urn:btih:" + linkHash + "&dn=x&tr=udp%3A%2F%2Ft.example%3A1337")
	hook := test.NewGlobal()
	defer hook.Reset()
	assertLogged := func(status int) {
		t.Helper()
		logged := false
		for _, e := range hook.AllEntries() {
			logged = logged || (e.Message == "user error shown" && e.Data["reason"] == "magnet_links_require_sign_in" && e.Data["surface"] == "ext" && e.Data["status"] == status)
			if line, _ := e.String(); strings.Contains(line, linkHash) {
				t.Errorf("a log line carries the magnet: %s", line)
			}
		}
		if !logged {
			t.Errorf("no refusal logged with surface=ext status=%d", status)
		}
		hook.Reset()
	}
	w := get(h, "/ru"+target, page)
	assertLogged(http.StatusFound)
	if w.Code != http.StatusFound {
		t.Fatalf("status %d, want 302", w.Code)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Path != "/ru/login" || loc.Query().Get("from") != "magnet" {
		t.Errorf("Location %q, want /ru/login?from=magnet", loc)
	}
	if ru := loc.Query().Get("return-url"); ru != "/ru"+target || !auth.IsSafeReturnPath(ru) {
		t.Errorf("return-url %q, want %q", ru, "/ru"+target)
	}
	if w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Robots-Tag") != "noindex" {
		t.Errorf("Cache-Control %q, X-Robots-Tag %q", w.Header().Get("Cache-Control"), w.Header().Get("X-Robots-Tag"))
	}
	w = get(h, target, map[string]string{"X-Requested-With": "XMLHttpRequest"})
	assertLogged(http.StatusUnauthorized)
	if w.Code != http.StatusUnauthorized || w.Body.Len() != 0 {
		t.Errorf("script: status %d, body %q; want an empty 401", w.Code, w.Body.String())
	}
}

// Who still gets the page: the flag off, anyone signed in, the demo torrent,
// and a url without a readable infohash, which renders as before (POST /
// answers it).
func TestExtMagnet_Renders(t *testing.T) {
	on := session.ResourceLinks{MagnetRequireSignIn: true, DemoHash: demoHash}
	link := "magnet:?xt=urn:btih:" + linkHash
	for _, tc := range []struct {
		name   string
		links  session.ResourceLinks
		user   *models.User
		magnet string
	}{
		{"flag off", session.ResourceLinks{RequireSignIn: true}, nil, link},
		{"signed in", on, &models.User{UserID: uuid.NewV4()}, link},
		{"demo", on, nil, "magnet:?xt=urn:btih:" + strings.ToUpper(demoHash) + "&dn=Demo"},
		{"unreadable", on, nil, "magnet:?xt=urn:btih:not-a-hash"},
	} {
		w := get(extRouter(t, tc.links, tc.user), extURL(tc.magnet), page)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "[ext]") {
			t.Errorf("%s: status %d (Location %q), want the page", tc.name, w.Code, w.Header().Get("Location"))
		}
	}
}

// The page submits what it is given to POST / by itself, so a GET from any
// site would add a web link (LINKS) in the visitor's name: such a url goes
// home without a page. A magnet and a bare infohash, which /show?magnet=
// embeds send, render as before.
func TestExtMagnetPassesNoWebLink(t *testing.T) {
	h := extRouter(t, session.ResourceLinks{}, nil)
	// "link:<id>" is a web link too: POST / opens its new version.
	for link, key := range map[string]string{"https://example.org/t/1": "error.webpage_url", "https://example.org/t/1.torrent": "error.torrent_url", "link:" + linkID: "error.webpage_url", "LINK:" + strings.ToUpper(linkID): "error.webpage_url"} {
		w := get(h, "/ext/magnet?url="+url.QueryEscape(link), page)
		loc, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusFound || loc == nil || loc.Path != "/" || loc.Query().Get("err") != key ||
			strings.Contains(loc.String(), "example.org") || strings.Contains(w.Body.String(), "example.org") || strings.Contains(w.Body.String(), "[ext]") {
			t.Errorf("%s: status %d Location %q body %q, want 302 / with %s, without the link", link, w.Code, w.Header().Get("Location"), w.Body.String(), key)
		}
	}
	for _, m := range []string{"magnet:?xt=urn:btih:" + linkHash, linkHash} {
		w := get(h, "/ext/magnet?url="+url.QueryEscape(m), page)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "[ext][magnet="+m+"]") {
			t.Errorf("%s: status %d body %q, want the page", m, w.Code, w.Body.String())
		}
	}
}
