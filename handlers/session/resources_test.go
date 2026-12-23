package session

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/guestlib"
)

// DEMO_MAGNET's torrent is the one exempt from RESOURCE_LINKS_REQUIRE_SIGN_IN,
// by infohash however the magnet spells it; a value without one exempts
// nothing. With the flag off it is not read at all.
func TestNewResourceLinksDemoHash(t *testing.T) {
	const h = "fedcba9876543210fedcba9876543210fedcba98"
	for _, tc := range []struct{ demo, want string }{
		{"magnet:?xt=urn:btih:" + h, h},
		{"magnet:?xt=urn:btih:FEDCBA9876543210FEDCBA9876543210FEDCBA98&dn=Demo&tr=udp%3A%2F%2Ft.example%3A1", h},
		{"magnet:?xt=urn:btih:73OLVGDWKQZBB7W4XKMHMVBSCD7NZOUY", h}, // base32
		{"magnet:?xt=urn:btih:73olvgdwkqzbb7w4xkmhmvbscd7nzouy", h}, // base32, lower case
		{"", ""},
		{"magnet:?xt=urn:btih:zz", ""},
		{"not a magnet", ""},
	} {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		for _, f := range common.RegisterFlags(nil) {
			f.Apply(fs)
		}
		if err := fs.Parse([]string{"--" + common.DemoMagnetFlag, tc.demo, "--" + common.ResourceLinksRequireSignIn}); err != nil {
			t.Fatal(err)
		}
		l := NewResourceLinks(cli.NewContext(cli.NewApp(), fs, nil))
		if l.DemoHash != tc.want || !l.RequireSignIn {
			t.Errorf("%q: %+v, want DemoHash %q and the flag on", tc.demo, l, tc.want)
		}
	}
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range common.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--" + common.DemoMagnetFlag, "magnet:?xt=urn:btih:" + h}); err != nil {
		t.Fatal(err)
	}
	if l := NewResourceLinks(cli.NewContext(cli.NewApp(), fs, nil)); l != (ResourceLinks{}) {
		t.Errorf("flag off: %+v, want the zero value", l)
	}
}

// An anonymous visitor with nothing added: only the demo torrent opens, and
// with no DEMO_MAGNET nothing does -- not even an empty resource id.
func TestResourceLinksMayOpenAnonymous(t *testing.T) {
	const demo = "fedcba9876543210fedcba9876543210fedcba98"
	gin.SetMode(gin.TestMode)
	mayOpen := func(l ResourceLinks, id string) (ok bool) {
		r := gin.New()
		r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test secret"))))
		r.GET("/", func(c *gin.Context) { ok = l.MayOpen(c, id) })
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		return
	}
	on := ResourceLinks{RequireSignIn: true, DemoHash: demo}
	for _, tc := range []struct {
		l    ResourceLinks
		id   string
		want bool
	}{
		{on, demo, true},
		{on, "FEDCBA9876543210FEDCBA9876543210FEDCBA98", true},
		{on, "89abcdef0123456789abcdef0123456789abcdef", false},
		{ResourceLinks{RequireSignIn: true}, "", false},
		{ResourceLinks{}, "89abcdef0123456789abcdef0123456789abcdef", true},
	} {
		if got := mayOpen(tc.l, tc.id); got != tc.want {
			t.Errorf("%+v MayOpen(%q) = %v, want %v", tc.l, tc.id, got, tc.want)
		}
	}
}

// A saved torrent opens for its guest under RESOURCE_LINKS_REQUIRE_SIGN_IN and
// MAGNET_LINKS_REQUIRE_SIGN_IN, also once it has left the session's last 50
// own adds; for no other session; and a failed read is no.
func TestResourceLinksMayOpenGuestSaved(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	g := guestlib.NewForTest(rdb, true)
	const saved = "0123456789abcdef0123456789abcdef01234567"
	if _, err := g.Add(context.Background(), "sid-a", saved); err != nil {
		t.Fatal(err)
	}
	check := func(l ResourceLinks, sid string, magnet bool) (ok bool) {
		r := gin.New()
		r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test secret"))), func(c *gin.Context) {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), Session{}, &Session{ID: sid}))
		})
		r.GET("/", func(c *gin.Context) {
			if magnet {
				ok = l.MayFollowMagnet(c, saved)
			} else {
				ok = l.MayOpen(c, saved)
			}
		})
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		return
	}
	on := ResourceLinks{RequireSignIn: true, MagnetRequireSignIn: true, Guest: g}
	// The same keys through a store whose writes are off: the flag rolled back.
	rolledBack := ResourceLinks{RequireSignIn: true, Guest: guestlib.NewForTest(rdb, false)}
	for _, c := range []struct {
		name   string
		l      ResourceLinks
		sid    string
		magnet bool
		want   bool
	}{
		{"its guest", on, "sid-a", false, true},
		{"its guest, magnet", on, "sid-a", true, true},
		{"its guest, the flag rolled back", rolledBack, "sid-a", false, true},
		{"another session", on, "sid-b", false, false},
		{"no session id", on, "", false, false},
		{"gate closed", ResourceLinks{RequireSignIn: true}, "sid-a", false, false},
	} {
		if got := check(c.l, c.sid, c.magnet); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// rest-api lower-cases an id, so a page opens by an upper-case URL too.
	upper := func() (ok bool) {
		r := gin.New()
		r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test secret"))), func(c *gin.Context) {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), Session{}, &Session{ID: "sid-a"}))
		})
		r.GET("/", func(c *gin.Context) { ok = on.MayOpen(c, strings.ToUpper(saved)) })
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		return
	}
	if !upper() {
		t.Error("upper-case id: not opened")
	}
	mr.Close()
	if check(on, "sid-a", false) {
		t.Error("Redis down: opened")
	}
}

// A failed read of the guest library is logged, but not when the visitor left:
// a closed tab is no failure of ours.
func TestGuestSavedClientGone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	mr.SetError("down")
	l := ResourceLinks{Guest: guestlib.NewForTest(redis.NewClient(&redis.Options{Addr: mr.Addr()}), true)}
	for _, gone := range []bool{true, false} {
		logs := logtest.NewGlobal()
		ctx, cancel := context.WithCancel(context.WithValue(context.Background(), Session{}, &Session{ID: "sid"}))
		if gone {
			cancel()
		}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
		if l.GuestSaved(c, "0123456789abcdef0123456789abcdef01234567") {
			t.Errorf("client gone %v: a failed read is yes", gone)
		}
		if n := len(logs.AllEntries()); (n == 0) != gone {
			t.Errorf("client gone %v: %d log lines", gone, n)
		}
		cancel()
	}
}
