package library

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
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
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/web"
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

// arm is the next-steps arm of the request; "" leaves none in the context.
func newGuestEnv(t *testing.T, links session.ResourceLinks, sid, arm string) *guestEnv {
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
		c.Request = c.Request.WithContext(withArm(ctx, arm))
		c.Next()
	})
	e.r.GET("/lib/", e.h.index)
	e.r.GET("/lib/:type", e.h.index)
	e.r.POST("/lib/add", e.h.add)
	e.r.POST("/lib/remove", e.h.remove)
	return e
}

func withArm(ctx context.Context, arm string) context.Context {
	if arm == "" {
		return ctx
	}
	return nextstep.WithAssignment(ctx, nextstep.Assignment{Bucket: 3, Arm: arm})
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

// get asks for path with the session cookie in (nil: none) and returns the
// answer with the session cookie it leaves, nil when it saved no session. An
// answer may save the session twice: the last cookie is the one a browser keeps.
func (e *guestEnv) get(path string, in *http.Cookie) (w *httptest.ResponseRecorder, saved *http.Cookie) {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if in != nil {
		req.AddCookie(in)
	}
	w = httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	for _, ck := range w.Result().Cookies() {
		if ck.Name == "session" {
			saved = ck
		}
	}
	return w, saved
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
	e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid", "")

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
	e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid", "")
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
	e := newGuestEnv(t, session.ResourceLinks{RequireSignIn: true, Guest: g}, "sid", "")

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
		e := newGuestEnv(t, session.ResourceLinks{Guest: tc.store}, tc.sid, "")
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
	e := newGuestEnv(t, session.ResourceLinks{Guest: guestlib.NewForTest(rdb, false)}, "sid", "")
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
	e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid", "")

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
		e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid", "")
		tc.fail(e, mr)
		w := e.post("/lib/add", guestLinkID)
		if loc := w.Header().Get("Location"); w.Code != http.StatusFound ||
			!strings.HasPrefix(loc, "/"+guestLinkID+"?") || !strings.Contains(loc, "status=error") {
			t.Errorf("%s: %d to %q, want 302 to the page with the error", tc.name, w.Code, loc)
		}
	}
}

