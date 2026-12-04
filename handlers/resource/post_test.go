package resource

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

	j "github.com/webtor-io/web-ui/jobs"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/web"
)

// A magnet's tr= and as= values are tracker and download URLs, and a private
// tracker's key is in them. A query the form refuses becomes an error that
// RedirectWithError logs: the query's length, and the query without them
// (common.RefusedQuery), so a refused title can still be read.
func TestBindArgs_RefusedQueryKeepsNoTracker(t *testing.T) {
	const passkey = "0123456789abcdef0123456789abcdef"
	const magnet = "magnet:?xt=urn:btih:5e4bd524&tr=http%3A%2F%2Ftracker.invalid%2Fannounce%3Fpasskey%3D" + passkey + "&as=https%3A%2F%2Ftracker.invalid%2F1." + passkey
	gin.SetMode(gin.TestMode)

	form := func(q string) *http.Request {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		_ = mw.WriteField("resource", q)
		_ = mw.Close()
		r := httptest.NewRequest(http.MethodPost, "/", &b)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		return r
	}
	for _, tc := range []struct {
		name string
		req  *http.Request
		has  []string
	}{
		{"the form", form(magnet), []string{"query_len=" + strconv.Itoa(len(magnet)), "xt=urn:btih:5e4bd524&tr=<redacted>&as=<redacted>"}},
		// The magnet route's query is path + RawQuery, without the "?".
		{"the magnet route", httptest.NewRequest(http.MethodGet, "/"+magnet, nil), []string{"xt=urn:btih:5e4bd524&tr=<redacted>&as=<redacted>"}},
		{"free text", form("Big Buck Bunny 2008"), []string{`query_len=19 query="Big Buck Bunny 2008"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = tc.req
			_, err := (&Handler{}).bindArgs(c)
			if err == nil {
				t.Fatal("the query was accepted")
			}
			msg := err.Error()
			if strings.Contains(msg, passkey) || strings.Contains(msg, "tracker.invalid") {
				t.Errorf("the error quotes the trackers: %s", msg)
			}
			for _, w := range append(tc.has, "wrong resource provided query_len=") {
				if !strings.Contains(msg, w) {
					t.Errorf("%s\nlacks %s", msg, w)
				}
			}
		})
	}
}

// A client gone before its job is queued gets neither a job nor a redirect:
// web.ErrorHandler records the request as 499.
func TestPostClientGone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(web.ErrorHandler(nil)) // renders nothing for a client that left
	// Load returns before it touches the queue, so an empty Jobs does.
	r.GET("/*path", (&Handler{jobs: &j.Jobs{}}).post)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/magnet:?xt=urn:btih:"+strings.Repeat("a", 40), nil).WithContext(gone))
	if rec.Code != web.StatusClientClosedRequest || rec.Header().Get("Location") != "" {
		t.Errorf("got %d, Location %q; want 499 and no redirect", rec.Code, rec.Header().Get("Location"))
	}
}

func testSurvey(t *testing.T) *common.LinkSurvey {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range common.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--" + common.LinkSurveySecretFlag + "=k"}); err != nil {
		t.Fatal(err)
	}
	return common.NewLinkSurvey(cli.NewContext(cli.NewApp(), fs, nil))
}

func TestBindArgs_SurveysWebLinks(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef01234567"
	gin.SetMode(gin.TestMode)
	hook := test.NewGlobal()
	hd := &Handler{survey: testSurvey(t)}
	bind := func(q string) {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		_ = mw.WriteField("resource", q)
		_ = mw.Close()
		r := httptest.NewRequest(http.MethodPost, "/", &b)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = r
		_, _ = hd.bindArgs(c)
	}
	hook.Reset()
	bind("https://example.org/t/1")
	e := hook.LastEntry()
	if e == nil || e.Message != "link survey" || e.Data["surface"] != "form" || e.Data["accepted"] != false || e.Data["signed_in"] != false {
		t.Errorf("refused link: %+v", e)
	}
	hook.Reset()
	bind("https://example.org/dl/" + h + ".torrent")
	e = hook.LastEntry()
	if e == nil || e.Data["accepted"] != true || e.Data["hex40"] != true {
		t.Errorf("hash link: %+v", e)
	}
	hook.Reset()
	bind("magnet:?xt=urn:btih:" + h)
	if len(hook.AllEntries()) != 0 {
		t.Errorf("a magnet was surveyed: %+v", hook.LastEntry())
	}
	// Under LINKS the form takes the link: accepted.
	hd.linksOn = true
	hook.Reset()
	bind("https://example.org/t/1")
	if e := hook.LastEntry(); e == nil || e.Data["accepted"] != true {
		t.Errorf("a link under LINKS: %+v", e)
	}
}

// Under LINKS the form takes an http(s) link as one for rest-api to open;
// without it, and for a link with no scheme, the refusal is today's.
func TestBindArgs_LinkOnlyWithLinks(t *testing.T) {
	gin.SetMode(gin.TestMode)
	bind := func(h *Handler, q string) (*PostArgs, error) {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		_ = mw.WriteField("resource", q)
		_ = mw.Close()
		r := httptest.NewRequest(http.MethodPost, "/", &b)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = r
		return h.bindArgs(c)
	}
	const link = "https://example.org/t/1-name"
	if args, err := bind(&Handler{linksOn: true}, link); err != nil || args == nil || !args.Link {
		t.Errorf("LINKS on: args %+v err %v, want a link", args, err)
	}
	if _, err := bind(&Handler{}, link); !errors.Is(err, common.ErrQueryWebPage) {
		t.Errorf("LINKS off: %v, want the web page refusal", err)
	}
	if _, err := bind(&Handler{linksOn: true}, "www.example.org/t/1-name"); !errors.Is(err, common.ErrQueryWebPage) {
		t.Errorf("no scheme: %v, want the web page refusal", err)
	}
}
