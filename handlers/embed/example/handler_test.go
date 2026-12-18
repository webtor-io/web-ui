package example

import (
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-contrib/multitemplate"
	"github.com/gin-gonic/gin"
	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/embed"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
)

const (
	testHash    = "13579bdf02468ace13579bdf02468ace13579bdf"
	testMagnet  = "magnet:?xt=urn:btih:" + testHash
	testTorrent = "https://example.org/sample.torrent"
	testFile    = "/Sample/sample.mp4"
	testIMDB    = "tt0000001"
)

// inTemplates runs the test in a directory holding the real example views and
// their layout, and nothing else: the views are what is checked, the rest of
// the site's partials would need every helper of the site.
func inTemplates(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	views, err := filepath.Glob("../../../templates/views/embed/example/*.html")
	if err != nil || len(views) == 0 {
		t.Fatalf("no example views: %v", err)
	}
	files := map[string]string{"../../../templates/layouts/embed/example.html": "templates/layouts/embed/example.html"}
	for _, v := range views {
		files[v] = "templates/views/embed/example/" + filepath.Base(v)
	}
	for from, to := range files {
		b, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, to)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
}

// router is /embed/example as serve.go mounts it, with the real web.Helper
// reading args.
func router(t *testing.T, args ...string) *gin.Engine {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range embed.RegisterFlags(common.RegisterFlags(nil)) {
		f.Apply(fs)
	}
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	gin.SetMode(gin.TestMode)
	re := multitemplate.NewRenderer()
	tm := template.NewManager[*web.Context](re).WithHelper(web.NewHelper(c, nil, nil))
	r := gin.New()
	r.HTMLRender = re
	RegisterHandler(c, r, tm)
	if err := tm.Init(); err != nil {
		t.Fatal(err)
	}
	return r
}

func get(r *gin.Engine, path string) (int, string) {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Code, w.Body.String()
}

// Without DEMO_MAGNET there is nothing to play: no examples at all.
func TestExamplesOffWithoutDemoMagnet(t *testing.T) {
	inTemplates(t)
	r := router(t, "--"+common.DemoTorrentFlag, testTorrent, "--"+common.DemoFileFlag, testFile, "--"+common.DemoIMDBIDFlag, testIMDB)
	for _, p := range []string{"/embed/example", "/embed/example/basic", "/embed/example/path"} {
		if code, _ := get(r, p); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, code)
		}
	}
}

// An example that needs a value the deployment did not give is neither
// listed nor served; each value turns on its own examples and no other.
func TestExamplesFollowTheirValues(t *testing.T) {
	inTemplates(t)
	gated := []string{"torrent_url", "path", "pwd_with_file", "imdb"}
	for _, tc := range []struct {
		name string
		args []string
		on   []string
	}{
		{"magnet alone", nil, nil},
		{"DEMO_TORRENT", []string{"--" + common.DemoTorrentFlag, testTorrent}, []string{"torrent_url"}},
		{"DEMO_FILE", []string{"--" + common.DemoFileFlag, testFile}, []string{"path", "pwd_with_file"}},
		{"DEMO_IMDB_ID", []string{"--" + common.DemoIMDBIDFlag, testIMDB}, []string{"imdb"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := router(t, append([]string{"--" + common.DemoMagnetFlag, testMagnet}, tc.args...)...)
			code, index := get(r, "/embed/example")
			if code != http.StatusOK {
				t.Fatalf("index: %d", code)
			}
			if code, _ := get(r, "/embed/example/basic"); code != http.StatusOK || !strings.Contains(index, `href="/embed/example/basic"`) {
				t.Errorf("basic: %d, listed %v", code, strings.Contains(index, `href="/embed/example/basic"`))
			}
			for _, name := range gated {
				want := false
				for _, o := range tc.on {
					want = want || o == name
				}
				listed := strings.Contains(index, `href="/embed/example/`+name+`"`)
				code, _ := get(r, "/embed/example/"+name)
				if listed != want || (code == http.StatusOK) != want || (!want && code != http.StatusNotFound) {
					t.Errorf("%s: listed %v, %d; want on=%v", name, listed, code, want)
				}
			}
		})
	}
}

// The examples play what the values say: DEMO_MAGNET in each (features
// included, once a magnet of its own), DEMO_FILE as the SDK's path and as
// pwd and file, DEMO_IMDB_ID, DEMO_TORRENT.
func TestExamplesRenderTheValues(t *testing.T) {
	inTemplates(t)
	r := router(t, "--"+common.DemoMagnetFlag, testMagnet, "--"+common.DemoTorrentFlag, testTorrent,
		"--"+common.DemoFileFlag, testFile, "--"+common.DemoIMDBIDFlag, testIMDB)
	for name, want := range map[string]string{
		"features":      testHash,
		"script":        testHash,
		"basic":         `src="` + testMagnet + `"`,
		"path":          `"path": "` + testFile + `"`,
		"pwd_with_file": `"pwd": "/Sample", "file": "sample.mp4"`,
		"imdb":          `"imdbId": "` + testIMDB + `"`,
		"torrent_url":   `src="` + testTorrent + `"`,
		"poster":        `/pub/webtor.jpg"`,
		"subtitles":     `/pub/example.ru.srt"`,
	} {
		code, body := get(r, "/embed/example/"+name)
		if code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("%s: %d, no %s in\n%s", name, code, want, body)
		}
	}
	if _, body := get(r, "/embed/example/features"); strings.Count(body, "btih:") != 1 {
		t.Errorf("features plays another magnet than DEMO_MAGNET:\n%s", body)
	}
}
