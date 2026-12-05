package resource

import (
	"context"
	"flag"
	"html/template"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
)

const linkPageID = "a71016d624820123456789abcdef0123456789ab"

// A link's page says it is one and where it comes from — the host, never the
// address — has no magnet, .torrent or ads, and keeps "Report a problem";
// a torrent's page is as it was.
func TestLinkPageHeader(t *testing.T) {
	tpl := resourceTemplates(t)
	if _, err := tpl.Parse(`{{ define "get_ads" }}[ads]{{ end }}`); err != nil {
		t.Fatal(err)
	}
	// The zero helper's demo prefix is "", which every magnet starts with: no
	// page would show ads.
	tpl.Funcs(template.FuncMap{"isDemoMagnet": func(string) bool { return false }})
	funcs := intentFuncs(t)
	tr := funcs["t"].(func(string, string) string)
	size := funcs["bitsForHumans"].(func(int64) string)(734003200)
	page := func(link bool) string {
		gd := intentPage("", false)
		if link {
			gd.Args.ID, gd.Resource.ID, gd.Resource.MagnetURI = linkPageID, linkPageID, ""
			gd.Resource.Name, gd.Resource.Size = "b.mp4", 734003200
			gd.Resource.Link = &api.ResourceLink{Kind: "direct", Host: "files.example.org"}
		}
		ctx := pageContext("en", gd)
		ctx.Claims = &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 0}}, Claims: &proto.Claims{Site: &proto.Site{NoAds: false}}}
		return execute(t, tpl, "main", ctx)
	}
	l := page(true)
	for _, want := range []string{tr("en", "link.badge"), tr("en", "link.reportProblem"),
		"/support?cause=2&infohash=" + linkPageID, `data-umami-event="report-problem"`} {
		if !strings.Contains(l, want) {
			t.Errorf("a link's page lacks %q", want)
		}
	}
	// One row under the title: the label, the host in a chip ("source: <host>"
	// only as its title), the size, the info button.
	row := `(?s)<span class="text-w-muted">` + tr("en", "link.sourceLabel") + `</span>\s*` +
		`<span [^>]*title="source: files\.example\.org">\s*<svg .*?</svg>\s*<span class="truncate">files\.example\.org</span>\s*</span>\s*` +
		`<span class="text-w-sub">` + regexp.QuoteMeta(size) + `</span>\s*<details class="dropdown static">`
	if !regexp.MustCompile(row).MatchString(l) {
		t.Error("a link's page lacks the source row: label, host chip, size, info button")
	}
	if n := strings.Count(l, "source: files.example.org"); n != 1 {
		t.Errorf("\"source: <host>\" is said %d times, want once: the chip's title", n)
	}
	// The notes are behind the info button and nowhere else.
	details := regexp.MustCompile(`(?s)<details class="dropdown static">.*?</details>`).FindString(l)
	for _, want := range []string{`aria-label="` + tr("en", "link.infoTitle") + `"`,
		template.HTMLEscapeString(tr("en", "link.note")), template.HTMLEscapeString(tr("en", "link.noteShare"))} {
		if !strings.Contains(details, want) {
			t.Errorf("the info button lacks %q", want)
		}
	}
	for _, k := range []string{"link.note", "link.noteShare"} {
		if strings.Count(l, template.HTMLEscapeString(tr("en", k))) != 1 {
			t.Errorf("%s is on the page outside the info button", k)
		}
	}
	// "Link" is a word the page says elsewhere: the badge is what follows its icon.
	if !regexp.MustCompile(`(?s)</svg>\s*` + tr("en", "link.badge") + `\s*</div>`).MatchString(l) {
		t.Error("a link's page lacks the badge")
	}
	for _, banned := range []string{"[ads]", "download-torrent", "data-magnet-hash", tr("en", "resource.reportProblem")} {
		if strings.Contains(l, banned) {
			t.Errorf("a link's page has %q", banned)
		}
	}
	tp := page(false)
	for _, want := range []string{"[ads]", "download-torrent", tr("en", "resource.reportProblem")} {
		if !strings.Contains(tp, want) {
			t.Errorf("a torrent's page lost %q", want)
		}
	}
	for _, banned := range []string{"source: ", `<details class="dropdown static">`,
		`<span class="text-w-muted">` + tr("en", "link.sourceLabel") + `</span>`, template.HTMLEscapeString(tr("en", "link.note"))} {
		if strings.Contains(tp, banned) {
			t.Errorf("a torrent's page has %q", banned)
		}
	}
}

