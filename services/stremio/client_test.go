package stremio

import (
	"context"
	"crypto/x509"
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/urfave/cli"
	"github.com/webtor-io/lazymap"
)

// addonClient is NewClient's, allowed to reach the test servers or not.
func addonClient(t *testing.T, allowPrivate bool) *http.Client {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range RegisterClientFlags(nil) {
		f.Apply(fs)
	}
	if allowPrivate {
		if err := fs.Set(StremioAllowPrivateNetworkFlag, "true"); err != nil {
			t.Fatal(err)
		}
	}
	return NewClient(cli.NewContext(cli.NewApp(), fs, nil))
}

// streamsVia asks the addon at base for a stream list through cl.
func streamsVia(cl *http.Client, base string) (*StreamsResponse, error) {
	cache := lazymap.New[*StreamsResponse](&lazymap.Config{Expire: time.Minute, ErrorExpire: time.Minute})
	return NewAddonStream(cl, base, cache, "", nil).GetStreams(context.Background(), "movie", "tt1")
}

// newAddon answers a stream list and keeps the requests it got.
func newAddon(t *testing.T) (*httptest.Server, *[]*http.Request) {
	t.Helper()
	var got []*http.Request
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r)
		_, _ = w.Write([]byte(`{"streams":[{"name":"Addon","infoHash":"08ada5a7a6183aae1e09d831df6748d566095a10"}]}`))
	}))
	t.Cleanup(s.Close)
	return s, &got
}

func movedTo(base string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, base+r.URL.Path, http.StatusMovedPermanently)
	}
}

const addonConfig = "/realdebrid=secret-key"

// An addon that moved answers from where it moved to, and its new address is
// not told the old one: the path there is the user's configuration.
func TestClientFollowsAMovedAddon(t *testing.T) {
	addon, got := newAddon(t)
	old := httptest.NewServer(movedTo(addon.URL))
	defer old.Close()

	resp, err := streamsVia(addonClient(t, true), old.URL+addonConfig)
	if err != nil || len(resp.Streams) != 1 {
		t.Fatalf("%v, %v; want the moved addon's one stream", resp, err)
	}
	if r := (*got)[0]; r.URL.Path != addonConfig+"/stream/movie/tt1.json" || r.Referer() != "" {
		t.Errorf("asked %q with Referer %q, want the same path and none", r.URL.Path, r.Referer())
	}

	*got = nil
	_, err = streamsVia(RefuseRedirects(addonClient(t, true)), old.URL)
	if err == nil || !strings.Contains(err.Error(), "status 301") || len(*got) != 0 {
		t.Errorf("RefuseRedirects: %v, %d requests to the new address; want status 301 and none", err, len(*got))
	}
}

// https to http would send the configuration in the clear.
func TestClientRefusesADowngrade(t *testing.T) {
	addon, got := newAddon(t)
	old := httptest.NewTLSServer(movedTo(addon.URL))
	defer old.Close()
	cl := addonClient(t, true)
	pool := x509.NewCertPool()
	pool.AddCert(old.Certificate())
	cl.Transport.(*http.Transport).TLSClientConfig.RootCAs = pool

	_, err := streamsVia(cl, old.URL+addonConfig)
	if err == nil || !strings.Contains(err.Error(), "status 301") || len(*got) != 0 {
		t.Errorf("%v, %d requests over http; want status 301 and none", err, len(*got))
	}
}

func TestClientStopsARedirectLoop(t *testing.T) {
	hits := 0
	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, r.URL.Path, http.StatusFound)
	}))
	defer loop.Close()
	_, err := streamsVia(addonClient(t, true), loop.URL)
	if err == nil || !strings.Contains(err.Error(), "status 302") || hits != maxRedirects+1 {
		t.Errorf("%v after %d requests, want status 302 after %d", err, hits, maxRedirects+1)
	}
}

// firstAnswer answers the first request itself, as a public address would, and
// hands the rest to the client's own transport.
type firstAnswer struct {
	location string
	rest     http.RoundTripper
}

func (f *firstAnswer) RoundTrip(r *http.Request) (*http.Response, error) {
	if f.location == "" {
		return f.rest.RoundTrip(r)
	}
	h := http.Header{"Location": {f.location}}
	f.location = ""
	return &http.Response{StatusCode: http.StatusFound, Header: h, Body: http.NoBody, Request: r}, nil
}

// The reason redirects were refused in 2026-08: a public addon sending us to an
// address inside the cluster. The dialer's guard is asked on every hop.
func TestClientRefusesARedirectInside(t *testing.T) {
	addon, got := newAddon(t)
	cl := addonClient(t, false)
	cl.Transport = &firstAnswer{location: addon.URL + addonConfig, rest: cl.Transport}
	_, err := streamsVia(cl, "http://addon.example")
	if err == nil || !strings.Contains(err.Error(), "private address") || len(*got) != 0 {
		t.Errorf("%v, %d requests inside; want a refusal to dial and none", err, len(*got))
	}
	if err != nil && strings.Contains(err.Error(), "secret-key") {
		t.Errorf("the error quotes the configuration: %v", err)
	}
}
