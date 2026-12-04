package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestClientAddr(t *testing.T) {
	for _, c := range []struct {
		name, peer string
		xff        []string // X-Forwarded-For lines, as sent
		cf, want   string
	}{
		{"a public peer is the visitor", "198.51.100.7:1234", nil, "", "198.51.100.7"},
		{"a public peer forging both headers", "198.51.100.7:1234", []string{"203.0.113.1"}, "203.0.113.2", "198.51.100.7"},
		{"behind ingress: the right element", "10.233.1.5:5555", []string{"203.0.113.9"}, "", "203.0.113.9"},
		{"a forged left element is not taken", "10.233.1.5:5555", []string{"6.6.6.6, 203.0.113.9"}, "", "203.0.113.9"},
		{"two header lines: the last element", "10.233.1.5:5555", []string{"6.6.6.6", "203.0.113.9"}, "", "203.0.113.9"},
		{"ingress saw Cloudflare: its header", "10.233.1.5:5555", []string{"198.51.100.20, 172.70.1.1"}, "198.51.100.20", "198.51.100.20"},
		{"a Cloudflare peer: its header", "162.158.1.1:443", nil, "198.51.100.21", "198.51.100.21"},
		{"Cloudflare with a broken header: itself", "162.158.1.1:443", nil, "not-an-ip", "162.158.1.1"},
		{"the header from a hop that is not Cloudflare", "10.233.1.5:5555", []string{"203.0.113.9"}, "198.51.100.22", "203.0.113.9"},
		{"behind ingress without the header: the peer", "10.233.1.5:5555", nil, "", "10.233.1.5"},
		{"self-hosted nginx on loopback", "127.0.0.1:40000", []string{"6.6.6.6, 198.51.100.30"}, "", "198.51.100.30"},
		{"an unreadable right element: the peer, not a left one", "10.233.1.5:5555", []string{"203.0.113.9, junk"}, "", "10.233.1.5"},
		// One hop only: a private right element is the address, not a cue to
		// walk further left. Production has one ingress in front of web-ui; a
		// second private proxy would put its visitors in one key — accepted.
		{"a private right element is the address", "10.233.1.5:5555", []string{"203.0.113.9, 10.0.0.7"}, "", "10.0.0.7"},
		{"IPv6 through Cloudflare", "[fd00::5]:443", []string{"2400:cb00::1"}, "2001:db8::5", "2001:db8::5"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = c.peer
			for _, v := range c.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if c.cf != "" {
				r.Header.Set("CF-Connecting-IP", c.cf)
			}
			if got := ClientAddr(r); got != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestVisitorKey(t *testing.T) {
	req := func(peer string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = peer
		return r
	}
	if got := VisitorKey(req("198.51.100.7:1"), "uid1"); got != "u:uid1" {
		t.Errorf("signed in: %s", got)
	}
	if got := VisitorKey(req("198.51.100.7:1"), ""); got != "a:198.51.100.7" {
		t.Errorf("guest: %s", got)
	}
	a := VisitorKey(req("[2001:db8:1:2:aaaa::1]:1"), "")
	b := VisitorKey(req("[2001:db8:1:2:bbbb:cccc:dddd:9]:1"), "")
	if a != b || a != "a:2001:db8:1:2::/64" {
		t.Errorf("one /64: %s and %s", a, b)
	}
	if VisitorKey(req("[2001:db8:1:3::1]:1"), "") == a {
		t.Error("another /64 shares the bucket")
	}
}

// The claims' remoteAddress keys rest-api's link limiter for a guest (§4а):
// a header the visitor wrote must not give a fresh bucket.
func TestClaimsCarryTheAddressTheProxySaw(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, c := range []struct{ peer, xff, cf, want string }{
		{"198.51.100.7:1", "", "203.0.113.66", "198.51.100.7"},
		{"10.233.1.5:1", "198.51.100.20, 172.70.1.1", "198.51.100.20", "198.51.100.20"},
	} {
		gc, _ := gin.CreateTestContext(httptest.NewRecorder())
		gc.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		gc.Request.RemoteAddr = c.peer
		if c.xff != "" {
			gc.Request.Header.Set("X-Forwarded-For", c.xff)
		}
		gc.Request.Header.Set("CF-Connecting-IP", c.cf)
		cl, err := (&Api{expire: 1}).MakeClaimsFromContext(gc, "webtor.example", nil, "s")
		if err != nil || cl.RemoteAddress != c.want {
			t.Errorf("%s: remoteAddress %q, want %q (%v)", c.peer, cl.RemoteAddress, c.want, err)
		}
	}
}
