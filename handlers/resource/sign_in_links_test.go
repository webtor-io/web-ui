package resource

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/common"
)

const (
	linkHash = "89abcdef0123456789abcdef0123456789abcdef"
	linkName = "the-shared-torrent-name"
	// demoHash is DEMO_MAGNET's torrent in these routers (linksDemoMagnet).
	demoHash = "fedcba9876543210fedcba9876543210fedcba98"
	demoName = "the-demo-torrent-name"
)

// linksDemoMagnet is the configured DEMO_MAGNET: upper case, with a name and
// a tracker, as an operator may well write it.
var linksDemoMagnet = "magnet:?xt=urn:btih:" + strings.ToUpper(demoHash) + "&dn=Demo&tr=udp%3A%2F%2Ftracker.example%3A1337"

// linksRestAPI knows two public torrents, linkHash and demoHash; anything
// else is not found.
func linksRestAPI(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/resource/"+linkHash {
			_, _ = w.Write([]byte(`{"id":"` + linkHash + `","name":"` + linkName + `"}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/resource/"+demoHash {
			_, _ = w.Write([]byte(`{"id":"` + demoHash + `","name":"` + demoName + `"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// linksRouter is the resource router with the flag on or off, for an
// anonymous visitor: a database handle without a host, as above.
func linksRouter(t *testing.T, on bool) http.Handler {
	t.Helper()
	return linksRouterPG(t, on, nil, &cs.PG{})
}

func linksRouterPG(t *testing.T, on bool, user *models.User, pg *cs.PG, extra ...string) *gin.Engine {
	t.Helper()
	flags := append([]string{"--" + common.DemoMagnetFlag, linksDemoMagnet}, extra...)
	if on {
		flags = append(flags, "--"+common.ResourceLinksRequireSignIn)
	}
	r := newResourceRouterFlags(t, linksRestAPI(t), nil, user, pg, nil, nil, flags...)
	// What the session's own-add list holds for linkHash.
	r.GET("/test/added", func(c *gin.Context) { c.String(http.StatusOK, strconv.FormatBool(session.AddedResource(c, linkHash))) })
	return r
}

// addedHere says whether the session behind cookie (empty: none) lists
// linkHash as its own add.
func addedHere(t *testing.T, r http.Handler, cookie string) bool {
	t.Helper()
	return do(r, http.MethodGet, "/test/added", cookie, nil).Body.String() == "true"
}

// sessionCookie is the session cookie w set, or "" when it set none: the
// last one, as a browser keeps it when a response saved the session twice.
func sessionCookie(w *httptest.ResponseRecorder) string {
	s := ""
	for _, c := range w.Result().Cookies() {
		if c.Name == "session" {
			s = c.Name + "=" + c.Value
		}
	}
	return s
}

func postAdd(r http.Handler) *httptest.ResponseRecorder {
	return do(r, http.MethodPost, "/", "", map[string]string{"form": "resource=" + linkHash})
}

// do sends one request carrying cookie (empty: none) and the headers h.
func do(r http.Handler, method, target, cookie string, h map[string]string) *httptest.ResponseRecorder {
	var body *strings.Reader
	if form, ok := h["form"]; ok {
		body = strings.NewReader(form)
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, target, body)
	for k, v := range h {
		if k != "form" {
			req.Header.Set(k, v)
		}
	}
	if _, ok := h["form"]; ok {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func cookieOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	c := sessionCookie(w)
	if c == "" {
		t.Fatalf("no session cookie (status %d)", w.Code)
	}
	return c
}

var page = map[string]string{"Accept": "text/html", "Sec-Fetch-Mode": "navigate"}

func assertOpens(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "[name="+linkName+"]") {
		t.Fatalf("status %d, body %q (Location %q): want the resource page", w.Code, w.Body.String(), w.Header().Get("Location"))
	}
}

// With the flag on, an anonymous visitor who did not add the torrent is sent
// to sign in, and back to the same file in the same language afterwards. The
// answer names nothing: no resource name, nothing a cache or index keeps.
func TestLinksRequireSignIn_AnonymousNavigationGoesToLogin(t *testing.T) {
	r := linksRouter(t, true)
	h := map[string]string{"X-Lang": "ru"}
	for k, v := range page {
		h[k] = v
	}
	w := do(r, http.MethodGet, "/"+linkHash+"?file=%2FSeason+1%2Fe01.mkv&tool=x", "", h)
	if w.Code != http.StatusFound {
		t.Fatalf("status %d, want 302", w.Code)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Path != "/ru/login" || loc.Query().Get("from") != "resource" {
		t.Errorf("Location %q, want /ru/login?from=resource", loc)
	}
	if got, want := loc.Query().Get("return-url"), "/ru/"+linkHash+"?file=%2FSeason+1%2Fe01.mkv&tool=x"; got != want {
		t.Errorf("return-url %q, want %q", got, want)
	}
	if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control %q, want private, no-store", got)
	}
	if got := w.Header().Get("X-Robots-Tag"); got != "noindex" {
		t.Errorf("X-Robots-Tag %q, want noindex", got)
	}
	if strings.Contains(w.Body.String(), linkName) {
		t.Errorf("the redirect names the resource: %q", w.Body.String())
	}
}

// A script (lib/async.js, a JSON client) gets an empty 401, as from
// auth.HasAuth: async.js turns it into a real navigation, which then gets the
// redirect above.
func TestLinksRequireSignIn_AnonymousScriptGets401(t *testing.T) {
	r := linksRouter(t, true)
	for name, h := range map[string]map[string]string{
		"async":   {"X-Requested-With": "XMLHttpRequest", "Accept": "text/html"},
		"json":    {"Accept": "application/json"},
		"no hint": {},
	} {
		w := do(r, http.MethodGet, "/"+linkHash, "", h)
		if w.Code != http.StatusUnauthorized || w.Body.Len() != 0 {
			t.Errorf("%s: status %d, body %q; want an empty 401", name, w.Code, w.Body.String())
		}
		if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
			t.Errorf("%s: Cache-Control %q, want private, no-store", name, got)
		}
	}
}

// The visitor's own add opens the page: the form (POST /) and the magnet
// route (/magnet:?…, the extension and the OS magnet handler) both count.
func TestLinksRequireSignIn_OwnAddOpens(t *testing.T) {
	for name, add := range map[string]func(http.Handler) *httptest.ResponseRecorder{
		"POST /": func(r http.Handler) *httptest.ResponseRecorder {
			return do(r, http.MethodPost, "/", "", map[string]string{"form": "resource=magnet%3A%3Fxt%3Durn%3Abtih%3A" + strings.ToUpper(linkHash)})
		},
		"magnet route": func(r http.Handler) *httptest.ResponseRecorder {
			return do(r, http.MethodGet, "/magnet:?xt=urn:btih:"+linkHash+"&dn=x", "", page)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := linksRouter(t, true)
			w := add(r)
			if w.Code != http.StatusAccepted {
				t.Fatalf("add: status %d, want 202 (Location %q)", w.Code, w.Header().Get("Location"))
			}
			cookie := cookieOf(t, w)
			assertOpens(t, do(r, http.MethodGet, "/"+linkHash, cookie, page))
			// Another browser holding the same link is still asked to sign in.
			if w := do(r, http.MethodGet, "/"+linkHash, "", page); w.Code != http.StatusFound {
				t.Errorf("another session: status %d, want 302", w.Code)
			}
		})
	}
}

// Signed in, any link opens: no library row, no session add. A signed-in
// page reads the database, hence a real one.
func TestLinksRequireSignIn_SignedInOpensAnyLink(t *testing.T) {
	db := pgtest.Start(t)
	r := linksRouterPG(t, true, &models.User{UserID: uuid.NewV4()}, pgtest.CS(t, db))
	assertOpens(t, do(r, http.MethodGet, "/"+linkHash, "", page))
}

// The gate runs once the id is known to be a resource: junk paths and dead
// hashes stay 404s, so dead links still leave the search indexes.
func TestLinksRequireSignIn_NotAResourceIsStill404(t *testing.T) {
	r := linksRouter(t, true)
	for _, p := range []string{"/wp-login.php", "/" + hashMissing} {
		if w := do(r, http.MethodGet, p, "", page); w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404 (Location %q)", p, w.Code, w.Header().Get("Location"))
		}
	}
}

// Off (the default), a link opens for anyone, as before.
func TestLinksRequireSignIn_OffOpensForAnyone(t *testing.T) {
	assertOpens(t, do(linksRouter(t, false), http.MethodGet, "/"+linkHash, "", page))
}

// The demo torrent (DEMO_MAGNET) opens for anyone, any query: the home
// page's demo is for visitors who have no account yet. Only that torrent.
func TestLinksRequireSignIn_DemoOpensForAnyone(t *testing.T) {
	r := linksRouter(t, true)
	w := do(r, http.MethodGet, "/"+demoHash+"?file=%2FSample.mp4", "", page)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "[name="+demoName+"]") {
		t.Fatalf("demo: status %d, body %q (Location %q): want the demo page", w.Code, w.Body.String(), w.Header().Get("Location"))
	}
	if w := do(r, http.MethodGet, "/"+linkHash, "", page); w.Code != http.StatusFound {
		t.Errorf("another torrent: status %d, want 302 to sign in", w.Code)
	}
}