// newGuestPage is newGuestEnv with guestTorrentID saved in session "sid" and
// the page's view a stub of what the guest's page hands it.
func newGuestPage(t *testing.T) (*miniredis.Miniredis, redis.UniversalClient, *guestEnv) {
	t.Helper()
	mr, rdb, g := guestStore(t)
	if _, err := g.Add(context.Background(), "sid", guestTorrentID); err != nil {
		t.Fatal(err)
	}
	e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid", "")
	if _, err := e.db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'n', 1, 1)`, guestTorrentID); err != nil {
		t.Fatal(err)
	}
	stubView(t, e.r, e.h, "index", `[n={{ len .Data.Items }}][banner={{ .Data.Guest.Banner }}][compact={{ .Data.Guest.Compact }}]`)
	return mr, rdb, e
}

func TestGuestLibraryPageHeadersAndCompact(t *testing.T) {
	page := func(t *testing.T, w *httptest.ResponseRecorder, body string) {
		t.Helper()
		if w.Code != http.StatusOK || w.Body.String() != body {
			t.Errorf("%d %s, want 200 %s", w.Code, w.Body.String(), body)
		}
		if cc, robots := w.Header().Get("Cache-Control"), w.Header().Get("X-Robots-Tag"); cc != "private, no-store" || robots != "noindex" {
			t.Errorf("Cache-Control %q, X-Robots-Tag %q", cc, robots)
		}
	}
	const full, compact, hidden = "[n=1][banner=true][compact=false]", "[n=1][banner=true][compact=true]", "[n=1][banner=false][compact=false]"

	t.Run("full twice, then one line", func(t *testing.T) {
		mr, _, e := newGuestPage(t)
		var ck *http.Cookie
		for i, want := range []string{full, full, compact} {
			// Between two visits, tabs and sorting use up no show.
			if ck != nil && want == full {
				if w, saved := e.get("/lib/torrents?sort=1", ck); w.Body.String() != full || saved != nil {
					t.Errorf("a tab: %s, session saved %v", w.Body.String(), saved != nil)
				}
			}
			w, saved := e.get("/lib/", ck)
			page(t, w, want)
			if (saved != nil) != (i < 2) {
				t.Errorf("request %d: session saved %v", i+1, saved != nil)
			}
			if saved != nil {
				ck = saved
			}
		}
		// The tabs are the account's: this torrent is no movie.
		w, _ := e.get("/lib/movies", ck)
		page(t, w, "[n=0][banner=true][compact=true]")
		w, _ = e.get("/lib/torrents?sort=1", ck)
		page(t, w, compact)
		// A visit extends the library's life.
		mr.FastForward(29 * 24 * time.Hour)
		w, _ = e.get("/lib/", ck)
		page(t, w, compact)
		if ttl := mr.TTL("guestlib:lib:sid"); ttl != guestlib.TTL {
			t.Errorf("TTL %v", ttl)
		}
	})

	// The library is found by the session's id: a visit keeps the session too,
	// also when the banner has nothing left to count.
	t.Run("the session is kept alive", func(t *testing.T) {
		_, _, e := newGuestPage(t)
		e.r.GET("/seed", func(c *gin.Context) {
			s := sessions.Default(c)
			s.Set(guestShownKey, 2)
			if err := s.Save(); err != nil {
				t.Error(err)
			}
		})
		_, ck := e.get("/seed", nil)
		w, kept := e.get("/lib/", ck)
		page(t, w, compact)
		if kept == nil {
			t.Fatal("the session was not saved")
		}
		if _, again := e.get("/lib/", kept); again != nil {
			t.Error("the session was saved again the same day")
		}
	})

	// Nothing to list: the sign-in as before, and no session written for it.
	t.Run("empty", func(t *testing.T) {
		_, _, e := newGuestPage(t)
		signIn := func(name string) {
			t.Helper()
			w, saved := e.get("/lib/", nil)
			if loc := w.Header().Get("Location"); w.Code != http.StatusFound || loc != "/login?from=library&return-url=%2Flib%2F" {
				t.Errorf("%s: %d to %q, want the sign-in", name, w.Code, loc)
			}
			if saved != nil {
				t.Errorf("%s: a session was written", name)
			}
		}
		if _, err := e.db.Exec(`DELETE FROM torrent_resource`); err != nil {
			t.Fatal(err)
		}
		signIn("no resource row")
		if err := e.h.links.Guest.Remove(context.Background(), "sid", guestTorrentID); err != nil {
			t.Fatal(err)
		}
		signIn("nothing saved")
	})

	// My files and Collections need an account: the sign-in, and back there.
	t.Run("the account's tabs", func(t *testing.T) {
		_, _, e := newGuestPage(t)
		for _, tab := range []string{"uploads", "collections"} {
			w, _ := e.get("/lib/"+tab, nil)
			if loc := w.Header().Get("Location"); w.Code != http.StatusFound || loc != "/login?from=library&return-url=%2Flib%2F"+tab {
				t.Errorf("%s: %d to %q, want the sign-in", tab, w.Code, loc)
			}
		}
	})

	// The tabs, the counts and the genres are read from the guest's rows.
	t.Run("movies and series", func(t *testing.T) {
		_, _, e := newGuestPage(t)
		stubView(t, e.r, e.h, "index", `{{ len .Data.Items }} of {{ .Data.Counts.All }}/{{ .Data.Counts.Movies }}/{{ .Data.Counts.Series }}{{ range .Data.Genres }}{{ with .Slug }} {{ . }}{{ end }}{{ end }}{{ if .Data.RateForm }} rate{{ end }}`)
		for _, q := range []string{
			`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes, torrent_size_bytes) VALUES ('` + guestLinkID + `', 'n', 1, 1, 0)`,
			`INSERT INTO media_info (resource_id, status) SELECT resource_id, 1 FROM torrent_resource`,
			`INSERT INTO movie_metadata (video_id, title, genres) VALUES ('tt1', 'F', '{drama}')`,
			`INSERT INTO series_metadata (video_id, title, genres) VALUES ('tt2', 'S', '{comedy}')`,
			`INSERT INTO movie (resource_id, title, movie_metadata_id) SELECT '` + guestTorrentID + `', 'F', movie_metadata_id FROM movie_metadata`,
			`INSERT INTO series (resource_id, title, series_metadata_id) SELECT '` + guestLinkID + `', 'S', series_metadata_id FROM series_metadata`,
		} {
			if _, err := e.db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.h.links.Guest.Add(context.Background(), "sid", guestLinkID); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]string{
			"/lib/":       "2 of 2/1/1",
			"/lib/movies": "1 of 2/1/1 drama",
			"/lib/series": "1 of 2/1/1 comedy",
			// Rating is an account's.
			"/lib/movies?rate-form=true&rate-video-id=tt1&rate-type=movie": "1 of 2/1/1 drama",
		} {
			if w, _ := e.get(path, nil); w.Body.String() != want {
				t.Errorf("%s: %d %q, want %q", path, w.Code, w.Body.String(), want)
			}
		}
	})

	// The last torrent removed on the page itself: the page comes back empty,
	// without the banner, not as a sign-in form in its place.
	t.Run("emptied by a removal", func(t *testing.T) {
		_, _, e := newGuestPage(t)
		remove := e.post("/lib/remove", guestTorrentID).Header().Get("Location")
		succeededURL, _ := url.Parse(remove)
		w, saved := e.get("/lib/?"+succeededURL.RawQuery, nil)
		page(t, w, "[n=0][banner=false][compact=false]")
		if saved != nil {
			t.Error("a session was written")
		}
		// Again, with nothing saved: no success, so the page is the sign-in.
		if loc := e.post("/lib/remove", guestTorrentID).Header().Get("Location"); loc != "/"+guestTorrentID {
			t.Errorf("a removal from nothing: to %q", loc)
		}
	})

	// What was saved still opens with writes off; the hidden banner does not
	// use up its two full shows.
	t.Run("writes off", func(t *testing.T) {
		_, rdb, e := newGuestPage(t)
		on := e.h.links.Guest
		e.h.links.Guest = guestlib.NewForTest(rdb, false)
		var ck *http.Cookie
		for range 3 {
			w, saved := e.get("/lib/", ck)
			page(t, w, hidden)
			if saved != nil {
				ck = saved
			}
		}
		e.h.links.Guest = on
		w, _ := e.get("/lib/", ck)
		page(t, w, full)
	})

	// A failed read is an error, not an empty library, and is not cached or
	// indexed either.
	t.Run("a failed read", func(t *testing.T) {
		mr, _, e := newGuestPage(t)
		failed := func(name string) {
			t.Helper()
			w, saved := e.get("/lib/", nil)
			page500 := w.Code == http.StatusInternalServerError && w.Body.Len() == 0
			if !page500 || saved != nil || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Robots-Tag") != "noindex" {
				t.Errorf("%s: %d %q, session saved %v, headers %v", name, w.Code, w.Body.String(), saved != nil, w.Header())
			}
		}
		if _, err := e.db.Exec(`ALTER TABLE torrent_resource RENAME TO gone`); err != nil {
			t.Fatal(err)
		}
		failed("the rows")
		mr.SetError("down")
		failed("the guest library")
	})
}

// signedInMerge runs one signed-in request of user, in session "sid" and arm,
// through the merge middleware and returns how many torrents it says it moved.
func signedInMerge(t *testing.T, g *guestlib.Store, db *pg.DB, user *models.User, arm string) (merged int) {
	t.Helper()
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), session.Session{}, &session.Session{ID: "sid"})
		ctx = context.WithValue(ctx, auth.UserContext{}, user)
		c.Request = c.Request.WithContext(withArm(ctx, arm))
	}, web.GuestLibraryMiddleware(g, pgtest.CS(t, db)))
	r.GET("/", func(c *gin.Context) { merged = web.NewContext(c).GuestLibraryMerged() })
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	return merged
}

// Reading never asks the flag or the arm: with writes closed by either, what
// was saved earlier still lists, is removed and moves into the account.
func TestGuestReadsDoNotAskTheFlagOrTheArm(t *testing.T) {
	mr, rdb, saved := guestStore(t)
	for _, tc := range []struct {
		name   string
		writes bool
		arm    string
	}{
		{"flag off", false, ""},
		{"control", true, nextstep.ArmControl},
	} {
		t.Run(tc.name, func(t *testing.T) {
			save := func() {
				t.Helper()
				if _, err := saved.Add(context.Background(), "sid", guestLinkID); err != nil {
					t.Fatal(err)
				}
			}
			save()
			g := guestlib.NewForTest(rdb, tc.writes)
			e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid", tc.arm)
			if _, err := e.db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'n', 1, 1)`, guestLinkID); err != nil {
				t.Fatal(err)
			}
			user := &models.User{Email: "guest@example.com"}
			if _, err := e.db.QueryOne(pg.Scan(&user.UserID), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, user.Email); err != nil {
				t.Fatal(err)
			}
			stubView(t, e.r, e.h, "index", `[n={{ len .Data.Items }}][banner={{ .Data.Guest.Banner }}]`)

			if w, _ := e.get("/lib/", nil); w.Code != http.StatusOK || w.Body.String() != "[n=1][banner=false]" {
				t.Errorf("list: %d %q", w.Code, w.Body.String())
			}

			succeeded(t, e.post("/lib/remove", guestLinkID), guestLinkID, "toast.removedFromLibrary")
			if has(t, saved, "sid", guestLinkID) {
				t.Error("remove: still saved")
			}

			save()
			if n := signedInMerge(t, g, e.db, user, tc.arm); n != 1 {
				t.Errorf("merge: %d torrents, want 1", n)
			}
			if in, err := models.IsInLibrary(context.Background(), e.db, user.UserID, guestLinkID); err != nil || !in {
				t.Errorf("merge: in the account's library %v, %v", in, err)
			}
			if keys := mr.Keys(); len(keys) != 0 {
				t.Errorf("merge: guest keys %v are left", keys)
			}
		})
	}
}

