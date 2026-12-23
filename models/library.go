package models

import (
	"context"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/go-pg/pg/v10"
	"github.com/go-pg/pg/v10/orm"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/torrent-store/links"
)

type SortType int

const (
	SortTypeRecentlyAdded SortType = iota
	SortTypeName
	SortTypeYear
	SortTypeRating
	// SortTypeRecentlyUpdated is last: ?sort=N of the others must not move.
	SortTypeRecentlyUpdated
)

// String returns the i18n message key for this sort type.
// Resolved in templates via {{ t $.Lang .Title }}.
func (s SortType) String() string {
	switch s {
	case SortTypeRecentlyAdded:
		return "library.sort.recentlyAdded"
	case SortTypeName:
		return "library.sort.name"
	case SortTypeYear:
		return "library.sort.year"
	case SortTypeRating:
		return "library.sort.rating"
	case SortTypeRecentlyUpdated:
		return "library.sort.recentlyUpdated"
	default:
		return "library.sort.unknown"
	}
}

// LibraryKind picks which rows of a library a list holds.
type LibraryKind int

const (
	LibraryAll      LibraryKind = iota // every row: JSON API, WebDAV all/, data export
	LibraryTorrents                    // everything but uploads and links
	LibraryUploads                     // uploads of any kind
	LibraryLinks                       // media links
	LibraryClips                       // links that are clips
	// LibraryOther: neither a clip nor a movie nor a series. The JSON API's
	// type=other lists it too and promised it never narrows for all of /v1
	// (docs/api.md): when the site's Other narrows (design §3.8, Audio), the
	// API gets a kind of its own instead.
	LibraryOther
)

// isClip, hasMovie and hasSeries are the Media predicates of the library row
// aliased a. Media is an exact partition with priority clip > movie > series:
// Clips = isClip, Movies = NOT isClip AND hasMovie, Series = NOT isClip AND
// NOT hasMovie AND hasSeries, Other = the rest. EXISTS is never NULL, so NOT
// of it is safe; a comparison on link_kind would be NULL for every torrent.
// The guards also hold the partition while enrichment replaces rows: a clip
// may keep a stale movie row, movie and series rows are swapped in two
// transactions (docs/library.md).
func isClip(a string) string {
	return "EXISTS (SELECT 1 FROM torrent_resource tc WHERE tc.resource_id = " + a + ".resource_id AND tc.link_kind = '" + LinkKindClip + "')"
}

func hasMovie(a string) string {
	return "EXISTS (SELECT 1 FROM movie hm WHERE hm.resource_id = " + a + ".resource_id)"
}

func hasSeries(a string) string {
	return "EXISTS (SELECT 1 FROM series hs WHERE hs.resource_id = " + a + ".resource_id)"
}

// The Media sections of a row, as mediaExpr names them.
const (
	MediaMovie  = "movie"
	MediaSeries = "series"
	MediaClip   = "clip"
	MediaOther  = "other"
)

// mediaExpr names the one Media section the row aliased a is in, by the same
// predicates and in the same priority as the tabs select it: the JSON API's
// item.media can then never disagree with its type=clips|other or with the
// site (design library-collections-2026-12-12 §3.2).
//
// For a select list, wrapped in a scalar subquery fenced with OFFSET 0, as
// hasPicture is and for the same reason: bare, Postgres turned the EXISTS
// into hashes of the whole movie, series and torrent_resource tables. On a
// pgtest database (50k resources, 15k movies, 5k series; one run) labels of
// 100 rows took 36 ms bare, a full scan of movie among it, and 8 ms
// wrapped, three index probes a row; of 1,000 rows 59 and 40 ms.
func mediaExpr(a string) string {
	return "(SELECT CASE WHEN " + isClip(a) + " THEN '" + MediaClip + "'" +
		" WHEN " + hasMovie(a) + " THEN '" + MediaMovie + "'" +
		" WHEN " + hasSeries(a) + " THEN '" + MediaSeries + "'" +
		" ELSE '" + MediaOther + "' END OFFSET 0)"
}

