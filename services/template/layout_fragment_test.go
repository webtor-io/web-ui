package template_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-contrib/multitemplate"
	"github.com/gin-gonic/gin"

	"github.com/webtor-io/web-ui/handlers/action"
	"github.com/webtor-io/web-ui/handlers/gift"
	"github.com/webtor-io/web-ui/handlers/library/helpers"
	"github.com/webtor-io/web-ui/handlers/resource"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/recommendations"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/stremio"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/turnstile"
	"github.com/webtor-io/web-ui/services/umami"
	"github.com/webtor-io/web-ui/services/web"
)

// xhr renders view through the manager's async path with the given layout
// headers and returns the recorded answer.
func xhr(tm *template.Manager[*web.Context], view string, headers map[string]string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.Request.Header.Set("X-Requested-With", "XMLHttpRequest")
	for k, v := range headers {
		c.Request.Header.Set(k, v)
	}
	tm.Build(view).WithLayout("main").HTML(http.StatusOK, web.NewContext(c))
	return rec
}

// A block asking a page it does not belong to for its fragment: the five
// pairs seen in production, on the real views and partials, with the snippets
// the real pages send (layouts/main.html #main, resource/get.html
// #torrent-status and #content). The view has no such template, so there is
// nothing to render and nothing of ours failed: 406, which lib/async.js turns
// into a document navigation, not 500. None of them is executed: the escaper
// refuses the name before a helper runs, so zero-value helpers are enough to
// parse the set.
func TestLayoutNamingAnotherPagesFragment(t *testing.T) {
	t.Chdir("../..")
	gin.SetMode(gin.TestMode)
	tm := template.NewManager[*web.Context](multitemplate.NewRenderer()).
		WithHelper(&web.Helper{}).
		WithHelper(&umami.Helper{}).
		WithHelper(&recommendations.Helper{}).
		WithHelper(&i18n.Helper{}).
		WithHelper(&turnstile.Helper{}).
		WithHelper(stremio.NewHelper()).
		WithHelper(&offer.Helper{}).
		WithHelper(helpers.NewStarsHelper()).
		WithHelper(helpers.NewMenuHelper()).
		WithHelper(helpers.NewSortHelper()).
		WithHelper(helpers.NewVideoContentHelper()).
		WithHelper(action.NewHelper()).
		WithHelper(resource.NewHelper("secret")).
		WithHelper(&gift.Helper{}).
		WithHelper(&reward.Helper{})
	for _, p := range []string{"*", "ext/*", "auth/*", "discover/*"} {
		tm.MustRegisterViews(p)
	}

	const (
		main    = `{{ template "main" . }}`
		status  = `{{ template "resource/status_inner" $ }}`
		content = `{{ template "resource/content" . }}`
	)
	for _, tc := range []struct {
		view    string
		headers map[string]string
	}{
		{"ext/magnet", map[string]string{"X-Layout": main}},
		{"auth/login", map[string]string{"X-Layout": status}},
		{"auth/callback", map[string]string{"X-Layout": status}},
		{"discover/index", map[string]string{"X-Layout": status}},
		{"index", map[string]string{"X-Layout": content}},
		// The same through an X-Update-* slot: #main's title on a page with no title.
		{"ext/magnet", map[string]string{"X-Update-Title": `{{ template "title" . }} | Webtor.io`}},
	} {
		rec := xhr(tm, tc.view, tc.headers)
		if rec.Code != http.StatusNotAcceptable {
			t.Errorf("%s %v: status %d, want 406; body %q", tc.view, tc.headers, rec.Code, rec.Body.String())
		}
	}
}

// What the 406 must not swallow: a fragment the view has, failing while it
// runs or refused by the escaper for anything but a missing name, is a fault
// of ours and stays 500. And the ordinary answer is untouched.
func TestLayoutFragmentFailingIsStill500(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"templates/layouts/main.html": `{{ template "main" . }}`,
		"templates/views/page.html":   `{{ define "main" }}[{{ boom }}]{{ end }}{{ define "ok" }}[ok]{{ end }}{{ define "open" }}<a href="{{ end }}`,
	} {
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
	tm := template.NewManager[*web.Context](multitemplate.NewRenderer()).
		WithFuncs(template.FuncMap{"boom": func() (string, error) { return "", os.ErrInvalid }})
	tm.MustRegisterViews("*")

	if rec := xhr(tm, "page", map[string]string{"X-Layout": `{{ template "main" . }}`}); rec.Code != http.StatusInternalServerError {
		t.Errorf("X-Layout: status %d, want 500", rec.Code)
	}
	if rec := xhr(tm, "page", map[string]string{"X-Layout": `{{ template "ok" . }}`, "X-Update-Title": `{{ template "main" . }}`}); rec.Code != http.StatusInternalServerError {
		t.Errorf("X-Update-Title: status %d, want 500", rec.Code)
	}
	// html/template's own *Error, another code (ErrEndContext).
	if rec := xhr(tm, "page", map[string]string{"X-Layout": `{{ template "open" . }}`}); rec.Code != http.StatusInternalServerError {
		t.Errorf("an escaping error: status %d, want 500", rec.Code)
	}
	rec := xhr(tm, "page", map[string]string{"X-Layout": `{{ template "ok" . }}`})
	if rec.Code != http.StatusOK || rec.Body.String() != `<template data-async-fragment="main">[ok]</template>` {
		t.Errorf("a fragment the view has: %d %q", rec.Code, rec.Body.String())
	}
	// Whatever answers under the page's URL to a script must not be what the
	// browser restores a tab from.
	for name, layout := range map[string]string{"a fragment": "ok", "a failure": "main", "a missing one": "nothing"} {
		if got := xhr(tm, "page", map[string]string{"X-Layout": `{{ template "` + layout + `" . }}`}).Header().Get("Cache-Control"); got != "private, no-store" {
			t.Errorf("%s: Cache-Control %q, want private, no-store", name, got)
		}
	}
}