func TestGuestControlWritesNothing(t *testing.T) {
	mr, _, g := guestStore(t)
	e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid", nextstep.ArmControl)
	if w := e.post("/lib/add", guestLinkID); w.Code != http.StatusForbidden {
		t.Errorf("control: status %d, want 403", w.Code)
	}
	if n := e.rows(t, "torrent_resource"); n != 0 || e.calls != 0 || len(mr.Keys()) != 0 {
		t.Errorf("control: %d resource rows, %d rest-api calls, keys %v, want none", n, e.calls, mr.Keys())
	}

	// The same request in the treatment arm saves.
	e = newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid", nextstep.ArmTreatment)
	succeeded(t, e.post("/lib/add", guestLinkID), guestLinkID, "toast.addedToLibrary")
	if !has(t, g, "sid", guestLinkID) {
		t.Error("treatment: not saved")
	}
}

// A purge (a ban) deletes a torrent's row and leaves the guest key: the page
// drops such an id, or the nav and the sign-in line would count it for as long
// as the guest keeps coming. Without a database a missing row says nothing.
func TestGuestLibraryPageDropsPurgedTorrents(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*miniredis.Miniredis, *guestEnv, *guestlib.Store) {
		t.Helper()
		mr, _, e := newGuestPage(t)
		g := e.h.links.Guest
		if _, err := g.Add(ctx, "sid", guestLinkID); err != nil {
			t.Fatal(err)
		}
		return mr, e, g
	}
	count := func(t *testing.T, g *guestlib.Store, want int) {
		t.Helper()
		if n, err := g.Count(ctx, "sid"); err != nil || n != want {
			t.Errorf("count %d, %v, want %d", n, err, want)
		}
	}
	list := func(t *testing.T, e *guestEnv, code int) {
		t.Helper()
		w, _ := e.get("/lib/", nil)
		if w.Code != code || (code == http.StatusOK && !strings.HasPrefix(w.Body.String(), "[n=1]")) {
			t.Errorf("%d %s, want %d", w.Code, w.Body.String(), code)
		}
	}

	t.Run("one of two", func(t *testing.T) {
		_, e, g := setup(t) // guestLinkID has no row
		list(t, e, http.StatusOK)
		count(t, g, 1)
		if !has(t, g, "sid", guestTorrentID) {
			t.Error("the saved torrent with a row went")
		}
	})
	t.Run("the only one", func(t *testing.T) {
		_, e, g := setup(t)
		if _, err := e.db.Exec(`DELETE FROM torrent_resource`); err != nil {
			t.Fatal(err)
		}
		list(t, e, http.StatusFound)
		count(t, g, 0)
	})
	t.Run("no database", func(t *testing.T) {
		_, e, g := setup(t)
		e.h.pg = &cs.PG{}
		list(t, e, http.StatusFound)
		count(t, g, 2)
	})
	t.Run("a failed removal", func(t *testing.T) {
		mr, e, g := setup(t)
		mr.Server().SetPreHook(func(p *server.Peer, cmd string, _ ...string) bool {
			if cmd != "ZREM" {
				return false
			}
			p.WriteError("down")
			return true
		})
		list(t, e, http.StatusOK)
		count(t, g, 2)
	})
}

