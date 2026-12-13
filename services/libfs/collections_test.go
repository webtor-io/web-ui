package libfs

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/prometheus/client_golang/prometheus"
	uuid "github.com/satori/go.uuid"
	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/web"
	"github.com/webtor-io/web-ui/services/webdav"
	"golang.org/x/text/unicode/norm"
)

// torrentsAPI is fakeTorrentAPI per resource ID.
type torrentsAPI map[string]*fakeTorrentAPI

func (f torrentsAPI) ListResourceContentCached(ctx context.Context, c *api.Claims, id string, args *api.ListResourceContentArgs) (*ra.ListResponse, error) {
	t, ok := f[id]
	if !ok {
		return &ra.ListResponse{}, nil
	}
	return t.ListResourceContentCached(ctx, c, id, args)
}

func (f torrentsAPI) ExportResourceContent(context.Context, *api.Claims, string, string, string) (*ra.ExportResponse, error) {
	return &ra.ExportResponse{ExportItems: map[string]ra.ExportItem{"download": {URL: "http://proxy.invalid/file"}}}, nil
}

const (
	hFilm   = "1111111111111111111111111111111111111111"
	hSolo   = "2222222222222222222222222222222222222222"
	hShared = "33333333333333333333333333333333aaaaaaa1"
	hShare2 = "44444444444444444444444444444444bbbbbbb2"
	hTwin   = "5555555555555555555555555555555555555555"
	hNoTR   = "6666666666666666666666666666666666666666"
	film    = "Фильм первый"
)

// davTree is WebDAV's tree over a disposable database, one user's library
// in it, and their requests.
type davTree struct {
	t   *testing.T
	db  *pg.DB
	uid uuid.UUID
	fs  *DebugDirectory
	h   *webdav.Handler
	ctx context.Context
}

