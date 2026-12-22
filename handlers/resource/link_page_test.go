package resource

import (
	"context"
	"flag"
	"html"
	"html/template"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/guestlib"
)

const linkPageID = "a71016d624820123456789abcdef0123456789ab"

// A link's page says where it comes from — the host, never the address —
// has no magnet, .torrent or ads, and keeps "Report a problem";
// a torrent's page is as it was.
func TestLinkPageHeader(t *testing.T) {
	tpl := resourceTemplates(t)
	if _, err := tpl.Parse(`{{ define "get_ads" }}[ads]{{ end }}`); err != nil {
		t.Fatal(err)
	}
	funcs := intentFuncs(t)
	tr := funcs["t"].(func(string, string) string)
	page := func(link, enriched bool) string {
		gd := intentPage("", false)
		if link {
			gd.Args.ID, gd.Resource.ID, gd.Resource.MagnetURI = linkPageID, linkPageID, ""
			gd.Resource.Name, gd.Resource.Size = "b.mp4", 734003200
			gd.Resource.Link = &api.ResourceLink{Kind: "direct", Host: "files.example.org"}
		}
		if enriched {
			gd.Movie = creditsMovie("tt1")
		}
		ctx := pageContext("en", gd)
		ctx.Claims = &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 0}}, Claims: &proto.Claims{Site: &proto.Site{NoAds: false}}}
		return execute(t, tpl, "main", ctx)
	}
	l := page(true, false)
	for _, want := range []string{tr("en", "link.reportProblem"),
		"/support?cause=2&infohash=" + linkPageID, `data-umami-event="report-problem"`} {
		if !strings.Contains(l, want) {
			t.Errorf("a link's page lacks %q", want)
		}
	}
	// "Report a problem" is an async navigation of main, not a page load.
	if tag := openTag(t, l, "/support?cause=2"); !strings.Contains(tag, `data-async-target="main"`) {
		t.Errorf("a link's report button is a page load: %s", tag)
	}
	// One row under the title: the label (only from sm) and the host chip that
	// opens the info panel ("source: <host>" only as its title). No size: the
	// file's Download button says it, and on a phone it wrapped under the chip.
	row := `(?s)<span class="hidden sm:inline text-w-muted">` + tr("en", "link.sourceLabel") + `</span>\s*` +
		`<details class="dropdown static min-w-0 max-w-full">\s*<summary [^>]*title="source: files\.example\.org">.*?</details>\s*</div>`
	if !regexp.MustCompile(row).MatchString(l) {
		t.Error("a link's page lacks the source row (label, host chip with its panel, nothing after it)")
	}
	if n := strings.Count(l, "source: files.example.org"); n != 1 {
		t.Errorf("\"source: <host>\" is said %d times, want once: the chip's title", n)
	}
	// The chip is the panel's toggle: its name is the host plus the panel's
	// heading for a screen reader.
	details := regexp.MustCompile(`(?s)<details class="dropdown static[^"]*">.*?</details>`).FindString(l)
	summary := regexp.MustCompile(`(?s)<summary .*?</summary>`).FindString(details)
	for _, want := range []string{`<span class="truncate">files.example.org</span>`,
		`<span class="sr-only"> — ` + template.HTMLEscapeString(tr("en", "link.infoTitle")) + `</span>`} {
		if !strings.Contains(summary, want) {
			t.Errorf("the chip lacks %q", want)
		}
	}
	// The notes are behind the chip and nowhere else.
	for _, want := range []string{template.HTMLEscapeString(tr("en", "link.note")), template.HTMLEscapeString(tr("en", "link.noteShare"))} {
		if !strings.Contains(details, want) {
			t.Errorf("the info panel lacks %q", want)
		}
	}
	for _, k := range []string{"link.note", "link.noteShare"} {
		if strings.Count(l, template.HTMLEscapeString(tr("en", k))) != 1 {
			t.Errorf("%s is on the page outside the info panel", k)
		}
	}
	// The panel opens past the card's bottom edge: the rounded card clips
	// nothing, a box inside it clips across only, in both headers.
	// overflow-hidden, every other card's class, cuts the panel everywhere;
	// overflow-x-clip on the rounded card cut it in WebKit (iOS Safari).
	card := regexp.MustCompile(`<div class="([^"]*rounded-2xl[^"]*border-w-pink/20)">`)
	for name, p := range map[string]string{"plain": l, "enriched": page(true, true)} {
		if name == "enriched" && !strings.Contains(p, `id="watched-button"`) {
			t.Fatal("the enriched header was not rendered")
		}
		m := card.FindAllStringSubmatch(p, -1)
		if len(m) != 1 {
			t.Errorf("%s header: %d header cards, want 1", name, len(m))
			continue
		}
		if strings.Contains(m[0][1], "overflow-") {
			t.Errorf("%s header card %q: want no overflow on the rounded card", name, m[0][1])
		}
		if n := strings.Count(p, `<div class="overflow-x-clip p-4 sm:p-6">`); n != 1 {
			t.Errorf("%s header: %d boxes clipping across inside the card, want 1", name, n)
		}
		if !strings.Contains(p, `title="source: files.example.org"`) {
			t.Errorf("%s header lacks the source chip", name)
		}
	}
	for _, banned := range []string{"[ads]", "download-torrent", "data-magnet-hash", tr("en", "resource.reportProblem")} {
		if strings.Contains(l, banned) {
			t.Errorf("a link's page has %q", banned)
		}
	}
	tp := page(false, false)
	for _, want := range []string{"[ads]", "download-torrent", tr("en", "resource.reportProblem")} {
		if !strings.Contains(tp, want) {
			t.Errorf("a torrent's page lost %q", want)
		}
	}
	for _, banned := range []string{"source: ", `<details class="dropdown static`,
		`text-w-muted">` + tr("en", "link.sourceLabel") + `</span>`, template.HTMLEscapeString(tr("en", "link.note"))} {
		if strings.Contains(tp, banned) {
			t.Errorf("a torrent's page has %q", banned)
		}
	}
}