// hasPicture: GET /lib/poster/<id>/<w>.jpg finds a picture for the row
// aliased a, in poster_resolver.Resolve's order: the poster of a movie, else
// of a series the resource was matched to, else its thumbnail (a cover file,
// a frame, a clip's post picture) while media_info still knows the resource
// (the thumbnail table has no foreign key and outlives a ban's purge).
//
// Every EXISTS is an index probe, fenced with OFFSET 0: idx_movie_resource_id
// and idx_series_resource_id then the metadata PK, thumbnail_resource_id_idx,
// the media_info PK; OR stops at the first picture, and media_info is asked
// only about a row with a thumbnail. Unfenced, Postgres turns an EXISTS of a
// select list into a hash of the whole table, built once per query, and at
// our sizes it chose that: on 50k resources and 500 rows of one user the list
// went from 27 to 123 ms, probed (1,450 probes) to 40 ms (docs/library.md).
// OFFSET 0 keeps the subquery as it is written.
//
// Not mirrored, so a row's <img> keeps onerror (its kind_icon stays under it):
// Resolve reads one movie row of a pack (LIMIT 1, no order) and here any
// movie row's poster counts; a poster URL that answers 404; a thumbnail whose
// S3 object is gone; a resource rest-api does not know, whose thumbnail is not
// looked at; a private resource (an upload, a private torrent) rest-api
// refuses the viewer; a thumbnail on an instance without the thumbnail
// service; a gone upload, which the template leaves out itself.
func hasPicture(a string) string {
	r := a + ".resource_id"
	return "(EXISTS (SELECT 1 FROM movie pm JOIN movie_metadata pmd ON pmd.movie_metadata_id = pm.movie_metadata_id WHERE pm.resource_id = " + r + " AND pmd.poster_url <> '' AND pmd.video_id <> '' OFFSET 0)" +
		" OR EXISTS (SELECT 1 FROM series ps JOIN series_metadata psd ON psd.series_metadata_id = ps.series_metadata_id WHERE ps.resource_id = " + r + " AND psd.poster_url <> '' AND psd.video_id <> '' OFFSET 0)" +
		" OR EXISTS (SELECT 1 FROM thumbnail pt WHERE pt.resource_id = " + r + " OFFSET 0)" +
		" AND EXISTS (SELECT 1 FROM media_info pi WHERE pi.resource_id = " + r + " OFFSET 0))"
}

// moviesGuard and seriesGuard keep a movie or series card of the row aliased
// a out of its tab when a higher-priority one claims the row.
func moviesGuard(a string) string { return "NOT " + isClip(a) }

func seriesGuard(a string) string { return "NOT " + isClip(a) + " AND NOT " + hasMovie(a) }

// uploadPattern is the LIKE form of the upload class: every ID that starts
// with UploadPrefix, whatever its kind.
const uploadPattern = UploadPrefix + "%"

// linkPattern is the LIKE form of the links' class.
const linkPattern = links.Prefix + "%"

type Library struct {
	tableName struct{} `pg:"library"`

	UserID     uuid.UUID `pg:"user_id,pk"`
	ResourceID string    `pg:"resource_id,pk"`
	CreatedAt  time.Time `pg:"created_at"`

	Torrent   *TorrentResource `pg:"rel:has-one,fk:resource_id"`
	MediaInfo *MediaInfo       `pg:"rel:has-one,fk:resource_id"`
	// ResourceMetadata: is_adult alone, joined by GetLibraryTorrentsList.
	ResourceMetadata *ResourceMetadata `pg:"rel:has-one,fk:resource_id"`
	Name             string
	// Gone: an upload whose files storage removed (UploadGoneIDs), set by
	// My files.
	Gone bool `pg:"-"`
	// HasPicture: the row's poster route has a picture (hasPicture), read by
	// GetLibraryRows alone. "-" keeps it out of every insert and update; a
	// select still scans the has_picture column into it.
	HasPicture bool `pg:"-"`
	// AddedAt: when the row was put in the collection listed, read by
	// GetCollectionItems alone ("-" as HasPicture).
	AddedAt time.Time `pg:"-"`
}

// IsAdult: the row's resource is classified adult (its picture then goes
// through /raw/ for a user who opted in). Unclassified is not adult.
func (l *Library) IsAdult() bool {
	return l.ResourceMetadata != nil && l.ResourceMetadata.IsAdult
}

