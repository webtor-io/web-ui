package libfs

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/vfs"
	"golang.org/x/text/unicode/norm"
)

// CollectionsDirectory is collections/ (design library-collections-2026-12-12
// §4.3, §5.2): a folder per collection of the user, by its name; in it a
// folder per item, by its torrent_resource.name as in all/; in that, the
// item's files as in all/. An item gets in by COPY from all|movies|series or
// another collection (MOVE from all|movies|series adds too, and the source
// stays), out by DELETE of its folder. Nothing here takes a row out of the
// library or touches its bytes (§4.4): never models.RemoveFromLibrary.
type CollectionsDirectory struct {
	BaseDirectory
	pg *cs.PG
	// all is all/: the library by name (MKCOL of an item) and the files of
	// an item.
	all *ContentDirectory
	// surface is the metric's (metrics.CollectionSurfaces).
	surface string
}

// item is a row of a collection under the name its folder has.
type item struct {
	name string
	row  *models.Library
}

// place is what a path under collections/ names, as far as it exists.
type place struct {
	segs  []string           // the path's names, as the client sent them
	c     *models.Collection // segs[0]'s; nil when there is none
	items []item             // c's
	item  *item              // segs[1] in c; nil when there is none
	rest  string             // the path inside the item: "/a/b", "" for the item
	sent  string             // rest as the client sent it (NFD from macOS)
}

// itemRoot is the item's folder under collections/, as the client named it.
func (p *place) itemRoot() string {
	return "/" + p.segs[0] + "/" + p.segs[1] + "/"
}

// asSent puts the client's form of p.rest back on a path TorrentDirectory
// returned for it: a listing asked for in NFD answers in NFD, or rclone drops
// every child as an "unknown path" and copies nothing, exit 0.
func (p *place) asSent(path string) string {
	return p.sent + strings.TrimPrefix(path, p.rest)
}

// segments splits a path into its names. "." and ".." are refused, not
// resolved, and so is an empty name between two slashes.
func segments(path string) ([]string, error) {
	p := strings.Trim(path, "/")
	if p == "" {
		return nil, nil
	}
	segs := strings.Split(p, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return nil, vfs.HTTPErrorf(http.StatusBadRequest, "a path may not have an empty name, \".\" or \"..\"")
		}
	}
	return segs, nil
}

// itemKey is what two item names are compared by: NFC (macOS sends NFD)
// and case aside, as collection names are (models.CollectionName).
func itemKey(name string) string {
	return strings.ToLower(norm.NFC.String(name))
}

// collectionKey is the key of the collection seg names; an invalid name is
// no stored collection's.
func collectionKey(seg string) string {
	_, key, err := models.CollectionName(seg)
	if err != nil {
		return ""
	}
	return key
}

// suffixed is the name of an item whose bare name another item of its
// collection holds: the last 8 hex of its ID, as the first 12 are shared by
// every link and every upload.
func suffixed(row *models.Library) string {
	id := row.ResourceID
	return row.Torrent.Name + " [" + id[max(0, len(id)-8):] + "]"
}

// itemNames names a collection's rows (§4.3): in the order they were put
// in, by (added, resource_id), the first of a name gets it bare, the others
// suffixed; adding one never renames another. A row without a
// torrent_resource row (library has no foreign key to it) is left out.
func itemNames(rows []*models.Library) []item {
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].AddedAt.Equal(rows[j].AddedAt) {
			return rows[i].AddedAt.Before(rows[j].AddedAt)
		}
		return rows[i].ResourceID < rows[j].ResourceID
	})
	bare := map[string]bool{}
	items := make([]item, 0, len(rows))
	for _, r := range rows {
		if r.Torrent == nil {
			continue
		}
		name, key := r.Torrent.Name, itemKey(r.Torrent.Name)
		if bare[key] {
			name = suffixed(r)
		}
		bare[key] = true
		items = append(items, item{name: name, row: r})
	}
	return items
}