// The resource page's button posts with lib/async.js, which follows the
// redirect with the same headers: the nav asked for with the save carries it.
func TestGuestAddRendersTheNavWithTheSave(t *testing.T) {
	_, _, g := guestStore(t)
	e := newGuestEnv(t, session.ResourceLinks{Guest: g}, "sid", "")
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test secret"))), func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), session.Session{}, &session.Session{ID: "sid"}))
	}, web.GuestLibraryMiddleware(g, pgtest.CS(t, e.db)))
	r.POST("/lib/add", e.h.add)
	r.GET("/:id", func(c *gin.Context) { e.h.tb.Build("library/index").HTML(http.StatusOK, web.NewContext(c)) })
	stubView(t, r, e.h, "index", `{{ define "nav" }}[nav {{ .GuestLibraryCount }}]{{ end }}`)
	e.r = r

	w := e.post("/lib/add", guestLinkID)
	succeeded(t, w, guestLinkID, "toast.addedToLibrary")
	req := httptest.NewRequest(http.MethodGet, w.Header().Get("Location"), nil)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("X-Update-nav", `{{ template "nav" . }}`)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if want := `<template data-async-fragment="nav">[nav 1]</template>`; w.Body.String() != want {
		t.Errorf("%d %s, want %s", w.Code, w.Body.String(), want)
	}
}
