package session

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/urfave/cli"
	csrf "github.com/utrack/gin-csrf"
	"github.com/webtor-io/web-ui/services/common"
)

// The session cookie's mode follows the scheme of DOMAIN. An http instance
// opened by LAN address must get a cookie the browser keeps on plain http
// (no Secure), or every CSRF-checked form answers 400 (self-hosted#116); an
// https one keeps SameSite=None+Secure so a cross-site embed still has a
// session.
func TestSessionCookieFollowsDomainScheme(t *testing.T) {
	// Release, as in every real deployment: the old gin.IsDebugging() gate
	// hid #116 in tests, which run in gin's default debug mode.
	prev := gin.Mode()
	gin.SetMode(gin.ReleaseMode)
	defer gin.SetMode(prev)

	for _, tc := range []struct {
		domain   string
		secure   bool
		sameSite http.SameSite
	}{
		{"http://localhost:8080", false, http.SameSiteLaxMode},
		{"http://192.168.1.50:8080", false, http.SameSiteLaxMode},
		{"https://webtor.io", true, http.SameSiteNoneMode},
		{"HTTPS://Example.com", true, http.SameSiteNoneMode},
	} {
		t.Run(tc.domain, func(t *testing.T) {
			app := cli.NewApp()
			app.Flags = RegisterFlags([]cli.Flag{
				cli.StringFlag{Name: common.SessionSecretFlag},
				cli.StringFlag{Name: common.DomainFlag},
			})
			r := gin.New()
			app.Action = func(c *cli.Context) error {
				return RegisterHandler(c, r, nil)
			}
			if err := app.Run([]string{"x", "--" + common.SessionSecretFlag, "0123456789abcdef0123456789abcdef",
				"--" + common.DomainFlag, tc.domain}); err != nil {
				t.Fatal(err)
			}
			r.GET("/", func(c *gin.Context) { c.String(200, "ok") })

			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
			var got *http.Cookie
			for _, ck := range w.Result().Cookies() {
				if ck.Name == "session" {
					got = ck
				}
			}
			if got == nil {
				t.Fatalf("no session cookie set: %v", w.Header().Values("Set-Cookie"))
			}
			if got.Secure != tc.secure || got.SameSite != tc.sameSite || !got.HttpOnly {
				t.Fatalf("session cookie Secure=%v SameSite=%v HttpOnly=%v, want Secure=%v SameSite=%v HttpOnly=true",
					got.Secure, got.SameSite, got.HttpOnly, tc.secure, tc.sameSite)
			}
		})
	}
}

// A page keeps the CSRF token it was rendered with. Once the session behind it
// is gone (the cookie expired) or replaced by another one, every later write
// from that tab got the same 400 until a reload; the 400 now carries the
// current token, and the next write that uses it passes.
func TestCSRFMismatchHandsBackCurrentToken(t *testing.T) {
	prev := gin.Mode()
	gin.SetMode(gin.ReleaseMode)
	defer gin.SetMode(prev)

	app := cli.NewApp()
	app.Flags = RegisterFlags([]cli.Flag{
		cli.StringFlag{Name: common.SessionSecretFlag},
		cli.StringFlag{Name: common.DomainFlag},
	})
	r := gin.New()
	app.Action = func(c *cli.Context) error { return RegisterHandler(c, r, nil) }
	if err := app.Run([]string{"x", "--" + common.SessionSecretFlag, "0123456789abcdef0123456789abcdef",
		"--" + common.DomainFlag, "https://webtor.io"}); err != nil {
		t.Fatal(err)
	}
	r.GET("/", func(c *gin.Context) { c.String(200, csrf.GetToken(c)) })
	r.PUT("/watch/position", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	page := func() (string, *http.Cookie) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		return w.Body.String(), sessionCookie(t, w)
	}
	put := func(token string, ck *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest("PUT", "/watch/position", nil)
		req.Header.Set("X-CSRF-TOKEN", token)
		if ck != nil {
			req.AddCookie(ck)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	stale, _ := page()
	_, other := page()
	for name, ck := range map[string]*http.Cookie{"cookie expired": nil, "session replaced": other} {
		t.Run(name, func(t *testing.T) {
			w := put(stale, ck)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("stale token: got %d, want 400", w.Code)
			}
			fresh := w.Header().Get(CSRFTokenHeader)
			if fresh == "" || fresh == stale {
				t.Fatalf("400 carries token %q, want a new one", fresh)
			}
			// No cookie came in, so the 400 had to start the session the
			// fresh token belongs to; otherwise keep the one that came in.
			if ck == nil {
				ck = sessionCookie(t, w)
			}
			if w2 := put(fresh, ck); w2.Code != http.StatusNoContent {
				t.Fatalf("retry with the handed-back token: got %d, want 204", w2.Code)
			}
		})
	}
}

func sessionCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, ck := range w.Result().Cookies() {
		if ck.Name == "session" {
			return ck
		}
	}
	t.Fatalf("no session cookie set: %v", w.Header().Values("Set-Cookie"))
	return nil
}