// nameIn is row's name among items: its own when it is one of them, else
// the one it gets when added. A new item comes last (its added time is
// now), so it is bare unless an item of its name is there already.
func nameIn(items []item, row *models.Library) (name string, member bool) {
	key := itemKey(row.Torrent.Name)
	name = row.Torrent.Name
	for _, it := range items {
		if it.row.ResourceID == row.ResourceID {
			return it.name, true
		}
		if itemKey(it.row.Torrent.Name) == key {
			name = suffixed(row)
		}
	}
	return name, false
}

func (s *CollectionsDirectory) user(ctx context.Context) (*pg.DB, uuid.UUID, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, uuid.Nil, errors.New("db is nil")
	}
	wcc, err := getWebContext(ctx)
	if err != nil {
		return nil, uuid.Nil, err
	}
	return db, wcc.User.ID, nil
}

// locate reads what path names: one query for the collection, one for its
// items (names computed here, §4.3), when there is one.
func (s *CollectionsDirectory) locate(ctx context.Context, path string) (*place, error) {
	segs, err := segments(path)
	if err != nil {
		return nil, err
	}
	p := &place{segs: segs}
	if len(segs) == 0 {
		return p, nil
	}
	if len(segs) > 2 {
		p.rest = "/" + strings.Join(segs[2:], "/")
		p.sent = p.rest
	}
	db, uID, err := s.user(ctx)
	if err != nil {
		return nil, err
	}
	list, err := models.ListCollections(ctx, db, uID)
	if err != nil {
		return nil, err
	}
	key := collectionKey(segs[0])
	for _, c := range list {
		if key != "" && c.NameKey == key {
			p.c = c
		}
	}
	if p.c == nil {
		return p, nil
	}
	rows, err := models.GetCollectionItems(ctx, db, uID, p.c.ID)
	if err != nil {
		return nil, err
	}
	p.items = itemNames(rows)
	if len(segs) == 1 {
		return p, nil
	}
	key = itemKey(segs[1])
	for i := range p.items {
		if itemKey(p.items[i].name) == key {
			p.item = &p.items[i]
			break
		}
	}
	if p.item != nil && !norm.NFC.IsNormalString(p.rest) {
		if _, rest, err := s.statIn(ctx, p.item.row, p.rest); err == nil {
			p.rest = rest
		}
	}
	return p, nil
}

// statIn stats rest in row's item: as sent, else in NFC. macOS sends NFD and
// names are mostly stored NFC; one stored NFD matches as sent. all/ (which S3
// shares) compares exactly, as before.
func (s *CollectionsDirectory) statIn(ctx context.Context, row *models.Library, rest string) (*vfs.FileInfo, string, error) {
	fi, err := s.all.TorrentDirectory.Stat(ctx, row.Torrent, rest)
	if nfc := norm.NFC.String(rest); vfs.IsNotFound(err) && nfc != rest {
		rest = nfc
		fi, err = s.all.TorrentDirectory.Stat(ctx, row.Torrent, rest)
	}
	return fi, rest, err
}

var errNotFound = vfs.NewHTTPError(http.StatusNotFound, errors.New("file not found"))

func (s *CollectionsDirectory) Stat(ctx context.Context, path string) (*vfs.FileInfo, error) {
	p, err := s.locate(ctx, path)
	if err != nil {
		return nil, err
	}
	switch {
	case len(p.segs) == 0:
		fi := newDirectoryFileInfo("/")
		return &fi, nil
	case p.c == nil:
		return nil, errNotFound
	case len(p.segs) == 1:
		return &vfs.FileInfo{Path: p.segs[0] + "/", ModTime: p.c.CreatedAt, IsDir: true}, nil
	case p.item == nil:
		return nil, errNotFound
	case p.rest == "":
		return &vfs.FileInfo{Path: p.itemRoot(), ModTime: p.item.row.AddedAt, IsDir: true}, nil
	}
	fi, err := s.all.TorrentDirectory.Stat(ctx, p.item.row.Torrent, p.rest)
	if err != nil {
		return nil, err
	}
	fi.Path = p.asSent(fi.Path)
	return AddPrefix(fi, p.itemRoot()), nil
}

