package api

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/prometheus/client_golang/prometheus"
	uuid "github.com/satori/go.uuid"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/libapi"
)

// The library rows of the fixture: one of each source, and of each Media
// section.
const (
	fxTorrent = "1000000000000000000000000000000000000001" // a torrent nothing was recognized in
	fxMovie   = "1000000000000000000000000000000000000002" // a pack of two movies
	fxSeries  = "1000000000000000000000000000000000000003"
	fxUpload  = "9c5db5752b7c0000000000000000000000000004" // an upload that is a movie
	fxClip    = "a71016d624820000000000000000000000000005"
	fxLink    = "a71016d624820000000000000000000000000006" // a direct link
	fxForeign = "1000000000000000000000000000000000000007" // the stranger's row only
)

type apiFixture struct {
	db              *pg.DB
	r               *gin.Engine
	owner, stranger uuid.UUID
}

// newAPIFixture is a database with the fixture's rows, and the API's library
// and collection routes behind a user taken from X-Test-User (authorize and
// the key are handler_test.go's).
func newAPIFixture(t *testing.T) *apiFixture {
	t.Helper()
	db := pgtest.Start(t)
	f := &apiFixture{db: db}
	newUser := func() uuid.UUID {
		var id uuid.UUID
		if _, err := db.QueryOne(pg.Scan(&id), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
			t.Fatal(err)
		}
		return id
	}
	f.owner, f.stranger = newUser(), newUser()
	for i, q := range []string{
		`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?0, 'torrent', 1, 1), (?1, 'pack', 2, 2), (?2, 'show', 1, 1), (?3, 'upload', 1, 1), (?4, 'clip', 1, 1), (?5, 'link', 1, 1), (?6, 'foreign', 1, 1)`,
		`UPDATE torrent_resource SET link_kind = 'clip', link_host = 'v.example' WHERE resource_id = ?4`,
		`UPDATE torrent_resource SET link_kind = 'direct', link_host = 'files.example' WHERE resource_id = ?5`,
		`INSERT INTO media_info (resource_id, status) VALUES (?1, ?7), (?2, ?7), (?3, ?7)`,
		`INSERT INTO movie (resource_id, title) VALUES (?1, 'm1'), (?1, 'm2'), (?3, 'u')`,
		`INSERT INTO series (resource_id, title) VALUES (?2, 's')`,
	} {
		if _, err := db.Exec(q, fxTorrent, fxMovie, fxSeries, fxUpload, fxClip, fxLink, fxForeign, models.MediaInfoStatusDone); err != nil {
			t.Fatalf("fixture %d: %v", i, err)
		}
	}
	// Distinct added times, so the order of every list is fixed.
	for i, id := range []string{fxTorrent, fxMovie, fxSeries, fxUpload, fxClip, fxLink} {
		if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name, created_at) VALUES (?, ?, ?, now() - ? * interval '1 minute')`, f.owner, id, id, i); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, 'foreign')`, f.stranger, fxForeign); err != nil {
		t.Fatal(err)
	}
	f.r = collectionsRouter(&Handler{pg: pgtest.CS(t, db)})
	return f
}

func collectionsRouter(h *Handler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if id, err := uuid.FromString(c.GetHeader("X-Test-User")); err == nil {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), auth.UserContext{}, &models.User{UserID: id}))
		}
		c.Next()
	})
	// As RegisterHandler registers them.
	r.GET("/library", h.listLibrary)
	r.GET("/library/:resource_id", h.getLibraryItem)
	r.GET("/collections", h.listCollections)
	r.POST("/collections", h.createCollection)
	r.PATCH("/collections/:id", h.renameCollection)
	r.DELETE("/collections/:id", h.deleteCollection)
	r.POST("/collections/:id/items", h.addCollectionItems)
	r.DELETE("/collections/:id/items/:resource_id", h.removeCollectionItem)
	return r
}

func (f *apiFixture) do(t *testing.T, uid uuid.UUID, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-Test-User", uid.String())
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	return w
}

// want answers status, and decodes the body into out unless it is nil.
func want(t *testing.T, w *httptest.ResponseRecorder, status int, out any) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%v: %s", err, w.Body.String())
		}
	}
}

func (f *apiFixture) list(t *testing.T, uid uuid.UUID, query string) libapi.LibraryListResponse {
	t.Helper()
	var res libapi.LibraryListResponse
	want(t, f.do(t, uid, http.MethodGet, "/library?limit=1000&"+query, ""), http.StatusOK, &res)
	return res
}