// The own-add list is kept only where something reads it. A signed-in visitor
// opens every link, and the list would crowd per-file track choices out of
// the session (4096 bytes, track choices evicted first); with both switches
// at their defaults nothing reads it at all.
func TestLinksRequireSignIn_AddRecordedOnlyWhenRead(t *testing.T) {
	signedIn := linksRouterPG(t, true, &models.User{UserID: uuid.NewV4()}, &cs.PG{})
	w := postAdd(signedIn)
	if w.Code != http.StatusAccepted {
		t.Fatalf("signed in: status %d, want 202", w.Code)
	}
	if addedHere(t, signedIn, sessionCookie(w)) {
		t.Error("signed in, flag on: the add was recorded")
	}
	off := linksRouterPG(t, false, nil, &cs.PG{})
	w = postAdd(off)
	if w.Code != http.StatusAccepted {
		t.Fatalf("flag off: status %d, want 202", w.Code)
	}
	if addedHere(t, off, sessionCookie(w)) {
		t.Error("anonymous, both switches at their defaults: the add was recorded")
	}
	// The control: the one case that needs the list records it.
	on := linksRouter(t, true)
	if w := postAdd(on); !addedHere(t, on, sessionCookie(w)) {
		t.Error("anonymous, flag on: the add was not recorded")
	}
}

