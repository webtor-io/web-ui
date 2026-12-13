package resource

import (
	"context"
	"html/template"
	"strings"
	"testing"

	uuid "github.com/satori/go.uuid"
	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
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

// "To collection" is on the page of a row of the viewer's library alone:
// not before the resource is added. The owner's own upload has it too
// (design §4.4: one's own upload can be put in), though its page has no
// library button: it lost the form with that button. A refused name comes
// back to the form, with its reason, a refusal of another form does not.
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
		{"", "2/1//"},
		{"?status=error&err=library.collections.err.edge&from=/lib/collections/add&name=Season+1.", "2/1/library.collections.err.edge/Season 1."},
		{"?status=error&err=error.unknown&from=/lib/add&name=Season+1.", "2/1//"},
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
	if got := collectOf(t, getUploadPage(t, r, uploadU)); got != "2/0//" {
		t.Errorf("the owner's upload: [collect=%s], want the form, in none of 2", got)
	}
}

// The form: a name typed or picked, posted with the session's token so that
// it works without JS; a chip per collection holding the resource, whose x
// takes it out of that collection and posts the same way. No form, no
// collections part at all.
func TestCollectFormTemplate(t *testing.T) {
	tpl, err := template.New("button.html").Funcs(intentFuncs(t)).ParseFiles("../../templates/partials/library/button.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ctx := &w.Context{Lang: "en", CSRF: "tok", User: &auth.User{ID: uuid.NewV4()}}
	res := &ExtendedResource{ResourceResponse: &ra.ResourceResponse{ID: torrentT}, InLibrary: true}
	if out := execute(t, tpl, "library/button", &w.CtxData{Ctx: ctx, Data: res}); strings.Contains(out, "/lib/collections") {
		t.Errorf("no form: %q", out)
	}
	a := &models.Collection{ID: uuid.NewV4(), Name: "Kids"}
	b := &models.Collection{ID: uuid.NewV4(), Name: "Later"}
	res.Collect = &CollectForm{All: []*models.Collection{a, b}, In: []*models.Collection{a}, ErrKey: "library.collections.err.edge", Name: "Season 1."}
	out := execute(t, tpl, "library/button", &w.CtxData{Ctx: ctx, Data: res})
	for _, want := range []string{
		`action="/lib/collections/add"`,
		`<input type="text" name="name" value="Season 1." list="collect-names" required`,
		// On a phone the field has its own line: beside a long button
		// (fr, nl) it was 100px wide.
		`<form class="flex flex-wrap gap-2 sm:max-w-md"`,
		`class="input input-sm max-sm:h-11 flex-1 max-sm:basis-full min-w-0`,
		`<datalist id="collect-names"><option value="Kids"></option><option value="Later"></option></datalist>`,
		"To collection",
		"A collection name cannot start with a dot or end with a dot or a space.",
		`href="/lib/collections?c=` + a.ID.String() + `"`,
		`action="/lib/collections/remove"`,
		`<input type="hidden" name="c" value="` + a.ID.String() + `" />`,
		`aria-label="Remove from “Kids”"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q", want)
		}
	}
	if n := strings.Count(out, `<input type="hidden" name="_csrf" value="tok" />`); n != 2 {
		t.Errorf("%d forms with the token, want 2: the form and the chip", n)
	}
	if strings.Contains(out, `value="`+b.ID.String()+`"`) {
		t.Error("a chip for a collection that does not hold the resource")
	}

	// One's own upload: no library button, the form all the same.
	up := &ExtendedResource{ResourceResponse: &ra.ResourceResponse{ID: uploadU}, InLibrary: true, Collect: &CollectForm{All: []*models.Collection{a}}}
	out = execute(t, tpl, "library/button", &w.CtxData{Ctx: ctx, Data: up})
	if !strings.Contains(out, `action="/lib/collections/add"`) || strings.Contains(out, `action="/lib/remove"`) {
		t.Errorf("one's own upload: want the form and no library button: %q", out)
	}
}
