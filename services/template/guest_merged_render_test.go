package template_test

import (
	html "html/template"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
)

// An ordinary sign-in ends in an async navigation (app/auth/processAuth.js
// clicks a link to main), and it is that request that moves the guest library:
// its answer has to carry the strip, which sits outside #main, and the next
// answer has to take it away. The requests here are the ones the layout's #main
// makes, over the real partials.
func TestGuestMergedStripFollowsAsyncNavigation(t *testing.T) {
	t.Chdir("../..")
	layout, err := os.ReadFile("templates/layouts/main.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(layout), `<div id="guest-library-merged" role="status">{{ template "guest_library/merged" $ }}</div>`) {
		t.Error("the strip is not in its slot #guest-library-merged, a live region there before its text is")
	}
	main := regexp.MustCompile(`<main id="main"[^>]*>`).FindString(string(layout))
	m := regexp.MustCompile("data-async-update-guestmerged=\"{{`(.*?)`}}\"").FindStringSubmatch(main)
	if m == nil {
		t.Fatalf("#main does not ask for the strip: %s", main)
	}

	gin.SetMode(gin.TestMode)
	tm := appManager().
		WithHelper(i18n.NewHelper(i18n.New(os.DirFS("locales")))).
		WithFuncs(template.FuncMap{"asset": func(p string) html.HTML { return html.HTML("[asset:" + p + "]") }})
	tm.MustRegisterViews("auth/*")
	fragment := func(merged int, step bool) string {
		t.Helper()
		rec := xhr(tm, "auth/logout", map[string]string{"X-Layout": `page`, "X-Update-guestmerged": m[1]},
			func(c *gin.Context) {
				if merged > 0 {
					web.SetGuestLibraryMerged(c, merged, step)
				}
			})
		f := regexp.MustCompile(`(?s)<template data-async-fragment="guestmerged">(.*?)</template>`).FindStringSubmatch(rec.Body.String())
		if rec.Code != http.StatusOK || f == nil {
			t.Fatalf("%d, no guestmerged fragment: %s", rec.Code, rec.Body.String())
		}
		return f[1]
	}
	strip := fragment(3, false)
	for _, want := range []string{
		"Done: 3 torrents from this browser are now in your account",
		`data-umami-impression="guest-library-merged"`, `data-umami-impression-n="3"`,
		"[asset:guest_library.js]",
	} {
		if !strings.Contains(strip, want) {
			t.Errorf("the answer that merged: no %q:\n%s", want, strip)
		}
	}
	if strings.Contains(strip, "role=") {
		t.Errorf("the strip is a live region of its own, inside the slot's:\n%s", strip)
	}
	// The account's first torrents: the script looks for the mark (celebrate).
	if strings.Contains(strip, "data-step-done") || !strings.Contains(fragment(3, true), " data-step-done>") {
		t.Error("the mark of a finished step is not on the strip of that merge alone")
	}
	// The script runs with its parent as this (lib/av.js), so it sits inside.
	if strings.Index(strip, "[asset:") > strings.LastIndex(strip, "</div>") {
		t.Errorf("the script is outside the strip:\n%s", strip)
	}
	if strip := fragment(0, false); strip != "" {
		t.Errorf("an answer without a merge: %q, want empty", strip)
	}
}