// linkPageHandler is a Handler on a rest-api that knows linkPageID as a link's
// one video file, with no database configured.
func linkPageHandler(t *testing.T) *Handler {
	t.Helper()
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
	return &Handler{api: api.New(c, srv.Client()), pg: cs.NewPG(c)}
}

// prepareGetData carries rest-api's link field to the page and still reads the
// file the way it reads a torrent's.
func TestPrepareGetDataCarriesTheLink(t *testing.T) {
	s := linkPageHandler(t)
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

// A guest's page knows the torrent is in their guest library, with no database
// configured too. A refused visitor pays for the access gate's read alone.
func TestPageInLibraryForGuest(t *testing.T) {
	restAPI, answer := privateRestAPI(t, linkPageID)
	answer(http.StatusOK, `{"id":"`+linkPageID+`","name":"b.mp4","multi_file":false,`+
		`"file":{"id":"i1","name":"b.mp4","path":"/b.mp4","type":"file","media_format":"video"}}`)
	mr := miniredis.RunT(t)
	g := guestlib.NewForTest(redis.NewClient(&redis.Options{Addr: mr.Addr()}), true)
	if _, err := g.Add(context.Background(), "sid-a", linkPageID); err != nil {
		t.Fatal(err)
	}
	router := func(flags ...string) func(sid, id string) *httptest.ResponseRecorder {
		r := newResourceRouterGuest(t, restAPI, nil, nil, &cs.PG{}, nil, nil, g, flags...)
		return func(sid, id string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, "/"+id, nil)
			req = req.WithContext(context.WithValue(req.Context(), session.Session{}, &session.Session{ID: sid}))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			return rec
		}
	}
	get := router()
	for _, tc := range []struct {
		sid, id string
		want    bool
	}{
		{"sid-a", linkPageID, true},
		{"sid-b", linkPageID, false},
		{"", linkPageID, false},
	} {
		rec := get(tc.sid, tc.id)
		if got := strings.Contains(rec.Body.String(), "[inlibrary]"); rec.Code != http.StatusOK || got != tc.want {
			t.Errorf("session %q, /%v: %d %q, want in the library %v", tc.sid, tc.id, rec.Code, rec.Body.String(), tc.want)
		}
	}
	refusing := router("--" + common.ResourceLinksRequireSignIn)
	before := mr.CommandCount()
	if rec := refusing("sid-b", linkPageID); rec.Code == http.StatusOK {
		t.Fatalf("refused visitor: %d", rec.Code)
	}
	if n := mr.CommandCount() - before; n != 1 {
		t.Errorf("refused visitor: %d Redis commands, want 1", n)
	}
	mr.Close()
	if rec := get("sid-a", linkPageID); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "[inlibrary]") {
		t.Errorf("Redis down: %d %q, want the page, not in the library", rec.Code, rec.Body.String())
	}
}

