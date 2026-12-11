package resource

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
)

// demoPage is the page example of the routers below, with a CC BY credit.
var demoPage = common.DemoExample{Kind: "page", URL: "https://example.org/details/one",
	Credit: "© Example · CC BY 4.0", License: "https://creativecommons.org/licenses/by/4.0/"}

const (
	// pageHash is the torrent behind demoPage, given with it in the values
	// (DEMO_EXAMPLES "hash"); torrentHash is a torrent item's.
	pageHash    = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"
	torrentHash = "2222222222222222222222222222222222222222"
)

// demoExamples is DEMO_EXAMPLES for these routers: demoPage with its
// torrent's hash (upper case, as an operator may copy it) and a torrent item.
var demoExamples = `[{"kind":"page","url":"` + demoPage.URL + `","hash":"` + strings.ToUpper(pageHash) + `","credit":"` + demoPage.Credit + `","license":"` + demoPage.License + `"},` +
	`{"kind":"torrent","url":"magnet:?xt=urn:btih:` + torrentHash + `","credit":"T"}]`

// demoRestAPI is rest-api for the demo routers: it knows linkHash, pageHash,
// torrentHash and demoHash, and stores demoPage's address as pageHash and
// anything else posted (another link, an uploaded .torrent) as linkHash.
func demoRestAPI(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		id := strings.TrimPrefix(r.URL.Path, "/resource/")
		if r.Method == http.MethodPost && r.URL.Path == "/resource" {
			b, _ := io.ReadAll(r.Body)
			id = linkHash
			if string(b) == demoPage.URL {
				id = pageHash
			}
		}
		switch id {
		case linkHash, pageHash, torrentHash, demoHash:
			_, _ = w.Write([]byte(`{"id":"` + id + `","name":"n-` + id + `"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// demoRouter is the resource router with LINKS, DEMO_MAGNET and the demo
// menu, the sign-in wall for guests on or off.
func demoRouter(t *testing.T, wall bool) *gin.Engine {
	flags := []string{"--" + common.LinksFlag, "--" + common.DemoMagnetFlag, linksDemoMagnet, "--" + common.DemoExamplesFlag, demoExamples}
	if wall {
		flags = append(flags, "--"+common.ResourceLinksRequireSignIn)
	}
	return newResourceRouterFlags(t, demoRestAPI(t), nil, nil, &cs.PG{}, nil, nil, flags...)
}

// addThroughForm posts the home form as a guest -- query in the field, and
// file as the .torrent when set -- waits for its load job and opens the page
// the job sent the browser to, its own-add token dropped. It returns that
// page's [demo=] (kind:credit, "" for none).
func addThroughForm(t *testing.T, r http.Handler, query string, file []byte, want string) string {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if file != nil {
		fw, err := mw.CreateFormFile("resource", "upload.torrent")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(file)
	}
	_ = mw.WriteField("resource", query)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var res struct {
		Log string `json:"job_log_url"` // /queue/load/job/<id>/log
	}
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		t.Fatalf("POST /: status %d body %q, want 202 and the job", w.Code, w.Body.String())
	}
	loc := do(r, http.MethodGet, "/test/redirect/"+path.Base(path.Dir(res.Log)), "", nil).Body.String()
	if p, _, _ := strings.Cut(loc, "?"); p != "/"+want {
		t.Fatalf("the load went to %q, want /%s", loc, want)
	}
	opened, _ := followOwn(t, r, loc, "/"+want, sessionCookie(w))
	if !strings.Contains(opened.Body.String(), "[name=n-"+want+"]") {
		t.Fatalf("status %d body %q: want the page of %s", opened.Code, opened.Body.String(), want)
	}
	return demoOf(t, opened.Body.String())
}

// demoOf is the page's [demo=] (kind:credit, "" for none).
func demoOf(t *testing.T, s string) string {
	t.Helper()
	i := strings.Index(s, "[demo=")
	if i < 0 {
		t.Fatalf("no [demo=] in %q", s)
	}
	return s[i+len("[demo=") : i+strings.Index(s[i:], "]")]
}

// The bypass of 2026-12-09: a .torrent uploaded together with the demo
// page's address in the field. The upload is what the job stores, so its
// page is any torrent the visitor chose: it keeps its ads.
func TestDemoAddressBesideAnUploadIsNoDemo(t *testing.T) {
	r := demoRouter(t, true)
	upload := []byte("d4:infod6:lengthi1e4:name1:x12:piece lengthi16384e6:pieces20:" + strings.Repeat("\x00", 20) + "ee")
	if got := addThroughForm(t, r, demoPage.URL, upload, linkHash); got != "" {
		t.Errorf("an upload beside the demo page's address: demo %q, want none (ads)", got)
	}
}

// A guest choosing the page item lands on its torrent's page through the
// own add of the load's redirect, as for any link, and that page is the
// example's: no ads, its credit.
func TestDemoPageItemOpensForAGuest(t *testing.T) {
	r := demoRouter(t, true)
	if got := addThroughForm(t, r, demoPage.URL, nil, pageHash); got != "page:"+demoPage.Credit {
		t.Errorf("the page item: demo %q, want page:%s", got, demoPage.Credit)
	}
}

// A page is a demo example's by its infohash alone, for anyone, with no
// session behind it: DEMO_MAGNET's, a torrent item's, the page item's hash
// from the values. Any other torrent keeps its ads.
func TestDemoPageByHash(t *testing.T) {
	r := demoRouter(t, false)
	for id, want := range map[string]string{
		pageHash:    "page:" + demoPage.Credit,
		torrentHash: "torrent:T",
		demoHash:    "torrent:",
		linkHash:    "",
	} {
		if got := demoOf(t, do(r, http.MethodGet, "/"+id, "", page).Body.String()); got != want {
			t.Errorf("/%s: demo %q, want %q", id, got, want)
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

// A demo item's page says the item's title and shows its poster, as its row
// in the menu does: an archive's torrent is named by its identifier and its
// first frame may be black, a stock file by its file name. Without them, and
// on any other page, the resource's own name and picture.
func TestDemoPageTitleAndPoster(t *testing.T) {
	tpl := resourceTemplates(t)
	render := func(demo *common.DemoExample) (title, main string) {
		gd := intentPage("", false)
		gd.Demo = demo
		ctx := pageContext("en", gd)
		return strings.TrimSpace(execute(t, tpl, "title", ctx)), execute(t, tpl, "main", ctx)
	}
	// A single-file page: its <title> is the name alone (TestClipTitleWithoutExt).
	title, main := render(&common.DemoExample{Kind: "page", Title: "Example film", Poster: "/pub/demo/page.jpg"})
	if title != "Example film" {
		t.Errorf("title %q, want the item's", title)
	}
	for _, want := range []string{
		`<img src="/pub/demo/page.jpg" alt="Example film"`,
		`title="Example film"`,
	} {
		if !strings.Contains(main, want) {
			t.Errorf("an item with a title and a poster: no %s", want)
		}
	}
	if strings.Contains(main, "/lib/poster/") {
		t.Error("the item's page still asks for the resource's poster")
	}
	for name, demo := range map[string]*common.DemoExample{
		"an item without them": {Kind: "page"},
		"another page":         nil,
	} {
		title, main := render(demo)
		if title != "Sintel" || !strings.Contains(main, `<img src="/lib/poster/`+intentHash+`/480.jpg" alt="Sintel"`) {
			t.Errorf("%s: title %q, or not the resource's poster and name", name, title)
		}
	}
}