// IconKind is the row's kind_icon (partials/icons.html): what the resource
// is by its source, by the sections' own tests (docs/library.md): a clip
// ("post"), a link, an upload, else a torrent. By prefix, as the Links tab
// selects (linkPattern), not links.Is, which also wants 40 hex characters.
// Not "Kind": LibraryKind picks a list's rows.
func (l *Library) IconKind() string {
	switch {
	case l.Torrent != nil && l.Torrent.IsClip():
		return "post"
	case strings.HasPrefix(l.ResourceID, links.Prefix):
		return "link"
	case strings.HasPrefix(l.ResourceID, UploadPrefix):
		return "upload"
	}
	return "torrent"
}

func IsInLibrary(ctx context.Context, db *pg.DB, uID uuid.UUID, resourceID string) (bool, error) {
	exists, err := db.Model((*Library)(nil)).
		Context(ctx).
		Where("user_id = ? AND resource_id = ?", uID, resourceID).
		Exists()
	if err != nil {
		return false, errors.Wrap(err, "failed to check library membership")
	}
	return exists, nil
}

// CountLibraryRows says how many of rIDs are rows of the user's library.
func CountLibraryRows(ctx context.Context, db *pg.DB, uID uuid.UUID, rIDs []string) (int, error) {
	n, err := db.Model((*Library)(nil)).
		Context(ctx).
		Where("user_id = ? AND resource_id = ANY(?::text[])", uID, pg.Array(rIDs)).
		Count()
	if err != nil {
		return 0, errors.Wrap(err, "failed to count library rows")
	}
	return n, nil
}

// GetLibraryByName finds a torrent of the user's library by its name, never an
// upload or a link: it serves WebDAV torrents/, which shows neither.
func GetLibraryByName(ctx context.Context, db *pg.DB, uID uuid.UUID, name string) (*Library, error) {
	var lib Library
	err := db.Model(&lib).
		Context(ctx).
		Where("library.user_id = ?", uID).
		Where("library.name = ?", name).
		Where("library.resource_id NOT LIKE ?", uploadPattern).
		Where("library.resource_id NOT LIKE ?", linkPattern).
		Relation("Torrent").
		Limit(1).
		Select()
	if errors.Is(err, pg.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch library torrent by name")
	}
	return &lib, nil
}

// GetLibraryByResourceID returns the user's entry for a resource, or nil when
// there is none. Nil is "not in this user's library" and covers both the
// missing row and someone else's row — the caller must not distinguish them.
func GetLibraryByResourceID(ctx context.Context, db *pg.DB, uID uuid.UUID, resourceID string) (*Library, error) {
	var lib Library
	err := db.Model(&lib).
		Context(ctx).
		Where("library.user_id = ?", uID).
		Where("library.resource_id = ?", resourceID).
		Relation("Torrent").
		Limit(1).
		Select()
	if errors.Is(err, pg.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch library entry by resource id")
	}
	return &lib, nil
}

func GetLibraryByTorrentName(ctx context.Context, db *pg.DB, uID uuid.UUID, name string) (*Library, error) {
	var lib Library
	err := db.Model(&lib).
		Context(ctx).
		Join("join torrent_resource as t on t.resource_id = library.resource_id").
		Where("library.user_id = ?", uID).
		Where("t.name = ?", name).
		Relation("Torrent").
		Limit(1).
		Select()
	if errors.Is(err, pg.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch library torrent by name")
	}
	return &lib, nil
}

// AddTorrentResource stores a torrent's row (one that exists stays as it is)
// and returns the name a library row of it takes. It writes no library row.
func AddTorrentResource(ctx context.Context, db pg.DBI, resourceID string, info *metainfo.Info, torrentSize int64) (string, error) {
	name := info.NameUtf8
	if name == "" {
		name = info.Name
	}

	filesCount := 1
	if info.Files != nil {
		filesCount = len(info.Files)
	}

	torrent := &TorrentResource{
		ResourceID:       resourceID,
		Name:             name,
		FileCount:        filesCount,
		SizeBytes:        info.TotalLength(),
		TorrentSizeBytes: torrentSize,
	}

	_, err := db.Model(torrent).
		Context(ctx).
		OnConflict("DO NOTHING").
		Insert()
	if err != nil {
		return "", errors.Wrap(err, "failed to insert torrent resource")
	}
	return name, nil
}

