package resource

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"
	"github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/web"
)

// magnetsOn is MAGNET_LINKS_REQUIRE_SIGN_IN on.
var magnetsOn = "--" + common.MagnetLinksRequireSignIn

// magnetRouter is the resource router with MAGNET_LINKS_REQUIRE_SIGN_IN on
// and RESOURCE_LINKS_REQUIRE_SIGN_IN off, behind the language middleware, as
// in production; anonymous unless user is set.
func magnetRouter(t *testing.T, user *models.User) (*gin.Engine, http.Handler) {
	t.Helper()
	r := linksRouterPG(t, false, user, &cs.PG{}, magnetsOn)
	r.UseRawPath = true
	return r, i18n.HTTPMiddleware(nil)(r)
}

func loadQueued(t *testing.T, r http.Handler) bool {
	t.Helper()
	return do(r, http.MethodGet, "/test/loads", "", nil).Body.String() == "true"
}

// assertSignInFirst checks a refused navigation: to /<lang>/login with the
// magnet card, and back to returnURL afterwards; nothing for a cache or an
// index.
func assertSignInFirst(t *testing.T, w *httptest.ResponseRecorder, loginPath string) string {
	t.Helper()
	if w.Code != http.StatusFound {
		t.Fatalf("status %d (Location %q), want 302", w.Code, w.Header().Get("Location"))
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Path != loginPath || loc.Query().Get("from") != "magnet" {
		t.Errorf("Location %q, want %s?from=magnet", loc, loginPath)
	}
	if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control %q, want private, no-store", got)
	}
	if got := w.Header().Get("X-Robots-Tag"); got != "noindex" {
		t.Errorf("X-Robots-Tag %q, want noindex", got)
	}
	ru := loc.Query().Get("return-url")
	if !auth.IsSafeReturnPath(ru) {
		t.Errorf("return-url %q is not a safe return path", ru)
	}
	return ru
}

// assertRefusalLogged checks the refusal is counted like other refusals and
// that no log line carries anything of the torrent: hash, name, tracker.
func assertRefusalLogged(t *testing.T, hook *test.Hook, surface string, status int) {
	t.Helper()
	found := false
	for _, e := range hook.AllEntries() {
		line, _ := e.String()
		if strings.Contains(line, linkHash) || strings.Contains(line, "t.example") || strings.Contains(line, "dn=") {
			t.Errorf("a log line carries the magnet: %s", line)
		}
		found = found || (e.Message == "user error shown" && e.Level == logrus.InfoLevel &&
			e.Data["err_key"] == "error.unauthorized" && e.Data["reason"] == "magnet_links_require_sign_in" &&
			e.Data["surface"] == surface && e.Data["status"] == status)
	}
	if !found {
		t.Errorf("no refusal logged with surface=%s status=%d", surface, status)
	}
}

// A magnet link someone else built sends an anonymous visitor to sign in and
// back to the same link, language kept. Nothing is loaded and nothing is
// recorded as their own add. The resource flag is off: the two are separate.
func TestMagnetLinks_AnonymousNavigationGoesToLogin(t *testing.T) {
	r, h := magnetRouter(t, nil)
	link := "/magnet:?xt=urn:btih:" + linkHash + "&dn=x&tr=udp%3A%2F%2Ft.example%3A1337"
	hook := test.NewGlobal()
	defer hook.Reset()
	w := do(h, http.MethodGet, "/ru"+link, "", page)
	assertRefusalLogged(t, hook, "magnet", http.StatusFound)
	if ru := assertSignInFirst(t, w, "/ru/login"); ru != "/ru"+link {
		t.Errorf("return-url %q, want %q", ru, "/ru"+link)
	}
	if c := sessionCookie(w); c != "" {
		t.Errorf("the refusal wrote the session (%s): an add was recorded", c)
	}
	if loadQueued(t, r) {
		t.Error("the refusal queued a load job")
	}
}

// The OS magnet: handler sends the magnet percent-encoded into the path. The
// way back is that same request: the same torrent, and a name with an
// encoded "#" stays whole instead of ending in a fragment.
func TestMagnetLinks_EncodedFormComesBackWhole(t *testing.T) {
	_, h := magnetRouter(t, nil)
	encoded := "/magnet%3A%3Fxt%3Durn%3Abtih%3A" + linkHash + "%26dn%3Da%2523b"
	for _, prefix := range []string{"", "/ru"} {
		ru := assertSignInFirst(t, do(h, http.MethodGet, prefix+encoded, "", page), prefix+"/login")
		hash, magnet, err := common.ResolveQueryHash(followMagnet(t, ru))
		if err != nil || hash != linkHash {
			t.Fatalf("%q: return-url %q leads to hash %q (%v), want %s", prefix, ru, hash, err, linkHash)
		}
		m, err := metainfo.ParseMagnetUri(magnet)
		if err != nil || m.DisplayName != "a#b" {
			t.Errorf("%q: return-url %q leads to name %q (%v), want a#b", prefix, ru, m.DisplayName, err)
		}
	}
}

