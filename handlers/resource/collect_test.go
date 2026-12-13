package resource

import (
	"bytes"
	"context"
	"html"
	"html/template"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"
	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	sc "github.com/webtor-io/web-ui/services/common"
	w "github.com/webtor-io/web-ui/services/web"
)

// collectOf is the page's [collect=]: the form's All/In/ErrKey/Name, "" for
// no form.
func collectOf(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, "[collect=")
	if i < 0 {
		t.Fatalf("no [collect=] in %q", page)
	}
	return page[i+len("[collect=") : i+strings.Index(page[i:], "]")]
}

// The menu's collections are on the page of a row of the viewer's library
// alone: not before the resource is added. The owner's own upload has them
// too (design §4.4: one's own upload can be put in), though its menu has no
// removal. A refused name comes back to the menu, open, with its reason; a
// refusal of another form does not. The menu comes back open from its own
// forms and from "Add to library" when there is a collection to tick.
func TestCollectFormOnlyOnALibraryRow(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	u := newUploadPageUser(t, db)
	srv := newUploadPageAPI(t, "Album")
	srv.mu.Lock()
	srv.public[torrentT] = true
	srv.mu.Unlock()
	srv.set(torrentT, videoItem("/Album/a.mkv", 0, 1<<20))
	srv.set(uploadU)
	r := newResourceRouterPG(t, srv.Server, nil, &models.User{UserID: u}, pgtest.CS(t, db))

	if got := collectOf(t, getUploadPage(t, r, torrentT)); got != "" {
		t.Errorf("not in the library: [collect=%s], want no form", got)
	}

	if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'Album', 1, 1) ON CONFLICT DO NOTHING`, torrentT); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, 'Album')`, u, torrentT); err != nil {
		t.Fatal(err)
	}
	a, _, err := models.CreateCollection(ctx, db, u, "A")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := models.CreateCollection(ctx, db, u, "B"); err != nil {
		t.Fatal(err)
	}
	if _, err := models.AddCollectionItems(ctx, db, u, a.ID, []string{torrentT}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ query, want string }{
		{"", "2/1///false"},
		{"?status=error&err=library.collections.err.edge&from=/lib/collections/add&name=Season+1.", "2/1/library.collections.err.edge/Season 1./true"},
		{"?status=error&err=error.unknown&from=/lib/add&name=Season+1.", "2/1///false"},
		{"?status=success&from=/lib/add&message=Added", "2/1///true"},
		{"?status=success&from=/lib/collections/remove", "2/1///true"},
		{"?status=success&from=/lib/collections/add&message=Added", "2/1///true"},
		{"?status=success&from=/vault/add", "2/1///false"},
	} {
		if got := collectOf(t, getUploadPage(t, r, torrentT+c.query)); got != c.want {
			t.Errorf("in the library%s: [collect=%s], want %s", c.query, got, c.want)
		}
	}

	if _, err := db.Exec(`INSERT INTO upload_reserve (user_id, resource_id) VALUES (?, ?)`, u, uploadU); err != nil {
		t.Fatal(err)
	}
	getUploadPage(t, r, uploadU)
	if in, err := models.IsInLibrary(ctx, db, u, uploadU); err != nil || !in {
		t.Fatalf("the upload's library row: %v, %v", in, err)
	}
	if got := collectOf(t, getUploadPage(t, r, uploadU)); got != "2/0///false" {
		t.Errorf("the owner's upload: [collect=%s], want the form, in none of 2", got)
	}
}

// Right after "Add to library" the menu opens only when there is a
// collection to tick: with none, "New collection" waits in it, closed.
func TestCollectOpen(t *testing.T) {
	one := &CollectForm{All: []*models.Collection{{ID: uuid.NewV4(), Name: "A"}}}
	none := &CollectForm{}
	for _, c := range []struct {
		f            *CollectForm
		status, from string
		want         bool
	}{
		{one, "success", "/lib/add", true},
		{none, "success", "/lib/add", false},
		{one, "error", "/lib/add", false},
		{none, "success", "/lib/collections/add", true},
		{none, "error", "/lib/collections/add", true},
		{one, "success", "/lib/collections/remove", true},
		{one, "", "", false},
		{one, "success", "/lib/remove", false},
	} {
		if got := collectOpen(c.f, c.status, c.from); got != c.want {
			t.Errorf("%d collections, %s from %q: open %v, want %v", len(c.f.All), c.status, c.from, got, c.want)
		}
	}
}

