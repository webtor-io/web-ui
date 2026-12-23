package resource

import (
	"context"
	"encoding/json"
	"flag"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-contrib/multitemplate"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/handlers/index"
	"github.com/webtor-io/web-ui/handlers/session"
	j "github.com/webtor-io/web-ui/jobs"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/enrich"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/onboarding"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

const (
	hashMissing = "0000000000000000000000000000000000000001"
	hashBanned  = "0000000000000000000000000000000000000002"
	hashBroken  = "0000000000000000000000000000000000000003"
)

// fakeRestAPI answers /resource/<hash> the way rest-api does for the three
// outcomes the resource page cannot render: no torrent (404), a refused one
// (banned or stoplisted: 403) and a failure on the way (500).
func fakeRestAPI(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/resource/") {
		case hashMissing:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found sha1=` + hashMissing + `"}`))
		case hashBanned:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"forbidden: restricted by the rightholder"}`))
		case hashBroken:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"failed to pull torrent: context deadline exceeded"}`))
		default:
			t.Errorf("unexpected rest-api call %s", r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

// newResourceRouter wires the resource and index handlers the way serve.go
// does, against the fake rest-api and stand-in views that print what the
// real ones branch on. The template manager resolves "templates/" against the
// working directory, hence the chdir.
func newResourceRouter(t *testing.T, restAPI *httptest.Server) *gin.Engine {
	return newResourceRouterAs(t, restAPI, nil, nil)
}

// newResourceRouterAs is newResourceRouter with a Vault (nil: none) and, when
// user is set, that user signed in on every request.
func newResourceRouterAs(t *testing.T, restAPI *httptest.Server, v *vault.Vault, user *models.User) *gin.Engine {
	// A database handle without a host (Get is nil): an anonymous visitor's
	// page renders without a database, a signed-in one's does not.
	return newResourceRouterPG(t, restAPI, v, user, &cs.PG{})
}

// newResourceRouterPG is newResourceRouterAs on the database pg.
func newResourceRouterPG(t *testing.T, restAPI *httptest.Server, v *vault.Vault, user *models.User, pg *cs.PG) *gin.Engine {
	return newResourceRouterEn(t, restAPI, v, user, pg, nil)
}

// newResourceRouterEn is newResourceRouterPG with the enricher en (nil: none).
func newResourceRouterEn(t *testing.T, restAPI *httptest.Server, v *vault.Vault, user *models.User, pg *cs.PG, en *enrich.Enricher) *gin.Engine {
	return newResourceRouterPics(t, restAPI, v, user, pg, en, nil)
}

// newResourceRouterPics is newResourceRouterEn with pics erasing an upload's
// pictures (nil: no thumbnail bucket).
func newResourceRouterPics(t *testing.T, restAPI *httptest.Server, v *vault.Vault, user *models.User, pg *cs.PG, en *enrich.Enricher, pics uploads.PictureEraser) *gin.Engine {
	return newResourceRouterFlags(t, restAPI, v, user, pg, en, pics)
}

// newResourceRouterFlags is newResourceRouterPics with extra command-line
// flags. Every router has a cookie session, the language middleware (X-Lang,
// as the path-prefix middleware sets it) and a load queue, as serve.go does.
func newResourceRouterFlags(t *testing.T, restAPI *httptest.Server, v *vault.Vault, user *models.User, pg *cs.PG, en *enrich.Enricher, pics uploads.PictureEraser, flags ...string) *gin.Engine {
	t.Helper()
	return newResourceRouterGuest(t, restAPI, v, user, pg, en, pics, nil, flags...)
}

// newResourceRouterGuest is newResourceRouterFlags with the guest library
// (nil: none), as serve.go hands it to the links.
func newResourceRouterGuest(t *testing.T, restAPI *httptest.Server, v *vault.Vault, user *models.User, pg *cs.PG, en *enrich.Enricher, pics uploads.PictureEraser, guest *guestlib.Store, flags ...string) *gin.Engine {
	t.Helper()
	locales, err := filepath.Abs("../../locales")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	files := map[string]string{
		"templates/layouts/main.html": `{{ template "main" . }}`,
		"templates/views/index.html":  `{{ define "main" }}[home][err={{ .ErrKey }}][instruction={{ .Data.Instruction }}]{{ end }}`,
		"templates/views/resource/get.html": `{{ define "main" }}[resource][name={{ .Data.Resource.Name }}][movie={{ with .Data.Movie }}{{ .Title }}{{ end }}]` +
			`[upload={{ with .Data.Upload }}{{ .IsOwner }}/{{ .CanWrite }}/{{ .Saved }}{{ end }}][uname={{ with .Data.Upload }}{{ .Name }}{{ end }}]` +
			`[unknown={{ with .Data.Upload }}{{ .VaultUnknown }}{{ end }}][unpaid={{ with .Data.Upload }}{{ .UnpaidPledge }}{{ end }}]` +
			`[incomplete={{ with .Data.Upload }}{{ .Incomplete }}{{ end }}]` +
			`[required={{ with .Data.VaultPledgeAddForm }}{{ printf "%.2f" .Required }}{{ end }}]` +
			`[pledgeEmpty={{ with .Data.VaultPledgeAddForm }}{{ .UploadEmpty }}{{ end }}]` +
			`[pledgeIncomplete={{ with .Data.VaultPledgeAddForm }}{{ .UploadIncomplete }}{{ end }}]` +
			`[pledgeStatus={{ with .Data.VaultPledgeAddForm }}{{ .Status }}{{ end }}][stored={{ .Data.VaultStored }}]` +
			`[state={{ with .Data.TorrentStatus }}{{ .State }}{{ end }}]` +
			`[demo={{ with .Data.Demo }}{{ .Kind }}:{{ .Credit }}{{ end }}]` +
			`[collect={{ with .Data.Resource.Collect }}{{ len .All }}/{{ len .In }}/{{ .ErrKey }}/{{ .Name }}/{{ .Open }}{{ end }}]` +
			`{{ if .Data.Resource.InLibrary }}[inlibrary]{{ end }}` +
			`{{ with .Data.NextDownload.Main }}[download={{ .Key }}]{{ end }}{{ with .Data.NextVideoEnd.Main }}[videoend={{ .Key }}]{{ end }}{{ end }}`,
		"templates/views/resource/private.html": `{{ define "main" }}[private][key={{ .Data.Key }}][signin={{ .Data.SignIn }}][upload={{ .Data.Upload }}][vault={{ .Data.VaultKept }}][target={{ .Data.Target }}]{{ end }}`,
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"templates/partials", "templates/views/resource"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)

	u, err := url.Parse(restAPI.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(u.Host)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range append(nextstep.RegisterFlags(api.RegisterFlags(nil)), common.RegisterFlags(nil)...) {
		f.Apply(fs)
	}
	// Explicit values for everything the environment could otherwise fill
	// in: the flags read their env vars on Apply, and a developer shell with
	// RAPIDAPI_HOST set would send these requests to the real API.
	if err := fs.Parse(append([]string{
		"--webtor-rest-api-host", host,
		"--webtor-rest-api-port", port,
		"--webtor-rest-api-secure=false",
		"--rapidapi-host", "",
		"--rapidapi-key", "",
		"--" + common.SessionSecretFlag, "test-secret",
	}, flags...)); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(web.NoindexDefault(false))
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test secret"))))
	i18nSvc := i18n.New(os.DirFS(locales))
	r.Use(i18n.GinMiddleware(i18nSvc))
	if user != nil {
		r.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), auth.UserContext{}, user))
		})
	}
	re := multitemplate.NewRenderer()
	r.HTMLRender = re
	tm := template.NewManager[*web.Context](re)
	apiSvc := api.New(c, restAPI.Client())
	queues := job.NewQueues(&job.NilStorage{})
	jobs := j.New(c, queues, tm, apiSvc, &enrich.Enricher{}, i18nSvc, nil, nil, nil, nil, nil, nil)
	// Whether any load job was ever queued on this router.
	r.GET("/test/loads", func(c *gin.Context) {
		_, ok := queues.Get("load")
		c.String(http.StatusOK, strconv.FormatBool(ok))
	})
	// Where the load job :id sent the browser at its end, "" for nowhere.
	r.GET("/test/redirect/:id", func(c *gin.Context) {
		loc := ""
		if q, ok := queues.Get("load"); ok {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
			defer cancel()
			items, _, _ := q.Log(ctx, c.Param("id"))
			for i := range items {
				if i.Level == job.Redirect {
					loc = i.Location
				}
			}
		}
		c.String(http.StatusOK, loc)
	})
	links := session.NewResourceLinks(c)
	links.Guest = guest
	RegisterHandler(c, r, tm, apiSvc, jobs, pg, v, en, nil, pics, links, common.DemoExamples(c), nil,
		onboarding.New(pg, false, nil, true), &nextstep.Switches{Download: c.Bool("next-step-download"), VideoEnd: c.Bool("next-step-video-end")})
	index.RegisterHandler(r, tm, nil)
	if err := tm.Init(); err != nil {
		t.Fatal(err)
	}
	return r
}