// followMagnet is the magnet the router reads when the browser follows
// target: through the language middleware, routed by the raw path.
func followMagnet(t *testing.T, target string) string {
	t.Helper()
	g := gin.New()
	g.UseRawPath = true
	got := ""
	g.GET("/:resource_id", func(c *gin.Context) { got = web.MagnetPathQuery(c.Request.URL) })
	i18n.HTTPMiddleware(nil)(g).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	if got == "" {
		t.Fatalf("%q does not reach the magnet route", target)
	}
	return got
}

// A script gets an empty 401, which lib/async.js turns into the navigation
// above.
func TestMagnetLinks_AnonymousScriptGets401(t *testing.T) {
	r, h := magnetRouter(t, nil)
	hook := test.NewGlobal()
	defer hook.Reset()
	w := do(h, http.MethodGet, "/magnet:?xt=urn:btih:"+linkHash, "", map[string]string{"X-Requested-With": "XMLHttpRequest", "Accept": "text/html"})
	assertRefusalLogged(t, hook, "magnet", http.StatusUnauthorized)
	if w.Code != http.StatusUnauthorized || w.Body.Len() != 0 {
		t.Errorf("status %d, body %q; want an empty 401", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control %q, want private, no-store", got)
	}
	if loadQueued(t, r) {
		t.Error("the refusal queued a load job")
	}
}

// Who still follows a magnet link: anyone for the demo torrent, anyone
// signed in, and, with the magnet flag off, everyone, the link counting as
// their own add as before.
func TestMagnetLinks_WhoFollows(t *testing.T) {
	r, anon := magnetRouter(t, nil)
	if w := do(anon, http.MethodGet, "/magnet:?xt=urn:btih:"+demoHash+"&dn=Demo", "", page); w.Code != http.StatusAccepted {
		t.Errorf("demo: status %d (Location %q), want 202", w.Code, w.Header().Get("Location"))
	}
	// The control for the refusals' "no load job".
	if !loadQueued(t, r) {
		t.Error("demo: no load job queued")
	}
	_, signedIn := magnetRouter(t, &models.User{UserID: uuid.NewV4()})
	if w := do(signedIn, http.MethodGet, "/magnet:?xt=urn:btih:"+linkHash, "", page); w.Code != http.StatusAccepted {
		t.Errorf("signed in: status %d (Location %q), want 202", w.Code, w.Header().Get("Location"))
	}
	off := linksRouter(t, true)
	w := do(off, http.MethodGet, "/magnet:?xt=urn:btih:"+linkHash+"&dn=x", "", page)
	if w.Code != http.StatusAccepted {
		t.Fatalf("magnet flag off: status %d (Location %q), want 202", w.Code, w.Header().Get("Location"))
	}
	if !addedHere(t, off, sessionCookie(w)) {
		t.Error("magnet flag off: the link was not recorded as an add")
	}
}

// A magnet pasted into the form loads without an account and counts as the
// visitor's own add: their own magnet link then opens too, in this session
// only.
func TestMagnetLinks_FormAddOpensTheLink(t *testing.T) {
	_, h := magnetRouter(t, nil)
	w := do(h, http.MethodPost, "/", "", map[string]string{"form": "resource=magnet%3A%3Fxt%3Durn%3Abtih%3A" + linkHash})
	if w.Code != http.StatusAccepted {
		t.Fatalf("POST /: status %d (Location %q), want 202", w.Code, w.Header().Get("Location"))
	}
	cookie := cookieOf(t, w)
	if !addedHere(t, h, cookie) {
		t.Fatal("POST /: the add was not recorded")
	}
	link := "/magnet:?xt=urn:btih:" + linkHash + "&dn=x"
	if w := do(h, http.MethodGet, link, cookie, page); w.Code != http.StatusAccepted {
		t.Errorf("same session: status %d (Location %q), want 202", w.Code, w.Header().Get("Location"))
	}
	if w := do(h, http.MethodGet, link, "", page); w.Code != http.StatusFound {
		t.Errorf("another session: status %d, want 302 to sign in", w.Code)
	}
}

// A magnet without a readable infohash is not the flag's business: the same
// answer as with the flag off (post's error), not a sign-in.
func TestMagnetLinks_UnreadableMagnetAnswersAsBefore(t *testing.T) {
	const broken = "/magnet:?xt=urn:btih:not-a-hash&dn=x"
	_, on := magnetRouter(t, nil)
	off := linksRouter(t, false)
	got, want := do(on, http.MethodGet, broken, "", page), do(off, http.MethodGet, broken, "", page)
	if got.Code != want.Code || got.Header().Get("Location") != want.Header().Get("Location") {
		t.Errorf("flag on: %d %q, flag off: %d %q", got.Code, got.Header().Get("Location"), want.Code, want.Header().Get("Location"))
	}
	if strings.Contains(got.Header().Get("Location"), "/login") {
		t.Errorf("sent to sign in: %q", got.Header().Get("Location"))
	}
}