// libraryButton renders library/button for res as the viewer user.
func libraryButton(t *testing.T, user *auth.User, res *ExtendedResource) string {
	t.Helper()
	tpl, err := template.New("button.html").Funcs(intentFuncs(t)).ParseFiles("../../templates/partials/library/button.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ctx := &w.Context{Lang: "en", CSRF: "tok", Path: "/" + res.ID, User: user}
	return execute(t, tpl, "library/button", &w.CtxData{Ctx: ctx, Data: res})
}

// The library button in each of its states (owner's decision 2026-12-13,
// variant A): "Add to library", or the sign-in for a visitor; once in the
// library one button, "In library", with a menu that opens without JS and
// closes from outside (data-demo-menu). In the menu a row per collection,
// ticked (aria-pressed) where the resource is, posting to remove or to add
// by the collection's id; a field for a new one; and "Remove from library".
// Every form carries the session's token: without JS nothing else would
// (TestLibraryButtonFormsWithoutJS). One's own upload: no removal, the collections all the same,
// its button saying "To collection".
func TestLibraryButtonTemplate(t *testing.T) {
	me := &auth.User{ID: uuid.NewV4(), Email: "me@example.com"}
	a := &models.Collection{ID: uuid.NewV4(), Name: "Kids"}
	b := &models.Collection{ID: uuid.NewV4(), Name: "Later"}
	res := func(in bool, f *CollectForm) *ExtendedResource {
		return &ExtendedResource{ResourceResponse: &ra.ResourceResponse{ID: torrentT}, InLibrary: in, Collect: f}
	}
	const details = `<details class="dropdown group shrink-0 max-sm:grow max-sm:static" data-demo-menu data-menu-fit`

	anon := libraryButton(t, &auth.User{}, res(false, nil))
	if !strings.Contains(anon, `href="/login?from=library&return-url=%2f`+torrentT+`"`) || strings.Contains(anon, "<details") {
		t.Errorf("anonymous: want the sign-in and no menu: %q", anon)
	}
	out := libraryButton(t, me, res(false, nil))
	if !strings.Contains(out, `action="/lib/add"`) || !strings.Contains(out, "Add to library") || strings.Contains(out, "<details") {
		t.Errorf("not in the library: want Add to library and no menu: %q", out)
	}

	// The collections could not be read: the menu has the removal alone.
	out = libraryButton(t, me, res(true, nil))
	for _, want := range []string{details + `>`, "In library", `action="/lib/remove"`, "Remove from library"} {
		if !strings.Contains(out, want) {
			t.Errorf("in the library, no collections read: no %q", want)
		}
	}
	if strings.Contains(out, "/lib/collections") || strings.Contains(out, "border-t") {
		t.Errorf("in the library, no collections read: a collections part or its line: %q", out)
	}

	out = libraryButton(t, me, res(true, &CollectForm{}))
	for _, want := range []string{details + `>`, `action="/lib/collections/add"`, `placeholder="New collection…"`, `action="/lib/remove"`} {
		if !strings.Contains(out, want) {
			t.Errorf("in the library, no collections: no %q", want)
		}
	}
	if strings.Contains(out, "<ul") || strings.Contains(out, "aria-pressed") {
		t.Errorf("in the library, no collections: a list: %q", out)
	}

	out = libraryButton(t, me, res(true, &CollectForm{All: []*models.Collection{a, b}, In: []*models.Collection{a}}))
	for _, want := range []string{
		details + `>`,
		// Many collections scroll inside the menu.
		`<ul class="max-h-60 overflow-y-auto overscroll-contain">`,
		`action="/lib/collections/remove" data-async-target="#library-button" data-async-push-state="false">
                    <input type="hidden" name="_csrf" value="tok" />
                    <input type="hidden" name="c" value="` + a.ID.String() + `" />
                    <input type="hidden" name="resource_id" value="` + torrentT + `" />
                    <button type="submit" id="library-c-` + a.ID.String() + `" aria-pressed="true"`,
		`action="/lib/collections/add" data-async-target="#library-button" data-async-push-state="false">
                    <input type="hidden" name="_csrf" value="tok" />
                    <input type="hidden" name="c" value="` + b.ID.String() + `" />
                    <input type="hidden" name="resource_id" value="` + torrentT + `" />
                    <button type="submit" id="library-c-` + b.ID.String() + `" aria-pressed="false"`,
		`<span class="min-w-0 truncate" title="Kids">Kids</span>`,
		`<input type="text" id="library-c-new" name="name" value="" required`,
		`<div class="my-1.5 border-t border-w-line"></div>`,
		`action="/lib/remove"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("with collections: no %q", want)
		}
	}
	if n := strings.Count(out, `<input type="hidden" name="_csrf" value="tok" />`); n != 4 {
		t.Errorf("%d forms with the token, want 4: two rows, the new name and the removal", n)
	}

	out = libraryButton(t, me, res(true, &CollectForm{All: []*models.Collection{a}, Open: true}))
	if !strings.Contains(out, details+` open>`) {
		t.Errorf("Open: the menu is not rendered open: %q", out)
	}

	out = libraryButton(t, me, res(true, &CollectForm{All: []*models.Collection{a}, Open: true, ErrKey: "library.collections.err.edge", Name: "Season 1."}))
	for _, want := range []string{
		details + ` open>`,
		`<input type="text" id="library-c-new" name="name" value="Season 1." required`,
		// Create has an id too: pressed, it gets the focus back next to the
		// refused name (lib/demoMenu.js), not the menu's summary.
		`<button type="submit" id="library-c-create" class="btn btn-sm btn-soft`,
		`<p role="alert" class="px-2.5 pb-1 text-xs text-error">A collection name cannot start with a dot or end with a dot or a space.</p>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("a refused name: no %q", want)
		}
	}

	up := &ExtendedResource{ResourceResponse: &ra.ResourceResponse{ID: uploadU}, InLibrary: true, Collect: &CollectForm{All: []*models.Collection{a}}}
	out = libraryButton(t, me, up)
	if !strings.Contains(out, details) || !strings.Contains(out, `name="c" value="`+a.ID.String()+`"`) || !strings.Contains(out, "To collection") {
		t.Errorf("one's own upload: want the menu with its collections: %q", out)
	}
	if strings.Contains(out, `action="/lib/remove"`) || strings.Contains(out, "In library") || strings.Contains(out, "border-t") {
		t.Errorf("one's own upload: a removal, its line or In library: %q", out)
	}
	up.Collect = nil
	if out := libraryButton(t, me, up); strings.TrimSpace(out) != "" {
		t.Errorf("one's own upload, no collections read: want nothing, got %q", out)
	}

	// Its target keeps the focus across "Add to library" and "Remove from
	// library" (lib/demoMenu.js): in both of the page's headers.
	page, err := os.ReadFile("../../templates/views/resource/get.html")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(page), `<div id="library-button" class="contents" data-keep-focus `); n != 2 {
		t.Errorf("%d #library-button with data-keep-focus, want 2", n)
	}
}

var (
	formRe   = regexp.MustCompile(`(?s)<form [^>]*action="([^"]*)"[^>]*>(.*?)</form>`)
	inputRe  = regexp.MustCompile(`<input type="(?:hidden|text)"(?: id="[^"]*")? name="([^"]+)" value="([^"]*)"`)
	noJSUser = &auth.User{ID: uuid.NewV4(), Email: "me@example.com"}
)