// With USE_DIRECT_LINKS off a guest opens what their guest library holds, the
// session's own adds no longer holding it, and the page says it is saved.
// Another session, and a failed read, are sent home.
func TestDirectLinksOffOpensGuestSaved(t *testing.T) {
	restAPI, answer := privateRestAPI(t, linkPageID)
	answer(http.StatusOK, `{"id":"`+linkPageID+`","name":"b.mp4","multi_file":false,`+
		`"file":{"id":"i1","name":"b.mp4","path":"/b.mp4","type":"file","media_format":"video"}}`)
	mr := miniredis.RunT(t)
	g := guestlib.NewForTest(redis.NewClient(&redis.Options{Addr: mr.Addr()}), true)
	if _, err := g.Add(context.Background(), "sid-a", linkPageID); err != nil {
		t.Fatal(err)
	}
	r := newResourceRouterGuest(t, restAPI, nil, nil, &cs.PG{}, nil, nil, g, "--"+common.UseDirectLinks+"=false")
	get := func(sid string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/"+linkPageID, nil)
		req = req.WithContext(context.WithValue(req.Context(), session.Session{}, &session.Session{ID: sid}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	sentHome := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
			t.Errorf("%s: %d to %q, want 302 to /", name, rec.Code, rec.Header().Get("Location"))
		}
	}
	if rec := get("sid-a"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "[inlibrary]") {
		t.Errorf("its guest: %d %q, want the page, in the library", rec.Code, rec.Body.String())
	}
	sentHome("another session", get("sid-b"))
	mr.Close()
	sentHome("Redis down", get("sid-a"))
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

// Without LINK_VAULT a link's page offers no Vault: the server refuses its
// pledge (vault.ErrLinkNoVault). A torrent's page keeps its button.
func TestLinkPageHasNoVault(t *testing.T) {
	tpl := resourceTemplates(t)
	if _, err := tpl.Parse(`{{ define "vault/button" }}[vault]{{ end }}`); err != nil {
		t.Fatal(err)
	}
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

// Under LINK_VAULT a link's page offers Vault when a copy of it may be made
// and says why not otherwise (vault.LinkRefusal) -- on the server-rendered
// slot and on its async refresh alike (url-import Э3).
func TestLinkPageVaultUnderLinkVault(t *testing.T) {
	tr := intentFuncs(t)["t"].(func(string, string) string)
	parse := func() *template.Template {
		tpl := resourceTemplates(t)
		if _, err := tpl.Parse(`{{ define "vault/button" }}[vault]{{ end }}`); err != nil {
			t.Fatal(err)
		}
		return tpl.Funcs(template.FuncMap{"isDemoMagnet": func(string) bool { return false }, "linkVaultEnabled": func() bool { return true }})
	}
	layoutOf := regexp.MustCompile(`id="pledge-button"[^>]*data-async-layout="([^"]*)"`)
	for _, c := range []struct {
		name string
		link *api.ResourceLink
		key  string // "": the button
	}{
		{"https file", &api.ResourceLink{Kind: "direct", Host: "files.example.org", Secure: true, Strong: true}, ""},
		{"http file", &api.ResourceLink{Kind: "direct", Host: "files.example.org", Strong: true}, "link.vaultInsecure"},
		{"clip without a strong validator", &api.ResourceLink{Kind: api.LinkKindClip, Host: "posts.example.org", Secure: true}, ""},
		{"http clip without a strong validator", &api.ResourceLink{Kind: api.LinkKindClip, Host: "posts.example.org"}, "link.vaultInsecure"},
		{"strong clip", &api.ResourceLink{Kind: api.LinkKindClip, Host: "posts.example.org", Secure: true, Strong: true}, ""},
	} {
		gd := intentPage("", false)
		gd.Vault = true
		gd.Args.ID, gd.Resource.ID, gd.Resource.MagnetURI = linkPageID, linkPageID, ""
		gd.Resource.Link = c.link
		ctx := pageContext("en", gd)
		page := execute(t, parse(), "main", ctx)
		m := layoutOf.FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("%s: no #pledge-button with its layout", c.name)
		}
		lt, err := parse().New("layout").Parse(html.UnescapeString(m[1]))
		if err != nil {
			t.Fatal(err)
		}
		for where, out := range map[string]string{"page": page, "async": execute(t, lt, "layout", ctx)} {
			if c.key == "" && !strings.Contains(out, "[vault]") {
				t.Errorf("%s, %s: no pledge button", c.name, where)
			}
			if c.key != "" && (strings.Contains(out, "[vault]") || !strings.Contains(out, template.HTMLEscapeString(tr("en", c.key)))) {
				t.Errorf("%s, %s: want %s instead of the button", c.name, where, c.key)
			}
		}
	}
}

// A clip's page is a link's page (url-import Э4): link.kind "clip" with the
// post's host. web-ui decides on the field, never on kind.
func TestClipPageIsALinkPage(t *testing.T) {
	tpl := resourceTemplates(t)
	if _, err := tpl.Parse(`{{ define "get_ads" }}[ads]{{ end }}{{ define "vault/button" }}[vault]{{ end }}`); err != nil {
		t.Fatal(err)
	}
	tr := intentFuncs(t)["t"].(func(string, string) string)
	gd := intentPage("", false)
	gd.Vault = true
	gd.Args.ID, gd.Resource.ID, gd.Resource.MagnetURI = linkPageID, linkPageID, ""
	gd.Resource.Name, gd.Resource.Size = "Launch.mp4", 12582912
	gd.Resource.Link = &api.ResourceLink{Kind: api.LinkKindClip, Host: "video.example.org", Secure: true, Strong: true}
	ctx := pageContext("en", gd)
	ctx.Claims = &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 0}}, Claims: &proto.Claims{Site: &proto.Site{NoAds: false}}}
	p := execute(t, tpl, "main", ctx)
	// Its own words where a post is not "a file": the short report label (2026-12).
	for _, want := range []string{`title="source: video.example.org"`, `<span class="truncate">video.example.org</span>`,
		"/support?cause=2&infohash=" + linkPageID, tr("en", "resource.reportShort")} {
		if !strings.Contains(p, want) {
			t.Errorf("a clip's page lacks %q", want)
		}
	}
	for _, banned := range []string{"[ads]", "[vault]", `id="pledge-button"`, "download-torrent", "data-magnet-hash"} {
		if strings.Contains(p, banned) {
			t.Errorf("a clip's page has %q", banned)
		}
	}
}

