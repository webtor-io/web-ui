package resource

import (
	"context"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"

	uuid "github.com/satori/go.uuid"
	proto "github.com/webtor-io/claims-provider/proto"
	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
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
// removal: "Delete all" instead. A refused name comes back to the menu,
// open, with its reason; a refusal of another form does not. The menu comes
// back open from its own forms and from "Add to library" when there is a
// collection to tick.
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
	// The GET a collection's press redirects to, whose data renders
	// #library-button again: the menu open, and the upload's view, which
	// "Delete all" in it reads (TestLibraryButtonOwnUpload).
	page := getUploadPage(t, r, uploadU+"?status=success&from=/lib/collections/add&message=Added")
	if got := collectOf(t, page); got != "2/0///true" || !strings.Contains(page, "[upload=true/true/false]") {
		t.Errorf("the owner's upload after a press: [collect=%s], want 2/0///true and the upload's view: %q", got, page)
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
// Every collection form carries the session's token: without JS nothing
// else would. One's own upload with uploads off: "In library" and the
// collections, no removal and no "Delete all" (TestLibraryButtonOwnUpload).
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
	// Byte for byte as before one's own upload got this button (a127be03's
	// render): its whitespace too, which the {{- and the summary's two
	// comments keep.
	if golden, err := os.ReadFile("testdata/library_button_in_library.html"); err != nil {
		t.Fatal(err)
	} else if out != string(golden) {
		t.Errorf("in the library, a torrent: the render changed from testdata/library_button_in_library.html: %q", out)
	}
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
		`<input type="text" name="name" value="" required`,
		`<div class="my-1.5 border-t border-w-line"></div>`,
		`action="/lib/remove"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("with collections: no %q", want)
		}
	}
	if n := strings.Count(out, `<input type="hidden" name="_csrf" value="tok" />`); n != 3 {
		t.Errorf("%d forms with the token, want 3: two rows and the new name", n)
	}

	out = libraryButton(t, me, res(true, &CollectForm{All: []*models.Collection{a}, Open: true}))
	if !strings.Contains(out, details+` open>`) {
		t.Errorf("Open: the menu is not rendered open: %q", out)
	}

	out = libraryButton(t, me, res(true, &CollectForm{All: []*models.Collection{a}, Open: true, ErrKey: "library.collections.err.edge", Name: "Season 1."}))
	for _, want := range []string{
		details + ` open>`,
		`<input type="text" name="name" value="Season 1." required`,
		`<p role="alert" class="px-2.5 pb-1 text-xs text-error">A collection name cannot start with a dot or end with a dot or a space.</p>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("a refused name: no %q", want)
		}
	}

	up := &ExtendedResource{ResourceResponse: &ra.ResourceResponse{ID: uploadU}, InLibrary: true, Collect: &CollectForm{All: []*models.Collection{a}}}
	out = libraryButton(t, me, up)
	if !strings.Contains(out, details) || !strings.Contains(out, `name="c" value="`+a.ID.String()+`"`) || !strings.Contains(out, "In library") {
		t.Errorf("one's own upload: want the menu with its collections: %q", out)
	}
	if strings.Contains(out, `action="/lib/remove"`) || strings.Contains(out, "/upload/delete") || strings.Contains(out, "border-t") {
		t.Errorf("one's own upload, uploads off: a removal, Delete all or a line: %q", out)
	}
	up.Collect = nil
	if out := libraryButton(t, me, up); strings.TrimSpace(out) != "" {
		t.Errorf("one's own upload, no collections read, uploads off: want nothing, got %q", out)
	}
}