func (s *CollectionsDirectory) ReadDir(ctx context.Context, path string, recursive bool) ([]vfs.FileInfo, error) {
	p, err := s.locate(ctx, path)
	if err != nil {
		return nil, err
	}
	switch {
	case len(p.segs) == 0:
		db, uID, err := s.user(ctx)
		if err != nil {
			return nil, err
		}
		list, err := models.ListCollections(ctx, db, uID)
		if err != nil {
			return nil, err
		}
		fis := make([]vfs.FileInfo, len(list))
		for i, c := range list {
			fis[i] = vfs.FileInfo{Path: c.Name + "/", ModTime: c.CreatedAt, IsDir: true}
		}
		return fis, nil
	case p.c == nil:
		return nil, errNotFound
	case len(p.segs) == 1:
		fis := make([]vfs.FileInfo, len(p.items))
		for i, it := range p.items {
			fis[i] = vfs.FileInfo{Path: "/" + p.segs[0] + "/" + it.name + "/", ModTime: it.row.AddedAt, IsDir: true}
		}
		return fis, nil
	case p.item == nil:
		return nil, errNotFound
	}
	fis, err := s.all.TorrentDirectory.ReadDir(ctx, p.item.row.Torrent, p.rest+"/", recursive)
	if err != nil {
		return nil, err
	}
	for i := range fis {
		fis[i].Path = p.asSent(fis[i].Path)
	}
	return AddPrefixes(fis, p.itemRoot()), nil
}

func (s *CollectionsDirectory) Open(ctx context.Context, path string) (io.ReadCloser, *url.URL, error) {
	p, err := s.locate(ctx, path)
	if err != nil {
		return nil, nil, err
	}
	if p.item == nil || p.rest == "" {
		return nil, nil, errNotFound
	}
	return s.all.TorrentDirectory.Open(ctx, p.item.row.Torrent, p.rest)
}

// Create refuses every PUT before a byte of its body is read: an item comes
// from the library, never from an upload. Counted, for design §5.2's GET+PUT
// decision (a client that copies by GET and PUT reads every file first).
func (s *CollectionsDirectory) Create(context.Context, string, io.ReadCloser, *vfs.CreateOptions) (*vfs.FileInfo, bool, error) {
	metrics.CollectionOp(s.surface, "put_denied")
	return nil, false, vfs.HTTPErrorf(http.StatusForbidden, "collections/ takes no uploads: copy an item from all/ (WebDAV COPY, rclone copy) instead")
}

// Mkdir makes a collection (collections/C) and answers the MKCOLs a client
// sends before a COPY into one (collections/C/I and the folders in I).
func (s *CollectionsDirectory) Mkdir(ctx context.Context, path string) error {
	p, err := s.locate(ctx, path)
	if err != nil {
		return err
	}
	switch {
	case len(p.segs) == 0:
		return vfs.HTTPErrorf(http.StatusMethodNotAllowed, "collections/ exists")
	case len(p.segs) == 1:
		return s.create(ctx, p)
	case p.c == nil:
		// rclone makes the parent on a 409 and asks again (§5.2): only where
		// the COPY that follows can add the item, or a failed mkdir leaves an
		// empty collection behind. A new collection is empty, so an item has
		// its bare name there (§4.3), and below it only its folders are.
		rows, err := s.all.byName(ctx, p.segs[1], false)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return notInLibrary(p.segs[1])
		}
		if p.rest != "" {
			if err := s.folderOf(ctx, rows, p.rest); err != nil {
				return err
			}
		}
		return vfs.HTTPErrorf(http.StatusConflict, "there is no collection %q: create it first", p.segs[0])
	case len(p.segs) == 2:
		return s.mkdirItem(ctx, p)
	}
	return s.mkdirSub(ctx, p)
}

func (s *CollectionsDirectory) create(ctx context.Context, p *place) error {
	if p.c != nil {
		return vfs.HTTPErrorf(http.StatusMethodNotAllowed, "the collection %q exists", p.c.Name)
	}
	db, uID, err := s.user(ctx)
	if err != nil {
		return err
	}
	c, created, err := models.CreateCollection(ctx, db, uID, p.segs[0])
	if err != nil {
		return nameError(err)
	}
	if !created {
		return vfs.HTTPErrorf(http.StatusMethodNotAllowed, "the collection %q exists", c.Name)
	}
	metrics.CollectionOp(s.surface, "create")
	return nil
}

