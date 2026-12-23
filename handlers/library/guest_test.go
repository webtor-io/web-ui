package library

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/redis/go-redis/v9"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/guestlib"
)

const (
	guestLinkID = "a71016d624820123456789abcdef0123456789ab"
	otherLinkID = "a71016d62482fedcba9876543210fedcba987654"
	// guestTorrentID is a torrent: its row is made of the .torrent's info.
	guestTorrentID = "0123456789abcdef0123456789abcdef01234567"
)

func guestTorrent(t *testing.T) []byte {
	info, err := bencode.Marshal(metainfo.Info{Name: "Sample", PieceLength: 1 << 18, Length: 1 << 18, Pieces: make([]byte, 20)})
	if err != nil {
		t.Error(err)
	}
	b, err := bencode.Marshal(metainfo.MetaInfo{InfoBytes: info})
	if err != nil {
		t.Error(err)
	}
	return b
}

// guestEnv is the library routes as a visitor without an account in session
// sid: rest-api answers the two ids with a link and counts its calls, the
// database is real.
type guestEnv struct {
	h     *Handler
	r     *gin.Engine
	db    *pg.DB
	calls int
}

func newGuestEnv(t *testing.T, links session.ResourceLinks, sid string) *guestEnv {
	t.Helper()
	e := &guestEnv{db: pgtest.Start(t)}
	restAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.calls++
		id := strings.TrimPrefix(r.URL.Path, "/resource/")
		if id == guestTorrentID+".torrent" {
			_, _ = w.Write(guestTorrent(t))
			return
		}
		if id != guestLinkID && id != otherLinkID && id != guestTorrentID {
			t.Errorf("unexpected %v %v", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + id + `","name":"b.mp4","size":734003200,"files_count":1}`))
	}))
	t.Cleanup(restAPI.Close)
	u, _ := url.Parse(restAPI.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--webtor-secret=test", "--rapidapi-host="}); err != nil {
		t.Fatal(err)
	}
	e.h = &Handler{api: api.New(cli.NewContext(cli.NewApp(), fs, nil), restAPI.Client()), pg: pgtest.CS(t, e.db), links: links}

	gin.SetMode(gin.TestMode)
	e.r = gin.New()
	e.r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test secret"))), func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), session.Session{}, &session.Session{ID: sid})
		ctx = context.WithValue(ctx, api.ClaimsContext{}, &api.Claims{Uid: "76543210fedcba9876543210fedcba9876543210"})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	e.r.GET("/lib/", e.h.index)
	e.r.POST("/lib/add", e.h.add)
	e.r.POST("/lib/remove", e.h.remove)
	return e
}

