package resource

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	uuid "github.com/satori/go.uuid"
	cs "github.com/webtor-io/common-services"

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

func linksRouterPG(t *testing.T, on bool, user *models.User, pg *cs.PG) http.Handler {
	t.Helper()
	flags := []string{"--" + common.DemoMagnetFlag, linksDemoMagnet}
	if on {
		flags = append(flags, "--"+common.ResourceLinksRequireSignIn)
	}
	return newResourceRouterFlags(t, linksRestAPI(t), nil, user, pg, nil, nil, flags...)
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
	for _, c := range w.Result().Cookies() {
		if c.Name == "session" {
			return c.Name + "=" + c.Value
		}
	}
	t.Fatalf("no session cookie (status %d)", w.Code)
	return ""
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
	w := do(r, http.MethodGet, "/"+demoHash+"?file=%2FSintel.mp4", "", page)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "[name="+demoName+"]") {
		t.Fatalf("demo: status %d, body %q (Location %q): want the demo page", w.Code, w.Body.String(), w.Header().Get("Location"))
	}
	if w := do(r, http.MethodGet, "/"+linkHash, "", page); w.Code != http.StatusFound {
		t.Errorf("another torrent: status %d, want 302 to sign in", w.Code)
	}
}