// nameErrors are models.CollectionName's refusals.
var nameErrors = []error{models.ErrCollectionNameEmpty, models.ErrCollectionNameLong, models.ErrCollectionNameChar, models.ErrCollectionNameEdge}

// nameError gives a refused name or the limit its status, the reason in the
// body. A name is a 400: WebDAV does not trim or otherwise fix it (§4.2), the
// client sent a name no collection can have. The limit is a 403: the name is
// fine, the account is full.
func nameError(err error) error {
	for _, e := range nameErrors {
		if errors.Is(err, e) {
			return vfs.NewHTTPError(http.StatusBadRequest, err)
		}
	}
	switch {
	case errors.Is(err, models.ErrCollectionLimit):
		return vfs.HTTPErrorf(http.StatusForbidden, "%v: %d collections at most", err, models.CollectionLimit)
	case errors.Is(err, models.ErrCollectionNameTaken):
		return vfs.NewHTTPError(http.StatusPreconditionFailed, err)
	case errors.Is(err, models.ErrCollectionNotFound):
		return vfs.NewHTTPError(http.StatusNotFound, err)
	}
	return err
}

func notInLibrary(name string) error {
	return vfs.HTTPErrorf(http.StatusForbidden, "there is no %q in your library: a collection holds items of the library only", name)
}

// mkdirItem answers MKCOL collections/C/I. Variant R (design §10.2, the
// owner's default): nothing is added, the COPY that follows adds I; 405
// ("exists"), which rclone takes for success without asking, so that
// `rclone copy` goes on to that COPY. I may be a suffixed name (§4.3): the
// one COPY's 400 asks for when C holds an item of I's name. Variant P would
// add I by name here (s.all.one, then models.AddCollectionItems), variant Q
// would answer 403: either is this one branch.
func (s *CollectionsDirectory) mkdirItem(ctx context.Context, p *place) error {
	if p.item != nil {
		return vfs.HTTPErrorf(http.StatusMethodNotAllowed, "%q is in the collection", p.item.name)
	}
	rows, err := s.all.byName(ctx, p.segs[1], true)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return notInLibrary(p.segs[1])
	}
	return vfs.HTTPErrorf(http.StatusMethodNotAllowed, "MKCOL adds nothing: copy %q from all/ into the collection", p.segs[1])
}

// mkdirSub answers MKCOL collections/C/I/sub: 405 where sub is a folder of
// I, so that `rclone copy` of an item with folders goes on. I is looked up
// in C, else in the library: before the first COPY it is not in C yet. Two
// rows of I's name: 405 when sub is a folder of either, as for I itself;
// the COPY decides (from a collection it knows the row, from all/ it says
// the name is ambiguous).
func (s *CollectionsDirectory) mkdirSub(ctx context.Context, p *place) error {
	var rows []*models.Library
	if p.item != nil {
		rows = []*models.Library{p.item.row}
	} else {
		var err error
		if rows, err = s.all.byName(ctx, p.segs[1], true); err != nil {
			return err
		}
	}
	if err := s.folderOf(ctx, rows, p.rest); err != nil {
		return err
	}
	return vfs.HTTPErrorf(http.StatusMethodNotAllowed, "%q is a folder of %q", p.rest, p.segs[1])
}

// folderOf is nil when rest is a folder of one of rows, else a 403.
func (s *CollectionsDirectory) folderOf(ctx context.Context, rows []*models.Library, rest string) error {
	for _, row := range rows {
		fi, _, err := s.statIn(ctx, row, rest)
		if err == nil && fi.IsDir {
			return nil
		}
		if err != nil && !vfs.IsNotFound(err) {
			return err
		}
	}
	return vfs.HTTPErrorf(http.StatusForbidden, "only the folders of an item of your library are in a collection")
}