// prepareGetData carries rest-api's link field to the page and still reads the
// file the way it reads a torrent's.
func TestPrepareGetDataCarriesTheLink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/resource/"+linkPageID {
			t.Errorf("unexpected rest-api call %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"id":"` + linkPageID + `","name":"b.mp4","multi_file":false,"size":734003200,` +
			`"file":{"id":"i1","name":"b.mp4","path":"/b.mp4","type":"file","size":734003200,"media_format":"video"},` +
			`"link":{"kind":"direct","host":"files.example.org"}}`))
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	host, port, _ := net.SplitHostPort(u.Host)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range append(api.RegisterFlags(nil), cs.RegisterPGFlags(nil)...) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{
		"--webtor-rest-api-host", host, "--webtor-rest-api-port", port, "--webtor-rest-api-secure=false",
		"--rapidapi-host", "", "--rapidapi-key", "", "--postgres-host", "",
	}); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	s := &Handler{api: api.New(c, srv.Client()), pg: cs.NewPG(c)}
	d, err := s.prepareGetData(context.Background(), &GetArgs{ID: linkPageID, Claims: &api.Claims{}, User: &auth.User{}})
	if err != nil {
		t.Fatal(err)
	}
	if d.Resource.Link == nil || d.Resource.Link.Host != "files.example.org" {
		t.Errorf("link = %+v", d.Resource.Link)
	}
	if d.Item == nil || d.Item.Name != "b.mp4" {
		t.Errorf("item = %+v", d.Item)
	}
}

// The host switched off (LINK_DENY_HOSTS) is rest-api's 403 link_door: the
// private refusal page, "links are off here", never a ban's wording.
func TestLinkPageHostTurnedOff(t *testing.T) {
	restAPI, answer := privateRestAPI(t, linkPageID)
	answer(http.StatusForbidden, `{"error":"web links are off on this server","code":"link_door"}`)
	r := newResourceRouter(t, restAPI)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+linkPageID, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", rec.Code)
	}
	want := "[private][key=link.door][signin=false][upload=false][vault=false][target=main]"
	if got := rec.Body.String(); got != want {
		t.Errorf("body %q, want %q", got, want)
	}
}

// A link's page offers no Vault: the pledge is refused by the server until
// copies of links exist. A torrent's page keeps its button.
func TestLinkPageHasNoVault(t *testing.T) {
	tpl := resourceTemplates(t)
	if _, err := tpl.Parse(`{{ define "vault/button" }}[vault]{{ end }}`); err != nil {
		t.Fatal(err)
	}
	tpl.Funcs(template.FuncMap{"isDemoMagnet": func(string) bool { return false }})
	page := func(link bool) string {
		gd := intentPage("", false)
		gd.Vault = true
		if link {
			gd.Args.ID, gd.Resource.ID, gd.Resource.MagnetURI = linkPageID, linkPageID, ""
			gd.Resource.Link = &api.ResourceLink{Kind: "direct", Host: "files.example.org"}
		}
		return execute(t, tpl, "main", pageContext("en", gd))
	}
	if l := page(true); strings.Contains(l, "[vault]") || strings.Contains(l, `id="pledge-button"`) {
		t.Error("a link's page has a pledge button")
	}
	if !strings.Contains(page(false), "[vault]") {
		t.Error("a torrent's page lost its pledge button")
	}
}