func AddTorrentToLibrary(ctx context.Context, db *pg.DB, uID uuid.UUID, resourceID string, info *metainfo.Info, displayName string, torrentSize int64) (*Library, error) {
	name, err := AddTorrentResource(ctx, db, resourceID, info, torrentSize)
	if err != nil {
		return nil, err
	}

	if displayName == "" {
		displayName = name
	}

	lib := &Library{
		UserID:     uID,
		ResourceID: resourceID,
		CreatedAt:  time.Now(),
		Name:       displayName,
	}

	_, err = db.Model(lib).
		Context(ctx).
		OnConflict("DO NOTHING").
		Insert()
	if err != nil {
		return nil, errors.Wrap(err, "failed to insert library entry")
	}

	return lib, nil
}

// AddLinkResource stores a link's row from rest-api's name, size, kind and
// host. A link has no .torrent (torrent_size_bytes 0) and no upload_reserve,
// which only uploads have. An existing row keeps its name, size and a kind it
// has; a kind it lacks (a row from before the column) is filled, and an add
// without a kind writes nothing over it (no host without a kind). It writes
// no library row.
func AddLinkResource(ctx context.Context, db pg.DBI, id, name string, size int64, kind, host string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes, torrent_size_bytes, link_kind, link_host)
		VALUES (?, ?, 1, ?, 0, NULLIF(?, ''), NULLIF(?, ''))
		ON CONFLICT (resource_id) DO UPDATE SET link_kind = EXCLUDED.link_kind, link_host = EXCLUDED.link_host
		WHERE torrent_resource.link_kind IS NULL AND EXCLUDED.link_kind IS NOT NULL`, id, name, size, kind, host)
	return errors.Wrap(err, "failed to insert link resource")
}

// AddLinkToLibrary is AddLinkResource and the user's library row, in one
// transaction.
func AddLinkToLibrary(ctx context.Context, db *pg.DB, uID uuid.UUID, id, name string, size int64, kind, host string) error {
	return db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		if err := AddLinkResource(ctx, tx, id, name, size, kind, host); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO library (user_id, resource_id, name, created_at) VALUES (?, ?, ?, now()) ON CONFLICT DO NOTHING`, uID, id, name); err != nil {
			return errors.Wrap(err, "failed to insert link library entry")
		}
		return nil
	})
}

// RemoveFromLibrary removes the user's entries for every given resource in one
// statement. No resources is a no-op: pg.In renders an empty slice as "IN ()",
// which is a syntax error.
func RemoveFromLibrary(ctx context.Context, db *pg.DB, uID uuid.UUID, rIDs ...string) error {
	if len(rIDs) == 0 {
		return nil
	}
	_, err := db.Model((*Library)(nil)).
		Context(ctx).
		Where("user_id = ? AND resource_id IN (?)", uID, pg.In(rIDs)).
		Delete()
	if err != nil {
		return errors.Wrap(err, "failed to remove from library")
	}
	return nil
}

func UpdateLibraryName(ctx context.Context, db *pg.DB, l *Library) error {
	_, err := db.Model(l).Context(ctx).WherePK().Column("name").Update()
	return err
}

// LibraryCounts are the library's sections. All, Torrents, Uploads and Links
// count rows (Links with its clips); Movies, Series, Clips and Other split
// the rows by Media, Movies and Series counting cards as their grids do (a
// pack of N movies is N).
type LibraryCounts struct {
	All, Torrents, Uploads, Links int
	Movies, Series, Clips, Other  int
}

// GetLibraryCounts counts every section in one pass over the user's rows, or
// over a guest library's (guestLibrary).
func GetLibraryCounts(ctx context.Context, db *pg.DB, uID uuid.UUID, guest ...*Library) (*LibraryCounts, error) {
	var c LibraryCounts
	with := "WITH "
	if len(guest) > 0 {
		with = "WITH library AS (?3), "
	}
	_, err := db.QueryOneContext(ctx, &c, with+`r AS (
			SELECT l.resource_id, `+isClip("l")+` AS clip,
				(SELECT count(*) FROM movie m WHERE m.resource_id = l.resource_id) AS mc,
				(SELECT count(*) FROM series s WHERE s.resource_id = l.resource_id) AS sc
			FROM library l
			WHERE l.user_id = ?0
		)
		SELECT count(*) AS "all",
			count(*) FILTER (WHERE resource_id NOT LIKE ?1 AND resource_id NOT LIKE ?2) AS torrents,
			count(*) FILTER (WHERE resource_id LIKE ?1) AS uploads,
			count(*) FILTER (WHERE resource_id LIKE ?2) AS links,
			coalesce(sum(mc) FILTER (WHERE NOT clip), 0) AS movies,
			coalesce(sum(sc) FILTER (WHERE NOT clip AND mc = 0), 0) AS series,
			count(*) FILTER (WHERE clip) AS clips,
			count(*) FILTER (WHERE NOT clip AND mc = 0 AND sc = 0) AS other
		FROM r`, uID, uploadPattern, linkPattern, guestLibrary(guest))
	if err != nil {
		return nil, errors.Wrap(err, "failed to count library sections")
	}
	return &c, nil
}

