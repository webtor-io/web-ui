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
// host of this visitor's submit carries the file as a hidden input and
// data-redirect-hash="action=stream", which progressLog.js puts on the
// redirect: ?file=...#action=stream, the resource view's own deep link
// (continue-watching's). Never the load job, whose log is replayed to
// whoever loads the same torrent in the same language.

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
	if a := bindPost(t, map[string]string{"autoplay": "1", "play": "/Sample/Sample.mp4"}); !a.Autoplay || a.Play != "/Sample/Sample.mp4" {
		t.Errorf("a demo item's submit: Autoplay %v Play %q", a.Autoplay, a.Play)
	}
	if a := bindPost(t, map[string]string{"autoplay": "1"}); !a.Autoplay || a.Play != "" {
		t.Errorf("autoplay without a file: Autoplay %v Play %q", a.Autoplay, a.Play)
	}
	for _, f := range []map[string]string{
		{}, {"autoplay": "true"}, {"autoplay": "0"}, {"play": "/Sample/Sample.mp4"},
	} {
		if a := bindPost(t, f); a.Autoplay || a.Play != "" {
			t.Errorf("%v: Autoplay %v Play %q, want neither", f, a.Autoplay, a.Play)
		}
	}
	// A file that is not a path from the root is dropped, autoplay stays:
	// the page then plays its own choice of file.
	for _, p := range []string{"Sample.mp4", "/a\nb.mp4", "/" + strings.Repeat("a", 512)} {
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
	stubTemplates(t, tpl, "hero_backdrop", "hero_snow", "hero_wave", "onboarding_checklist", "continue_watching", "discover", "promo", "about", "private/refusal", "upload/log", "gift/strips", "reward/strip")
	j := &job.Job{ID: "j1", Queue: "load"}
	host := func(args *PostArgs) string {
		main := execute(t, tpl, "main", &w.Context{Lang: "en", Data: newPostData(j, args)})
		i := strings.Index(main, "data-async-progress-log=")
		if i < 0 {
			t.Fatal("no log host")
		}
		return main[i : i+strings.Index(main[i:], `<div class="pt-3`)]
	}
	const auto = ` data-redirect-hash="action=stream">`
	if h := host(&PostArgs{Autoplay: true, Play: "/Sample/Sample.mp4"}); strings.Count(h, auto) != 1 ||
		!strings.Contains(h, `<input type="hidden" name="file" value="/Sample/Sample.mp4" />`) {
		t.Errorf("autoplay with a file: the host does not carry both\n%s", h)
	}
	if h := host(&PostArgs{Autoplay: true}); strings.Count(h, auto) != 1 || strings.Contains(h, `name="file"`) {
		t.Errorf("autoplay alone: want the fragment and no file\n%s", h)
	}
	if h := host(&PostArgs{}); strings.Contains(h, "data-redirect-hash") || strings.Contains(h, `name="file"`) || strings.Contains(h, "autoplay") {
		t.Errorf("an ordinary submit starts playing\n%s", h)
	}
}