func ids(items []libapi.LibraryItem) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.ResourceID)
	}
	return out
}

// apiOpCount is webui_collection_ops_total{surface="api", op}.
func apiOpCount(t *testing.T, op string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range families {
		if mf.GetName() != "webui_collection_ops_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			l := map[string]string{}
			for _, p := range m.GetLabel() {
				l[p.GetName()] = p.GetValue()
			}
			if l["surface"] == "api" && l["op"] == op {
				return m.GetCounter().GetValue()
			}
		}
	}
	t.Fatalf("no api/%s series", op)
	return 0
}

// type= lists what the site's section of the same name lists, by the same
// predicate (one predicate for the site and the API, design §3.2), and every
// item says its source and media as the sections do.
func TestListLibraryTypesAgreeWithSections(t *testing.T) {
	f := newAPIFixture(t)
	ctx := context.Background()
	for typ, kind := range map[string]models.LibraryKind{
		"all": models.LibraryAll, "torrents": models.LibraryTorrents, "uploads": models.LibraryUploads,
		"links": models.LibraryLinks, "clips": models.LibraryClips, "other": models.LibraryOther,
	} {
		site, err := models.GetLibraryRows(ctx, f.db, f.owner, models.SortTypeRecentlyAdded, kind)
		if err != nil {
			t.Fatal(err)
		}
		siteIDs := libraryIDsOf(site)
		res := f.list(t, f.owner, "type="+typ)
		if got := ids(res.Items); !reflect.DeepEqual(got, siteIDs) || res.Count != len(siteIDs) || res.Type != typ {
			t.Errorf("type=%s: %v (%d, type %q), the site's section %v", typ, got, res.Count, res.Type, siteIDs)
		}
	}
	// movies and series list the rows of the site's cards, a row per card.
	cards := map[string][]string{}
	movies, err := models.GetLibraryMovieListFiltered(ctx, f.db, f.owner, models.SortTypeRecentlyAdded, models.LibraryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range movies {
		cards["movies"] = append(cards["movies"], m.ResourceID)
	}
	series, err := models.GetLibrarySeriesListFiltered(ctx, f.db, f.owner, models.SortTypeRecentlyAdded, models.LibraryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range series {
		cards["series"] = append(cards["series"], s.ResourceID)
	}
	for _, typ := range []string{"movies", "series"} {
		got := ids(f.list(t, f.owner, "type="+typ).Items)
		slices.Sort(got)
		slices.Sort(cards[typ])
		if !reflect.DeepEqual(got, cards[typ]) {
			t.Errorf("type=%s: %v, the site's cards %v", typ, got, cards[typ])
		}
	}

	wantItem := map[string][2]string{ // source, media
		fxTorrent: {"torrent", "other"}, fxMovie: {"torrent", "movie"}, fxSeries: {"torrent", "series"},
		fxUpload: {"upload", "movie"}, fxClip: {"link", "clip"}, fxLink: {"link", "other"},
	}
	// The type of each media value lists exactly the items of that value; a
	// value this test does not know (a later one, as audio) is listed under
	// other, for as long as /v1 lasts.
	byMedia := func(m string) string {
		if t, ok := map[string]string{"movie": "movies", "series": "series", "clip": "clips"}[m]; ok {
			return t
		}
		return "other"
	}
	bySource := map[string]string{"torrent": "torrents", "upload": "uploads", "link": "links"}
	lists := map[string][]string{}
	for _, typ := range []string{"torrents", "uploads", "links", "movies", "series", "clips", "other"} {
		lists[typ] = ids(f.list(t, f.owner, "type="+typ).Items)
	}
	all := f.list(t, f.owner, "")
	if len(all.Items) != len(wantItem) {
		t.Fatalf("all: %v", ids(all.Items))
	}
	for _, it := range all.Items {
		w := wantItem[it.ResourceID]
		if it.Source != w[0] || it.Media != w[1] {
			t.Errorf("%s: source %q media %q, want %v", it.ResourceID, it.Source, it.Media, w)
		}
		if it.Collections == nil || len(it.Collections) != 0 {
			t.Errorf("%s: collections %#v, want []", it.ResourceID, it.Collections)
		}
		for typ, got := range lists {
			if in := typ == byMedia(it.Media) || typ == bySource[it.Source]; slices.Contains(got, it.ResourceID) != in {
				t.Errorf("%s (%s, %s) in type=%s: %v, want %v", it.ResourceID, it.Source, it.Media, typ, !in, in)
			}
		}
	}
	// On the wire: an empty list, not null; the new fields beside the old.
	w := f.do(t, f.owner, http.MethodGet, "/library/"+fxClip, "")
	var raw map[string]any
	want(t, w, http.StatusOK, &raw)
	if keys := slices.Sorted(maps.Keys(raw)); !reflect.DeepEqual(keys, []string{"added_at", "collections", "files_count", "media", "name", "resource_id", "size", "source"}) ||
		!strings.Contains(w.Body.String(), `"collections":[]`) || raw["source"] != "link" || raw["media"] != "clip" {
		t.Errorf("item %s", w.Body.String())
	}

	// Unchanged: the movies/series filters elsewhere, an unknown type.
	for q, msg := range map[string]string{
		"type=clips&sort=year":       "sort=year needs type",
		"type=other&watched=watched": "watched=watched needs type",
		"type=uploads&sort=rating":   "sort=rating needs type",
		"type=audio":                 "type must be all, torrents, uploads, links, movies, series, clips or other",
	} {
		if w := f.do(t, f.owner, http.MethodGet, "/library?"+q, ""); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), msg) {
			t.Errorf("%s: %d %s", q, w.Code, w.Body.String())
		}
	}
	if w := f.do(t, f.owner, http.MethodGet, "/library?type=series&sort=year&watched=unwatched", ""); w.Code != http.StatusOK {
		t.Errorf("series by year, unwatched: %d %s", w.Code, w.Body.String())
	}
}