// RemoveAll takes an item out of a collection (collections/C/I) or deletes
// a collection (collections/C); the library rows stay either way. A file of
// an item cannot leave on its own: an item is the whole row. With
// opts.WholeItem (S3) a path inside an item names the item.
func (s *CollectionsDirectory) RemoveAll(ctx context.Context, path string, opts *vfs.RemoveAllOptions) error {
	segs, err := segments(path)
	if err != nil {
		return err
	}
	if len(segs) > 2 {
		if opts == nil || !opts.WholeItem {
			return vfs.HTTPErrorf(http.StatusForbidden, "an item leaves a collection whole: delete its folder (rclone purge remote:collections/%s/%s)", segs[0], segs[1])
		}
		path = "/" + segs[0] + "/" + segs[1]
	}
	p, err := s.locate(ctx, path)
	if err != nil {
		return err
	}
	db, uID, err := s.user(ctx)
	if err != nil {
		return err
	}
	switch {
	case len(p.segs) == 0:
		return vfs.HTTPErrorf(http.StatusForbidden, "collections/ cannot be deleted")
	case p.c == nil:
		return errNotFound
	case len(p.segs) == 1:
		if err := models.DeleteCollection(ctx, db, uID, p.c.ID); err != nil {
			return nameError(err)
		}
		metrics.CollectionOp(s.surface, "delete")
		return nil
	case p.item == nil:
		return errNotFound
	}
	n, err := models.RemoveCollectionItems(ctx, db, uID, p.c.ID, []string{p.item.row.ResourceID})
	if err != nil {
		return err
	}
	if n == 0 {
		return errNotFound
	}
	metrics.CollectionOp(s.surface, "remove")
	return nil
}

// itemSource is a root a COPY into collections/ takes an item from:
// all|movies|series (ContentDirectory) and collections/ itself.
type itemSource interface {
	// sourceItem is the library row path names and the path inside it, ""
	// for the item itself.
	sourceItem(ctx context.Context, path string) (*models.Library, string, error)
}

func (s *CollectionsDirectory) sourceItem(ctx context.Context, path string) (*models.Library, string, error) {
	p, err := s.locate(ctx, path)
	if err != nil {
		return nil, "", err
	}
	switch {
	case len(p.segs) < 2:
		return nil, "", vfs.HTTPErrorf(http.StatusForbidden, "a whole collection cannot be copied: copy its items")
	case p.item == nil:
		return nil, "", errNotFound
	}
	return p.item.row, p.rest, nil
}

// add puts the item src names into the collection dest names: COPY, and
// MOVE from all|movies|series, whose source stays (owner's decision of
// 2026-12-12, against RFC 4918: a drag in Cyberduck and `rclone move` then
// add without a byte moved). dest must be where the item is or will be:
// collections/C/<its name in C>/<the same path inside it>. Already in C:
// 204, or 412 under "Overwrite: F". No C: 409, or with makeCollection C is
// made once dest is right (a new collection is empty: I has its bare name).
func (s *CollectionsDirectory) add(ctx context.Context, from itemSource, src, dest string, noOverwrite, makeCollection bool) (bool, error) {
	row, rest, err := from.sourceItem(ctx, src)
	if err != nil {
		return false, err
	}
	if rest != "" {
		if _, err := s.all.TorrentDirectory.Stat(ctx, row.Torrent, rest); err != nil {
			return false, err
		}
	}
	d, err := s.locate(ctx, dest)
	if err != nil {
		return false, err
	}
	switch {
	case len(d.segs) < 2:
		return false, vfs.HTTPErrorf(http.StatusForbidden, "an item goes into collections/<collection>/<item>")
	case d.c == nil && !makeCollection:
		return false, vfs.HTTPErrorf(http.StatusConflict, "there is no collection %q: create it first", d.segs[0])
	}
	cName := d.segs[0]
	if d.c != nil {
		cName = d.c.Name
	}
	if from == itemSource(s) && d.c != nil {
		if ss, _ := segments(src); collectionKey(ss[0]) == d.c.NameKey {
			return false, vfs.HTTPErrorf(http.StatusForbidden, "%q is in %q already", d.segs[1], d.c.Name)
		}
	}
	name, member := nameIn(d.items, row)
	if itemKey(d.segs[1]) != itemKey(name) || norm.NFC.String(d.rest) != norm.NFC.String(rest) {
		return false, vfs.HTTPErrorf(http.StatusBadRequest, "an item keeps its name and its paths: the destination is collections/%s/%s%s", cName, name, rest)
	}
	if member {
		if noOverwrite {
			return false, vfs.HTTPErrorf(http.StatusPreconditionFailed, "%q is in %q already", name, d.c.Name)
		}
		return false, nil
	}
	db, uID, err := s.user(ctx)
	if err != nil {
		return false, err
	}
	if d.c == nil {
		c, created, err := models.CreateCollection(ctx, db, uID, d.segs[0])
		if err != nil {
			return false, nameError(err)
		}
		if created {
			metrics.CollectionOp(s.surface, "create")
		}
		d.c = c
	}
	n, err := models.AddCollectionItems(ctx, db, uID, d.c.ID, []string{row.ResourceID})
	if err != nil {
		return false, err
	}
	if n > 0 {
		metrics.CollectionOp(s.surface, "add")
	}
	return n > 0, nil
}