// Without JS each form of the library button is a plain POST, and the
// session's CSRF check (handlers/session, gin-csrf; /lib/ is not exempt)
// takes the token from its body alone: the header is lib/async.js's. Every
// form of the button, in each state, goes through the real middleware with
// the fields it renders and nothing else, as a browser without JS sends it;
// and, without its _csrf, is refused -- the check is live here.
func TestLibraryButtonFormsWithoutJS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app := cli.NewApp()
	app.Flags = session.RegisterFlags([]cli.Flag{cli.StringFlag{Name: sc.SessionSecretFlag}, cli.StringFlag{Name: sc.DomainFlag}})
	app.Action = func(c *cli.Context) error { return session.RegisterHandler(c, r, nil) }
	if err := app.Run([]string{"x", "--" + sc.SessionSecretFlag, "0123456789abcdef0123456789abcdef", "--" + sc.DomainFlag, "http://localhost"}); err != nil {
		t.Fatal(err)
	}
	tpl, err := template.New("button.html").Funcs(intentFuncs(t)).ParseFiles("../../templates/partials/library/button.html")
	if err != nil {
		t.Fatal(err)
	}
	a := &models.Collection{ID: uuid.NewV4(), Name: "Kids"}
	states := map[string]*ExtendedResource{
		"not in the library": {ResourceResponse: &ra.ResourceResponse{ID: torrentT}},
		"in it":              {ResourceResponse: &ra.ResourceResponse{ID: torrentT}, InLibrary: true, Collect: &CollectForm{All: []*models.Collection{a}, In: []*models.Collection{a}}},
	}
	r.GET("/:state", func(c *gin.Context) {
		ctx := &w.Context{Lang: "en", CSRF: session.GetFromContext(c).CSRF, Path: "/" + torrentT, User: noJSUser}
		if err := tpl.ExecuteTemplate(c.Writer, "library/button", &w.CtxData{Ctx: ctx, Data: states[c.Param("state")]}); err != nil {
			c.String(http.StatusInternalServerError, err.Error())
		}
	})
	r.POST("/lib/*path", func(c *gin.Context) { c.String(http.StatusOK, "passed") })
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	cl := &http.Client{Jar: jar}
	post := func(action string, fields [][2]string) int {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for _, f := range fields {
			_ = mw.WriteField(f[0], f[1])
		}
		_ = mw.Close()
		res, err := cl.Post(srv.URL+action, mw.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	want := map[string][]string{
		"not in the library": {"/lib/add"},
		"in it":              {"/lib/collections/remove", "/lib/collections/add", "/lib/remove"},
	}
	for state, actions := range want {
		res, err := cl.Get(srv.URL + "/" + url.PathEscape(state))
		if err != nil {
			t.Fatal(err)
		}
		page, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		forms := formRe.FindAllStringSubmatch(string(page), -1)
		if res.StatusCode != http.StatusOK || len(forms) != len(actions) {
			t.Fatalf("%s: status %d, %d forms, want %d:\n%s", state, res.StatusCode, len(forms), len(actions), page)
		}
		for i, f := range forms {
			if f[1] != actions[i] {
				t.Errorf("%s: form %d posts to %s, want %s", state, i, f[1], actions[i])
			}
			var fields, untokened [][2]string
			for _, in := range inputRe.FindAllStringSubmatch(f[2], -1) {
				v := html.UnescapeString(in[2])
				if in[1] == "name" {
					v = "Later" // required: a browser sends none empty
				}
				fields = append(fields, [2]string{in[1], v})
				if in[1] != "_csrf" {
					untokened = append(untokened, fields[len(fields)-1])
				}
			}
			if code := post(f[1], fields); code != http.StatusOK {
				t.Errorf("%s: %s without JS: %d, want it through the CSRF check", state, f[1], code)
			}
			if code := post(f[1], untokened); code != http.StatusBadRequest {
				t.Errorf("%s: %s without its _csrf: %d, want 400", state, f[1], code)
			}
		}
	}
}