// A link (LINKS) has no hash before its job: the own-add list gets no empty
// entry, the one the visitor would carry for nothing.
func TestLinkPostAddsNoEmptyHash(t *testing.T) {
	r := linksRouterPG(t, true, nil, &cs.PG{}, "--"+common.LinksFlag)
	r.GET("/test/added-empty", func(c *gin.Context) { c.String(http.StatusOK, strconv.FormatBool(session.AddedResource(c, ""))) })
	w := do(r, http.MethodPost, "/", "", map[string]string{"form": "resource=" + url.QueryEscape("https://example.org/t/1")})
	if w.Code != http.StatusAccepted {
		t.Fatalf("status %d, want 202", w.Code)
	}
	if do(r, http.MethodGet, "/test/added-empty", sessionCookie(w), nil).Body.String() != "false" {
		t.Error("the link went into the own-add list as an empty hash")
	}
}

// followOwn opens target, a page URL carrying an own-add token: it must
// answer 302 to want, the same URL without the token, and followOwn opens
// that with the session cookie the 302 set. It returns the page and the
// cookie.
func followOwn(t *testing.T, r http.Handler, target, want, cookie string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	w := do(r, http.MethodGet, target, cookie, page)
	if w.Code != http.StatusFound || w.Header().Get("Location") != want {
		t.Fatalf("GET %s: status %d Location %q, want 302 to %s", target, w.Code, w.Header().Get("Location"), want)
	}
	if c := sessionCookie(w); c != "" {
		cookie = c
	}
	return do(r, http.MethodGet, want, cookie, page), cookie
}

