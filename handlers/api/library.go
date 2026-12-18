package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/models"
	restapi "github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/web"
)

// listLibrary godoc
//
//	@Summary		List your library
//	@Description	The torrents and uploads saved to the account, newest first by default.
//	@Description
//	@Description	`type` filters the same way the library tabs do: `movies` and `series` mean a torrent or upload with
//	@Description	at least one recognized film or show, which is decided by enrichment — one added a moment ago may
//	@Description	not be classified yet and shows up under `other` until it is.
//	@Description
//	@Description	The types come in the tabs' two groups. By source: `all`, `torrents`, `uploads`, `links` (clips are
//	@Description	links) — an item's `source`. By media, where every item is in exactly one: `movies`, `series`,
//	@Description	`clips`, `other` — an item's `media`. `other` is everything that is neither a clip nor a film nor a
//	@Description	show, and stays so for as long as `/v1` lasts: a `media` value added later, one a client does not
//	@Description	know, is listed under it.
//	@Description
//	@Description	`collection` narrows any of them to the items of one of your collections; it answers `404` for an id
//	@Description	that is not one of your collections, an empty one included. With it, `sort=recent` orders by when
//	@Description	an item was put in the collection, not by its `added_at`.
//	@Tags			library
//	@Produce		json
//	@Security		BearerAuth
//	@Param			type		query		string	false	"Filter"	Enums(all, torrents, uploads, links, movies, series, clips, other)	default(all)
//	@Param			sort		query		string	false	"Sort order; year and rating need type=movies or type=series"	Enums(recent, name, year, rating)		default(recent)
//	@Param			watched		query		string	false	"Watched filter; needs type=movies or type=series"	Enums(all, watched, unwatched)		default(all)
//	@Param			collection	query		string	false	"Only the items of this collection (its id)"	format(uuid)
//	@Param			limit		query		int		false	"Page size (default 100, max 1000)"
//	@Param			offset		query		int		false	"Page offset"
//	@Success		200			{object}	libapi.LibraryListResponse
//	@Failure		400			{object}	libapi.ErrorResponse
//	@Failure		401			{object}	libapi.ErrorResponse
//	@Failure		402			{object}	libapi.ErrorResponse
//	@Failure		404			{object}	libapi.ErrorResponse	"`collection` is not one of your collections"
//	@Failure		429			{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/library [get]
func (s *Handler) listLibrary(c *gin.Context) {
	typ := c.DefaultQuery("type", libapi.LibraryTypeAll)
	if _, rows := libraryKinds[typ]; !rows && typ != libapi.LibraryTypeMovies && typ != libapi.LibraryTypeSeries {
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest,
			"type must be all, torrents, uploads, links, movies, series, clips or other", nil))
		return
	}
	sort := c.DefaultQuery("sort", libapi.LibrarySortRecent)
	switch sort {
	case libapi.LibrarySortRecent, libapi.LibrarySortName:
	case libapi.LibrarySortYear, libapi.LibrarySortRating:
		// A bare torrent has no release year or rating; both live in the
		// movie/series metadata, so the section must narrow it down.
		if typ != libapi.LibraryTypeMovies && typ != libapi.LibraryTypeSeries {
			s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "sort="+sort+" needs type=movies or type=series", nil))
			return
		}
	default:
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "sort must be recent, name, year or rating", nil))
		return
	}
	watched := c.DefaultQuery("watched", libapi.LibraryWatchedAll)
	switch watched {
	case libapi.LibraryWatchedAll:
	case libapi.LibraryWatchedWatched, libapi.LibraryWatchedUnwatched:
		if typ != libapi.LibraryTypeMovies && typ != libapi.LibraryTypeSeries {
			s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "watched="+watched+" needs type=movies or type=series", nil))
			return
		}
	default:
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "watched must be all, watched or unwatched", nil))
		return
	}
	limit, err := uintQuery(c, "limit")
	if err != nil {
		s.abort(c, err)
		return
	}
	offset, err := uintQuery(c, "offset")
	if err != nil {
		s.abort(c, err)
		return
	}
	// Present, even empty, is a filter: an empty id is not one of the
	// caller's collections (404), not the whole library.
	colRaw, filtered := c.GetQuery("collection")
	var colID uuid.UUID
	if filtered {
		if colID, err = collectionParam(colRaw); err != nil {
			s.abort(c, err)
			return
		}
	}

	db, err := s.db()
	if err != nil {
		s.abort(c, err)
		return
	}
	u := auth.GetUserFromContext(c)
	ctx := c.Request.Context()
	// The collection's items by when each was put in it; nil when not
	// filtering.
	var in map[string]time.Time
	if filtered {
		if in, err = collectionMembers(ctx, db, u.ID, colID); err != nil {
			s.abort(c, err)
			return
		}
	}
	rows, lerr := loadLibrary(ctx, db, u.ID, typ, sort, watched)
	if lerr != nil {
		s.abort(c, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to load the library", lerr))
		return
	}
	if in != nil {
		rows = slices.DeleteFunc(rows, func(l *models.Library) bool {
			_, ok := in[l.ResourceID]
			return !ok
		})
		// recent in a collection is when an item was put in it, as on the
		// site's collection page (design §4.1, models.GetCollectionRows);
		// stable, so a tie keeps the library's order, as there.
		if sort == libapi.LibrarySortRecent {
			slices.SortStableFunc(rows, func(a, b *models.Library) int { return in[b.ResourceID].Compare(in[a.ResourceID]) })
		}
		metrics.CollectionOp(metrics.CollectionSurfaceAPI, "list")
	}

	res := &libapi.LibraryListResponse{
		Items:  []libapi.LibraryItem{},
		Count:  len(rows),
		Limit:  pageLimit(int(limit)),
		Offset: int(offset),
		Type:   typ,
		Sort:   sort,
		Watched: func() string {
			if watched == libapi.LibraryWatchedAll {
				return ""
			}
			return watched
		}(),
	}
	if filtered {
		res.Collection = colID.String()
	}
	// Paged in memory: the underlying queries are the library UI's, which read
	// the whole list to render counts, and a library big enough for that to
	// matter does not exist yet. Worth revisiting the day it does.
	start := min(res.Offset, len(rows))
	page := rows[start : start+min(res.Limit, len(rows)-start)]
	if res.Items, err = libraryItems(ctx, db, u.ID, page...); err != nil {
		s.abort(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// getLibraryItem godoc
//
//	@Summary		Get one library entry
//	@Description	Answers `404` when the resource is not in your library, which is how a client checks membership
//	@Description	before offering to add or remove it.
//	@Tags			library
//	@Produce		json
//	@Security		BearerAuth
//	@Param			resource_id	path		string	true	"Infohash"	example(13579bdf02468ace13579bdf02468ace13579bdf)
//	@Success		200			{object}	libapi.LibraryItem
//	@Failure		401			{object}	libapi.ErrorResponse
//	@Failure		402			{object}	libapi.ErrorResponse
//	@Failure		404			{object}	libapi.ErrorResponse
//	@Failure		429			{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/library/{resource_id} [get]
func (s *Handler) getLibraryItem(c *gin.Context) {
	l, err := s.libraryItem(c)
	if err != nil {
		s.abort(c, err)
		return
	}
	s.writeLibraryItem(c, http.StatusOK, l)
}

// addLibrary godoc
//
//	@Summary		Add a torrent to your library
//	@Description	Takes a resource id that is already in the store — `POST /resource` puts it there and returns one.
//	@Description
//	@Description	Idempotent: adding a resource already in the library answers `200` with the existing entry, and only
//	@Description	a real insert answers `201`. Adding also queues
//	@Description	enrichment (title, year, poster, movie/series classification), which runs in the background — the
//	@Description	entry is usable immediately but may not answer to `type=movies` for a little while.
//	@Tags			library
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		libapi.LibraryAddRequest	true	"Resource to add"
//	@Success		200		{object}	libapi.LibraryItem			"Already in the library"
//	@Success		201		{object}	libapi.LibraryItem
//	@Failure		400		{object}	libapi.ErrorResponse
//	@Failure		401		{object}	libapi.ErrorResponse
//	@Failure		402		{object}	libapi.ErrorResponse
//	@Failure		403		{object}	libapi.ErrorResponse	"A private torrent you may not use: code `private_torrent` (`reason`: `sign_in`, `no_record` or `token_in_query`), `private_torrent_file` (its .torrent is never served) or `private_unavailable`; or the plan does not allow it (`forbidden`)"
//	@Failure		404		{object}	libapi.ErrorResponse	"The resource is not in the store"
//	@Failure		422		{object}	libapi.ErrorResponse	"A private torrent refused on upload: code `private_needs_account`, `private_no_tracker`, `private_too_many_trackers`, `private_magnet` (a magnet without a tracker: upload its .torrent file or use a magnet that includes the tracker), `private_tracker_refused` (`reason`: `key`, `account`, `unregistered`, `client` or `other`) or `private_unavailable`"
//	@Failure		503		{object}	libapi.ErrorResponse	"A private torrent could not be checked now: code `private_verify_unavailable` (the `Retry-After` header says when to try again) or `store_outdated`"
//	@Failure		429		{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/library [post]
func (s *Handler) addLibrary(c *gin.Context) {
	var req libapi.LibraryAddRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest,
			"body must be a JSON object with \"resource_id\"", err))
		return
	}
	rID := normalizeResourceID(req.ResourceID)
	if rID == "" {
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "resource_id is required", nil))
		return
	}
	db, err := s.db()
	if err != nil {
		s.abort(c, err)
		return
	}
	u := auth.GetUserFromContext(c)

	// Already there: answer 200 with the existing entry rather than 201. The
	// insert below is ON CONFLICT DO NOTHING, so a retry would otherwise report
	// "created" for something it did not create — and clients branch on that.
	existing, derr := models.GetLibraryByResourceID(c.Request.Context(), db, u.ID, rID)
	if derr != nil {
		s.abort(c, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to check the library", derr))
		return
	}
	if existing != nil {
		s.writeLibraryItem(c, http.StatusOK, existing)
		return
	}

	// The torrent is fetched and parsed rather than trusted from the request:
	// the library row carries name, size and file count, and those have to come
	// from the metainfo the store actually holds. Same path the UI's add
	// button takes; rest-api decides first whether this caller may have it.
	it, aerr := s.api.LibraryTorrent(c.Request.Context(), restapi.GetClaimsFromContext(c), rID)
	if aerr != nil {
		s.abort(c, upstreamError(aerr, "failed to fetch the torrent"))
		return
	}
	if it == nil {
		s.abort(c, notFound("no such resource in the store — POST /resource first"))
		return
	}
	if it.Info == nil {
		derr = models.AddLinkToLibrary(c.Request.Context(), db, u.ID, rID, it.Name, it.Size, it.LinkKind, it.LinkHost)
	} else {
		_, derr = models.AddTorrentToLibrary(c.Request.Context(), db, u.ID, rID, it.Info, "", it.TorrentSize)
	}
	if derr != nil {
		s.abort(c, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to add to the library", derr))
		return
	}
	if s.jobs != nil {
		_, _ = s.jobs.Enrich(web.NewContext(c), rID)
	}
	// Re-read rather than return what the insert built: that struct carries no
	// Torrent relation, so size and file count would go out as zeros — which
	// reads as "an empty torrent was added", not as "not loaded".
	created, derr := models.GetLibraryByResourceID(c.Request.Context(), db, u.ID, rID)
	if derr != nil || created == nil {
		s.abort(c, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal,
			"the entry was added but could not be read back", derr))
		return
	}
	s.writeLibraryItem(c, http.StatusCreated, created)
}

