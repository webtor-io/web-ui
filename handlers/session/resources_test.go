package session

import (
	"flag"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/common"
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
