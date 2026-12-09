package resource

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
)

// demoPage is the page example of the routers below, with a CC BY credit.
var demoPage = common.DemoExample{Kind: "page", URL: "https://example.org/details/one",
	Credit: "© Example · CC BY 4.0", License: "https://creativecommons.org/licenses/by/4.0/"}

// The form's add is the demo menu's when it posts a demo example's link
// exactly, as the menu does, and picks nothing: a page's other torrents are
// not the example. Its load then signs the resource it gets as that
// example's (jobs resourcePath).
func TestDemoKeyOnlyForTheMenusLink(t *testing.T) {
	s := &Handler{useDirectLinks: true, demos: []common.DemoExample{demoPage, {Kind: "torrent", URL: "magnet:?xt=urn:btih:" + demoHash}}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	for name, tc := range map[string]struct {
		args *PostArgs
		want string
	}{
		"the menu's page":         {&PostArgs{Query: demoPage.URL, Link: true}, demoPage.Key()},
		"spaces around":           {&PostArgs{Query: " " + demoPage.URL + "\n", Link: true}, demoPage.Key()},
		"picked one of its links": {&PostArgs{Query: demoPage.URL, Link: true, Pick: linkHash}, ""},
		"another page":            {&PostArgs{Query: demoPage.URL + "/other", Link: true}, ""},
		"not a link":              {&PostArgs{Query: "magnet:?xt=urn:btih:" + demoHash}, ""},
	} {
		if got := s.loadArgs(c, tc.args).Demo; got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// A demo example's page has no ads and says the example's credit under the
// header, linked to its licence; any other page has its ads and no credit.
func TestDemoPageHasNoAdsAndItsCredit(t *testing.T) {
	tpl := resourceTemplates(t)
	if _, err := tpl.Parse(`{{ define "get_ads" }}[ads]{{ end }}`); err != nil {
		t.Fatal(err)
	}
	page := func(demo *common.DemoExample) string {
		gd := intentPage("", false)
		gd.Demo = demo
		ctx := pageContext("en", gd)
		ctx.Claims = &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 0}}, Claims: &proto.Claims{Site: &proto.Site{NoAds: false}}}
		return execute(t, tpl, "main", ctx)
	}
	credit := `<p class="mb-4 text-xs text-w-muted" data-demo-credit><a href="https://creativecommons.org/licenses/by/4.0/" rel="license noopener" target="_blank" class="hover:underline">© Example · CC BY 4.0</a></p>`
	if out := page(&demoPage); strings.Contains(out, "[ads]") || !strings.Contains(out, credit) {
		t.Errorf("a demo example's page: ads %v, credit %v", strings.Contains(out, "[ads]"), strings.Contains(out, credit))
	}
	plain := demoPage
	plain.License = ""
	if out := page(&plain); !strings.Contains(out, `data-demo-credit>© Example · CC BY 4.0</p>`) {
		t.Error("a credit without a licence: not said as plain text")
	}
	if out := page(&common.DemoExample{Kind: "torrent"}); strings.Contains(out, "[ads]") || strings.Contains(out, "data-demo-credit") {
		t.Error("a demo example without a credit: ads or an empty credit line")
	}
	if out := page(nil); !strings.Contains(out, "[ads]") || strings.Contains(out, "data-demo-credit") {
		t.Error("another page: no ads, or a credit")
	}
}

// The demo token on a link's redirect marks its resource as the example's
// for this session: the page answers 302 without the token, and from then
// on the page, in this session, is the example's. A forged token, one for
// another resource or one of no example configured does nothing, nor does
// the token in another session. DEMO_MAGNET's torrent is a demo for anyone.
func TestDemoPageFromItsToken(t *testing.T) {
	ex := `[{"kind":"page","url":"` + demoPage.URL + `","credit":"` + demoPage.Credit + `","license":"` + demoPage.License + `"}]`
	r := linksRouterPG(t, false, nil, &cs.PG{}, "--"+common.DemoExamplesFlag, ex)
	demoOf := func(w interface{ String() string }) string {
		s := w.String()
		i := strings.Index(s, "[demo=")
		if i < 0 {
			t.Fatalf("no [demo=] in %q", s)
		}
		return s[i+len("[demo=") : i+strings.Index(s[i:], "]")]
	}
	sign := func(secret, id, key string) string {
		tok, err := session.SignDemo(secret, id, key, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	want := "page:" + demoPage.Credit
	opened, cookie := followOwn(t, r, "/"+linkHash+"?demo="+sign("test-secret", linkHash, demoPage.Key()), "/"+linkHash, "")
	if got := demoOf(opened.Body); got != want {
		t.Errorf("with its token: demo %q, want %q", got, want)
	}
	if got := demoOf(do(r, http.MethodGet, "/"+linkHash, cookie, page).Body); got != want {
		t.Errorf("again in the session: demo %q, want %q", got, want)
	}
	if got := demoOf(do(r, http.MethodGet, "/"+linkHash, "", page).Body); got != "" {
		t.Errorf("another session: demo %q", got)
	}
	for name, tok := range map[string]string{
		"forged":           sign("another-secret", linkHash, demoPage.Key()),
		"another resource": sign("test-secret", demoHash, demoPage.Key()),
		"no such example":  sign("test-secret", linkHash, common.DemoExample{URL: "https://example.org/other"}.Key()),
	} {
		if opened, _ := followOwn(t, r, "/"+linkHash+"?demo="+tok, "/"+linkHash, ""); demoOf(opened.Body) != "" {
			t.Errorf("%s token: demo %q", name, demoOf(opened.Body))
		}
	}
	if got := demoOf(do(r, http.MethodGet, "/"+demoHash, "", page).Body); got != "torrent:" {
		t.Errorf("DEMO_MAGNET's torrent: demo %q, want torrent:", got)
	}
}
