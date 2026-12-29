package stremio

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/services/egress"
)

// NewClient builds the client that fetches a user-supplied Stremio addon URL.
//
// The URL comes from the user, so the destination is theirs to choose. The
// handler's own checks (scheme, a manifest.json suffix, a three-name denylist)
// are not an egress policy: they compare the string typed in, so 127.0.0.2,
// [::1], the link-local metadata address and any cluster DNS name all pass —
// and following a redirect discards even the path constraint.
//
// So the rule lives where it can see the address actually dialled: the dialer
// checks every hop of a redirect as it checks the first address, and
// followRedirect decides which hops are taken at all.
func NewClient(c *cli.Context) *http.Client {
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: false},
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
			Control:   egress.DialControl(c.Bool(StremioAllowPrivateNetworkFlag)),
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}

	// Configure proxy if provided. With a proxy the dialer only ever sees
	// the proxy's address, so the egress decision moves to the proxy — the
	// same trade-off Torznab makes.
	proxyURL := c.String(StremioProxyFlag)
	if proxyURL != "" {
		if parsedURL, err := url.Parse(proxyURL); err == nil {
			transport.Proxy = http.ProxyURL(parsedURL)
		}
	}

	client := &http.Client{
		Timeout:       30 * time.Second,
		Transport:     transport,
		CheckRedirect: followRedirect,
	}

	return client
}

// maxRedirects is for an addon that moved, and moved again. Every hop spends
// the 5s the whole answer has (defaultStreamTimeout).
const maxRedirects = 3

// followRedirect is the client's CheckRedirect. A public addon that moves
// leaves a redirect at its old address, and Stremio follows it; refusing, as
// this client did from 2026-08-29 until 2026-12, left 752 accounts whose only
// addons had moved without a single source.
//
// A hop not taken is answered with the redirect itself, so the caller reports
// "status 301" as for any other failure. Not taken: more than maxRedirects,
// anything but http(s), and https to http -- the path is the user's
// configuration, debrid keys included, and would go out in the clear.
//
// The Referer goes for the same reason: net/http sets it to the previous URL
// in full before it calls this.
func followRedirect(req *http.Request, via []*http.Request) error {
	from, to := via[len(via)-1].URL.Scheme, req.URL.Scheme
	if len(via) > maxRedirects || to != "https" && (to != "http" || from == "https") {
		return http.ErrUseLastResponse
	}
	req.Header.Del("Referer")
	return nil
}

// RefuseRedirects makes the client answer with the redirect instead of
// following it, for the caller that must not see an addon come back to life
// (subscription.go).
func RefuseRedirects(cl *http.Client) *http.Client {
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return cl
}