// LibraryLabels is what the JSON API tells of a library row beside the row:
// its Media section (mediaExpr) and the ids of the user's collections that
// hold it, by name key.
type LibraryLabels struct {
	ResourceID  string
	Media       string
	Collections []string `pg:",array"`
}

// GetLibraryLabels labels those of rIDs that are rows of the user's library,
// by resource ID, in one query: a page of the API's list, or one item. An ID
// outside the library has no labels.
func GetLibraryLabels(ctx context.Context, db *pg.DB, uID uuid.UUID, rIDs []string) (map[string]*LibraryLabels, error) {
	var rows []*LibraryLabels
	_, err := db.QueryContext(ctx, &rows, `SELECT l.resource_id, `+mediaExpr("l")+` AS media,
		ARRAY(SELECT ci.collection_id::text FROM collection_item ci JOIN collection c ON c.collection_id = ci.collection_id
			WHERE ci.user_id = l.user_id AND ci.resource_id = l.resource_id ORDER BY c.name_key) AS collections
		FROM library l
		WHERE l.user_id = ? AND l.resource_id = ANY(?::text[])`, uID, pg.Array(rIDs))
	if err != nil {
		return nil, errors.Wrap(err, "failed to label library rows")
	}
	m := make(map[string]*LibraryLabels, len(rows))
	for _, r := range rows {
		m[r.ResourceID] = r
	}
	return m, nil
}

// GetLibraryTorrentsList lists the user's rows of a kind for the JSON API,
// WebDAV and the data export: HasPicture is not read.
func GetLibraryTorrentsList(ctx context.Context, db *pg.DB, uID uuid.UUID, sort SortType, kind LibraryKind) ([]*Library, error) {
	return getLibraryList(ctx, db, uID, sort, kind, false, uuid.Nil)
}

// GetLibraryRows is GetLibraryTorrentsList for the library page's row lists,
// with HasPicture: only the page shows pictures, so only it pays for
// hasPicture's probes. guest: see guestLibrary.
func GetLibraryRows(ctx context.Context, db *pg.DB, uID uuid.UUID, sort SortType, kind LibraryKind, guest ...*Library) ([]*Library, error) {
	return getLibraryList(ctx, db, uID, sort, kind, true, uuid.Nil, guest...)
}

// guestLibrary is a guest library (services/guestlib) as rows of the library
// table: items' ResourceID and CreatedAt, the resource's own name, and uuid.Nil
// for the user, whose id a visitor without an account has too. An item without
// a torrent_resource row is left out.
//
// The page's queries take the items as their last argument and read this in the
// table's place: a WITH query named library hides the table of that name from
// the rest of the statement, so the sections, sorts, filters and counts are the
// same SQL for a guest and an account.
func guestLibrary(items []*Library) *orm.SafeQueryAppender {
	ids, added := make([]string, len(items)), make([]time.Time, len(items))
	for i, it := range items {
		ids[i], added[i] = it.ResourceID, it.CreatedAt
	}
	return pg.SafeQuery(`SELECT ?::uuid AS user_id, tr.resource_id, g.created_at, tr.name
		FROM unnest(?::text[], ?::timestamptz[]) AS g(resource_id, created_at)
		JOIN torrent_resource tr ON tr.resource_id = g.resource_id`, uuid.Nil, pg.Array(ids), pg.Array(added))
}

// fromGuest makes q read guest in place of the library table; with no items it
// leaves q as it is.
func fromGuest(db *pg.DB, q *orm.Query, guest []*Library) *orm.Query {
	if len(guest) == 0 {
		return q
	}
	return q.With("library", db.Model().TableExpr("(?) AS g", guestLibrary(guest)).ColumnExpr("*"))
}

