package library

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/handlers/library/shared"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/web"
)

// collectionsEnv is a database with two users whose libraries hold testTorrent
// and testClip, and a router of the collection routes signed in as the first.
type collectionsEnv struct {
	db       *pg.DB
	me, them uuid.UUID
	r        *gin.Engine
}

func newCollectionsEnv(t *testing.T) *collectionsEnv {
	t.Helper()
	db := pgtest.Start(t)
	e := &collectionsEnv{db: db}
	for _, id := range []string{testTorrent, testClip} {
		if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'n', 1, 1)`, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []*uuid.UUID{&e.me, &e.them} {
		if _, err := db.QueryOne(pg.Scan(u), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{testTorrent, testClip} {
			if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, 'n')`, *u, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = locales.Close() })
	h := &Handler{pg: pgtest.CS(t, db)}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gin.Recovery(), i18n.GinMiddleware(i18n.New(locales.FS())), func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), auth.UserContext{}, &models.User{UserID: e.me})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	// As handler.go registers them.
	r.GET("/lib/:type", h.index)
	cg := r.Group("/lib/collections")
	cg.POST("/new", h.collectionNew)
	cg.POST("/rename", h.collectionRename)
	cg.POST("/delete", h.collectionDelete)
	cg.POST("/add", h.collectionAdd)
	cg.POST("/remove", h.collectionRemove)
	e.r = r
	return e
}