// A resource URL that names nothing answers 404 with the home page itself --
// the reason above the form -- and stays noindex. It used to be a 302 to /?err=,
// i.e. a 200 home page, which is why dead hash links could never leave the
// search indexes.
func TestResourceGet_NamesNothing_Is404HomePage(t *testing.T) {
	restAPI, seen := fakeRestAPI(t)
	r := newResourceRouter(t, restAPI)

	cases := []struct {
		path string
		key  string
	}{
		// Not an ID at all: no run of five hex digits, rest-api is never asked.
		{"/wp-login.php", "error.invalid_resource"},
		{"/library", "error.invalid_resource"},
		{"/this-page-does-not-exist", "error.invalid_resource"},
		{"/index.html", "error.invalid_resource"},
		// An ID nobody has: a share link whose torrent is gone.
		{"/" + hashMissing, "error.not_found"},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404 (Location %q)", tc.path, w.Code, w.Header().Get("Location"))
		}
		if got := w.Header().Get("X-Robots-Tag"); !strings.HasPrefix(got, "noindex") {
			t.Errorf("%s: X-Robots-Tag %q, want noindex", tc.path, got)
		}
		// The home page of whoever asked: never kept by a shared cache.
		if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
			t.Errorf("%s: Cache-Control %q, want private, no-store", tc.path, got)
		}
		body := w.Body.String()
		if !strings.Contains(body, "[home][err="+tc.key+"]") {
			t.Errorf("%s: body %q, want the home page with %s", tc.path, body, tc.key)
		}
		// The home form carries the instruction in a hidden field; the
		// path of a dead URL must not become one.
		if !strings.Contains(body, "[instruction=]") {
			t.Errorf("%s: body %q, want an empty instruction", tc.path, body)
		}
	}
	for _, p := range seen() {
		if p != "/resource/"+hashMissing {
			t.Errorf("rest-api asked for %s: an invalid ID must not reach it", p)
		}
	}
}