// GetCollectionRows is GetLibraryRows of the rows in the user's collection
// collectionID; someone else's collection has none. Added sorts by when a
// row was put in the collection.
func GetCollectionRows(ctx context.Context, db *pg.DB, uID, collectionID uuid.UUID, sort SortType) ([]*Library, error) {
	return getLibraryList(ctx, db, uID, sort, LibraryAll, true, collectionID)
}

// GetCollectionItems is GetCollectionRows for WebDAV collections/, with
// AddedAt and without HasPicture: a folder has no picture.
func GetCollectionItems(ctx context.Context, db *pg.DB, uID, collectionID uuid.UUID) ([]*Library, error) {
	return getLibraryList(ctx, db, uID, SortTypeRecentlyAdded, LibraryAll, false, collectionID)
}

// getLibraryList lists the user's rows of kind; with a collection other than
// uuid.Nil, only that collection's, with AddedAt.
func getLibraryList(ctx context.Context, db *pg.DB, uID uuid.UUID, sort SortType, kind LibraryKind, pictures bool, collection uuid.UUID, guest ...*Library) ([]*Library, error) {
	var list []*Library

	query := fromGuest(db, db.Model(&list), guest).
		Context(ctx).
		Where("library.user_id = ?", uID).
		Relation("Torrent").
		Relation("ResourceMetadata.is_adult")
	added := "library.created_at DESC"
	var extra []string
	if collection != uuid.Nil {
		// A join, not EXISTS: the item's created_at is the sort. One item
		// per row at most (collection_item_pk).
		query.Join("JOIN collection_item AS ci ON ci.user_id = library.user_id AND ci.resource_id = library.resource_id AND ci.collection_id = ?", collection)
		added = "ci.created_at DESC, library.created_at DESC"
		extra = append(extra, "ci.created_at AS added_at")
	}
	if pictures {
		extra = append(extra, hasPicture("library")+" AS has_picture")
	}
	if len(extra) > 0 {
		// The model's own columns, not library.*: go-pg fails a select on a
		// column the struct lacks, so a column a migration adds before the
		// code reads it (stage migrates the prod database first) would
		// break every row tab.
		query.ColumnExpr("?TableColumns")
		for _, e := range extra {
			query.ColumnExpr(e)
		}
	}

	switch kind {
	case LibraryTorrents:
		query.Where("library.resource_id NOT LIKE ?", uploadPattern)
		query.Where("library.resource_id NOT LIKE ?", linkPattern)
	case LibraryUploads:
		query.Where("library.resource_id LIKE ?", uploadPattern)
	case LibraryLinks:
		query.Where("library.resource_id LIKE ?", linkPattern)
	case LibraryClips:
		query.Where(isClip("library"))
	case LibraryOther:
		query.Where("NOT " + isClip("library") + " AND NOT " + hasMovie("library") + " AND NOT " + hasSeries("library"))
	}

	switch sort {
	case SortTypeName:
		query.OrderExpr("torrent.name ASC") // вместо torrent_resource.name
	case SortTypeRecentlyUpdated:
		// An upload never changed counts from when it was added.
		query.OrderExpr("COALESCE(torrent.updated_at, library.created_at) DESC")
	case SortTypeRecentlyAdded:
		fallthrough
	default:
		query.OrderExpr(added)
	}

	err := query.Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch library list")
	}

	return list, nil
}

func GetMovieByID(ctx context.Context, db *pg.DB, uID uuid.UUID, movieID string) (*Movie, error) {
	var m Movie

	query := db.Model(&m).
		Context(ctx).
		Join("join library as l").
		JoinOn("movie.resource_id = l.resource_id").
		Where("movie.movie_id = ?", movieID).
		Where("l.user_id = ?", uID).
		Limit(1)

	err := query.Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch movie")
	}

	return &m, nil
}

func GetMoviesByVideoID(ctx context.Context, db *pg.DB, uID uuid.UUID, videoID string) ([]*Movie, error) {
	var list []*Movie

	query := db.Model(&list).
		Context(ctx).
		Join("left join movie_metadata as mmd").
		JoinOn("movie.movie_metadata_id = mmd.movie_metadata_id").
		Join("join library as l").
		JoinOn("movie.resource_id = l.resource_id").
		Where("l.user_id = ?", uID).
		Where("mmd.video_id = ?", videoID).
		Relation("MovieMetadata")

	err := query.Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch movie list")
	}

	return list, nil
}

