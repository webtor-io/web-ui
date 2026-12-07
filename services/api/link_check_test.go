package api

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/metrics"
)

// thpDirect is an Api that sends a torrent-http-proxy URL where it points
// (jobs/scripts directAPI). The flag is set explicitly: flags read their env
// vars on Apply, and a shell with USE_INTERNAL_TORRENT_HTTP_PROXY set would
// rewrite the host.
func thpDirect(t *testing.T) *Api {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--use-internal-torrent-http-proxy=false"}); err != nil {
		t.Fatal(err)
	}
	return New(cli.NewContext(cli.NewApp(), fs, nil), http.DefaultClient)
}

func TestCheckLink(t *testing.T) {
	for _, c := range []struct {
		name          string
		status        int
		header, retry string
		class         string
	}{
		{"cached or the source's byte", 206, "", "", "ok"},
		{"gone", 404, "gone", "", "gone"},
		{"changed", 404, "changed", "", "changed"},
		{"banned, by link-seeder", 404, "blocked", "", "blocked"},
		{"source did not answer", 424, "unreachable", "30", "unreachable"},
		{"host denied", 424, "off", "", "off"},
		{"a class of a later stage", 424, "building", "5", "other"},
		{"the gate's ban", 403, "", "", "blocked"},
		{"404 without a class", 404, "", "", "other"},
		{"proxy limit", 429, "", "10", "busy"},
		{"link-seeder pod full of this ID", 503, "", "", "busy"}, // the stub sets X-Seeder-Reason: busy for this row
		{"proxy failure", 502, "", "", "error"},
		{"a clip's platform breaker or the resolver busy", 424, "busy", "900", "busy"},
		{"a clip's locator refused by the resolver's filter", 404, "refused", "", "refused"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Range"); got != "bytes=0-0" {
					t.Errorf("Range %q", got)
				}
				if c.header != "" {
					w.Header().Set("X-Link-Error", c.header)
				}
				if c.retry != "" {
					w.Header().Set("Retry-After", c.retry)
				}
				if c.status == http.StatusServiceUnavailable {
					w.Header().Set("X-Seeder-Reason", "busy")
				}
				w.WriteHeader(c.status)
			}))
			defer srv.Close()
			lc, err := thpDirect(t).CheckLink(context.Background(), srv.URL+"/link/"+linkTestID+"/b.mp4?token=SECRET0")
			if err != nil || lc.Class() != c.class || lc.RetryAfter != c.retry {
				t.Fatalf("%+v %v, want class %s retry %q", lc, err, c.class, c.retry)
			}
			if !slices.Contains(metrics.LinkPrecheckClasses, lc.Class()) {
				t.Errorf("class %q is not a series of webui_link_precheck_total", lc.Class())
			}
		})
	}
}

// One byte is asked for; a 200 with the whole file must not be read.
func TestCheckLinkReadsNoBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, 1<<20))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// The status arrives before the body either way: a read shows as the
	// deadline spent, the server holding the rest until the client leaves.
	if lc, err := thpDirect(t).CheckLink(ctx, srv.URL+"/x"); err != nil || lc.Class() != "ok" || ctx.Err() != nil {
		t.Fatalf("%+v %v (%v), want ok before the deadline", lc, err, ctx.Err())
	}
}

// A transport failure is an error, and its text carries no viewer's token:
// the caller may log it.
func TestCheckLinkErrorHasNoToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	u := srv.URL + "/link/" + linkTestID + "/b.mp4?token=SECRET0"
	srv.Close()
	lc, err := thpDirect(t).CheckLink(context.Background(), u)
	if err == nil {
		t.Fatalf("%+v, want a transport error", lc)
	}
	if strings.Contains(err.Error(), "SECRET0") {
		t.Errorf("the error quotes the token: %v", err)
	}
}
