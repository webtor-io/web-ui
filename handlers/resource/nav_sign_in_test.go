package resource

import (
	"html"
	"html/template"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/handlers/index"
	"github.com/webtor-io/web-ui/services/auth"
	w "github.com/webtor-io/web-ui/services/web"
)

// The navbar's Sign in, burger and desktop alike, names its source and comes
// back to the page it was clicked on; on a sign-in page it keeps the way back
// /login already holds. html/template writes the & as &amp;.
func TestNavSignInNamesNavAndThePage(t *testing.T) {
	tpl, err := template.New("nav.html").Funcs(intentFuncs(t)).ParseFiles("../../templates/partials/nav.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	stubTemplates(t, tpl, "lang_suggest_banner", "open_instance_banner")
	// On /login both language switchers link /…/login too, with data-lang:
	// they are not sign-in links.
	signIn := regexp.MustCompile(`<a\s[^>]*href="([^"]*/login[^"]*)"[^>]*>`)
	nav := func(lang, path string, u *auth.User) []*url.URL {
		out := execute(t, tpl, "nav", &w.Context{Lang: lang, Path: path, User: u, Data: &index.Data{}})
		var links []*url.URL
		for _, m := range signIn.FindAllStringSubmatch(out, -1) {
			if strings.Contains(m[0], "data-lang=") {
				continue
			}
			l, err := url.Parse(html.UnescapeString(m[1]))
			if err != nil {
				t.Fatal(err)
			}
			links = append(links, l)
		}
		return links
	}
	const hash = "/0123456789abcdef0123456789abcdef01234567"
	links := nav("ru", hash, &auth.User{})
	if len(links) != 2 {
		t.Fatalf("resource page: %d sign-in links, want 2", len(links))
	}
	for _, l := range links {
		if l.Path != "/ru/login" || l.Query().Get("from") != "nav" || l.Query().Get("return-url") != "/ru"+hash {
			t.Errorf("resource page: %s", l)
		}
	}
	for _, path := range []string{"/login", "/logout"} {
		links := nav("en", path, &auth.User{})
		if len(links) != 2 {
			t.Fatalf("%s: %d sign-in links, want 2", path, len(links))
		}
		for _, l := range links {
			if l.Query().Get("from") != "nav" || l.Query().Has("return-url") {
				t.Errorf("%s: %s", path, l)
			}
		}
	}
	if n := len(nav("ru", hash, signedIn)); n != 0 {
		t.Errorf("signed in: %d sign-in links, want 0", n)
	}
}

// The New Year tree by the navbar logo is there in season, on any page, and
// gone out of it.
func TestNavNewYearTree(t *testing.T) {
	for _, season := range []bool{true, false} {
		funcs := intentFuncs(t)
		funcs["newYear"] = func() bool { return season }
		tpl, err := template.New("nav.html").Funcs(funcs).ParseFiles("../../templates/partials/nav.html")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		stubTemplates(t, tpl, "lang_suggest_banner", "open_instance_banner")
		out := execute(t, tpl, "nav", &w.Context{Lang: "en", Path: "/profile", User: &auth.User{}})
		if got := strings.Contains(out, `class="logo-ny `); got != season {
			t.Errorf("season %v: tree = %v", season, got)
		}
	}
}