// renameLibrary godoc
//
//	@Summary		Rename a library entry
//	@Description	Changes the name the item is shown under everywhere — the library, WebDAV and S3 all read this
//	@Description	row. It does not touch the torrent itself.
//	@Tags			library
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			resource_id	path		string						true	"Infohash"	example(13579bdf02468ace13579bdf02468ace13579bdf)
//	@Param			body		body		libapi.LibraryRenameRequest	true	"New name"
//	@Success		200			{object}	libapi.LibraryItem
//	@Failure		400			{object}	libapi.ErrorResponse
//	@Failure		401			{object}	libapi.ErrorResponse
//	@Failure		402			{object}	libapi.ErrorResponse
//	@Failure		404			{object}	libapi.ErrorResponse
//	@Failure		429			{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/library/{resource_id} [patch]
func (s *Handler) renameLibrary(c *gin.Context) {
	var req libapi.LibraryRenameRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest,
			"body must be a JSON object with \"name\"", err))
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "name must not be empty", nil))
		return
	}
	l, err := s.libraryItem(c)
	if err != nil {
		s.abort(c, err)
		return
	}
	db, err := s.db()
	if err != nil {
		s.abort(c, err)
		return
	}
	l.Name = name
	if derr := models.UpdateLibraryName(c.Request.Context(), db, l); derr != nil {
		s.abort(c, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to rename", derr))
		return
	}
	s.writeLibraryItem(c, http.StatusOK, l)
}