// A line said in place of the pledge button (vault.LinkRefusal) wraps inside
// the row: the slot is shrink-0, and without max-w-full the line stretched it
// to one 1100 px line in a 690 px row, cut mid-word by the card's clip
// (2026-12-11). Both slots: the link layout and the torrent one.
func TestPledgeSlotWrapsItsLine(t *testing.T) {
	tpl := resourceTemplates(t)
	if _, err := tpl.Parse(`{{ define "vault/button" }}[vault]{{ end }}`); err != nil {
		t.Fatal(err)
	}
	tpl = tpl.Funcs(template.FuncMap{"isDemoMagnet": func(string) bool { return false }, "linkVaultEnabled": func() bool { return true }})
	slot := regexp.MustCompile(`id="pledge-button" class="([^"]*)"`)
	for _, link := range []*api.ResourceLink{nil, {Kind: "direct", Host: "files.example.org", Strong: true}} {
		gd := intentPage("", false)
		gd.Vault = true
		if link != nil {
			gd.Args.ID, gd.Resource.ID, gd.Resource.MagnetURI = linkPageID, linkPageID, ""
			gd.Resource.Link = link
		}
		m := slot.FindStringSubmatch(execute(t, tpl, "main", pageContext("en", gd)))
		if m == nil {
			t.Fatalf("link=%v: no #pledge-button", link != nil)
		}
		if !strings.Contains(" "+m[1]+" ", " max-w-full ") {
			t.Errorf("link=%v: #pledge-button class %q: a refusal line would not wrap", link != nil, m[1])
		}
		// The link's report button sits in the same wrapping row on a phone:
		// without max-w-full its group ran 5.4 px past the card (es, 320 px).
		if link != nil {
			r := report.FindStringSubmatch(execute(t, tpl, "main", pageContext("en", gd)))
			if r == nil || !strings.Contains(" "+r[1]+" ", " max-w-full ") {
				t.Errorf("link's report group %q: want max-w-full", r)
			}
		}
	}
}

var report = regexp.MustCompile(`<div class="([^"]*)">\s*<a href="[^"]*/support\?cause=2&`)
