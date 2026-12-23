package resource

import (
	"html/template"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/webtor-io/web-ui/services/auth"
	w "github.com/webtor-io/web-ui/services/web"
)

// The nav of a guest with saved torrents links the library with their number,
// in the desktop bar and in the burger; with none, or signed in, it is as
// before. The strip after the merge says how many moved.
func TestNavGuestLibraryAndMergedStrip(t *testing.T) {
	funcs := intentFuncs(t)
	funcs["asset"] = func(name string) template.HTML { return template.HTML("<!--" + name + "-->") }
	tpl, err := template.New("nav.html").Funcs(funcs).ParseFiles(
		"../../templates/partials/nav.html", "../../templates/partials/guest_library/merged.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	// ctx is a request whose guest library holds saved torrents, or whose
	// merge moved merged of them.
	ctx := func(lang string, u *auth.User, saved, merged int) *w.Context {
		gc, _ := gin.CreateTestContext(httptest.NewRecorder())
		gc.Request = httptest.NewRequest("GET", "/", nil)
		w.SetGuestLibraryCounter(gc, func() int { return saved })
		w.SetGuestLibraryMerged(gc, merged)
		c := w.NewContext(gc)
		c.Lang, c.User = lang, u
		return c
	}

	link := regexp.MustCompile(`(?s)<a [^>]*href="/lib/"[^>]*>.*?</a>`)
	tag := regexp.MustCompile(`<[^>]*>`)
	for _, tc := range []struct {
		name  string
		u     *auth.User
		saved int
		want  []string // the text of each link, the desktop's and the burger's
	}{
		{"three saved", &auth.User{}, 3, []string{"Library 3", "Library 3"}},
		{"nothing saved", &auth.User{}, 0, nil},
		{"signed in", signedIn, 3, []string{"Library", "Library"}},
	} {
		out := execute(t, tpl, "nav", ctx("en", tc.u, tc.saved, 0))
		var got []string
		for _, a := range link.FindAllString(out, -1) {
			if strings.Contains(a, "badge") != (tc.name == "three saved") {
				t.Errorf("%s: badge in %s", tc.name, a)
			}
			got = append(got, strings.Join(strings.Fields(tag.ReplaceAllString(a, " ")), " "))
		}
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%s: links %q, want %q", tc.name, got, tc.want)
		}
	}

	strip := execute(t, tpl, "guest_library/merged", ctx("ru", signedIn, 0, 3))
	for _, want := range []string{
		"Готово: 3 торрента из этого браузера теперь в вашем аккаунте",
		`role="status"`,
		"mt-[72px]", // under the fixed navbar
		`data-umami-impression="guest-library-merged"`, `data-umami-impression-n="3"`,
		"<!--guest_library.js-->",
	} {
		if !strings.Contains(strip, want) {
			t.Errorf("strip: no %q:\n%s", want, strip)
		}
	}
	if strip := execute(t, tpl, "guest_library/merged", ctx("ru", signedIn, 0, 0)); strings.TrimSpace(strip) != "" {
		t.Errorf("a strip without a merge:\n%s", strip)
	}
}