// Without JS a form is a plain POST, and the check above takes the token from
// its body alone: the X-CSRF-TOKEN header is lib/async.js's. So every POST
// form in templates/ carries _csrf -- without it no form passes the check
// without JS; where the answer then goes is each handler's (web.ReturnURL) --
// but the ones below, each with its reason; one that no longer needs its line
// fails too. A method this test cannot read (templated, misspelt) fails as
// well: it could be a POST. And the token is never first in a daisyUI .join
// or before a form's .join-item, nor last in a .join: a hidden input is still
// an element, and join.css gives the start corners and the 0 margin to the
// :first-child, the end corners to the :last-child -- it squared the nav
// search's corners and shifted it by a pixel, for every visitor.
func TestEveryPostFormCarriesTheToken(t *testing.T) {
	// "file" for all of its forms, "file /path" for the form posting there.
	const job = "rendered by a job (jobs/load.go, jobs/scripts/action.go) into a log only JS shows; a run is shared, so another session's token in it would override the header of this one's"
	const confirm = "its only confirmation is a JS confirm(): without JS the missing token is what stops a single click"
	noToken := map[string]string{
		"views/load/errors/magnet.html":                               job,
		"views/load/errors/link_pick.html":                            job,
		"views/action/errors/link_source.html":                        job,
		"views/action/errors/no_peers.html":                           job,
		"views/action/errors/slow_download.html":                      job,
		"partials/private/refusal.html":                               job + " (views/load/errors/private.html)",
		"views/profile/get.html /profile/delete":                      confirm,
		"views/resource/get.html /upload/delete":                      confirm,
		"partials/profile/api.html /api-credentials/regenerate":       confirm,
		"partials/profile/s3.html /s3-credentials/regenerate":         confirm,
		"partials/profile/embed_domains.html /embed-domain/delete/%s": confirm,
	}
	form := regexp.MustCompile(`(?s)<form\b([^>]*)>(.*?)</form>`)
	// A comment's "<form method=\"dialog\">" would start a match that swallows
	// the real form after it (partials/profile/subscriptions.html).
	comment := regexp.MustCompile(`(?s)\{\{-?\s*/\*.*?\*/\s*-?\}\}`)
	method := regexp.MustCompile(`(?i)\smethod\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	formmethod := regexp.MustCompile(`(?i)\sformmethod\s*=\s*["']?\s*post\b`)
	join := regexp.MustCompile(`\sclass="(?:[^"]*\s)?join(?:\s|")`)
	first := regexp.MustCompile(`^\s*<input type="hidden" name="_csrf"`)
	last := regexp.MustCompile(`<input type="hidden" name="_csrf"[^>]*>\s*$`)
	path := regexp.MustCompile(`action="[^"]*?"(/[^"]*)"`)
	used := map[string]bool{}
	n := 0
	err := filepath.WalkDir("../../templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".html") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(filepath.ToSlash(p), "../../templates/")
		for _, m := range form.FindAllStringSubmatch(comment.ReplaceAllString(string(b), ""), -1) {
			v := "get"
			if mm := method.FindStringSubmatch(m[1]); mm != nil {
				v = strings.ToLower(strings.TrimSpace(mm[1] + mm[2] + mm[3]))
			}
			switch {
			case v == "post":
			case v != "get" && v != "dialog":
				t.Errorf("%s: method %q, not a literal get, post or dialog: is it a POST?", rel, v)
				continue
			case !formmethod.MatchString(m[2]):
				continue
			}
			n++
			key := rel
			if a := path.FindStringSubmatch(m[1]); a != nil {
				key += " " + a[1]
			}
			listed := rel
			if _, ok := noToken[rel]; !ok {
				listed = key
			}
			_, ok := noToken[listed]
			used[listed] = ok
			has := strings.Contains(m[2], `name="_csrf"`)
			if ok && has {
				t.Errorf("%s: listed as without the token, but has it", key)
			}
			if !ok && !has {
				t.Errorf("%s: a POST form without _csrf answers 400 without JS", key)
			}
			isJoin := join.MatchString(m[1])
			if (isJoin || strings.Contains(m[2], "join-item")) && first.MatchString(m[2]) || isJoin && last.MatchString(m[2]) {
				t.Errorf("%s: the token at an end of a join takes its corners: put it after the first item, before the last", key)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n < 50 {
		t.Fatalf("%d POST forms found, want the templates' 80 or so: is the pattern still right?", n)
	}
	for k := range noToken {
		if !used[k] {
			t.Errorf("%s: listed, but no such form", k)
		}
	}
}