func GetLibraryMovieTorrentList(ctx context.Context, db *pg.DB, uID uuid.UUID, sort SortType, watchedFilter string) ([]*Library, error) {
	var list []*Library

	query := db.Model(&list).
		Context(ctx).
		Join("join movie as m").
		JoinOn("m.resource_id = library.resource_id").
		Join("left join movie_metadata as mmd").
		JoinOn("m.movie_metadata_id = mmd.movie_metadata_id").
		Join("left join movie_status as ums").
		JoinOn("ums.user_id = library.user_id AND ums.video_id = mmd.video_id AND ums.watched = true").
		Where("library.user_id = ?", uID).
		Where(moviesGuard("library")).
		Relation("Torrent")

	switch watchedFilter {
	case "unwatched":
		query.Where("ums.video_id IS NULL")
	case "watched":
		query.Where("ums.video_id IS NOT NULL")
	}

	switch sort {
	case SortTypeName:
		query.OrderExpr("torrent.name ASC") // вместо torrent_resource.name
	case SortTypeYear:
		query.OrderExpr("mmd.year DESC NULLS LAST")
	case SortTypeRating:
		query.OrderExpr("mmd.rating DESC NULLS LAST")
	case SortTypeRecentlyAdded:
		fallthrough
	default:
		query.OrderExpr("library.created_at DESC")
	}

	err := query.Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch movie torrent list")
	}

	return list, nil
}

func GetLibrarySeriesTorrentList(ctx context.Context, db *pg.DB, uID uuid.UUID, sort SortType, watchedFilter string) ([]*Library, error) {
	var list []*Library

	query := db.Model(&list).
		Context(ctx).
		Join("join series as s").
		JoinOn("s.resource_id = library.resource_id").
		Join("left join series_metadata as smd").
		JoinOn("s.series_metadata_id = smd.series_metadata_id").
		Join("left join series_status as uss").
		JoinOn("uss.user_id = library.user_id AND uss.video_id = smd.video_id AND uss.watched = true").
		Where("library.user_id = ?", uID).
		Where(seriesGuard("library")).
		Relation("Torrent")

	switch watchedFilter {
	case "unwatched":
		query.Where("uss.video_id IS NULL")
	case "watched":
		query.Where("uss.video_id IS NOT NULL")
	}

	switch sort {
	case SortTypeName:
		query.OrderExpr("torrent.name ASC") // вместо torrent_resource.name
	case SortTypeYear:
		query.OrderExpr("smd.year DESC NULLS LAST")
	case SortTypeRating:
		query.OrderExpr("smd.rating DESC NULLS LAST")
	case SortTypeRecentlyAdded:
		fallthrough
	default:
		query.OrderExpr("library.created_at DESC")
	}

	err := query.Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch movie torrent list")
	}

	return list, nil
}

// LibraryFilter narrows the movie and series lists of the library page.
// Watched is "", "unwatched" or "watched" and matches the status table's
// watched column; Genre is a genre slug (services/genre), "" for any.
type LibraryFilter struct {
	Watched string
	Genre   string
}

// where adds the filter's conditions; md and st are the aliases the query
// joins the metadata and status tables under.
func (f LibraryFilter) where(q *orm.Query, md, st string) {
	switch f.Watched {
	case "unwatched":
		q.Where(st + ".video_id IS NULL")
	case "watched":
		q.Where(st + ".video_id IS NOT NULL")
	}
	if f.Genre != "" {
		// NULL genres (not derived yet) match no genre.
		q.Where("? = ANY("+md+".genres)", f.Genre)
	}
}

// GetLibraryMovieList loads movies in the user's library, optionally filtered
// by watched state. watchedFilter is one of "", "unwatched", or "watched" and
// matches against movie_status.watched column.
func GetLibraryMovieList(ctx context.Context, db *pg.DB, uID uuid.UUID, sort SortType, watchedFilter string) ([]*Movie, error) {
	return GetLibraryMovieListFiltered(ctx, db, uID, sort, LibraryFilter{Watched: watchedFilter})
}