// One's own upload gets the button every row of the library has (owner's
// decision 2026-12-14): "In library" and the collections, and in place of
// "Remove from library", after the same line, "Delete all", pink as the
// removal, posting /upload/delete into main and asking first -- the name,
// and the Vault copy where one may be kept (not writable). Only with
// uploads on and for the owner; with the collections unreadable the menu
// holds "Delete all" alone, and with neither there is no button. A torrent
// and someone else's upload (a kind other than 0) keep "Remove from
// library" with uploads on, whatever the page's data holds.
func TestLibraryButtonOwnUpload(t *testing.T) {
	me := &auth.User{ID: uuid.NewV4(), Email: "me@example.com"}
	a := &models.Collection{ID: uuid.NewV4(), Name: "Kids"}
	render := func(t *testing.T, id string, enabled bool, f *CollectForm, up *UploadView) string {
		t.Helper()
		tpl, err := template.New("button.html").Funcs(intentFuncs(t)).Funcs(template.FuncMap{"uploadsEnabled": func() bool { return enabled }}).
			ParseFiles("../../templates/partials/library/button.html")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		ctx := &w.Context{Lang: "en", CSRF: "tok", Path: "/" + id, User: me, Data: &GetData{Upload: up}}
		res := &ExtendedResource{ResourceResponse: &ra.ResourceResponse{ID: id}, InLibrary: true, Collect: f}
		return execute(t, tpl, "library/button", &w.CtxData{Ctx: ctx, Data: res})
	}
	coll := func() *CollectForm { return &CollectForm{All: []*models.Collection{a}} }
	writable := &UploadView{IsOwner: true, CanWrite: true, Name: "Name"}
	saved := &UploadView{IsOwner: true, Name: "Name"}
	const (
		form = `<form method="post" enctype="multipart/form-data" action="/upload/delete" data-async-target="main">
            <input type="hidden" name="resource_id" value="` + uploadU + `" />`
		row          = `<button type="submit" class="flex w-full items-center gap-3 min-h-11 sm:min-h-9 px-2.5 rounded-lg text-left text-sm text-w-pinkL hover:bg-w-pink/10 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-w-pinkL cursor-pointer" onclick="return confirm(`
		confirmFull  = `onclick="return confirm('Delete “Name” and all its files for good?')"`
		confirmVault = `onclick="return confirm('Delete “Name” and all its files for good? Its Vault copy will be deleted too.')"`
		line         = `<div class="my-1.5 border-t border-w-line"></div>`
	)

	out := render(t, uploadU, true, coll(), writable)
	checkPage(t, out, []string{`data-demo-menu`, "In library", `name="c" value="` + a.ID.String() + `"`, line, form, row, confirmFull, binPath, "Delete all"},
		[]string{"To collection", `action="/lib/remove"`, "Remove from library", "Its Vault copy"})
	if i, j := strings.Index(out, line), strings.Index(out, form); i < 0 || j < i {
		t.Errorf("the line at %d, Delete all at %d: want the line first", i, j)
	}
	if i, j := strings.Index(out, "In library"), strings.Index(out, "</summary>"); i < 0 || i > j {
		t.Errorf("In library at %d, the summary's end at %d", i, j)
	}

	checkPage(t, render(t, uploadU, true, coll(), saved), []string{form, confirmVault}, nil)

	// The collections could not be read: Delete all alone, with no line.
	out = render(t, uploadU, true, nil, writable)
	checkPage(t, out, []string{`data-demo-menu`, "In library", form, confirmFull}, []string{"/lib/collections", line, `action="/lib/remove"`})

	for _, c := range []struct {
		name    string
		enabled bool
		up      *UploadView
	}{
		{"uploads off", false, writable},
		{"not the owner's", true, &UploadView{CanWrite: true, Name: "Name"}},
		{"no upload view", true, nil},
	} {
		checkPage(t, render(t, uploadU, c.enabled, coll(), c.up), []string{"In library", `name="c"`}, []string{"/upload/delete", "Delete all", line, `action="/lib/remove"`})
		if out := render(t, uploadU, c.enabled, nil, c.up); strings.TrimSpace(out) != "" {
			t.Errorf("%s, no collections read: want nothing, got %q", c.name, out)
		}
	}

	for _, id := range []string{torrentT, kind1} {
		for _, f := range []*CollectForm{coll(), nil} {
			checkPage(t, render(t, id, true, f, writable), []string{"In library", `action="/lib/remove"`, "Remove from library"}, []string{"/upload/delete", "Delete all"})
		}
	}
}

// Without an account "Add to library" is the sign-in and back to the page. The
// torrent it names is saved by lib/saveAtSignIn.js then; the control group's
// link names none.
func TestLibraryButtonGuest(t *testing.T) {
	res := &ExtendedResource{ResourceResponse: &ra.ResourceResponse{ID: torrentT}}
	tpl, err := template.New("button.html").Funcs(intentFuncs(t)).ParseFiles("../../templates/partials/library/button.html")
	if err != nil {
		t.Fatal(err)
	}
	for arm, saves := range map[string]bool{nextstep.ArmTreatment: true, "": true, nextstep.ArmControl: false} {
		ctx := &w.Context{Lang: "en", CSRF: "tok", Path: "/" + torrentT, User: &auth.User{}, Arm: arm}
		out := execute(t, tpl, "library/button", &w.CtxData{Ctx: ctx, Data: res})
		if !strings.Contains(out, `href="/login?from=library&return-url=%2f`+torrentT+`"`) ||
			!strings.Contains(out, `data-umami-event="add-to-library-anonymous"`) ||
			strings.Contains(out, "<form") || strings.Contains(out, "/lib/") {
			t.Errorf("arm %q: %q", arm, out)
		}
		if strings.Contains(out, ` data-save-at-sign-in="`+torrentT+`"`) != saves || strings.Contains(out, "data-save-at-sign-in") != saves {
			t.Errorf("arm %q: saves at the sign-in, want %v: %q", arm, saves, out)
		}
	}
	// A member's form has no _csrf field: gin-csrf reads it before the header
	// the script sends, so a stale tab's would refuse a request the header lets
	// through.
	out := libraryButton(t, signedIn, res)
	if !strings.Contains(out, `action="/lib/add"`) || strings.Contains(out, "_csrf") || strings.Contains(out, "data-save-at-sign-in") {
		t.Errorf("member: %q", out)
	}
}

// A save may finish the library step of the checklist: the button's container
// asks for the nav, whose counter shows it, as #content does.
func TestLibraryButtonUpdatesTheNav(t *testing.T) {
	tpl := resourceTemplates(t)
	update := regexp.MustCompile(`data-async-update-nav="[^"]*"`)
	for name, enriched := range map[string]bool{"plain": false, "enriched": true} {
		gd := intentPage("", false)
		if enriched {
			gd.Movie = creditsMovie("tt1")
		}
		ctx := pageContext("en", gd)
		ctx.Claims = &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 0}}, Claims: &proto.Claims{Site: &proto.Site{NoAds: false}}}
		out := execute(t, tpl, "main", ctx)
		want := update.FindString(openTag(t, out, `id="content"`))
		if got := update.FindString(openTag(t, out, `id="library-button"`)); want == "" || got != want {
			t.Errorf("%s: #library-button has %q, #content %q", name, got, want)
		}
	}
}