func libraryIDsOf(ls []*models.Library) []string {
	out := []string{}
	for _, l := range ls {
		out = append(out, l.ResourceID)
	}
	return out
}

// Every row of design §5.4's table, someone else's collection on each.
func TestCollectionsEndpoints(t *testing.T) {
	f := newAPIFixture(t)
	owner, stranger := f.owner, f.stranger
	create := func(uid uuid.UUID, name string, status int) libapi.Collection {
		t.Helper()
		var c libapi.Collection
		want(t, f.do(t, uid, http.MethodPost, "/collections", `{"name":`+jsonString(name)+`}`), status, &c)
		return c
	}
	listCols := func(uid uuid.UUID) libapi.CollectionListResponse {
		t.Helper()
		var res libapi.CollectionListResponse
		want(t, f.do(t, uid, http.MethodGet, "/collections", ""), http.StatusOK, &res)
		return res
	}
	notFoundBody := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		if w.Code != http.StatusNotFound || errCode(t, w) != libapi.CodeNotFound {
			t.Fatalf("status %d %s, want 404 not_found", w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	var kids, b libapi.Collection
	t.Run("create", func(t *testing.T) {
		if res := listCols(owner); res.Items == nil || len(res.Items) != 0 || res.Count != 0 {
			t.Fatalf("empty list %+v", res)
		}
		n := apiOpCount(t, "create")
		kids = create(owner, "  Kids ", http.StatusCreated)
		if kids.Name != "Kids" || kids.ItemsCount != 0 || uuid.FromStringOrNil(kids.ID) == uuid.Nil || kids.CreatedAt.IsZero() {
			t.Fatalf("created %+v", kids)
		}
		// The same name in another case is the same collection: 200, no new one.
		if again := create(owner, "kids", http.StatusOK); again.ID != kids.ID || again.Name != "Kids" {
			t.Errorf("again %+v, want %+v", again, kids)
		}
		if got := apiOpCount(t, "create") - n; got != 1 {
			t.Errorf("%v creates counted, want 1", got)
		}
		b = create(owner, "b", http.StatusCreated)
		// Names are the stranger's own.
		if s := create(stranger, "Kids", http.StatusCreated); s.ID == kids.ID {
			t.Error("the stranger got the owner's collection")
		}
		for _, bad := range []string{"", "   ", "a/b", ".hidden", "dot.", strings.Repeat("x", 65)} {
			w := f.do(t, owner, http.MethodPost, "/collections", `{"name":`+jsonString(bad)+`}`)
			if w.Code != http.StatusBadRequest || errCode(t, w) != libapi.CodeBadRequest {
				t.Errorf("%q: %d %s", bad, w.Code, w.Body.String())
			}
		}
		// The reason, in the message; an empty or missing name too.
		for body, reason := range map[string]error{
			`{"name":"a/b"}`: models.ErrCollectionNameChar,
			`{"name":""}`:    models.ErrCollectionNameEmpty,
			`{"name":"  "}`:  models.ErrCollectionNameEmpty,
			`{"name":null}`:  models.ErrCollectionNameEmpty,
			`{}`:             models.ErrCollectionNameEmpty,
		} {
			var e libapi.ErrorResponse
			if want(t, f.do(t, owner, http.MethodPost, "/collections", body), http.StatusBadRequest, &e); e.Error.Message != reason.Error() {
				t.Errorf("%s: %+v, want %q", body, e, reason)
			}
		}
		if res := listCols(owner); res.Count != 2 || res.Items[0].ID != b.ID || res.Items[1].ID != kids.ID {
			t.Errorf("by name key: %+v", res)
		}
	})

	t.Run("limit", func(t *testing.T) {
		full := uuid.NewV4()
		if _, err := f.db.Exec(`INSERT INTO "user" (user_id, email) VALUES (?, ?)`, full, full.String()+"@example.com"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.Exec(`INSERT INTO collection (user_id, name, name_key) SELECT ?, 'C' || i, 'c' || i FROM generate_series(1, ?) i`, full, models.CollectionLimit); err != nil {
			t.Fatal(err)
		}
		w := f.do(t, full, http.MethodPost, "/collections", `{"name":"one more"}`)
		if w.Code != http.StatusConflict || errCode(t, w) != libapi.CodeConflict {
			t.Errorf("the 101st: %d %s", w.Code, w.Body.String())
		}
		// At the limit an existing name still answers with its collection.
		if c := create(full, "c7", http.StatusOK); c.Name != "C7" {
			t.Errorf("existing at the limit: %+v", c)
		}
	})

	add := func(uid uuid.UUID, id, body string) *httptest.ResponseRecorder {
		return f.do(t, uid, http.MethodPost, "/collections/"+id+"/items", body)
	}
	t.Run("add", func(t *testing.T) {
		n := apiOpCount(t, "add")
		var res libapi.CollectionItemsResponse
		// Own, foreign, own, a duplicate in another case, one nobody has.
		want(t, add(owner, kids.ID, `{"resource_ids":["`+fxMovie+`","`+fxForeign+`","`+fxClip+`","`+strings.ToUpper(fxMovie)+`","2000000000000000000000000000000000000000"]}`), http.StatusOK, &res)
		if res.Added != 2 || res.ItemsCount != 2 || !reflect.DeepEqual(res.NotInLibrary, []string{fxForeign, "2000000000000000000000000000000000000000"}) {
			t.Errorf("add %+v", res)
		}
		// Again: nothing new, and an empty list, not null.
		w := add(owner, kids.ID, `{"resource_ids":["`+fxMovie+`"]}`)
		want(t, w, http.StatusOK, &res)
		if res.Added != 0 || res.ItemsCount != 2 || !strings.Contains(w.Body.String(), `"not_in_library":[]`) {
			t.Errorf("again %s", w.Body.String())
		}
		if got := apiOpCount(t, "add") - n; got != 2 {
			t.Errorf("%v adds counted, want 2", got)
		}
		// The stranger's own row cannot go into the owner's collection, nor
		// the owner's rows into it through the stranger.
		foreign := notFoundBody(add(stranger, kids.ID, `{"resource_ids":["`+fxForeign+`"]}`))
		missing := notFoundBody(add(owner, uuid.NewV4().String(), `{"resource_ids":["`+fxMovie+`"]}`))
		if foreign != missing {
			t.Errorf("someone else's %s, a missing one %s: want the same", foreign, missing)
		}
		for name, body := range map[string]string{
			"none":         `{"resource_ids":[]}`,
			"no field":     `{}`,
			"1001":         `{"resource_ids":[` + strings.TrimSuffix(strings.Repeat(`"`+fxMovie+`",`, 1001), ",") + `]}`,
			"not an id":    `{"resource_ids":["` + fxMovie + `","xyz"]}`,
			"a magnet":     `{"resource_ids":["magnet:?xt=urn:btih:` + fxMovie + `"]}`,
			"not a list":   `{"resource_ids":"` + fxMovie + `"}`,
			"not a object": `[]`,
		} {
			if w := add(owner, kids.ID, body); w.Code != http.StatusBadRequest {
				t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
			}
		}
		// 1000 is the bound, not past it.
		thousand := make([]string, 1000)
		for i := range thousand {
			thousand[i] = fmt.Sprintf("%040x", i)
		}
		thousand[0] = fxSeries
		body, _ := json.Marshal(map[string][]string{"resource_ids": thousand})
		want(t, add(owner, b.ID, string(body)), http.StatusOK, &res)
		if res.Added != 1 || res.ItemsCount != 1 || len(res.NotInLibrary) != 999 {
			t.Errorf("1000 ids: added %d, %d items, %d not in the library", res.Added, res.ItemsCount, len(res.NotInLibrary))
		}
	})

	t.Run("item labels and list", func(t *testing.T) {
		var it libapi.LibraryItem
		want(t, f.do(t, owner, http.MethodGet, "/library/"+fxMovie, ""), http.StatusOK, &it)
		if !reflect.DeepEqual(it.Collections, []string{kids.ID}) {
			t.Errorf("collections of %s: %v, want [%s]", fxMovie, it.Collections, kids.ID)
		}
		want(t, f.do(t, owner, http.MethodPost, "/collections/"+b.ID+"/items", `{"resource_ids":["`+fxMovie+`"]}`), http.StatusOK, nil)
		want(t, f.do(t, owner, http.MethodGet, "/library/"+fxMovie, ""), http.StatusOK, &it)
		if !reflect.DeepEqual(it.Collections, []string{b.ID, kids.ID}) {
			t.Errorf("collections of %s: %v, want by name [b Kids]", fxMovie, it.Collections)
		}
		if res := listCols(owner); res.Items[0].ItemsCount != 2 || res.Items[1].ItemsCount != 2 {
			t.Errorf("counts %+v", res.Items)
		}

		n := apiOpCount(t, "list")
		res := f.list(t, owner, "collection="+kids.ID)
		if !reflect.DeepEqual(ids(res.Items), []string{fxMovie, fxClip}) || res.Count != 2 || res.Collection != kids.ID {
			t.Errorf("kids: %v (%d), collection %q", ids(res.Items), res.Count, res.Collection)
		}
		// With type, sort, watched, limit and offset.
		for q, wantIDs := range map[string][]string{
			"type=clips":    {fxClip},
			"type=other":    {},
			"type=links":    {fxClip},
			"type=torrents": {fxMovie},
			"type=movies":   {fxMovie, fxMovie},
			"type=movies&sort=year&watched=unwatched": {fxMovie, fxMovie},
			"sort=name":        {fxClip, fxMovie},
			"limit=1&offset=1": {fxClip},
			// Past any page, not an overflow.
			"offset=9223372036854775807": {},
		} {
			res := f.list(t, owner, "collection="+strings.ToUpper(kids.ID)+"&"+q)
			if got := ids(res.Items); !reflect.DeepEqual(got, wantIDs) || res.Collection != kids.ID {
				t.Errorf("%s: %v, collection %q; want %v", q, got, res.Collection, wantIDs)
			}
		}
		if res := f.list(t, owner, "collection="+kids.ID+"&limit=1&offset=1"); res.Count != 2 {
			t.Errorf("count of a page: %d, want the 2 of the collection", res.Count)
		}
		if got := apiOpCount(t, "list") - n; got != 11 {
			t.Errorf("%v lists counted, want 11", got)
		}
		if res := f.list(t, owner, "type=all"); res.Collection != "" || len(res.Items) != 6 {
			t.Errorf("unfiltered: collection %q, %d items", res.Collection, len(res.Items))
		}
		foreign := notFoundBody(f.do(t, stranger, http.MethodGet, "/library?collection="+kids.ID, ""))
		missing := notFoundBody(f.do(t, owner, http.MethodGet, "/library?collection="+uuid.NewV4().String(), ""))
		nilID := notFoundBody(f.do(t, owner, http.MethodGet, "/library?collection="+uuid.Nil.String(), ""))
		notID := notFoundBody(f.do(t, owner, http.MethodGet, "/library?collection=kids", ""))
		// Present but empty is not the whole library.
		empty := notFoundBody(f.do(t, owner, http.MethodGet, "/library?collection=&type=all", ""))
		bare := notFoundBody(f.do(t, owner, http.MethodGet, "/library?collection", ""))
		if foreign != missing || missing != nilID || nilID != notID || notID != empty || empty != bare {
			t.Errorf("404s differ: %s %s %s %s %s %s", foreign, missing, nilID, notID, empty, bare)
		}
	})

	t.Run("remove", func(t *testing.T) {
		n := apiOpCount(t, "remove")
		del := func(uid uuid.UUID, id, rID string) *httptest.ResponseRecorder {
			return f.do(t, uid, http.MethodDelete, "/collections/"+id+"/items/"+rID, "")
		}
		foreign := notFoundBody(del(stranger, kids.ID, fxClip))
		missing := notFoundBody(del(owner, uuid.NewV4().String(), fxClip))
		if foreign != missing {
			t.Errorf("someone else's %s, a missing one %s", foreign, missing)
		}
		want(t, del(owner, kids.ID, strings.ToUpper(fxClip)), http.StatusNoContent, nil)
		notFoundBody(del(owner, kids.ID, fxClip)) // not idempotent, as DELETE /library
		notFoundBody(del(owner, kids.ID, fxForeign))
		if got := ids(f.list(t, owner, "collection="+kids.ID).Items); !reflect.DeepEqual(got, []string{fxMovie}) {
			t.Errorf("after remove: %v", got)
		}
		if got := ids(f.list(t, owner, "type=clips").Items); !reflect.DeepEqual(got, []string{fxClip}) {
			t.Errorf("the library lost the clip: %v", got)
		}
		if got := apiOpCount(t, "remove") - n; got != 1 {
			t.Errorf("%v removes counted, want 1", got)
		}
	})

	t.Run("rename", func(t *testing.T) {
		n := apiOpCount(t, "rename")
		patch := func(uid uuid.UUID, id, body string) *httptest.ResponseRecorder {
			return f.do(t, uid, http.MethodPatch, "/collections/"+id, body)
		}
		var c libapi.Collection
		want(t, patch(owner, kids.ID, `{"name":"KIDS"}`), http.StatusOK, &c) // case only
		if c.ID != kids.ID || c.Name != "KIDS" || c.ItemsCount != 1 {
			t.Errorf("case only: %+v", c)
		}
		want(t, patch(owner, kids.ID, `{"name":" Children "}`), http.StatusOK, &c)
		if c.Name != "Children" || c.ItemsCount != 1 {
			t.Errorf("renamed %+v", c)
		}
		if w := patch(owner, kids.ID, `{"name":"B"}`); w.Code != http.StatusConflict || errCode(t, w) != libapi.CodeConflict {
			t.Errorf("taken: %d %s", w.Code, w.Body.String())
		}
		for _, body := range []string{`{"name":"a\\b"}`, `{"name":""}`, `{}`, `nope`} {
			if w := patch(owner, kids.ID, body); w.Code != http.StatusBadRequest {
				t.Errorf("%s: %d %s", body, w.Code, w.Body.String())
			}
		}
		for _, body := range []string{`{"name":""}`, `{}`} {
			var e libapi.ErrorResponse
			if want(t, patch(owner, kids.ID, body), http.StatusBadRequest, &e); e.Error.Message != models.ErrCollectionNameEmpty.Error() {
				t.Errorf("%s: %+v", body, e)
			}
		}
		foreign := notFoundBody(patch(stranger, kids.ID, `{"name":"mine"}`))
		missing := notFoundBody(patch(owner, uuid.NewV4().String(), `{"name":"mine"}`))
		if foreign != missing {
			t.Errorf("someone else's %s, a missing one %s", foreign, missing)
		}
		if got := apiOpCount(t, "rename") - n; got != 2 {
			t.Errorf("%v renames counted, want 2", got)
		}
		if res := listCols(owner); res.Items[1].Name != "Children" {
			t.Errorf("list after rename: %+v", res.Items)
		}
	})

	t.Run("delete", func(t *testing.T) {
		n := apiOpCount(t, "delete")
		foreign := notFoundBody(f.do(t, stranger, http.MethodDelete, "/collections/"+kids.ID, ""))
		missing := notFoundBody(f.do(t, owner, http.MethodDelete, "/collections/"+uuid.NewV4().String(), ""))
		if foreign != missing {
			t.Errorf("someone else's %s, a missing one %s", foreign, missing)
		}
		want(t, f.do(t, owner, http.MethodDelete, "/collections/"+kids.ID, ""), http.StatusNoContent, nil)
		notFoundBody(f.do(t, owner, http.MethodDelete, "/collections/"+kids.ID, ""))
		// The library keeps every row, and the other collection its items.
		if got := f.list(t, owner, ""); len(got.Items) != 6 {
			t.Errorf("library after delete: %v", ids(got.Items))
		}
		var it libapi.LibraryItem
		want(t, f.do(t, owner, http.MethodGet, "/library/"+fxMovie, ""), http.StatusOK, &it)
		if !reflect.DeepEqual(it.Collections, []string{b.ID}) {
			t.Errorf("collections of %s after delete: %v", fxMovie, it.Collections)
		}
		if got := apiOpCount(t, "delete") - n; got != 1 {
			t.Errorf("%v deletes counted, want 1", got)
		}
	})

	// Put in one at a time, against the library's order (fxTorrent is its
	// newest row, fxLink its oldest): recent is the collection's order, as
	// the site's collection page has it; name and type are as without it.
	t.Run("order", func(t *testing.T) {
		c := create(owner, "order", http.StatusCreated)
		for _, rID := range []string{fxTorrent, fxClip, fxLink} {
			want(t, add(owner, c.ID, `{"resource_ids":["`+rID+`"]}`), http.StatusOK, nil)
		}
		site, err := models.GetCollectionRows(context.Background(), f.db, owner, uuid.FromStringOrNil(c.ID), models.SortTypeRecentlyAdded)
		if err != nil {
			t.Fatal(err)
		}
		if got, siteIDs := ids(f.list(t, owner, "collection="+c.ID).Items), libraryIDsOf(site); !reflect.DeepEqual(got, []string{fxLink, fxClip, fxTorrent}) || !reflect.DeepEqual(got, siteIDs) {
			t.Errorf("recent: %v, the site %v, want [link clip torrent]", got, siteIDs)
		}
		for q, wantIDs := range map[string][]string{
			"type=links": {fxLink, fxClip},
			"sort=name":  {fxClip, fxLink, fxTorrent},
		} {
			if got := ids(f.list(t, owner, "collection="+c.ID+"&"+q).Items); !reflect.DeepEqual(got, wantIDs) {
				t.Errorf("%s: %v, want %v", q, got, wantIDs)
			}
		}
	})
}

// A collection id that is not a UUID, and a malformed body, are refused
// before the database is asked: with none here, anything that reaches it
// answers 503.
func TestCollectionsRefuseBeforeTheDatabase(t *testing.T) {
	r := collectionsRouter(&Handler{pg: &cs.PG{}})
	id := uuid.NewV4().String()
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodGet, "/library?collection=kids", "", http.StatusNotFound},
		{http.MethodGet, "/library?collection=", "", http.StatusNotFound},
		{http.MethodGet, "/library?collection", "", http.StatusNotFound},
		{http.MethodPatch, "/collections/kids", `{"name":"x"}`, http.StatusNotFound},
		{http.MethodDelete, "/collections/kids", "", http.StatusNotFound},
		{http.MethodPost, "/collections/kids/items", `{"resource_ids":["` + fxMovie + `"]}`, http.StatusNotFound},
		{http.MethodDelete, "/collections/kids/items/" + fxMovie, "", http.StatusNotFound},
		{http.MethodPost, "/collections/" + id + "/items", `{"resource_ids":[]}`, http.StatusBadRequest},
		{http.MethodPost, "/collections/" + id + "/items", `{"resource_ids":[` + strings.TrimSuffix(strings.Repeat(`"`+fxMovie+`",`, 1001), ",") + `]}`, http.StatusBadRequest},
		{http.MethodPost, "/collections/" + id + "/items", `{"resource_ids":["xyz"]}`, http.StatusBadRequest},
		{http.MethodPost, "/collections", `{"name":1}`, http.StatusBadRequest},
		// Past the guards: the database is asked.
		{http.MethodPost, "/collections/" + id + "/items", `{"resource_ids":["` + fxMovie + `"]}`, http.StatusServiceUnavailable},
		{http.MethodGet, "/library?collection=" + id, "", http.StatusServiceUnavailable},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != c.status {
			t.Errorf("%s %s %s: %d %s, want %d", c.method, c.path, c.body, w.Code, w.Body.String(), c.status)
		}
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
