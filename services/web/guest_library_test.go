package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/redis/go-redis/v9"
	uuid "github.com/satori/go.uuid"
	logtest "github.com/sirupsen/logrus/hooks/test"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	at "github.com/webtor-io/web-ui/services/access_token"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/nextstep"
)

const (
	guestA   = "0123456789abcdef0123456789abcdef01234567"
	guestSid = "GUESTSID"
)

// serveAs runs one GET through mw as session sid, signed in as user (nil: a guest), and h.
func serveAs(t *testing.T, mw gin.HandlerFunc, sid string, user *models.User, h gin.HandlerFunc) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), session.Session{}, &session.Session{ID: sid})
		if user != nil {
			ctx = context.WithValue(ctx, auth.UserContext{}, user)
		}
		c.Request = c.Request.WithContext(ctx)
	}, mw)
	ran := false
	r.GET("/", func(c *gin.Context) { ran = true; h(c) })
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if !ran {
		t.Error("the request did not reach its handler")
	}
}

// guestEnv: guestA and a position in it saved by guestSid, and an account with neither.
func guestEnv(t *testing.T) (*pg.DB, *guestlib.Store, *models.User) {
	t.Helper()
	db := pgtest.Start(t)
	g := guestlib.NewForTest(redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()}), true)
	user := &models.User{Email: "guest@example.com"}
	if _, err := db.QueryOne(pg.Scan(&user.UserID), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, user.Email); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes, torrent_size_bytes) VALUES (?, 'n', 1, 1, 0)`, guestA); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := g.Add(ctx, guestSid, guestA); err != nil {
		t.Fatal(err)
	}
	if err := g.PutPosition(ctx, guestSid, guestlib.Position{ResourceID: guestA, Path: "/f.mkv", Position: 40, Duration: 100}); err != nil {
		t.Fatal(err)
	}
	return db, g, user
}

// The first signed-in request moves the library before its handler runs, so the
// page it renders already has it.
func TestGuestLibraryMiddlewareMergesOnFirstSignedInRequest(t *testing.T) {
	db, g, user := guestEnv(t)
	ctx := context.Background()
	mw := GuestLibraryMiddleware(g, pgtest.CS(t, db))
	logs := logtest.NewGlobal()

	serveAs(t, mw, guestSid, nil, func(*gin.Context) {})
	if n, _ := g.Count(ctx, guestSid); n != 1 {
		t.Fatal("a guest's request took the library")
	}
	merged, inLib := -1, false
	read := func(c *gin.Context) {
		merged = NewContext(c).GuestLibraryMerged()
		inLib, _ = models.IsInLibrary(c.Request.Context(), db, user.UserID, guestA)
	}
	// No such account: the write fails, the page renders, the library waits.
	serveAs(t, mw, guestSid, &models.User{UserID: uuid.NewV4(), Email: user.Email}, read)
	if n, _ := g.Count(ctx, guestSid); merged != 0 || n != 1 {
		t.Fatalf("a failed merge: merged %d, %d still saved", merged, n)
	}
	serveAs(t, mw, guestSid, user, read)
	if merged != 1 || !inLib {
		t.Fatalf("merged %d, in library %v", merged, inLib)
	}
	if wh, _ := models.GetWatchPosition(ctx, db, user.UserID, guestA, "/f.mkv"); wh == nil || wh.Position != 40 {
		t.Errorf("position %+v", wh)
	}
	serveAs(t, mw, guestSid, user, read)
	if merged != 0 {
		t.Errorf("merged again: %d", merged)
	}

	var lines []string
	for _, e := range logs.AllEntries() {
		if strings.HasPrefix(e.Message, "guest library") {
			lines = append(lines, e.Message)
		}
		if l, _ := e.String(); strings.Contains(l, guestSid) || strings.Contains(l, user.Email) {
			t.Errorf("a session id or an email in the log: %s", l)
		}
	}
	if len(lines) != 2 || lines[0] != "guest library merge failed" || lines[1] != "guest library merged" {
		t.Errorf("logged %q", lines)
	}
}

// An identity that came from an access token does not own the session: another
// site's <img src=".../stremio/manifest.json?token=<its own token>"> carries the
// visitor's session cookie (SameSite=None), and a merge would hand the visitor's
// library to the token's account.
func TestGuestLibraryMiddlewareSkipsTokenRequests(t *testing.T) {
	db, g, user := guestEnv(t)
	ctx := context.Background()
	mw := GuestLibraryMiddleware(g, pgtest.CS(t, db))
	merged, count := -1, -1
	read := func(c *gin.Context) {
		merged, count = NewContext(c).GuestLibraryMerged(), NewContext(c).GuestLibraryCount()
	}
	for _, scope := range [][]string{{"stremio:read"}, nil} { // a token with no scope is a token too
		serveAs(t, func(c *gin.Context) {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), at.TokenScope{}, scope))
			mw(c)
		}, guestSid, user, read)
		if merged != 0 || count != 0 {
			t.Errorf("scope %v: merged %d, count %d", scope, merged, count)
		}
		if n, _ := g.Count(ctx, guestSid); n != 1 {
			t.Errorf("scope %v: %d torrents still saved", scope, n)
		}
		if p, _ := g.GetPosition(ctx, guestSid, guestA, "/f.mkv"); p == nil {
			t.Errorf("scope %v: the position is gone", scope)
		}
		if in, err := models.IsInLibrary(ctx, db, user.UserID, guestA); in || err != nil {
			t.Errorf("scope %v: in the token's account: %v, %v", scope, in, err)
		}
	}
	// The same user signed in: it is the token that stops the merge.
	serveAs(t, mw, guestSid, user, read)
	if merged != 1 {
		t.Errorf("without a token: merged %d", merged)
	}
}

func TestGuestLibraryCountIsLazy(t *testing.T) {
	mr := miniredis.RunT(t)
	g := guestlib.NewForTest(redis.NewClient(&redis.Options{Addr: mr.Addr()}), true)
	if _, err := g.Add(context.Background(), guestSid, guestA); err != nil {
		t.Fatal(err)
	}
	mw := GuestLibraryMiddleware(g, &cs.PG{})
	before := mr.CommandCount()
	serveAs(t, mw, guestSid, nil, func(*gin.Context) {})
	if mr.CommandCount() != before {
		t.Error("a page without the nav read the guest library")
	}
	var n1, n2 int
	count := func(c *gin.Context) {
		n1, n2 = NewContext(c).GuestLibraryCount(), NewContext(c).GuestLibraryCount()
	}
	serveAs(t, mw, guestSid, nil, count)
	if n1 != 1 || n2 != 1 || mr.CommandCount() != before+1 {
		t.Errorf("count %d %d, reads %d", n1, n2, mr.CommandCount()-before)
	}

	before = mr.CommandCount()
	serveAs(t, mw, "", nil, count)
	if n1 != 0 || mr.CommandCount() != before {
		t.Errorf("no session id: count %d, reads %d", n1, mr.CommandCount()-before)
	}
	serveAs(t, GuestLibraryMiddleware(nil, &cs.PG{}), guestSid, nil, count)
	if n1 != 0 || mr.CommandCount() != before {
		t.Errorf("no store: count %d, reads %d", n1, mr.CommandCount()-before)
	}
	mr.SetError("down")
	serveAs(t, mw, guestSid, nil, count)
	if n1 != 0 {
		t.Errorf("a failed read: count %d", n1)
	}
	// A Context built without a request, as render tests build it.
	if c := (&Context{}); c.GuestLibraryCount() != 0 || c.GuestLibraryMerged() != 0 {
		t.Error("a Context without a request is not zero")
	}
}

// A visitor who closed the tab is not a failure of ours: neither the merge nor
// the count warns about it. Redis failing with the visitor still there does.
func TestGuestLibraryMiddlewareClientGone(t *testing.T) {
	db, _, user := guestEnv(t)
	mr := miniredis.RunT(t)
	g := guestlib.NewForTest(redis.NewClient(&redis.Options{Addr: mr.Addr()}), true)
	mw := GuestLibraryMiddleware(g, pgtest.CS(t, db))
	mr.SetError("down")
	for _, u := range []*models.User{nil, user} {
		for _, gone := range []bool{true, false} {
			logs := logtest.NewGlobal()
			serveAs(t, func(c *gin.Context) {
				ctx, cancel := context.WithCancel(c.Request.Context())
				defer cancel()
				if gone {
					cancel()
				}
				c.Request = c.Request.WithContext(ctx)
				mw(c)
			}, guestSid, u, func(c *gin.Context) { NewContext(c).GuestLibraryCount() })
			var lines []string
			for _, l := range logs.AllEntries() {
				if strings.Contains(l.Message, "guest library") {
					lines = append(lines, l.Message)
				}
			}
			if (len(lines) == 0) != gone {
				t.Errorf("signed in %v, client gone %v: logged %q", u != nil, gone, lines)
			}
		}
	}
}

// The write predicate: the store's writes, a session id, and not the control arm.
func TestGuestLibraryWrites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rdb := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	on, off := guestlib.NewForTest(rdb, true), guestlib.NewForTest(rdb, false)
	for _, tc := range []struct {
		g        *guestlib.Store
		sid, arm string
		want     bool
	}{
		{on, "sid", "", true}, // nothing in the context: treatment
		{on, "sid", nextstep.ArmTreatment, true},
		{on, "sid", nextstep.ArmControl, false},
		{on, "", nextstep.ArmTreatment, false},
		{off, "sid", nextstep.ArmTreatment, false},
		{nil, "sid", nextstep.ArmTreatment, false},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx := context.WithValue(context.Background(), session.Session{}, &session.Session{ID: tc.sid})
		if tc.arm != "" {
			ctx = nextstep.WithAssignment(ctx, nextstep.Assignment{Bucket: 3, Arm: tc.arm})
		}
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
		if got := GuestLibraryWrites(c, tc.g); got != tc.want {
			t.Errorf("store %v, writes %v, sid %q, arm %q: %v, want %v", tc.g != nil, tc.g.Writes(), tc.sid, tc.arm, got, tc.want)
		}
	}
}

// The merge that brings an account its first torrents finishes the checklist's
// library step, for whoever still sees the checklist.
func TestGuestLibraryMergeFinishesTheLibraryStep(t *testing.T) {
	db, g, user := guestEnv(t)
	now := time.Now()
	for _, tc := range []struct {
		name   string
		has    bool // the account has a torrent already
		arm    string
		hidden *time.Time
		done   *time.Time
		want   bool
	}{
		{"first torrents", false, nextstep.ArmTreatment, nil, nil, true},
		{"control", false, nextstep.ArmControl, nil, nil, false},
		{"hid the checklist", false, nextstep.ArmTreatment, &now, nil, false},
		{"finished it", false, nextstep.ArmTreatment, nil, &now, false},
		{"not the first", true, nextstep.ArmTreatment, nil, nil, false},
	} {
		if _, err := g.Add(context.Background(), guestSid, guestA); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`DELETE FROM library`); err != nil {
			t.Fatal(err)
		}
		if tc.has {
			if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, 'n')`, user.UserID, guestA); err != nil {
				t.Fatal(err)
			}
		}
		u := *user
		u.OnboardingDoneAt = tc.done
		mw := GuestLibraryMiddleware(g, pgtest.CS(t, db))
		n, step := 0, false
		serveAs(t, func(c *gin.Context) {
			c.Request = c.Request.WithContext(nextstep.WithAssignment(c.Request.Context(), nextstep.Assignment{Arm: tc.arm}))
			SetUserSettings(c, &models.UserSettings{UserID: u.UserID, OnboardingHiddenAt: tc.hidden})
			mw(c)
		}, guestSid, &u, func(c *gin.Context) {
			n, step = NewContext(c).GuestLibraryMerged(), NewContext(c).GuestLibraryStepDone()
		})
		if n != 1 || step != tc.want {
			t.Errorf("%s: merged %d, step done %v", tc.name, n, step)
		}
	}
}
