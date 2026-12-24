package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/redis/go-redis/v9"
	uuid "github.com/satori/go.uuid"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	at "github.com/webtor-io/web-ui/services/access_token"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/guestlib"
)

const (
	guestA   = "0123456789abcdef0123456789abcdef01234567"
	guestSid = "GUESTSID"
)

// serveAs runs one GET through mw as session guestSid, signed in as user (nil: a guest), and h.
func serveAs(t *testing.T, mw gin.HandlerFunc, user *models.User, h gin.HandlerFunc) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), session.Session{}, &session.Session{ID: guestSid})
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

// guestEnv: guestA and a position in it saved by guestSid (the keys as
// services/guestlib has them), and an account with neither.
func guestEnv(t *testing.T) (*pg.DB, *miniredis.Miniredis, *models.User) {
	t.Helper()
	db, mr := pgtest.Start(t), miniredis.RunT(t)
	user := &models.User{Email: "guest@example.com"}
	if _, err := db.QueryOne(pg.Scan(&user.UserID), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, user.Email); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes, torrent_size_bytes) VALUES (?, 'n', 1, 1, 0)`, guestA); err != nil {
		t.Fatal(err)
	}
	if _, err := mr.ZAdd("guestlib:lib:"+guestSid, 1_800_000_000_000, guestA); err != nil {
		t.Fatal(err)
	}
	mr.HSet("guestlib:pos:"+guestSid, guestA+"\x00/f.mkv", `{"Position":40,"Duration":100,"Watched":false,"UpdatedAt":"2026-12-23T10:00:00Z"}`)
	return db, mr, user
}

func guestMiddleware(t *testing.T, mr *miniredis.Miniredis, db *pg.DB) gin.HandlerFunc {
	return GuestLibraryMiddleware(guestlib.New(redis.NewClient(&redis.Options{Addr: mr.Addr()})), pgtest.CS(t, db))
}

// The first signed-in request moves the library before its handler runs, so the
// page it renders already has it.
func TestGuestLibraryMiddlewareMergesOnFirstSignedInRequest(t *testing.T) {
	db, mr, user := guestEnv(t)
	mw := guestMiddleware(t, mr, db)
	logs := logtest.NewGlobal()
	before, commands := mr.Dump(), mr.CommandCount()

	// A guest's request does not even ask.
	serveAs(t, mw, nil, func(*gin.Context) {})
	if mr.Dump() != before || mr.CommandCount() != commands {
		t.Fatal("a guest's request read or took the library")
	}
	inLib := false
	read := func(c *gin.Context) {
		inLib, _ = models.IsInLibrary(c.Request.Context(), db, user.UserID, guestA)
	}
	// No such account: the write fails, the page renders, the library waits.
	serveAs(t, mw, &models.User{UserID: uuid.NewV4(), Email: user.Email}, read)
	if inLib || mr.Dump() != before {
		t.Fatalf("a failed merge: in library %v, Redis:\n%s", inLib, mr.Dump())
	}
	serveAs(t, mw, user, read)
	if !inLib || len(mr.Keys()) != 0 {
		t.Fatalf("in library %v, keys %q", inLib, mr.Keys())
	}
	if wh, _ := models.GetWatchPosition(context.Background(), db, user.UserID, guestA, "/f.mkv"); wh == nil || wh.Position != 40 {
		t.Errorf("position %+v", wh)
	}
	serveAs(t, mw, user, read) // nothing left to move, and nothing logged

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
	db, mr, user := guestEnv(t)
	mw := guestMiddleware(t, mr, db)
	before := mr.Dump()
	for _, scope := range [][]string{{"stremio:read"}, nil} { // a token with no scope is a token too
		serveAs(t, func(c *gin.Context) {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), at.TokenScope{}, scope))
			mw(c)
		}, user, func(*gin.Context) {})
		if after := mr.Dump(); after != before {
			t.Errorf("scope %v: Redis changed:\n%s", scope, after)
		}
		if in, err := models.IsInLibrary(context.Background(), db, user.UserID, guestA); in || err != nil {
			t.Errorf("scope %v: in the token's account: %v, %v", scope, in, err)
		}
	}
	// The same user signed in: it is the token that stops the merge.
	serveAs(t, mw, user, func(*gin.Context) {})
	if in, err := models.IsInLibrary(context.Background(), db, user.UserID, guestA); !in || err != nil {
		t.Errorf("without a token: in the account %v, %v", in, err)
	}
}

// A visitor who closed the tab is not a failure of ours: the merge does not warn
// about it. Redis failing with the visitor still there does.
func TestGuestLibraryMiddlewareClientGone(t *testing.T) {
	db, mr, user := guestEnv(t)
	mw := guestMiddleware(t, mr, db)
	mr.SetError("down")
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
		}, user, func(*gin.Context) {})
		var lines []string
		for _, l := range logs.AllEntries() {
			if strings.Contains(l.Message, "guest library") {
				lines = append(lines, l.Message)
			}
		}
		if (len(lines) == 0) != gone {
			t.Errorf("client gone %v: logged %q", gone, lines)
		}
	}
}
