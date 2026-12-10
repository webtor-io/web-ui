package resource

import (
	"bytes"
	"html/template"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/webtor-io/web-ui/services/job"
	w "github.com/webtor-io/web-ui/services/web"
)

// A demo item starts playing once loaded (docs/links.md «Demo menu»). Its
// form posts autoplay=1 and, when the values name the file, play. The log
// host of this visitor's submit carries them as hidden inputs, which the
// redirect turns into ?autoplay=1&file=... (progressLog.js, the div-host
// path) -- never the load job, whose log is replayed to whoever loads the
// same torrent in the same language. The page, asked with ?autoplay=1 and
// a file to show, marks itself, and get.js presses Watch as it does for
// #action=stream.

func bindPost(t *testing.T, fields map[string]string) *PostArgs {
	t.Helper()
	gin.SetMode(gin.TestMode)
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	_ = mw.WriteField("resource", "magnet:?xt=urn:btih:"+intentHash)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/", &b)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = r
	args, err := (&Handler{}).bindArgs(c)
	if err != nil {
		t.Fatalf("%v: %v", fields, err)
	}
	return args
}

func TestBindArgsReadsAutoplay(t *testing.T) {
	if a := bindPost(t, map[string]string{"autoplay": "1", "play": "/Sintel/Sintel.mp4"}); !a.Autoplay || a.Play != "/Sintel/Sintel.mp4" {
		t.Errorf("a demo item's submit: Autoplay %v Play %q", a.Autoplay, a.Play)
	}
	if a := bindPost(t, map[string]string{"autoplay": "1"}); !a.Autoplay || a.Play != "" {
		t.Errorf("autoplay without a file: Autoplay %v Play %q", a.Autoplay, a.Play)
	}
	for _, f := range []map[string]string{
		{}, {"autoplay": "true"}, {"autoplay": "0"}, {"play": "/Sintel/Sintel.mp4"},
	} {
		if a := bindPost(t, f); a.Autoplay || a.Play != "" {
			t.Errorf("%v: Autoplay %v Play %q, want neither", f, a.Autoplay, a.Play)
		}
	}
	// A file that is not a path from the root is dropped, autoplay stays:
	// the page then plays its own choice of file.
	for _, p := range []string{"Sintel.mp4", "/a\nb.mp4", "/" + strings.Repeat("a", 512)} {
		if a := bindPost(t, map[string]string{"autoplay": "1", "play": p}); !a.Autoplay || a.Play != "" {
			t.Errorf("play %q: Autoplay %v Play %q", p, a.Autoplay, a.Play)
		}
	}
}

func TestProgressHostCarriesAutoplay(t *testing.T) {
	tpl, err := template.New("index.html").Funcs(intentFuncs(t)).ParseFiles(
		"../../templates/views/index.html",
		"../../templates/partials/load/progress.html",
		"../../templates/partials/job_log.html",
		"../../templates/partials/about/heading.html",
	)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	stubTemplates(t, tpl, "hero_backdrop", "hero_wave", "onboarding_checklist", "continue_watching", "discover", "promo", "about", "private/refusal", "upload/log")
	j := &job.Job{ID: "j1", Queue: "load"}
	host := func(args *PostArgs) string {
		main := execute(t, tpl, "main", &w.Context{Lang: "en", Data: newPostData(j, args)})
		i := strings.Index(main, "data-async-progress-log=")
		if i < 0 {
			t.Fatal("no log host")
		}
		return main[i : i+strings.Index(main[i:], `<div class="pt-3`)]
	}
	const auto = `<input type="hidden" name="autoplay" value="1" />`
	if h := host(&PostArgs{Autoplay: true, Play: "/Sintel/Sintel.mp4"}); !strings.Contains(h, auto) ||
		!strings.Contains(h, `<input type="hidden" name="file" value="/Sintel/Sintel.mp4" />`) {
		t.Errorf("autoplay with a file: the host does not carry both\n%s", h)
	}
	if h := host(&PostArgs{Autoplay: true}); !strings.Contains(h, auto) || strings.Contains(h, `name="file"`) {
		t.Errorf("autoplay alone: want autoplay and no file\n%s", h)
	}
	if h := host(&PostArgs{}); strings.Contains(h, `name="autoplay"`) || strings.Contains(h, `name="file"`) {
		t.Errorf("an ordinary submit carries autoplay\n%s", h)
	}
}

func TestBindGetArgsReadsAutoplay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	bind := func(query string) *GetArgs {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/"+intentHash+query, nil)
		c.Params = gin.Params{{Key: "resource_id", Value: intentHash}}
		args, err := (&Handler{}).bindGetArgs(c)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return args
	}
	if !bind("?file=%2FSintel%2FSintel.mp4&autoplay=1").Autoplay {
		t.Error("?autoplay=1: not read")
	}
	for _, q := range []string{"", "?autoplay=", "?autoplay=true", "?autoplay=0"} {
		if bind(q).Autoplay {
			t.Errorf("%q: Autoplay, want none", q)
		}
	}
}

func TestResourcePageMarksAutoplay(t *testing.T) {
	tpl := resourceTemplates(t)
	page := func(gd *GetData) string { return execute(t, tpl, "main", pageContext("en", gd)) }
	const mark = `data-autoplay`
	on := intentPage("", true)
	on.Args.Autoplay = true
	if out := page(on); strings.Count(out, mark) != 1 {
		t.Errorf("?autoplay=1 with a file: %d marks, want 1", strings.Count(out, mark))
	}
	if out := page(intentPage("", true)); strings.Contains(out, mark) {
		t.Error("no ?autoplay=1: marked")
	}
	noFile := intentPage("", true)
	noFile.Args.Autoplay = true
	noFile.List, noFile.Item = nil, nil
	if out := page(noFile); strings.Contains(out, mark) {
		t.Error("nothing to play: marked")
	}
}