// The async navigation (data-async links, X-Requested-With) renders whatever
// body comes back, whatever the status: the dead link still shows the page.
func TestResourceGet_NamesNothing_AsyncGetsTheFragment(t *testing.T) {
	restAPI, _ := fakeRestAPI(t)
	r := newResourceRouter(t, restAPI)

	req := httptest.NewRequest(http.MethodGet, "/"+hashMissing, nil)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("X-Layout", `{{ template "main" . }}`)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", w.Code)
	}
	if !strings.Contains(w.Body.String(), `<template data-async-fragment="main">[home][err=error.not_found]`) {
		t.Errorf("body %q, want the main fragment of the home page", w.Body.String())
	}
}

func TestResourceGet_NamesNothing_JSON(t *testing.T) {
	restAPI, _ := fakeRestAPI(t)
	r := newResourceRouter(t, restAPI)

	req := httptest.NewRequest(http.MethodGet, "/"+hashMissing, nil)
	req.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", w.Code)
	}
	var got map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	if got["status"] != "error" || got["message"] != "error.not_found" {
		t.Errorf("body %v, want status=error message=error.not_found", got)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("Cache-Control %q, want private, no-store", cc)
	}
}

// What stays a redirect: a refused resource (its policy is separate), a
// failure on our side (says nothing about the URL), and every form error --
// the POST and the magnet GET that shares its handler.
func TestResourceGet_OtherFailuresStillRedirect(t *testing.T) {
	restAPI, _ := fakeRestAPI(t)
	r := newResourceRouter(t, restAPI)

	cases := []struct {
		method, path, form string
		key                string
	}{
		{http.MethodGet, "/" + hashBanned, "", "error.forbidden"},
		{http.MethodGet, "/" + hashBroken, "", "error.generic"},
		{http.MethodPost, "/", "resource=not+a+magnet", "error.free_text"},
		{http.MethodGet, "/magnet:?xt=urn:btih:zz", "", "error.magnet_invalid"},
	}
	for _, tc := range cases {
		var req *http.Request
		if tc.form != "" {
			req = httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.form))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			req = httptest.NewRequest(tc.method, tc.path, nil)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusFound {
			t.Errorf("%s %s: status %d, want 302", tc.method, tc.path, w.Code)
			continue
		}
		loc, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		if loc.Path != "/" || loc.Query().Get("err") != tc.key || loc.Query().Get("status") != "error" {
			t.Errorf("%s %s: Location %q, want /?err=%s&status=error", tc.method, tc.path, loc, tc.key)
		}
	}
}

// Keep the fixture hashes honest: the handler only calls rest-api for an ID
// that passes the hex check, so a fixture that does not would silently test
// the invalid branch instead.
func TestResourceGet_FixtureHashesAreHashes(t *testing.T) {
	for _, h := range []string{hashMissing, hashBanned, hashBroken} {
		if len(h) != 40 || common.SHA1R.FindString(h) != h {
			t.Errorf("%s is not a 40-hex infohash", h)
		}
	}
}

// A pasted infohash one character short is a form error like the others -- a
// redirect back to the form -- and its numbers go with it, for the sentence
// "it has 39 characters, a full one has 40".
func TestPostHashOfTheWrongLengthSaysSo(t *testing.T) {
	restAPI, seen := fakeRestAPI(t)
	r := newResourceRouter(t, restAPI)

	const hash = "13579bdf02468ace13579bdf02468ace13579bdf"
	for _, tc := range []struct{ query, count, full string }{
		{hash[:39], "39", "40"},
		{hash + "f", "41", "40"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("resource="+tc.query))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Return-Url", "/magnet-to-torrent")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusFound {
			t.Fatalf("%s: status %d, want 302", tc.query, w.Code)
		}
		loc, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		q := loc.Query()
		if loc.Path != "/magnet-to-torrent" || q.Get("err") != "error.hash_length" || q.Get("err_count") != tc.count || q.Get("err_full") != tc.full {
			t.Errorf("%s: Location %q, want /magnet-to-torrent?err=error.hash_length&err_count=%s&err_full=%s", tc.query, loc, tc.count, tc.full)
		}
	}
	if s := seen(); len(s) != 0 {
		t.Errorf("rest-api asked for %v: a refused input must not reach it", s)
	}
}