func newDavTree(t *testing.T) *davTree {
	t.Helper()
	db := pgtest.Start(t)
	var uid uuid.UUID
	if _, err := db.QueryOne(pg.Scan(&uid), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for id, name := range map[string]string{hFilm: film, hSolo: "Solo", hShared: "Shared Name", hShare2: "shared name", hTwin: "Twin"} {
		if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes, created_at) VALUES (?, ?, 1, 1, ?)`, id, name, created); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, ?)`, uid, id, name); err != nil {
			t.Fatal(err)
		}
	}
	// A row whose torrent_resource row is gone: library has no foreign key to
	// it.
	if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, 'ghost')`, uid, hNoTR); err != nil {
		t.Fatal(err)
	}
	fs := New(pgtest.CS(t, db), nil, nil, "webdav").(*DebugDirectory)
	fs.Inner.(*RootDirectory).Children[RootAll].(*ContentDirectory).TorrentDirectory.api = torrentsAPI{
		hFilm: {files: []ra.ListItem{
			file("/"+film+"/movie.mkv", 100, "video/x-matroska"),
			file("/"+film+"/Subs/en.srt", 5, "text/plain"),
			file("/"+film+"/Ещё/русский.srt", 6, "text/plain"),
			file("/"+film+"/notes.txt", 3, "text/plain"),
		}},
		hSolo:   {files: []ra.ListItem{file("/solo.mkv", 7, "video/x-matroska")}},
		hShared: {files: []ra.ListItem{file("/a.mkv", 1, "video/x-matroska")}},
		hShare2: {files: []ra.ListItem{file("/b.mkv", 2, "video/x-matroska")}},
		hTwin:   {files: []ra.ListItem{file("/t.mkv", 4, "video/x-matroska")}},
	}
	ctx := context.WithValue(context.Background(), web.Context{}, &web.Context{User: &auth.User{ID: uid}, ApiClaims: &api.Claims{}})
	return &davTree{t: t, db: db, uid: uid, fs: fs, h: &webdav.Handler{FileSystem: fs}, ctx: ctx}
}

func escape(p string) string { return (&url.URL{Path: p}).EscapedPath() }

// do sends one request; hdr pairs are header, value. A Destination is a
// path, sent as an absolute URL.
func (d *davTree) do(method, path string, body io.Reader, hdr ...string) (int, string) {
	d.t.Helper()
	r := httptest.NewRequest(method, escape(path), body)
	for i := 0; i+1 < len(hdr); i += 2 {
		v := hdr[i+1]
		if hdr[i] == "Destination" {
			v = "http://example.com" + escape(v)
		}
		r.Header.Set(hdr[i], v)
	}
	w := httptest.NewRecorder()
	d.h.ServeHTTP(w, r.WithContext(d.ctx))
	return w.Code, w.Body.String()
}

func (d *davTree) want(code int, method, path string, hdr ...string) string {
	d.t.Helper()
	got, body := d.do(method, path, nil, hdr...)
	if got != code {
		d.t.Errorf("%s %s %v: %d %q, want %d", method, path, hdr, got, strings.TrimSpace(body), code)
	}
	return body
}

// members is the resource IDs in the user's collection name, by name.
func (d *davTree) members(name string) map[string]bool {
	d.t.Helper()
	var ids []string
	if _, err := d.db.Query(&ids, `SELECT ci.resource_id FROM collection_item ci JOIN collection c USING (collection_id) WHERE c.user_id = ? AND c.name = ?`, d.uid, name); err != nil {
		d.t.Fatal(err)
	}
	m := map[string]bool{}
	for _, id := range ids {
		m[id] = true
	}
	return m
}

func (d *davTree) libraryRows() int {
	d.t.Helper()
	n, err := d.db.Model((*models.Library)(nil)).Where("user_id = ?", d.uid).Count()
	if err != nil {
		d.t.Fatal(err)
	}
	return n
}

func (d *davTree) names(path string) []string {
	d.t.Helper()
	fis, err := d.fs.ReadDir(d.ctx, path, false)
	if err != nil {
		d.t.Fatalf("ReadDir %s: %v", path, err)
	}
	var names []string
	for _, fi := range fis {
		names = append(names, strings.TrimPrefix(fi.Path, path))
	}
	return names
}

// opCount is webui_collection_ops_total{surface="webdav", op}.
func opCount(t *testing.T, op string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != "webui_collection_ops_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			l := map[string]string{}
			for _, p := range m.GetLabel() {
				l[p.GetName()] = p.GetValue()
			}
			if l["surface"] == "webdav" && l["op"] == op {
				return m.GetCounter().GetValue()
			}
		}
	}
	t.Fatalf("no webdav/%s series", op)
	return 0
}

// countingBody counts what is read of a request's body, 1 MiB at most.
type countingBody struct{ n *int }

func (b countingBody) Read(p []byte) (int, error) {
	if *b.n >= 1<<20 {
		return 0, io.EOF
	}
	*b.n += len(p)
	return len(p), nil
}

// The method/path matrix of design §5.2, through the WebDAV handler on the
// real tree and database. Nothing done in collections/ takes a row out of
// the library (§4.4).
func TestWebDAVCollections(t *testing.T) {
	d := newDavTree(t)
	rows := d.libraryRows()
	c := "/collections/"

	// Empty by default; the root lists collections/ last, sorted.
	if got := d.names(c); len(got) != 0 {
		t.Errorf("collections/ of a new user: %v", got)
	}
	if got := strings.Join(d.names("/"), ","); got != "all/,collections/,movies/,series/,torrents/" {
		t.Errorf("root: %s", got)
	}

	// MKCOL collections/C.
	creates := opCount(t, "create")
	d.want(201, "MKCOL", c+"Дети/")
	d.want(405, "MKCOL", c+"Дети/")
	d.want(405, "MKCOL", c+"дети") // one key
	if got := opCount(t, "create") - creates; got != 1 {
		t.Errorf("create counted %v times, want 1", got)
	}
	if body := d.want(400, "MKCOL", c+"bad./"); !strings.Contains(body, models.ErrCollectionNameEdge.Error()) {
		t.Errorf("a refused name without its reason: %q", body)
	}
	d.want(400, "MKCOL", c+" lead/x/../")

	// MKCOL collections/C/I (variant R) and C/I/sub.
	d.want(405, "MKCOL", c+"Дети/"+film+"/")
	if m := d.members("Дети"); len(m) != 0 {
		t.Errorf("MKCOL of an item added %v (variant R adds nothing)", m)
	}
	d.want(405, "MKCOL", c+"Дети/"+strings.ToUpper(film)+"/")
	d.want(403, "MKCOL", c+"Дети/Nope/")
	d.want(409, "MKCOL", c+"None/"+film+"/")
	// Not 409 for a name not in the library: rclone would make None, then
	// fail on the 403, and leave an empty collection behind.
	d.want(403, "MKCOL", c+"None/Nope/")
	d.want(403, "MKCOL", c+"None/Nope/Subs/")
	d.want(405, "MKCOL", c+"Дети/"+film+"/Subs/")
	d.want(403, "MKCOL", c+"Дети/"+film+"/notes.txt/")
	d.want(403, "MKCOL", c+"Дети/"+film+"/Nope/")
	d.want(409, "MKCOL", c+"None/"+film+"/Subs/")
	d.want(409, "MKCOL", norm.NFD.String(c+"None/"+film+"/Ещё/"))
	// Nor where the COPY that follows cannot add: a new collection is empty,
	// so no item has a suffixed name in it, and below an item only its
	// folders are.
	d.want(409, "MKCOL", c+"None/Solo/")
	d.want(403, "MKCOL", c+"None/Solo [22222222]/")
	d.want(403, "MKCOL", c+"None/Solo [22222222]/x/")
	d.want(403, "MKCOL", c+"None/"+film+"/Nope/")
	d.want(403, "MKCOL", c+"None/"+film+"/notes.txt/")
	d.want(403, "MKCOL", c+"None/"+film+"/Subs/en.srt/")

	// COPY all/I/p → collections/C/I/p, as rclone copies: file by file.
	adds := opCount(t, "add")
	src, dst := "/all/"+film+"/movie.mkv", c+"Дети/"+film+"/movie.mkv"
	d.want(201, "COPY", src, "Destination", dst)
	d.want(204, "COPY", "/all/"+film+"/Subs/en.srt", "Destination", c+"Дети/"+film+"/Subs/en.srt")
	d.want(412, "COPY", src, "Destination", dst, "Overwrite", "F")
	if got := opCount(t, "add") - adds; got != 1 {
		t.Errorf("add counted %v times, want 1", got)
	}
	if m := d.members("Дети"); !m[hFilm] || len(m) != 1 {
		t.Errorf("Дети: %v, want the film", m)
	}
	if body := d.want(400, "COPY", src, "Destination", c+"Дети/Other/movie.mkv"); !strings.Contains(body, "collections/Дети/"+film+"/movie.mkv") {
		t.Errorf("a wrong item name without the expected one: %q", body)
	}
	d.want(400, "COPY", src, "Destination", c+"Дети/"+film+"/other.mkv")
	d.want(404, "COPY", "/all/"+film+"/nope.mkv", "Destination", c+"Дети/"+film+"/nope.mkv")
	d.want(404, "COPY", "/all/Nope/", "Destination", c+"Дети/Nope/")
	d.want(409, "COPY", src, "Destination", c+"None/"+film+"/movie.mkv")
	d.want(403, "COPY", "/all/Shared Name/", "Destination", c+"Дети/Shared Name/") // "shared name" too
	d.want(403, "COPY", "/torrents/Solo.torrent", "Destination", c+"Дети/Solo.torrent")
	d.want(403, "COPY", "/all/Solo/", "Destination", "/all/Solo2/")
	d.want(403, "COPY", "/all/Solo/", "Destination", c+"Дети/")
	d.want(403, "COPY", c+"Дети/", "Destination", c+"B/")
	d.want(403, "COPY", c+"Дети/"+film+"/", "Destination", "/all/"+film+"/")
	d.want(400, "COPY", "/all/../Solo/", "Destination", c+"Дети/Solo/")

	// NFD, as macOS sends it, finds the NFC names.
	nfd := norm.NFD.String(c + "дети/" + film + "/movie.mkv")
	if nfd == norm.NFC.String(nfd) {
		t.Fatal("the probe is no NFD")
	}
	if _, err := d.fs.Stat(d.ctx, nfd); err != nil {
		t.Errorf("Stat of the NFD path: %v", err)
	}
	// Below the item too: the names are stored NFC.
	nfd = norm.NFD.String(c + "дети/" + film + "/Ещё/русский.srt")
	// Answered under the name as sent, or the client takes the answer for
	// another path's.
	if fi, err := d.fs.Stat(d.ctx, nfd); err != nil || fi.Size != 6 || fi.Path != nfd {
		t.Errorf("Stat of an NFD file name: %+v, %v", fi, err)
	}
	if _, u, err := d.fs.Open(d.ctx, nfd); err != nil || u == nil {
		t.Errorf("Open of an NFD file name: %v, %v", u, err)
	}
	nfdDir := norm.NFD.String(c + "дети/" + film + "/Ещё/")
	if fi, err := d.fs.Stat(d.ctx, nfdDir); err != nil || fi.Path != nfdDir {
		t.Errorf("Stat of an NFD folder: %+v, %v", fi, err)
	}
	// Every child under the folder as sent: rclone drops one that is not
	// ("Item with unknown path received") and copies nothing, exit 0.
	if fis, err := d.fs.ReadDir(d.ctx, nfdDir, false); err != nil || len(fis) != 1 || fis[0].Path != nfdDir+"русский.srt" {
		t.Errorf("ReadDir of an NFD folder: %v, %v", fis, err)
	}

	// COPY between collections.
	d.want(201, "MKCOL", c+"B/")
	d.want(403, "COPY", c+"Дети/"+film+"/", "Destination", c+"дети/"+film+"/")
	d.want(201, "COPY", c+"Дети/"+film+"/", "Destination", c+"B/"+film+"/")
	d.want(204, "COPY", c+"Дети/"+film+"/", "Destination", c+"B/"+film+"/")

	// MOVE all|movies|series → collections adds; the source stays.
	d.want(201, "MOVE", "/all/Solo/", "Destination", c+"B/Solo/", "Overwrite", "F")
	if _, err := d.fs.Stat(d.ctx, "/all/Solo/"); err != nil {
		t.Errorf("all/Solo after MOVE = add: %v", err)
	}
	d.want(412, "MOVE", "/all/Solo/", "Destination", c+"B/Solo/", "Overwrite", "F")
	d.want(403, "MOVE", "/all/Solo/", "Destination", "/movies/Solo/")

	// MOVE collections/C1/I → collections/C2/I moves the membership.
	removes := opCount(t, "remove")
	d.want(201, "MOVE", c+"B/Solo/", "Destination", c+"Дети/Solo/")
	if b, k := d.members("B"), d.members("Дети"); b[hSolo] || !k[hSolo] {
		t.Errorf("after MOVE: B %v, Дети %v", b, k)
	}
	if got := opCount(t, "remove") - removes; got != 1 {
		t.Errorf("remove counted %v times, want 1", got)
	}
	d.want(204, "MOVE", c+"Дети/"+film+"/", "Destination", c+"B/"+film+"/")
	if b, k := d.members("B"), d.members("Дети"); !b[hFilm] || k[hFilm] {
		t.Errorf("after MOVE onto a member: B %v, Дети %v", b, k)
	}
	d.want(403, "MOVE", c+"Дети/Solo/", "Destination", c+"B/Other/")
	d.want(403, "MOVE", c+"Дети/Solo/", "Destination", c+"Дети/Solo2/")
	// Into its own collection under another case: it would leave and come
	// back as the newest item, renaming the items named as it is.
	d.want(403, "MOVE", c+"Дети/Solo/", "Destination", c+"дети/Solo/")
	d.want(403, "MOVE", c+"Дети/Solo/solo.mkv", "Destination", c+"B/Solo/solo.mkv")
	d.want(409, "MOVE", c+"Дети/Solo/", "Destination", c+"None/Solo/")
	d.want(404, "MOVE", c+"Дети/Nope/", "Destination", c+"B/Nope/")
	d.want(403, "MOVE", c+"Дети/Solo/", "Destination", "/all/Solo/")

	// MOVE collections/C1 → collections/C2 renames.
	d.want(201, "MOVE", c+"B/", "Destination", c+"B2/")
	d.want(201, "MOVE", c+"B2/", "Destination", c+"b2/")
	if got := strings.Join(d.names(c), ","); got != "b2/,Дети/" {
		t.Errorf("after the renames: %s", got)
	}
	if b := d.members("b2"); !b[hFilm] {
		t.Errorf("b2 lost its items: %v", b)
	}
	d.want(412, "MOVE", c+"b2/", "Destination", c+"дети/")
	d.want(412, "MOVE", c+"b2/", "Destination", c+"дети/", "Overwrite", "F")
	d.want(400, "MOVE", c+"b2/", "Destination", c+"b2./")
	d.want(404, "MOVE", c+"None/", "Destination", c+"Other/")
	d.want(403, "MOVE", c+"b2/", "Destination", c+"Дети/b2/")

	// DELETE.
	if body := d.want(403, "DELETE", c+"b2/"+film+"/movie.mkv"); !strings.Contains(body, "rclone purge") {
		t.Errorf("a file's DELETE without the way that works: %q", body)
	}
	d.want(204, "DELETE", c+"b2/"+film+"/")
	d.want(404, "DELETE", c+"b2/"+film+"/")
	d.want(204, "DELETE", c+"b2/")
	d.want(404, "DELETE", c+"b2/")
	d.want(403, "DELETE", c)

	// PUT: refused before a byte of the body is read, and counted.
	denied := opCount(t, "put_denied")
	for _, p := range []string{c + "Дети/x.mkv", c + "Дети/Solo/solo.mkv"} {
		var n int
		if code, _ := d.do("PUT", p, countingBody{&n}); code != 403 || n != 0 {
			t.Errorf("PUT %s: %d, %d bytes read; want 403 and none", p, code, n)
		}
	}
	if got := opCount(t, "put_denied") - denied; got != 2 {
		t.Errorf("put_denied counted %v times, want 2", got)
	}

	// LOCK and PROPPATCH as before.
	d.want(405, "LOCK", c+"Дети/")
	const touch = `<?xml version="1.0"?><d:propertyupdate xmlns:d="DAV:"><d:set><d:prop><d:getlastmodified>Mon, 01 Jan 2024 00:00:00 GMT</d:getlastmodified></d:prop></d:set></d:propertyupdate>`
	if code, body := d.do("PROPPATCH", c+"Дети/Solo/solo.mkv", strings.NewReader(touch)); code != 207 || !strings.Contains(body, "403") {
		t.Errorf("PROPPATCH: %d %q, want 207 with a 403", code, body)
	}

	if got := d.libraryRows(); got != rows {
		t.Errorf("library rows %d, were %d: something in collections/ removed one", got, rows)
	}
}

// Same-named items are both reachable: the first added gets the bare name,
// the other its ID's last 8 hex (§4.3); removing the first renames the
// second (design risk 8). A row without a torrent_resource row is left out.
func TestWebDAVCollectionItemNames(t *testing.T) {
	d := newDavTree(t)
	ctx := context.Background()
	col, _, err := models.CreateCollection(ctx, d.db, d.uid, "Mix")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{hShare2, hShared, hNoTR} {
		if _, err := models.AddCollectionItems(ctx, d.db, d.uid, col.ID, []string{id}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond) // created_at orders them
	}
	if got := strings.Join(d.names("/collections/Mix/"), ","); got != "shared name/,Shared Name [aaaaaaa1]/" {
		t.Errorf("Mix: %s", got)
	}
	for p, size := range map[string]int64{"/collections/Mix/shared name/b.mkv": 2, "/collections/Mix/Shared Name [aaaaaaa1]/a.mkv": 1} {
		if fi, err := d.fs.Stat(d.ctx, p); err != nil || fi.Size != size {
			t.Errorf("Stat %s: %+v, %v", p, fi, err)
		}
	}
	// A third of the name, from another collection, would be suffixed: COPY
	// says where. (From all/ it could not come by name: there the name is
	// ambiguous.)
	if _, err := d.db.Exec(`UPDATE torrent_resource SET name = 'Shared name' WHERE resource_id = ?`, hTwin); err != nil {
		t.Fatal(err)
	}
	other, _, err := models.CreateCollection(ctx, d.db, d.uid, "Other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := models.AddCollectionItems(ctx, d.db, d.uid, other.ID, []string{hTwin}); err != nil {
		t.Fatal(err)
	}
	d.want(403, "COPY", "/all/Shared name/", "Destination", "/collections/Mix/Shared name/")
	if body := d.want(400, "COPY", "/collections/Other/Shared name/", "Destination", "/collections/Mix/Shared name/"); !strings.Contains(body, "collections/Mix/Shared name [55555555]") {
		t.Errorf("the expected name: %q", body)
	}
	// rclone makes the folder COPY's 400 names before it copies into it.
	d.want(405, "MKCOL", "/collections/Mix/Shared name [55555555]/")
	d.want(403, "MKCOL", "/collections/Mix/Shared name [deadbeef]/")
	d.want(201, "COPY", "/collections/Other/Shared name/", "Destination", "/collections/Mix/Shared name [55555555]/")
	d.want(204, "DELETE", "/collections/Mix/shared name/")
	if got := strings.Join(d.names("/collections/Mix/"), ","); got != "Shared Name/,Shared name [55555555]/" {
		t.Errorf("Mix after its first is gone: %s", got)
	}

	// Two library rows of one name, one with a folder Subs: MKCOL of the
	// folder is 405 as MKCOL of the item is, and the COPY decides. From a
	// collection it knows the row; from all/ it cannot, and says so.
	if _, err := d.db.Exec(`UPDATE torrent_resource SET name = ? WHERE resource_id = ?`, film, hSolo); err != nil {
		t.Fatal(err)
	}
	if _, err := models.AddCollectionItems(ctx, d.db, d.uid, other.ID, []string{hFilm}); err != nil {
		t.Fatal(err)
	}
	d.want(405, "MKCOL", "/collections/Mix/"+film+"/")
	d.want(405, "MKCOL", "/collections/Mix/"+film+"/Subs/")
	d.want(403, "MKCOL", "/collections/Mix/"+film+"/Nope/")
	if body := d.want(403, "COPY", "/all/"+film+"/Subs/en.srt", "Destination", "/collections/Mix/"+film+"/Subs/en.srt"); !strings.Contains(body, "ambiguous") {
		t.Errorf("COPY of an ambiguous name without the reason: %q", body)
	}
	d.want(201, "COPY", "/collections/Other/"+film+"/Subs/en.srt", "Destination", "/collections/Mix/"+film+"/Subs/en.srt")
}

// A file in collections/ is the file in all/: same size and ModTime
// (torrent_resource.created_at), else rclone with vendor=owncloud would
// PROPPATCH the time after a COPY and fail on our 403, and sync would see a
// change. The collection's folder has the collection's time, the item's the
// time it was put in (§4.3).
func TestWebDAVCollectionModTimes(t *testing.T) {
	d := newDavTree(t)
	d.want(201, "MKCOL", "/collections/A/")
	d.want(201, "COPY", "/all/"+film+"/", "Destination", "/collections/A/"+film+"/")
	var col, added, tr time.Time
	if _, err := d.db.QueryOne(pg.Scan(&col, &added), `SELECT c.created_at, ci.created_at FROM collection c JOIN collection_item ci USING (collection_id) WHERE c.user_id = ?`, d.uid); err != nil {
		t.Fatal(err)
	}
	if _, err := d.db.QueryOne(pg.Scan(&tr), `SELECT created_at FROM torrent_resource WHERE resource_id = ?`, hFilm); err != nil {
		t.Fatal(err)
	}
	stat := func(p string) time.Time {
		t.Helper()
		fi, err := d.fs.Stat(d.ctx, p)
		if err != nil {
			t.Fatalf("Stat %s: %v", p, err)
		}
		return fi.ModTime
	}
	if got := stat("/collections/A/"); !got.Equal(col) {
		t.Errorf("collection folder %v, want collection.created_at %v", got, col)
	}
	if got := stat("/collections/A/" + film + "/"); !got.Equal(added) {
		t.Errorf("item folder %v, want collection_item.created_at %v", got, added)
	}
	for _, f := range []string{"movie.mkv", "Subs/en.srt"} {
		in, err := d.fs.Stat(d.ctx, "/collections/A/"+film+"/"+f)
		if err != nil {
			t.Fatal(err)
		}
		all, err := d.fs.Stat(d.ctx, "/all/"+film+"/"+f)
		if err != nil {
			t.Fatal(err)
		}
		if !in.ModTime.Equal(all.ModTime) || !in.ModTime.Equal(tr) || in.Size != all.Size {
			t.Errorf("%s: %v %d in the collection, %v %d in all/, torrent_resource %v", f, in.ModTime, in.Size, all.ModTime, all.Size, tr)
		}
	}
	fis, err := d.fs.ReadDir(d.ctx, "/collections/A/"+film+"/", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, fi := range fis {
		if !fi.ModTime.Equal(tr) {
			t.Errorf("listed %s at %v, want %v", fi.Path, fi.ModTime, tr)
		}
	}
}

// The 101st collection is refused with the reason, not as a name.
func TestWebDAVCollectionLimit(t *testing.T) {
	d := newDavTree(t)
	for i := 0; i < models.CollectionLimit; i++ {
		if _, _, err := models.CreateCollection(context.Background(), d.db, d.uid, fmt.Sprintf("c%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if body := d.want(403, "MKCOL", "/collections/one more/"); !strings.Contains(body, models.ErrCollectionLimit.Error()) {
		t.Errorf("the limit without its reason: %q", body)
	}
}

// torrents/ renames as before, but only to a free name inside torrents/
// (design §9 risk 7): it renamed the row by the destination's base name
// whatever the destination was.
func TestWebDAVTorrentsMove(t *testing.T) {
	d := newDavTree(t)
	d.want(412, "MOVE", "/torrents/Solo.torrent", "Destination", "/torrents/Twin.torrent")
	d.want(412, "MOVE", "/torrents/Solo.torrent", "Destination", "/torrents/Twin.torrent", "Overwrite", "F")
	d.want(403, "MOVE", "/torrents/Solo.torrent", "Destination", "/all/Renamed/")
	d.want(403, "MOVE", "/torrents/Solo.torrent", "Destination", "/torrents/sub/Renamed.torrent")
	d.want(403, "MOVE", "/torrents/Solo.torrent", "Destination", "/collections/A/Solo.torrent")
	d.want(403, "COPY", "/torrents/Solo.torrent", "Destination", "/torrents/Copy.torrent")
	for name, id := range map[string]string{"Solo": hSolo, "Twin": hTwin} {
		if l, err := models.GetLibraryByName(context.Background(), d.db, d.uid, name); err != nil || l == nil || l.ResourceID != id {
			t.Errorf("%s after the refused MOVEs: %+v, %v", name, l, err)
		}
	}
	d.want(201, "MOVE", "/torrents/Solo.torrent", "Destination", "/torrents/Solo 2.torrent")
	d.want(201, "MOVE", "/torrents/Solo 2.torrent", "Destination", "/torrents/Solo 2.torrent")
	if l, err := models.GetLibraryByName(context.Background(), d.db, d.uid, "Solo 2"); err != nil || l == nil || l.ResourceID != hSolo {
		t.Errorf("Solo 2: %+v, %v", l, err)
	}
}

// S3 mounts the same tree, but collections are WebDAV's alone until phase
// 4: S3 shows no collections bucket and cannot reach one.
func TestS3HasNoCollections(t *testing.T) {
	ctx := context.Background()
	for source, want := range map[string]string{
		"s3":     "all/,movies/,series/,torrents/",
		"webdav": "all/,collections/,movies/,series/,torrents/",
	} {
		fs := New(nil, nil, nil, source)
		for i := 0; i < 5; i++ { // map order is random: sorted every time
			fis, err := fs.ReadDir(ctx, "/", false)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, fi := range fis {
				names = append(names, fi.Path)
			}
			if got := strings.Join(names, ","); got != want {
				t.Errorf("%s root: %s, want %s", source, got, want)
			}
		}
		_, err := fs.Stat(ctx, "/collections/")
		if source == "s3" && (err == nil || !strings.HasPrefix(err.Error(), "404")) {
			t.Errorf("s3 collections/: %v, want a 404", err)
		}
	}
	s3 := New(nil, nil, nil, "s3")
	if err := s3.Mkdir(ctx, "/collections/A/"); err == nil || !strings.HasPrefix(err.Error(), "403") {
		t.Errorf("s3 Mkdir: %v, want a 403", err)
	}
	if _, err := s3.Copy(ctx, "/all/X/", "/collections/A/X/", nil); err == nil || !strings.HasPrefix(err.Error(), "403") {
		t.Errorf("s3 Copy: %v, want a 403", err)
	}
	var n int
	if _, _, err := s3.Create(ctx, "/collections/A/x", io.NopCloser(countingBody{&n}), nil); err == nil || !strings.HasPrefix(err.Error(), "403") {
		t.Errorf("s3 Create: %v, want a 403", err)
	}
}
