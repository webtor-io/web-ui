package api

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/web"
)

// Collections over the API (design library-collections-2026-12-12 §5.4): the
// models the site's forms call (models/collection.go), so a name, the limit
// and the scope to the caller's own collections mean the same on every
// surface. Someone else's collection and one that does not exist are the
// same 404, as with library entries.

// resourceIDRe is a resource id once normalized: an infohash, an upload's or
// a link's id are all 40 lowercase hex.
var resourceIDRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

func collectionNotFound() *libapi.Error {
	return notFound("no such collection")
}

// collectionParam is a collection id from the request. Anything but a UUID
// is a 404 before the database is asked: no collection has such an id, and
// Postgres would answer it with an error, not with nothing.
func collectionParam(raw string) (uuid.UUID, *libapi.Error) {
	id, err := uuid.FromString(raw)
	if err != nil {
		return uuid.Nil, collectionNotFound()
	}
	return id, nil
}

// collection is the caller's collection id with its item count, or a 404.
// ponytail: found in ListCollections (at most models.CollectionLimit rows),
// so the count is the same subquery the list answers with; a count on
// models.GetCollection the day the limit grows.
func collection(ctx context.Context, db *pg.DB, uID, id uuid.UUID) (*models.Collection, *libapi.Error) {
	list, err := models.ListCollections(ctx, db, uID)
	if err != nil {
		return nil, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to load the collections", err)
	}
	for _, c := range list {
		if uuid.Equal(c.ID, id) {
			return c, nil
		}
	}
	return nil, collectionNotFound()
}

// collectionMembers is the resource ids in the caller's collection id, with
// when each was put in it, or a 404.
func collectionMembers(ctx context.Context, db *pg.DB, uID, id uuid.UUID) (map[string]time.Time, *libapi.Error) {
	c, err := models.GetCollection(ctx, db, uID, id)
	if err != nil {
		return nil, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to load the collection", err)
	}
	if c == nil {
		return nil, collectionNotFound()
	}
	rows, err := models.GetCollectionItems(ctx, db, uID, id)
	if err != nil {
		return nil, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to load the collection", err)
	}
	in := make(map[string]time.Time, len(rows))
	for _, l := range rows {
		in[l.ResourceID] = l.AddedAt
	}
	return in, nil
}

// collectionError answers a refusal of the models: a name refused says why
// (400), a name taken is 409, the limit is 409, a collection that is not the
// caller's is 404.
func collectionError(err error, what string) *libapi.Error {
	switch {
	case errors.Is(err, models.ErrCollectionNameEmpty), errors.Is(err, models.ErrCollectionNameLong),
		errors.Is(err, models.ErrCollectionNameChar), errors.Is(err, models.ErrCollectionNameEdge):
		return libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, err.Error(), nil)
	case errors.Is(err, models.ErrCollectionNameTaken):
		return libapi.NewError(http.StatusConflict, libapi.CodeConflict, err.Error(), nil)
	case errors.Is(err, models.ErrCollectionLimit):
		return libapi.NewError(http.StatusConflict, libapi.CodeConflict, "you have 100 collections already, the most there can be: delete one first", nil)
	case errors.Is(err, models.ErrCollectionNotFound):
		return collectionNotFound()
	}
	return libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to "+what, err)
}

// bindCollectionName reads a name to create or rename to, trimmed as the
// site trims it; models.CollectionName judges the rest.
func bindCollectionName(c *gin.Context) (string, *libapi.Error) {
	var req libapi.CollectionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		return "", libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "body must be a JSON object with \"name\"", err)
	}
	return strings.TrimSpace(req.Name), nil
}

