package library

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/web"
)

// The site's forms of collections (design library-collections-2026-12-12
// §5.1): create, rename and delete on /lib/collections, add by name from a
// resource's page and from select mode on the other tabs (#bulk-collect),
// remove from a resource's page and from select mode in a collection. Free
// for every signed-in user. Nothing here takes a row out of the library.
//
// Each answers as /lib/add and /lib/remove do, by a redirect to the page the
// form was on (web.RedirectWithSuccess*, X-Return-Url). The forms also work
// without JS: they carry _csrf, and returnTo stands in for the header the
// browser then does not send. A collection that is not the user's -- someone
// else's or none -- is 404, the same for both (notFound).

// collectionErrKeys are the reasons the page gives for a refused name or a
// full list, by the model's errors.
var collectionErrKeys = []struct {
	err error
	key string
}{
	{models.ErrCollectionNameEmpty, "library.collections.err.empty"},
	{models.ErrCollectionNameLong, "library.collections.err.long"},
	{models.ErrCollectionNameChar, "library.collections.err.char"},
	{models.ErrCollectionNameEdge, "library.collections.err.edge"},
	{models.ErrCollectionLimit, "library.collections.err.limit"},
	{models.ErrCollectionNameTaken, "library.collections.err.taken"},
}

// redirectWithCollectionErr sends the form back with the reason of err:
// one of collectionErrKeys, or whatever web.ClassifyError makes of it.
func redirectWithCollectionErr(c *gin.Context, err error) {
	for _, e := range collectionErrKeys {
		if errors.Is(err, e.err) {
			err = web.NewUserError(e.key, err)
			break
		}
	}
	web.RedirectWithError(c, err)
}

// notFound answers an unknown collection and someone else's alike: 404 and
// the error page (web.ErrorHandler renders it, as nothing is written here).
func notFound(c *gin.Context) {
	c.Status(http.StatusNotFound)
	_ = c.Error(web.NewUserError("error.not_found", models.ErrCollectionNotFound))
	c.Abort()
}

// returnTo makes path, in the page's language, where the redirect goes when
// the form came without lib/async.js's X-Return-Url: a browser without JS
// posts a plain form and sends no such header.
func returnTo(c *gin.Context, path string) {
	if c.GetHeader("X-Return-Url") == "" {
		c.Request.Header.Set("X-Return-Url", i18n.LangPath(i18n.GetLang(c), path))
	}
}

// collectionUser is the signed-in user and the database, or nil after
// answering: 403 as /lib/add and /lib/remove do, or an error.
func (s *Handler) collectionUser(c *gin.Context) (*auth.User, *pg.DB) {
	u := auth.GetUserFromContext(c)
	if !u.HasAuth() {
		c.AbortWithStatus(http.StatusForbidden)
		return nil, nil
	}
	db := s.pg.Get()
	if db == nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.New("no db"))
		return nil, nil
	}
	return u, db
}

// formCollectionID is the form's collection, c; uuid.Nil for none or one
// that is not an id.
func formCollectionID(c *gin.Context) uuid.UUID {
	id, _ := uuid.FromString(c.PostForm("c"))
	return id
}

// formName is the form's name, trimmed: the site trims, WebDAV and S3 do
// not (models.CollectionName).
func formName(c *gin.Context) string {
	return strings.TrimSpace(c.PostForm("name"))
}

func (s *Handler) collectionNew(c *gin.Context) {
	u, db := s.collectionUser(c)
	if u == nil {
		return
	}
	returnTo(c, "/lib/collections")
	_, created, err := models.CreateCollection(c.Request.Context(), db, u.ID, formName(c))
	if err != nil {
		redirectWithCollectionErr(c, err)
		return
	}
	if created {
		metrics.CollectionOp(metrics.CollectionSurfaceSite, "create")
	}
	web.RedirectWithSuccess(c)
}

func (s *Handler) collectionRename(c *gin.Context) {
	u, db := s.collectionUser(c)
	if u == nil {
		return
	}
	returnTo(c, "/lib/collections")
	err := models.RenameCollection(c.Request.Context(), db, u.ID, formCollectionID(c), formName(c))
	if errors.Is(err, models.ErrCollectionNotFound) {
		notFound(c)
		return
	}
	if err != nil {
		redirectWithCollectionErr(c, err)
		return
	}
	metrics.CollectionOp(metrics.CollectionSurfaceSite, "rename")
	web.RedirectWithSuccess(c)
}

func (s *Handler) collectionDelete(c *gin.Context) {
	u, db := s.collectionUser(c)
	if u == nil {
		return
	}
	returnTo(c, "/lib/collections")
	err := models.DeleteCollection(c.Request.Context(), db, u.ID, formCollectionID(c))
	if errors.Is(err, models.ErrCollectionNotFound) {
		notFound(c)
		return
	}
	if err != nil {
		redirectWithCollectionErr(c, err)
		return
	}
	metrics.CollectionOp(metrics.CollectionSurfaceSite, "delete")
	web.RedirectWithSuccess(c)
}

// collectionAdd puts the form's rows into the user's collection by name,
// creating it when no collection has the name yet.
func (s *Handler) collectionAdd(c *gin.Context) {
	u, db := s.collectionUser(c)
	if u == nil {
		return
	}
	rIDs, err := web.FormBulkIDs(c)
	if err != nil {
		web.RedirectWithError(c, err)
		return
	}
	// Without JS only the resource page's form, of one row, posts here.
	if len(rIDs) == 1 {
		returnTo(c, "/"+rIDs[0])
	}
	ctx := c.Request.Context()
	col, created, err := models.CreateCollection(ctx, db, u.ID, formName(c))
	if err != nil {
		redirectWithCollectionErr(c, err)
		return
	}
	if created {
		metrics.CollectionOp(metrics.CollectionSurfaceSite, "create")
	}
	if _, err := models.AddCollectionItems(ctx, db, u.ID, col.ID, rIDs); err != nil {
		web.RedirectWithError(c, err)
		return
	}
	metrics.CollectionOp(metrics.CollectionSurfaceSite, "add")
	web.RedirectWithSuccessAndMessage(c, "toast.addedToCollection")
}

// collectionRemove takes the form's rows out of the user's collection c,
// never out of the library: the resource page's chip and select mode in a
// collection.
func (s *Handler) collectionRemove(c *gin.Context) {
	u, db := s.collectionUser(c)
	if u == nil {
		return
	}
	ctx := c.Request.Context()
	// RemoveCollectionItems of someone else's collection removes nothing
	// and says so as for a row not in it: the owner is checked first.
	col, err := models.GetCollection(ctx, db, u.ID, formCollectionID(c))
	if err != nil {
		web.RedirectWithError(c, err)
		return
	}
	if col == nil {
		notFound(c)
		return
	}
	rIDs, err := web.FormBulkIDs(c)
	if err != nil {
		web.RedirectWithError(c, err)
		return
	}
	if len(rIDs) == 1 {
		returnTo(c, "/"+rIDs[0])
	}
	if _, err := models.RemoveCollectionItems(ctx, db, u.ID, col.ID, rIDs); err != nil {
		web.RedirectWithError(c, err)
		return
	}
	metrics.CollectionOp(metrics.CollectionSurfaceSite, "remove")
	web.RedirectWithSuccess(c)
}