// Move renames a collection (collections/C1 → collections/C2) or moves an
// item from one collection to another (collections/C1/I → collections/C2/I),
// nothing else: an item keeps its name, and its files go with it.
func (s *CollectionsDirectory) Move(ctx context.Context, path, dest string, opts *vfs.MoveOptions) (bool, error) {
	ss, err := segments(path)
	if err != nil {
		return false, err
	}
	ds, err := segments(dest)
	if err != nil {
		return false, err
	}
	switch {
	case len(ss) == 1 && len(ds) == 1:
		return s.rename(ctx, path, ds[0])
	case len(ss) == 2 && len(ds) == 2:
		return s.moveItem(ctx, path, dest, opts != nil && opts.NoOverwrite)
	}
	return false, vfs.HTTPErrorf(http.StatusForbidden, "MOVE in collections/ renames a collection or moves an item to another collection whole, under its name")
}

// rename renames a collection to name. A new case of its own name is the
// same collection; another collection's name is 412 whatever Overwrite says
// (models.ErrCollectionNameTaken): it would be deleted with its items
// otherwise.
func (s *CollectionsDirectory) rename(ctx context.Context, path, name string) (bool, error) {
	p, err := s.locate(ctx, path)
	if err != nil {
		return false, err
	}
	if p.c == nil {
		return false, errNotFound
	}
	db, uID, err := s.user(ctx)
	if err != nil {
		return false, err
	}
	if err := models.RenameCollection(ctx, db, uID, p.c.ID, name); err != nil {
		return false, nameError(err)
	}
	metrics.CollectionOp(s.surface, "rename")
	return true, nil
}

// moveItem moves an item between collections in one transaction.
func (s *CollectionsDirectory) moveItem(ctx context.Context, path, dest string, noOverwrite bool) (bool, error) {
	p, err := s.locate(ctx, path)
	if err != nil {
		return false, err
	}
	if p.item == nil {
		return false, errNotFound
	}
	d, err := s.locate(ctx, dest)
	if err != nil {
		return false, err
	}
	if d.c == nil {
		return false, vfs.HTTPErrorf(http.StatusConflict, "there is no collection %q: create it first", d.segs[0])
	}
	name, member := nameIn(d.items, p.item.row)
	if d.c.ID == p.c.ID || itemKey(d.segs[1]) != itemKey(name) {
		return false, vfs.HTTPErrorf(http.StatusForbidden, "an item keeps its name: it moves to collections/<another collection>/%s", name)
	}
	if member && noOverwrite {
		return false, vfs.HTTPErrorf(http.StatusPreconditionFailed, "%q is in %q already", name, d.c.Name)
	}
	db, uID, err := s.user(ctx)
	if err != nil {
		return false, err
	}
	added, err := models.MoveCollectionItem(ctx, db, uID, p.c.ID, d.c.ID, p.item.row.ResourceID)
	if err != nil {
		return false, nameError(err)
	}
	metrics.CollectionOp(s.surface, "remove")
	if added {
		metrics.CollectionOp(s.surface, "add")
	}
	return added, nil
}

var _ vfs.FileSystem = (*CollectionsDirectory)(nil)