// post sends the form of the resource page's button, as a script unless
// navigation.
func (e *guestEnv) post(path, id string, navigation ...bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(url.Values{"resource_id": {id}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Return-Url", "/"+id)
	if len(navigation) > 0 && navigation[0] {
		req.Header.Set("Sec-Fetch-Mode", "navigate")
	} else {
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
	}
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

func (e *guestEnv) rows(t *testing.T, table string) (n int) {
	t.Helper()
	if _, err := e.db.QueryOne(pg.Scan(&n), "SELECT count(*) FROM "+table); err != nil {
		t.Fatal(err)
	}
	return n
}

func succeeded(t *testing.T, w *httptest.ResponseRecorder, id, message string) {
	t.Helper()
	loc := w.Header().Get("Location")
	if w.Code != http.StatusFound || !strings.HasPrefix(loc, "/"+id+"?") ||
		!strings.Contains(loc, "status=success") || !strings.Contains(loc, message) {
		t.Errorf("%d to %q, want 302 to /%v with %v", w.Code, loc, id, message)
	}
}

func has(t *testing.T, g *guestlib.Store, sid, id string) bool {
	t.Helper()
	ok, err := g.Has(context.Background(), sid, id)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func guestStore(t *testing.T) (*miniredis.Miniredis, redis.UniversalClient, *guestlib.Store) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return mr, rdb, guestlib.NewForTest(rdb, true)
}

func TestGuestAddAndRemove(t *testing.T) {
	_, _, g := guestStore(t)
	e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid")

	w := e.post("/lib/add", guestLinkID)
	succeeded(t, w, guestLinkID, "toast.addedToLibrary")
	if !strings.Contains(w.Header().Get("Set-Cookie"), "session=") {
		t.Error("the session was not kept alive")
	}
	if !has(t, g, "sid", guestLinkID) {
		t.Error("not saved")
	}
	var name string
	if _, err := e.db.QueryOne(pg.Scan(&name), `SELECT name FROM torrent_resource WHERE resource_id = ?`, guestLinkID); err != nil || name != "b.mp4" {
		t.Errorf("resource row %q, %v", name, err)
	}
	if n := e.rows(t, "library"); n != 0 {
		t.Errorf("%d library rows, want none", n)
	}

	succeeded(t, e.post("/lib/remove", guestLinkID), guestLinkID, "toast.removedFromLibrary")
	if has(t, g, "sid", guestLinkID) {
		t.Error("still saved")
	}
}

// An id comes from the client: what is not one reaches neither rest-api nor
// the database.
func TestGuestAddRefusesWhatIsNotAnID(t *testing.T) {
	_, _, g := guestStore(t)
	e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid")
	for _, id := range []string{"", "abc", strings.ToUpper(guestLinkID), guestLinkID + "a", guestLinkID + "/list"} {
		if w := e.post("/lib/add", id); w.Code != http.StatusBadRequest {
			t.Errorf("%q: status %d, want 400", id, w.Code)
		}
	}
	if n := e.rows(t, "torrent_resource"); n != 0 || e.calls != 0 {
		t.Errorf("%d resource rows, %d rest-api calls, want none", n, e.calls)
	}
}

// Saving is no way around RESOURCE_LINKS_REQUIRE_SIGN_IN: exempt lets a guest
// open what they saved, so a save of what they may not open is refused before
// anything is written.
func TestGuestAddRespectsMayOpen(t *testing.T) {
	_, _, g := guestStore(t)
	e := newGuestEnv(t, session.ResourceLinks{RequireSignIn: true, Guest: g}, "sid")

	w := e.post("/lib/add", guestLinkID)
	if w.Code != http.StatusForbidden {
		t.Errorf("status %d, want 403", w.Code)
	}
	if has(t, g, "sid", guestLinkID) {
		t.Error("saved")
	}
	if n := e.rows(t, "torrent_resource"); n != 0 || e.calls != 0 {
		t.Errorf("%d resource rows, %d rest-api calls, want none", n, e.calls)
	}
	// The session is saved before the slow checks: saved after them it would
	// overwrite what other requests saved in the meantime.
	if !strings.Contains(w.Header().Get("Set-Cookie"), "session=") {
		t.Error("the session was not kept alive ahead of the access check")
	}
}

func TestGuestRoutesWithTheGateClosed(t *testing.T) {
	mr, rdb, g := guestStore(t)
	for _, tc := range []struct {
		name  string
		store *guestlib.Store
		sid   string
	}{
		{"no store", nil, "sid"},
		{"no session id", g, ""},
	} {
		e := newGuestEnv(t, session.ResourceLinks{Guest: tc.store}, tc.sid)
		for _, navigation := range []bool{false, true} {
			if w := e.post("/lib/add", guestLinkID, navigation); w.Code != http.StatusForbidden {
				t.Errorf("%s, add, navigation %v: status %d, want 403", tc.name, navigation, w.Code)
			}
		}
		if w := e.post("/lib/remove", guestLinkID); w.Code != http.StatusForbidden {
			t.Errorf("%s, remove: status %d, want 403", tc.name, w.Code)
		}
		if n := e.rows(t, "torrent_resource"); n != 0 || e.calls != 0 || len(mr.Keys()) != 0 {
			t.Errorf("%s: %d resource rows, %d rest-api calls, keys %v, want none", tc.name, n, e.calls, mr.Keys())
		}
		w := httptest.NewRecorder()
		e.r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/lib/", nil))
		if loc := w.Header().Get("Location"); w.Code != http.StatusFound || !strings.HasPrefix(loc, "/login?from=library") {
			t.Errorf("%s, list: %d to %q, want the sign-in", tc.name, w.Code, loc)
		}
	}

	// Writes off, the flag rolled back: what was saved earlier can still be
	// removed, by the "In library" button its guest still sees.
	if _, err := g.Add(context.Background(), "sid", guestLinkID); err != nil {
		t.Fatal(err)
	}
	e := newGuestEnv(t, session.ResourceLinks{Guest: guestlib.NewForTest(rdb, false)}, "sid")
	if w := e.post("/lib/add", otherLinkID); w.Code != http.StatusForbidden {
		t.Errorf("writes off, add: status %d, want 403", w.Code)
	}
	if n := e.rows(t, "torrent_resource"); n != 0 || e.calls != 0 {
		t.Errorf("writes off: %d resource rows, %d rest-api calls, want none", n, e.calls)
	}
	succeeded(t, e.post("/lib/remove", guestLinkID), guestLinkID, "toast.removedFromLibrary")
	if has(t, g, "sid", guestLinkID) {
		t.Error("writes off: still saved")
	}
}

func TestGuestAddATorrent(t *testing.T) {
	_, _, g := guestStore(t)
	e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid")

	succeeded(t, e.post("/lib/add", guestTorrentID), guestTorrentID, "toast.addedToLibrary")
	var name string
	if _, err := e.db.QueryOne(pg.Scan(&name), `SELECT name FROM torrent_resource WHERE resource_id = ?`, guestTorrentID); err != nil || name != "Sample" {
		t.Errorf("resource row %q, %v", name, err)
	}
	if n, l := e.rows(t, "torrent_resource"), e.rows(t, "library"); n != 1 || l != 0 {
		t.Errorf("%d resource rows, %d library rows, want 1 and none", n, l)
	}
	if !has(t, g, "sid", guestTorrentID) {
		t.Error("not saved")
	}
}

// A failed save answers a redirect with the error: the button posts async, and
// an empty answer would be swapped in where it was.
func TestGuestAddFailureKeepsTheButton(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(*guestEnv, *miniredis.Miniredis)
	}{
		{"the resource row", func(e *guestEnv, _ *miniredis.Miniredis) { e.h.pg = &cs.PG{} }},
		{"the guest library", func(_ *guestEnv, mr *miniredis.Miniredis) { mr.Close() }},
	} {
		mr, _, g := guestStore(t)
		e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid")
		tc.fail(e, mr)
		w := e.post("/lib/add", guestLinkID)
		if loc := w.Header().Get("Location"); w.Code != http.StatusFound ||
			!strings.HasPrefix(loc, "/"+guestLinkID+"?") || !strings.Contains(loc, "status=error") {
			t.Errorf("%s: %d to %q, want 302 to the page with the error", tc.name, w.Code, loc)
		}
	}
}