// deleteLibrary godoc
//
//	@Summary		Remove a torrent from your library
//	@Description	Removes the entry from your library. The resource itself stays in the store and keeps working —
//	@Description	this is not a takedown, and a Vault pledge on it is a separate thing (`DELETE /vault/pledges`).
//	@Description
//	@Description	Not idempotent: removing something that is not there answers `404`.
//	@Description
//	@Description	An upload of your own is not removed from the library: it is deleted as a whole, with its files,
//	@Description	on its page on the site, and this answers `409`.
//	@Tags			library
//	@Produce		json
//	@Security		BearerAuth
//	@Param			resource_id	path	string	true	"Infohash"	example(13579bdf02468ace13579bdf02468ace13579bdf)
//	@Success		204			"Removed"
//	@Failure		401			{object}	libapi.ErrorResponse
//	@Failure		402			{object}	libapi.ErrorResponse
//	@Failure		404			{object}	libapi.ErrorResponse
//	@Failure		409			{object}	libapi.ErrorResponse	"The resource is your upload: delete it on its page"
//	@Failure		429			{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/library/{resource_id} [delete]
func (s *Handler) deleteLibrary(c *gin.Context) {
	// Someone else's upload and one not in the library are a 404 as anything
	// else: the check comes after the row's.
	if _, err := s.libraryItem(c); err != nil {
		s.abort(c, err)
		return
	}
	id := normalizeResourceID(c.Param("resource_id"))
	// An upload is deleted as a whole: taking only its library row away would
	// leave its files, its Vault copy and its quota with no link to them.
	if uploads.Owned(id) {
		s.abort(c, libapi.NewError(http.StatusConflict, libapi.CodeConflict,
			"an upload is not removed from the library: delete the upload itself on its page", nil))
		return
	}
	db, err := s.db()
	if err != nil {
		s.abort(c, err)
		return
	}
	u := auth.GetUserFromContext(c)
	if derr := models.RemoveFromLibrary(c.Request.Context(), db, u.ID, id); derr != nil {
		s.abort(c, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to remove from the library", derr))
		return
	}
	c.Status(http.StatusNoContent)
}

// libraryItem resolves the path parameter to a row the caller owns, so every
// handler that acts on one gets the same 404 for "not yours" as for "not
// there" — the difference is not the caller's business.
func (s *Handler) libraryItem(c *gin.Context) (*models.Library, *libapi.Error) {
	db, err := s.db()
	if err != nil {
		return nil, err
	}
	u := auth.GetUserFromContext(c)
	l, derr := models.GetLibraryByResourceID(c.Request.Context(), db, u.ID, normalizeResourceID(c.Param("resource_id")))
	if derr != nil {
		return nil, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to load the library entry", derr)
	}
	if l == nil {
		return nil, notFound("this resource is not in your library")
	}
	return l, nil
}

func (s *Handler) db() (*pg.DB, *libapi.Error) {
	db := s.pg.Get()
	if db == nil {
		return nil, libapi.NewError(http.StatusServiceUnavailable, libapi.CodeUnavailable, "database is not available", nil)
	}
	return db, nil
}

// writeLibraryItem answers with one row in the wire shape.
func (s *Handler) writeLibraryItem(c *gin.Context, status int, l *models.Library) {
	db, err := s.db()
	if err != nil {
		s.abort(c, err)
		return
	}
	items, err := libraryItems(c.Request.Context(), db, auth.GetUserFromContext(c).ID, l)
	if err != nil {
		s.abort(c, err)
		return
	}
	c.JSON(status, items[0])
}

// libraryItems is rows in the wire shape, labelled in one query for all of
// them: a page costs one query more than its rows, not one per row.
func libraryItems(ctx context.Context, db *pg.DB, userID uuid.UUID, rows ...*models.Library) ([]libapi.LibraryItem, *libapi.Error) {
	items := make([]libapi.LibraryItem, 0, len(rows))
	if len(rows) == 0 {
		return items, nil
	}
	ids := make([]string, len(rows))
	for i, l := range rows {
		ids[i] = l.ResourceID
	}
	labels, err := models.GetLibraryLabels(ctx, db, userID, ids)
	if err != nil {
		return nil, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to load the library", err)
	}
	for _, l := range rows {
		items = append(items, libapi.NewLibraryItem(l, labels[l.ResourceID]))
	}
	return items, nil
}

// libraryKinds are the types that list rows, by the site's own sections
// (handlers/library getLibraryList): the same models.LibraryKind, so the same
// predicate. movies and series list rows through their own queries. other
// must never narrow inside /v1 (see models.LibraryOther).
var libraryKinds = map[string]models.LibraryKind{
	libapi.LibraryTypeAll:      models.LibraryAll,
	libapi.LibraryTypeTorrents: models.LibraryTorrents,
	libapi.LibraryTypeUploads:  models.LibraryUploads,
	libapi.LibraryTypeLinks:    models.LibraryLinks,
	libapi.LibraryTypeClips:    models.LibraryClips,
	libapi.LibraryTypeOther:    models.LibraryOther,
}

func loadLibrary(ctx context.Context, db *pg.DB, userID uuid.UUID, typ string, sort string, watched string) ([]*models.Library, error) {
	st := models.SortTypeRecentlyAdded
	switch sort {
	case libapi.LibrarySortName:
		st = models.SortTypeName
	case libapi.LibrarySortYear:
		st = models.SortTypeYear
	case libapi.LibrarySortRating:
		st = models.SortTypeRating
	}
	if watched == libapi.LibraryWatchedAll {
		watched = "" // the models treat empty as "no filter"
	}
	switch typ {
	case libapi.LibraryTypeMovies:
		return models.GetLibraryMovieTorrentList(ctx, db, userID, st, watched)
	case libapi.LibraryTypeSeries:
		return models.GetLibrarySeriesTorrentList(ctx, db, userID, st, watched)
	default:
		return models.GetLibraryTorrentsList(ctx, db, userID, st, libraryKinds[typ])
	}
}

const (
	defaultPageLimit = 100
	maxPageLimit     = 1000
)

func pageLimit(v int) int {
	if v <= 0 {
		return defaultPageLimit
	}
	return min(v, maxPageLimit)
}
