package index

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gin-contrib/multitemplate"
	"github.com/gin-gonic/gin"

	"github.com/webtor-io/web-ui/handlers/common"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/platforms"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
)

// newHomeRouter serves the index routes with a stand-in index view that
// prints what the real one branches on, so the test reads status, headers
// and the error key without the whole template set. The template manager
// resolves "templates/" against the working directory, hence the chdir.
func newHomeRouter(t *testing.T) *gin.Engine {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"templates/layouts/main.html": `{{ template "main" . }}`,
		"templates/views/index.html":  `{{ define "main" }}[err={{ .ErrKey }}][args={{ with .ErrArgs }}{{ .Count }}/{{ .Full }}{{ end }}][instruction={{ .Data.Instruction }}]{{ end }}`,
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
	if err := os.MkdirAll(filepath.Join(dir, "templates/partials"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(metrics.Middleware(), web.NoindexDefault(false))
	re := multitemplate.NewRenderer()
	r.HTMLRender = re
	tm := template.NewManager[*web.Context](re)
	RegisterHandler(r, tm, nil)
	if err := tm.Init(); err != nil {
		t.Fatal(err)
	}
	return r
}

func get(r *gin.Engine, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	return w
}

// The home page and the tool pages come back with ?err= after a failed form
// (web.RedirectWithErrorAndPath) and, until now, after every dead resource
// link. That URL is one visit's state: it must not be indexed, while the
// page itself stays indexable.
func TestHomeWithErrIsNoindex(t *testing.T) {
	r := newHomeRouter(t)
	tool := "/" + common.Tools[0].Url

	cases := []struct {
		target    string
		robots    string
		wantInBod string
	}{
		{"/", "index, follow", "[err=]"},
		{tool, "index, follow", "[err=]"},
		{"/?status=error&err=error.not_found&from=%2Fdeadbeef", "noindex", "[err=error.not_found]"},
		{tool + "?status=error&err=error.invalid_resource&from=%2F", "noindex", "[err=error.invalid_resource]"},
		// Not shown without status=error, but still an error-state URL.
		{"/?err=error.not_found", "noindex", "[err=]"},
		{"/?status=success&from=%2Fprofile", "index, follow", "[err=]"},
	}
	for _, tc := range cases {
		w := get(r, tc.target)
		if w.Code != http.StatusOK {
			t.Errorf("%s: status %d, want 200", tc.target, w.Code)
		}
		if got := w.Header().Get("X-Robots-Tag"); got != tc.robots {
			t.Errorf("%s: X-Robots-Tag %q, want %q", tc.target, got, tc.robots)
		}
		if !strings.Contains(w.Body.String(), tc.wantInBod) {
			t.Errorf("%s: body %q, want it to contain %q", tc.target, w.Body.String(), tc.wantInBod)
		}
	}
}

// error.hash_length comes back with its numbers next to ?err= (see
// web.RedirectWithErrorAndPath); the page reads them only alongside an error
// it shows, and only when they are numbers an infohash can have.
func TestHomeErrorCarriesItsNumbers(t *testing.T) {
	r := newHomeRouter(t)
	tool := "/" + common.Tools[0].Url
	cases := []struct{ target, want string }{
		{"/?status=error&err=error.hash_length&err_count=39&err_full=40&from=%2F", "[err=error.hash_length][args=39/40]"},
		{tool + "?status=error&err=error.hash_length&err_count=31&err_full=32&from=%2F", "[err=error.hash_length][args=31/32]"},
		{"/?status=error&err=error.free_text&from=%2F", "[err=error.free_text][args=]"},
		// forged or stray numbers are dropped
		{"/?status=error&err=error.hash_length&err_count=39&err_full=7&from=%2F", "[args=]"},
		{"/?status=error&err=error.hash_length&err_count=100000&err_full=40&from=%2F", "[args=]"},
		{"/?err_count=39&err_full=40", "[err=][args=]"},
	}
	for _, tc := range cases {
		w := get(r, tc.target)
		if !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: body %q, want it to contain %q", tc.target, w.Body.String(), tc.want)
		}
	}
}

// The home page says where it spent its time before rendering, so a slow
// load can be split in DevTools without the logs.
func TestHomeReportsServerTiming(t *testing.T) {
	st := get(newHomeRouter(t), "/").Header().Get("Server-Timing")
	for _, part := range []string{"mw;dur=", "db;dur=", "ctx;dur="} {
		if !strings.Contains(st, part) {
			t.Errorf("Server-Timing %q lacks %q", st, part)
		}
	}
}

// A platform page is served while the platform list has the platform. Off,
// its route stays registered and answers what an unknown /<id> answers: 404,
// the home page with error.invalid_resource, out of the index. On again, the
// page is back without a restart.
func TestPlatformPageFollowsTheList(t *testing.T) {
	saved := slices.Clone(common.Tools)
	// The platform pages go with the restored list; the filter AddPlatformPages
	// left behind reads nothing else.
	t.Cleanup(func() { common.Tools = saved })
	on := true
	common.AddPlatformPages([]platforms.Site{{Name: "example", Label: "Example", Slug: "example-video-downloader"}},
		func(string) bool { return on }, func(string, string, map[string]any) error { return nil })
	r := newHomeRouter(t)
	for _, tc := range []struct {
		on     bool
		status int
		body   string
		robots string
	}{
		{true, http.StatusOK, "[err=][args=][instruction=example-video-downloader]", "index, follow"},
		{false, http.StatusNotFound, "[err=error.invalid_resource]", "noindex"},
		{true, http.StatusOK, "[instruction=example-video-downloader]", "index, follow"},
	} {
		on = tc.on
		w := get(r, "/example-video-downloader")
		if w.Code != tc.status {
			t.Errorf("on=%v: status %d, want %d", tc.on, w.Code, tc.status)
		}
		if !strings.Contains(w.Body.String(), tc.body) {
			t.Errorf("on=%v: body %q, want it to contain %q", tc.on, w.Body.String(), tc.body)
		}
		if got := w.Header().Get("X-Robots-Tag"); got != tc.robots {
			t.Errorf("on=%v: X-Robots-Tag %q, want %q", tc.on, got, tc.robots)
		}
		if !tc.on && w.Header().Get("Cache-Control") != "private, no-store" {
			t.Errorf("on=false: Cache-Control %q, want private, no-store", w.Header().Get("Cache-Control"))
		}
	}
}