// toSignIn says w sends the visitor to the login form.
func toSignIn(w *httptest.ResponseRecorder) bool {
	return w.Code == http.StatusFound && strings.HasPrefix(w.Header().Get("Location"), "/login?")
}

// A guest's own add by link: the job that resolved it signs the redirect
// with the session's own key, and the page takes it as the session's add,
// then sends the browser to the same URL without the token, so the token
// stays out of the address bar, history and analytics. The token opens
// nothing in another browser (№ 3а; the wall is on since 2026-12-02).
func TestLinksRequireSignIn_LinkAddOpens(t *testing.T) {
	r := linksRouterPG(t, true, nil, &cs.PG{})
	r.GET("/test/ownkey", func(c *gin.Context) { c.String(http.StatusOK, session.OwnKey(c)) })
	w := do(r, http.MethodGet, "/test/ownkey", "", nil)
	cookie, key := cookieOf(t, w), w.Body.String()
	tok, err := session.SignOwnAdd("test-secret", key, linkHash, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	opened, cookie := followOwn(t, r, "/"+linkHash+"?own="+tok+"&x=1", "/"+linkHash+"?x=1", cookie)
	assertOpens(t, opened)
	assertOpens(t, do(r, http.MethodGet, "/"+linkHash, cookie, page)) // the add stays
	// Past its 10 minutes the token adds nothing, and a reload opens all the
	// same, with it in the address or without: the session holds the add.
	// What lets the page take it out of the address (lib/historySeed.js
	// dropOwnToken). In another session the stale one opens nothing.
	stale, err := session.SignOwnAdd("test-secret", key, linkHash, time.Now().Add(-session.OwnAddTTL-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	opened, _ = followOwn(t, r, "/"+linkHash+"?own="+stale, "/"+linkHash, cookie)
	assertOpens(t, opened)
	fresh := cookieOf(t, do(r, http.MethodGet, "/test/ownkey", "", nil))
	if w, _ := followOwn(t, r, "/"+linkHash+"?own="+stale, "/"+linkHash, fresh); !toSignIn(w) {
		t.Errorf("a stale token: status %d Location %q, want the sign-in redirect", w.Code, w.Header().Get("Location"))
	}
	if w, _ := followOwn(t, r, "/"+linkHash+"?own="+tok, "/"+linkHash, ""); !toSignIn(w) {
		t.Errorf("no session: status %d Location %q, want the sign-in redirect", w.Code, w.Header().Get("Location"))
	}
	other := cookieOf(t, do(r, http.MethodGet, "/test/ownkey", "", nil))
	if w, _ := followOwn(t, r, "/"+linkHash+"?own="+tok, "/"+linkHash, other); !toSignIn(w) {
		t.Errorf("another session: status %d Location %q, want the sign-in redirect", w.Code, w.Header().Get("Location"))
	}
	// The page's language stays: it is the path's prefix, gone from the
	// request's path by the time the handler reads it.
	ru := map[string]string{"X-Lang": "ru"}
	if w := do(r, http.MethodGet, "/"+linkHash+"?own="+tok, "", ru); w.Header().Get("Location") != "/ru/"+linkHash {
		t.Errorf("ru: Location %q, want /ru/%s", w.Header().Get("Location"), linkHash)
	}
	// An address that url.URL writes anew as "//host/…" is not followed: the
	// token leaves the URL on this site.
	r.UseRawPath = true // as web.New sets it
	if w := do(r, http.MethodGet, "/%2Fexample.org%2F"+linkHash+"%7C?own=x", "", nil); w.Header().Get("Location") != "/%2Fexample.org%2F"+linkHash+"%7C" {
		t.Errorf("encoded path: Location %q", w.Header().Get("Location"))
	}
	if w := do(r, http.MethodGet, "/%2Fexample.org%2F"+linkHash+"|?own=x", "", nil); w.Header().Get("Location") != "/" {
		t.Errorf("rewritten path: Location %q, want /", w.Header().Get("Location"))
	}
}

// Signed in by the time the link's page opens: the page opens anyway, and
// the token does not put the torrent into the session's own-add list.
func TestLinkAddNotKeptSignedIn(t *testing.T) {
	db := pgtest.Start(t)
	r := linksRouterPG(t, true, &models.User{UserID: uuid.NewV4()}, pgtest.CS(t, db))
	r.GET("/test/ownkey", func(c *gin.Context) { c.String(http.StatusOK, session.OwnKey(c)) })
	w := do(r, http.MethodGet, "/test/ownkey", "", nil)
	cookie, key := cookieOf(t, w), w.Body.String()
	tok, err := session.SignOwnAdd("test-secret", key, linkHash, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	opened, cookie := followOwn(t, r, "/"+linkHash+"?own="+tok, "/"+linkHash, cookie)
	assertOpens(t, opened)
	if addedHere(t, r, cookie) {
		t.Error("signed in: the token's add was recorded")
	}
}

// A link's POST gives the session its own key only where the own add is
// read: a guest behind the wall. With no wall and direct links on, nothing
// reads it, and the session carries nothing for it.
func TestLinkPostKeepsAnOwnKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		wall bool
		want string
	}{
		{"wall on", true, "true"},
		{"no wall", false, "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := linksRouterPG(t, tc.wall, nil, &cs.PG{}, "--"+common.LinksFlag)
			r.GET("/test/haskey", func(c *gin.Context) {
				c.String(http.StatusOK, strconv.FormatBool(sessions.Default(c).Get("own-key") != nil))
			})
			w := do(r, http.MethodPost, "/", "", map[string]string{"form": "resource=" + url.QueryEscape("https://example.org/t/1")})
			if w.Code != http.StatusAccepted {
				t.Fatalf("status %d, want 202", w.Code)
			}
			if got := do(r, http.MethodGet, "/test/haskey", sessionCookie(w), nil).Body.String(); got != tc.want {
				t.Errorf("own key kept: %s, want %s", got, tc.want)
			}
		})
	}
}

// USE_DIRECT_LINKS=false, unchanged by the flag but fixed in passing: an own
// add opens (the list held job ids, never hashes), and so does a signed-in
// user's library row with nothing in the session (it was never consulted).
// Anyone else still goes home.
func TestDirectLinksOff(t *testing.T) {
	db := pgtest.Start(t)
	off := "--" + common.UseDirectLinks + "=false"

	anon := linksRouterPG(t, false, nil, &cs.PG{}, off)
	if w := do(anon, http.MethodGet, "/"+linkHash, "", page); w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
		t.Errorf("anonymous, no add: status %d Location %q, want 302 to /", w.Code, w.Header().Get("Location"))
	}
	w := postAdd(anon)
	if w.Code != http.StatusAccepted {
		t.Fatalf("add: status %d, want 202", w.Code)
	}
	assertOpens(t, do(anon, http.MethodGet, "/"+linkHash, sessionCookie(w), page))

	var uid uuid.UUID
	if _, err := db.QueryOne(pg.Scan(&uid), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
		t.Fatal(err)
	}
	user := &models.User{UserID: uid}
	signedIn := linksRouterPG(t, false, user, pgtest.CS(t, db), off)
	if w := do(signedIn, http.MethodGet, "/"+linkHash, "", page); w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
		t.Errorf("signed in, no library row: status %d Location %q, want 302 to /", w.Code, w.Header().Get("Location"))
	}
	if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'n', 1, 1)`, linkHash); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, 'n')`, uid, linkHash); err != nil {
		t.Fatal(err)
	}
	assertOpens(t, do(signedIn, http.MethodGet, "/"+linkHash, "", page))
}