// GetLibraryMovieListFiltered is GetLibraryMovieList with every filter of
// the library page. guest: see guestLibrary.
func GetLibraryMovieListFiltered(ctx context.Context, db *pg.DB, uID uuid.UUID, sort SortType, f LibraryFilter, guest ...*Library) ([]*Movie, error) {
	var list []*Movie

	query := fromGuest(db, db.Model(&list), guest).
		Context(ctx).
		Join("join library as l").
		JoinOn("movie.resource_id = l.resource_id").
		Join("left join movie_metadata as mmd").
		JoinOn("movie.movie_metadata_id = mmd.movie_metadata_id").
		Join("left join movie_status as ums").
		JoinOn("ums.user_id = l.user_id AND ums.video_id = mmd.video_id AND ums.watched = true").
		Where("l.user_id = ?", uID).
		Where(moviesGuard("l")).
		Relation("MovieMetadata").
		Relation("ResourceMetadata")

	f.where(query, "mmd", "ums")

	switch sort {
	case SortTypeRecentlyAdded:
		query.OrderExpr("l.created_at DESC")
	case SortTypeName:
		query.OrderExpr("mmd.title ASC")
	case SortTypeYear:
		query.OrderExpr("mmd.year DESC NULLS LAST")
	case SortTypeRating:
		query.OrderExpr("mmd.rating DESC NULLS LAST")
	}

	err := query.Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch movie list")
	}

	return list, nil
}

// GetLibrarySeriesList is the series counterpart to GetLibraryMovieList.
// Filtering considers only series-level series_status (manual declaration
// or auto_all_episodes); per-episode rows are not included in the filter.
func GetLibrarySeriesList(ctx context.Context, db *pg.DB, uID uuid.UUID, sort SortType, watchedFilter string) ([]*Series, error) {
	return GetLibrarySeriesListFiltered(ctx, db, uID, sort, LibraryFilter{Watched: watchedFilter})
}

// GetLibrarySeriesListFiltered is GetLibrarySeriesList with every filter of
// the library page. guest: see guestLibrary.
func GetLibrarySeriesListFiltered(ctx context.Context, db *pg.DB, uID uuid.UUID, sort SortType, f LibraryFilter, guest ...*Library) ([]*Series, error) {
	var list []*Series

	query := fromGuest(db, db.Model(&list), guest).
		Context(ctx).
		Join("join library as l").
		JoinOn("series.resource_id = l.resource_id").
		Join("left join series_metadata as smd").
		JoinOn("series.series_metadata_id = smd.series_metadata_id").
		Join("left join series_status as uss").
		JoinOn("uss.user_id = l.user_id AND uss.video_id = smd.video_id AND uss.watched = true").
		Where("l.user_id = ?", uID).
		Where(seriesGuard("l")).
		Relation("SeriesMetadata").
		Relation("ResourceMetadata")

	f.where(query, "smd", "uss")

	switch sort {
	case SortTypeRecentlyAdded:
		query.OrderExpr("l.created_at DESC")
	case SortTypeName:
		query.OrderExpr("smd.title ASC")
	case SortTypeYear:
		query.OrderExpr("smd.year DESC NULLS LAST")
	case SortTypeRating:
		query.OrderExpr("smd.rating DESC NULLS LAST")
	}

	err := query.Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch series list")
	}

	return list, nil
}

// GetLibraryGenres returns the distinct genre slugs of the user's movies or
// series, in no particular order: the options of the library's genre filter.
// guest: see guestLibrary.
func GetLibraryGenres(ctx context.Context, db *pg.DB, uID uuid.UUID, ct ContentType, guest ...*Library) ([]string, error) {
	var query *orm.Query
	switch ct {
	case ContentTypeMovie:
		query = db.Model((*Movie)(nil)).
			Join("join movie_metadata as md").
			JoinOn("movie.movie_metadata_id = md.movie_metadata_id").
			Join("join library as l").
			JoinOn("movie.resource_id = l.resource_id")
	case ContentTypeSeries:
		query = db.Model((*Series)(nil)).
			Join("join series_metadata as md").
			JoinOn("series.series_metadata_id = md.series_metadata_id").
			Join("join library as l").
			JoinOn("series.resource_id = l.resource_id")
	default:
		return nil, errors.Errorf("no library genres for content type %q", ct)
	}
	var genres []string
	err := fromGuest(db, query, guest).
		Context(ctx).
		ColumnExpr("DISTINCT unnest(md.genres)").
		Where("l.user_id = ?", uID).
		Select(&genres)
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch library genres")
	}
	return genres, nil
}