// listCollections godoc
//
//	@Summary		List your collections
//	@Description	Every collection of the account (100 at most, so there is no paging), ordered by name regardless of
//	@Description	case. A collection is private: nobody else can see it, and there is no way to share one.
//	@Tags			collections
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	libapi.CollectionListResponse
//	@Failure		401	{object}	libapi.ErrorResponse
//	@Failure		402	{object}	libapi.ErrorResponse
//	@Failure		429	{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/collections [get]
func (s *Handler) listCollections(c *gin.Context) {
	db, err := s.db()
	if err != nil {
		s.abort(c, err)
		return
	}
	list, lerr := models.ListCollections(c.Request.Context(), db, auth.GetUserFromContext(c).ID)
	if lerr != nil {
		s.abort(c, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to load the collections", lerr))
		return
	}
	res := libapi.CollectionListResponse{Items: make([]libapi.Collection, 0, len(list)), Count: len(list)}
	for _, col := range list {
		res.Items = append(res.Items, libapi.NewCollection(col))
	}
	metrics.CollectionOp(metrics.CollectionSurfaceAPI, "list")
	c.JSON(http.StatusOK, res)
}

// createCollection godoc
//
//	@Summary		Create a collection
//	@Description	Idempotent by name: when one of your collections already has the name, in any case, it answers
//	@Description	`200` with that collection and changes nothing; only a new collection answers `201`. An account
//	@Description	has 100 collections at most: a new one past that answers `409`.
//	@Tags			collections
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		libapi.CollectionRequest	true	"Name"
//	@Success		200		{object}	libapi.Collection			"A collection with this name exists already"
//	@Success		201		{object}	libapi.Collection
//	@Failure		400		{object}	libapi.ErrorResponse	"The name is refused; `message` says why"
//	@Failure		401		{object}	libapi.ErrorResponse
//	@Failure		402		{object}	libapi.ErrorResponse
//	@Failure		409		{object}	libapi.ErrorResponse	"You have 100 collections already"
//	@Failure		429		{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/collections [post]
func (s *Handler) createCollection(c *gin.Context) {
	name, err := bindCollectionName(c)
	if err != nil {
		s.abort(c, err)
		return
	}
	db, err := s.db()
	if err != nil {
		s.abort(c, err)
		return
	}
	ctx := c.Request.Context()
	uID := auth.GetUserFromContext(c).ID
	col, created, cerr := models.CreateCollection(ctx, db, uID, name)
	if cerr != nil {
		s.abort(c, collectionError(cerr, "create the collection"))
		return
	}
	if created {
		metrics.CollectionOp(metrics.CollectionSurfaceAPI, "create")
		c.JSON(http.StatusCreated, libapi.NewCollection(col))
		return
	}
	// The existing one, with its count.
	if col, err = collection(ctx, db, uID, col.ID); err != nil {
		s.abort(c, err)
		return
	}
	c.JSON(http.StatusOK, libapi.NewCollection(col))
}

// renameCollection godoc
//
//	@Summary		Rename a collection
//	@Description	The items stay: they belong to the collection's id, not to its name. A change of case only
//	@Description	(`kids` → `Kids`) renames; another collection's name, in any case, answers `409`.
//	@Tags			collections
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string						true	"Collection id"	format(uuid)
//	@Param			body	body		libapi.CollectionRequest	true	"New name"
//	@Success		200		{object}	libapi.Collection
//	@Failure		400		{object}	libapi.ErrorResponse	"The name is refused; `message` says why"
//	@Failure		401		{object}	libapi.ErrorResponse
//	@Failure		402		{object}	libapi.ErrorResponse
//	@Failure		404		{object}	libapi.ErrorResponse
//	@Failure		409		{object}	libapi.ErrorResponse	"Another collection has this name"
//	@Failure		429		{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/collections/{id} [patch]
func (s *Handler) renameCollection(c *gin.Context) {
	id, err := collectionParam(c.Param("id"))
	if err != nil {
		s.abort(c, err)
		return
	}
	name, err := bindCollectionName(c)
	if err != nil {
		s.abort(c, err)
		return
	}
	db, err := s.db()
	if err != nil {
		s.abort(c, err)
		return
	}
	ctx := c.Request.Context()
	uID := auth.GetUserFromContext(c).ID
	if rerr := models.RenameCollection(ctx, db, uID, id, name); rerr != nil {
		s.abort(c, collectionError(rerr, "rename the collection"))
		return
	}
	metrics.CollectionOp(metrics.CollectionSurfaceAPI, "rename")
	col, err := collection(ctx, db, uID, id)
	if err != nil {
		s.abort(c, err)
		return
	}
	c.JSON(http.StatusOK, libapi.NewCollection(col))
}

// deleteCollection godoc
//
//	@Summary		Delete a collection
//	@Description	Deletes the collection and nothing else: its items stay in your library, and in your other
//	@Description	collections.
//	@Tags			collections
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path	string	true	"Collection id"	format(uuid)
//	@Success		204	"Deleted"
//	@Failure		401	{object}	libapi.ErrorResponse
//	@Failure		402	{object}	libapi.ErrorResponse
//	@Failure		404	{object}	libapi.ErrorResponse
//	@Failure		429	{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/collections/{id} [delete]
func (s *Handler) deleteCollection(c *gin.Context) {
	id, err := collectionParam(c.Param("id"))
	if err != nil {
		s.abort(c, err)
		return
	}
	db, err := s.db()
	if err != nil {
		s.abort(c, err)
		return
	}
	if derr := models.DeleteCollection(c.Request.Context(), db, auth.GetUserFromContext(c).ID, id); derr != nil {
		s.abort(c, collectionError(derr, "delete the collection"))
		return
	}
	metrics.CollectionOp(metrics.CollectionSurfaceAPI, "delete")
	c.Status(http.StatusNoContent)
}

// addCollectionItems godoc
//
//	@Summary		Put library items into a collection
//	@Description	Takes 1 to 1000 ids of your library items in one request. Idempotent: an item already in the
//	@Description	collection is left as it is, and `added` counts only the new ones. An id that is not in your
//	@Description	library is not added and comes back in `not_in_library` — add it to the library first
//	@Description	(`POST /library`).
//	@Tags			collections
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string							true	"Collection id"	format(uuid)
//	@Param			body	body		libapi.CollectionItemsRequest	true	"Items to put in"
//	@Success		200		{object}	libapi.CollectionItemsResponse
//	@Failure		400		{object}	libapi.ErrorResponse	"No ids, more than 1000, or one that is not a resource id"
//	@Failure		401		{object}	libapi.ErrorResponse
//	@Failure		402		{object}	libapi.ErrorResponse
//	@Failure		404		{object}	libapi.ErrorResponse
//	@Failure		429		{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/collections/{id}/items [post]
func (s *Handler) addCollectionItems(c *gin.Context) {
	id, err := collectionParam(c.Param("id"))
	if err != nil {
		s.abort(c, err)
		return
	}
	var req libapi.CollectionItemsRequest
	if berr := c.ShouldBindJSON(&req); berr != nil {
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "body must be a JSON object with \"resource_ids\"", berr))
		return
	}
	if n := len(req.ResourceIDs); n == 0 || n > web.MaxBulkIDs {
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "resource_ids must hold 1 to 1000 ids", nil))
		return
	}
	for i, rID := range req.ResourceIDs {
		req.ResourceIDs[i] = normalizeResourceID(rID)
		if !resourceIDRe.MatchString(req.ResourceIDs[i]) {
			s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "resource_ids["+strconv.Itoa(i)+"] is not a resource id", nil))
			return
		}
	}
	// Distinct, in the order sent; no more than sent, so never past the bound.
	rIDs, _ := web.BulkIDs(req.ResourceIDs)
	db, err := s.db()
	if err != nil {
		s.abort(c, err)
		return
	}
	ctx := c.Request.Context()
	uID := auth.GetUserFromContext(c).ID
	if _, err = collection(ctx, db, uID, id); err != nil {
		s.abort(c, err)
		return
	}
	added, aerr := models.AddCollectionItems(ctx, db, uID, id, rIDs)
	if aerr != nil {
		s.abort(c, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to add to the collection", aerr))
		return
	}
	metrics.CollectionOp(metrics.CollectionSurfaceAPI, "add")
	// An id with no labels is not a row of the caller's library.
	labels, lerr := models.GetLibraryLabels(ctx, db, uID, rIDs)
	if lerr != nil {
		s.abort(c, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to load the library", lerr))
		return
	}
	res := libapi.CollectionItemsResponse{Added: added, NotInLibrary: []string{}}
	for _, rID := range rIDs {
		if labels[rID] == nil {
			res.NotInLibrary = append(res.NotInLibrary, rID)
		}
	}
	col, err := collection(ctx, db, uID, id)
	if err != nil {
		s.abort(c, err)
		return
	}
	res.ItemsCount = col.ItemsCount
	c.JSON(http.StatusOK, res)
}

// removeCollectionItem godoc
//
//	@Summary		Take an item out of a collection
//	@Description	Only out of the collection: the item stays in your library and in your other collections. Not
//	@Description	idempotent, as `DELETE /library/{resource_id}`: an item that is not in the collection answers `404`.
//	@Tags			collections
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id			path	string	true	"Collection id"	format(uuid)
//	@Param			resource_id	path	string	true	"Resource id"	example(13579bdf02468ace13579bdf02468ace13579bdf)
//	@Success		204			"Taken out"
//	@Failure		401			{object}	libapi.ErrorResponse
//	@Failure		402			{object}	libapi.ErrorResponse
//	@Failure		404			{object}	libapi.ErrorResponse	"No such collection, or the item is not in it"
//	@Failure		429			{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/collections/{id}/items/{resource_id} [delete]
func (s *Handler) removeCollectionItem(c *gin.Context) {
	id, err := collectionParam(c.Param("id"))
	if err != nil {
		s.abort(c, err)
		return
	}
	db, err := s.db()
	if err != nil {
		s.abort(c, err)
		return
	}
	// Scoped to the caller's own collection by the model: someone else's
	// takes nothing out, as one that does not exist.
	n, rerr := models.RemoveCollectionItems(c.Request.Context(), db, auth.GetUserFromContext(c).ID, id, []string{normalizeResourceID(c.Param("resource_id"))})
	if rerr != nil {
		s.abort(c, libapi.NewError(http.StatusInternalServerError, libapi.CodeInternal, "failed to remove from the collection", rerr))
		return
	}
	if n == 0 {
		s.abort(c, notFound("no such item in this collection"))
		return
	}
	metrics.CollectionOp(metrics.CollectionSurfaceAPI, "remove")
	c.Status(http.StatusNoContent)
}