// collection makes u's collection name holding ids.
func (e *collectionsEnv) collection(t *testing.T, u uuid.UUID, name string, ids ...string) *models.Collection {
	t.Helper()
	ctx := context.Background()
	c, _, err := models.CreateCollection(ctx, e.db, u, name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := models.AddCollectionItems(ctx, e.db, u, c.ID, ids); err != nil {
		t.Fatal(err)
	}
	return c
}

// post sends form to path as a form of the page returnURL would; "" is a
// browser without JS, which sends no X-Return-Url. hdr are more headers.
func (e *collectionsEnv) post(t *testing.T, path string, form url.Values, returnURL string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if returnURL != "" {
		req.Header.Set("X-Return-Url", returnURL)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

func (e *collectionsEnv) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

// redirect is where w redirects, with its query.
func redirect(t *testing.T, w *httptest.ResponseRecorder) (string, url.Values) {
	t.Helper()
	if w.Code != http.StatusFound {
		t.Fatalf("status %d, want a redirect; body %q", w.Code, w.Body.String())
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc.Path, loc.Query()
}

// itemsOf are the rows in collection id, whoever's it is.
func (e *collectionsEnv) itemsOf(t *testing.T, id uuid.UUID) []string {
	t.Helper()
	var ids []string
	if _, err := e.db.Query(&ids, `SELECT resource_id FROM collection_item WHERE collection_id = ? ORDER BY resource_id`, id); err != nil {
		t.Fatal(err)
	}
	return ids
}

// Someone else's collection is not found on every route, as an unknown one
// and a c that is no id: 404, and the collection, its name and its items as
// they were. Not 403: an id must not tell that it exists.
func TestCollectionOfSomeoneElseIsNotFound(t *testing.T) {
	e := newCollectionsEnv(t)
	theirs := e.collection(t, e.them, "Theirs", testTorrent)
	for _, c := range []struct{ name, id string }{
		{"someone else's", theirs.ID.String()},
		{"unknown", uuid.NewV4().String()},
		{"not an id", "theirs"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if w := e.get(t, "/lib/collections?c="+url.QueryEscape(c.id)); w.Code != http.StatusNotFound {
				t.Errorf("GET ?c=: status %d, want 404", w.Code)
			}
			for _, p := range []struct {
				path string
				form url.Values
			}{
				{"/lib/collections/rename", url.Values{"c": {c.id}, "name": {"Mine"}}},
				{"/lib/collections/delete", url.Values{"c": {c.id}}},
				{"/lib/collections/remove", url.Values{"c": {c.id}, "resource_id": {testTorrent}}},
			} {
				if w := e.post(t, p.path, p.form, "/lib/collections"); w.Code != http.StatusNotFound {
					t.Errorf("POST %s: status %d, want 404", p.path, w.Code)
				}
			}
		})
	}
	got, err := models.GetCollection(context.Background(), e.db, e.them, theirs.ID)
	if err != nil || got == nil || got.Name != "Theirs" {
		t.Fatalf("their collection: %+v, %v; want it as it was", got, err)
	}
	if items := e.itemsOf(t, theirs.ID); len(items) != 1 || items[0] != testTorrent {
		t.Errorf("their items %v, want [%s]", items, testTorrent)
	}
}

// Remove takes the selection out of the collection and leaves the library
// rows, the collection and its other items where they were.
func TestCollectionRemoveKeepsTheLibraryRows(t *testing.T) {
	e := newCollectionsEnv(t)
	mine := e.collection(t, e.me, "Mine", testTorrent, testClip)
	back := "/lib/collections?c=" + mine.ID.String()
	path, q := redirect(t, e.post(t, "/lib/collections/remove", url.Values{"c": {mine.ID.String()}, "resource_ids": {testTorrent}}, back))
	if path != "/lib/collections" || q.Get("c") != mine.ID.String() || q.Get("status") != "success" {
		t.Errorf("redirect %s?%s, want success back to the collection", path, q.Encode())
	}
	if items := e.itemsOf(t, mine.ID); len(items) != 1 || items[0] != testClip {
		t.Errorf("items %v, want [%s]", items, testClip)
	}
	for _, id := range []string{testTorrent, testClip} {
		if in, err := models.IsInLibrary(context.Background(), e.db, e.me, id); err != nil || !in {
			t.Errorf("%s: in the library %v, %v; want it kept", id, in, err)
		}
	}
}

// "To collection" by name: a new name creates the collection, the same name
// in another case finds it. Without JS the resource page's form comes back
// to that page, in its language, with the toast.
func TestCollectionAddByName(t *testing.T) {
	e := newCollectionsEnv(t)
	path, q := redirect(t, e.post(t, "/lib/collections/add", url.Values{"name": {"  Watch later "}, "resource_id": {testTorrent}}, "", i18n.LangHeader, "ru"))
	if path != "/ru/"+testTorrent || q.Get("status") != "success" || q.Get("message") != "Добавлено в коллекцию" {
		t.Errorf("redirect %s?%s, want the resource page in ru with the toast", path, q.Encode())
	}
	redirect(t, e.post(t, "/lib/collections/add", url.Values{"name": {"watch LATER"}, "resource_ids": {testTorrent + "," + testClip}}, "/lib/"))
	cols, err := models.ListCollections(context.Background(), e.db, e.me)
	if err != nil || len(cols) != 1 || cols[0].Name != "Watch later" || cols[0].ItemsCount != 2 {
		t.Fatalf("collections %+v, %v; want one, Watch later, with 2 items", cols, err)
	}
}

// Without JS a form sends no X-Return-Url: the list's forms come back to the
// list, in the page's language.
func TestCollectionFormsWithoutJS(t *testing.T) {
	e := newCollectionsEnv(t)
	path, q := redirect(t, e.post(t, "/lib/collections/new", url.Values{"name": {"Kids"}}, "", i18n.LangHeader, "de"))
	if path != "/de/lib/collections" || q.Get("status") != "success" {
		t.Errorf("new: redirect %s?%s, want /de/lib/collections", path, q.Encode())
	}
	cols, err := models.ListCollections(context.Background(), e.db, e.me)
	if err != nil || len(cols) != 1 {
		t.Fatalf("collections %+v, %v", cols, err)
	}
	id := cols[0].ID.String()
	if path, _ := redirect(t, e.post(t, "/lib/collections/rename", url.Values{"c": {id}, "name": {"Family"}}, "")); path != "/lib/collections" {
		t.Errorf("rename: redirect %s, want /lib/collections", path)
	}
	if path, _ := redirect(t, e.post(t, "/lib/collections/delete", url.Values{"c": {id}}, "")); path != "/lib/collections" {
		t.Errorf("delete: redirect %s, want /lib/collections", path)
	}
	e.collection(t, e.me, "Chip", testTorrent)
	chip := e.collection(t, e.me, "Chip")
	if path, _ := redirect(t, e.post(t, "/lib/collections/remove", url.Values{"c": {chip.ID.String()}, "resource_id": {testTorrent}}, "")); path != "/"+testTorrent {
		t.Errorf("remove: redirect %s, want the resource page", path)
	}
}

// A refused name or a full list comes back with its reason, a key of its
// own, not "something went wrong".
func TestCollectionErrorsSayWhy(t *testing.T) {
	e := newCollectionsEnv(t)
	e.collection(t, e.me, "Taken")
	other := e.collection(t, e.me, "Other")
	for _, c := range []struct {
		path string
		form url.Values
		key  string
	}{
		{"/lib/collections/new", url.Values{"name": {"   "}}, "library.collections.err.empty"},
		{"/lib/collections/new", url.Values{"name": {strings.Repeat("x", 65)}}, "library.collections.err.long"},
		{"/lib/collections/new", url.Values{"name": {"a/b"}}, "library.collections.err.char"},
		{"/lib/collections/new", url.Values{"name": {".hidden"}}, "library.collections.err.edge"},
		{"/lib/collections/rename", url.Values{"c": {other.ID.String()}, "name": {"TAKEN"}}, "library.collections.err.taken"},
		{"/lib/collections/add", url.Values{"name": {"a\\b"}, "resource_id": {testTorrent}}, "library.collections.err.char"},
	} {
		_, q := redirect(t, e.post(t, c.path, c.form, "/lib/collections"))
		if q.Get("status") != "error" || q.Get("err") != c.key {
			t.Errorf("%s %v: %s, want error %s", c.path, c.form, q.Encode(), c.key)
		}
	}
	// Taken and Other are two of them.
	for i := 2; i < models.CollectionLimit; i++ {
		e.collection(t, e.me, fmt.Sprintf("c%d", i))
	}
	_, q := redirect(t, e.post(t, "/lib/collections/new", url.Values{"name": {"One more"}}, "/lib/collections"))
	if q.Get("err") != "library.collections.err.limit" {
		t.Errorf("past the limit: %s, want library.collections.err.limit", q.Encode())
	}
}

// collectionsPage renders the library page of data as /lib/collections, the
// session's CSRF token "tok".
func collectionsPage(t *testing.T, data *IndexData, errKey string) string {
	t.Helper()
	ctx := &web.Context{Lang: "en", Path: "/lib/collections", CSRF: "tok", ErrKey: errKey, Data: data}
	return render(t, withUploads(parseLibrary(t), true), `{{ template "main" . }}`, ctx)
}

var pillRe = regexp.MustCompile(`<a class="btn btn-sm [^"]*" href="([^"]*)"( aria-current="page")?`)

// The list: a form for a new collection; a row per collection to open it,
// with its count, and a menu to rename or delete it, deleting said first to
// leave the items in the library. Every form carries the session's token:
// without JS nothing else would. The second row of the menu is the list's
// pill alone, open.
func TestCollectionsListRenders(t *testing.T) {
	a := &models.Collection{ID: uuid.NewV4(), Name: "Kids", ItemsCount: 1}
	b := &models.Collection{ID: uuid.NewV4(), Name: "Watch later", ItemsCount: 3}
	data := &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeCollections}, Counts: models.LibraryCounts{All: 4, Torrents: 4}, Collections: []*models.Collection{a, b}}
	out := collectionsPage(t, data, "")
	for _, want := range []string{
		`action="/lib/collections/new"`,
		`href="/lib/collections?c=` + a.ID.String() + `"`,
		`href="/lib/collections?c=` + b.ID.String() + `"`,
		">1 item<", ">3 items<",
		`action="/lib/collections/rename"`, `action="/lib/collections/delete"`,
		`<input type="hidden" name="c" value="` + a.ID.String() + `" />`,
		"Delete “Kids”? Its items stay in your library.",
		`aria-label="Rename or delete “Watch later”"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q", want)
		}
	}
	if n := strings.Count(out, `<input type="hidden" name="_csrf" value="tok" />`); n != 5 {
		t.Errorf("%d forms with the token, want 5: new, and rename and delete of each", n)
	}
	for _, not := range []string{`id="bulk-collect"`, `id="bulk-remove"`, "No collections yet"} {
		if strings.Contains(out, not) {
			t.Errorf("the list has %q", not)
		}
	}
	pills := pillRe.FindAllStringSubmatch(out, -1)
	if len(pills) != 1 || pills[0][1] != "/lib/collections" || pills[0][2] == "" {
		t.Errorf("pills %q, want All collections alone, open", pills)
	}

	empty := collectionsPage(t, &IndexData{Args: data.Args, Counts: data.Counts}, "")
	if !strings.Contains(empty, "No collections yet") || !strings.Contains(empty, `action="/lib/collections/new"`) {
		t.Error("no collections: no empty state or no form")
	}
	refused := collectionsPage(t, data, "library.collections.err.limit")
	if !strings.Contains(refused, `<p role="alert" class="text-sm text-error mb-3 max-sm:mt-3">You have 100 collections`) {
		t.Error("the limit's reason is not shown")
	}
}

// The limit's text in every locale says the limit there is.
func TestCollectionLimitTextSaysTheLimit(t *testing.T) {
	files, err := filepath.Glob("../../locales/*.json")
	if err != nil || len(files) != 12 {
		t.Fatalf("locales %v, %v", files, err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if s, _ := m["library.collections.err.limit"].(string); !strings.Contains(s, strconv.Itoa(models.CollectionLimit)) {
			t.Errorf("%s: %q does not say %d", f, s, models.CollectionLimit)
		}
	}
}

// An open collection: its rows as a row tab lists them, and two pills, the
// list's and its own, the own one open. Select mode there only takes rows
// out of it, with the collection riding along, and offers no
// "To collection"; on any other tab it does, with the names to pick from.
func TestCollectionPageRenders(t *testing.T) {
	a := &models.Collection{ID: uuid.NewV4(), Name: "Kids", ItemsCount: 1}
	b := &models.Collection{ID: uuid.NewV4(), Name: "Watch later", ItemsCount: 3}
	row := &models.Library{ResourceID: testTorrent, CreatedAt: time.Now(), Torrent: &models.TorrentResource{Name: "Album"}}
	counts := models.LibraryCounts{All: 4, Torrents: 4, Other: 4}
	out := collectionsPage(t, &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeCollections, Collection: a.ID}, Counts: counts, Items: []any{row}, Collections: []*models.Collection{a, b}, Collection: a}, "")
	pills := pillRe.FindAllStringSubmatch(out, -1)
	if len(pills) != 2 || pills[0][1] != "/lib/collections" || pills[0][2] != "" || pills[1][1] != "/lib/collections?c="+a.ID.String() || pills[1][2] == "" {
		t.Errorf("pills %q, want All collections, then Kids open", pills)
	}
	for _, want := range []string{
		`href="/` + testTorrent + `"`,
		`action="/lib/collections/remove"`,
		`<input type="hidden" name="c" value="` + a.ID.String() + `" form="bulk-remove">`,
		"Remove from collection",
		`data-bulk-confirm="Remove the selection from this collection? It stays in your library."`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("a collection: no %q", want)
		}
	}
	if strings.Contains(out, `id="bulk-collect"`) || strings.Contains(out, `action="/lib/remove"`) {
		t.Error("select mode in a collection can put rows elsewhere or take them out of the library")
	}
	var filter string
	for _, f := range filterForms(out) {
		filter = f[0]
	}
	if !strings.Contains(filter, `<input type="hidden" name="c" value="`+a.ID.String()+`">`) {
		t.Errorf("the sort form loses the collection: %q", filter)
	}

	other := collectionsPage(t, &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeOther}, Counts: counts, Items: []any{row}, Collections: []*models.Collection{a, b}}, "")
	for _, want := range []string{
		`<form id="bulk-collect"`, `action="/lib/collections/add"`,
		`<option value="Kids"></option><option value="Watch later"></option>`,
		`action="/lib/remove"`,
	} {
		if !strings.Contains(other, want) {
			t.Errorf("Other: no %q", want)
		}
	}
}

const libraryFixtureRegen = "UPDATE_FIXTURES=1 go test -count=1 -ldflags '-X google.golang.org/protobuf/reflect/protoregistry.conflictPolicy=ignore' " +
	`./handlers/library/ -run TestLibraryPageFixtureIsCurrent`

// The library page's markup assets/src/js/lib/bulkCollect.test.js runs
// app/bulk_select.js against: the Other tab with two rows and two
// collections, from the real templates. Committed, because `npm test` must
// not need a Go toolchain; generated, because a hand-written copy would keep
// passing after the template changed.
func TestLibraryPageFixtureIsCurrent(t *testing.T) {
	tpl := withUploads(parseLibrary(t), true).Funcs(template.FuncMap{
		"asset": func(name string) template.HTML { return template.HTML(`<script src="/assets/` + name + `"></script>`) },
	})
	added := time.Now().Add(-49 * time.Hour)
	data := &IndexData{
		Args:   &shared.IndexArgs{Section: shared.SectionTypeOther},
		Counts: models.LibraryCounts{All: 2, Torrents: 2, Other: 2},
		Items: []any{
			&models.Library{ResourceID: testTorrent, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Album"}},
			&models.Library{ResourceID: testClip, CreatedAt: added, Torrent: &models.TorrentResource{Name: "Notes"}},
		},
		Collections: []*models.Collection{
			{ID: uuid.FromStringOrNil("6f0b1d4e-0000-4000-8000-000000000001"), Name: "Kids", ItemsCount: 1},
			{ID: uuid.FromStringOrNil("6f0b1d4e-0000-4000-8000-000000000002"), Name: "Watch later", ItemsCount: 0},
		},
	}
	body := render(t, tpl, `{{ template "main" . }}`, &web.Context{Lang: "en", Path: "/lib/other", CSRF: "csrf-token", Data: data})
	got := []byte("<!-- Generated by handlers/library TestLibraryPageFixtureIsCurrent — do not edit.\n     " + libraryFixtureRegen + " -->\n" + body + "\n")
	const path = "../../assets/src/js/lib/__fixtures__/library-page.html"
	if os.Getenv("UPDATE_FIXTURES") != "" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v — generate it with:\n\n    %s", err, libraryFixtureRegen)
	}
	if !bytes.Equal(want, got) {
		t.Errorf("%s is stale. Regenerate it, then run `npm test`:\n\n    %s", path, libraryFixtureRegen)
	}
}
