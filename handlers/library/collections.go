package library

import (
	"net/http"
	"net/url"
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
// §5.1): create, rename and delete on /lib/collections, add (by id or by a
// name) from a resource's page and from select mode on the other tabs
// (#bulk-collect), remove from a resource's page and from select mode in a
// collection. Free for every signed-in user. Nothing here takes a row out of
// the library.
//
// Each answers as /lib/add and /lib/remove do, by a redirect to the page the
// form was on (web.RedirectWithSuccess*, X-Return-Url). The forms also work
// without JS: they carry _csrf, and returnTo stands in for the header the
// browser then does not send. A collection that is not the user's -- someone
// else's or none -- is the same for both: 404 on rename and delete
// (notFound), nothing to put in or take out on add and remove.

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

// keepRefusedName brings a refused name back to the form's page in ?name=
// (CollectForm.Name, IndexData.RefusedName), so that fixing one character is
// not typing it all again. Only what a name can be in bytes: a longer paste
// is not worth a redirect header too long for the proxy in front.
func keepRefusedName(c *gin.Context, name string) {
	u, err := url.Parse(c.GetHeader("X-Return-Url"))
	if err != nil || name == "" || len(name) > 4*64 { // 64 runes of 4 bytes at most
		return
	}
	q := u.Query()
	q.Set("name", name)
	u.RawQuery = q.Encode()
	c.Request.Header.Set("X-Return-Url", u.String())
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
	name := formName(c)
	_, created, err := models.CreateCollection(c.Request.Context(), db, u.ID, name)
	if err != nil {
		keepRefusedName(c, name)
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

// collectionAdd puts the form's rows into the user's collection c (a row of
// the resource page's menu, a collection picked in select mode), or by name,
// creating it when no collection has the name yet. A c that is not the
// user's (deleted in another tab, someone else's, none) is answered as
// remove answers it: nothing changes, and the redirect re-renders the menu
// without it.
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
	// None of the rows is in the library any more (gone in another tab, by
	// WebDAV, by a purge since the page was drawn): nothing would go in, so
	// say so, and leave no new empty collection behind. Not "nothing was
	// added": rows already in the collection are a success.
	n, err := models.CountLibraryRows(ctx, db, u.ID, rIDs)
	if err != nil {
		web.RedirectWithError(c, err)
		return
	}
	if n == 0 {
		web.RedirectWithError(c, web.NewUserError("error.not_found", errors.New("no row of the library to add")))
		return
	}
	var col *models.Collection
	if _, byID := c.GetPostForm("c"); byID {
		if col, err = models.GetCollection(ctx, db, u.ID, formCollectionID(c)); err != nil {
			web.RedirectWithError(c, err)
			return
		}
		if col == nil {
			web.RedirectWithSuccess(c)
			return
		}
	} else {
		name := formName(c)
		var created bool
		if col, created, err = models.CreateCollection(ctx, db, u.ID, name); err != nil {
			keepRefusedName(c, name)
			redirectWithCollectionErr(c, err)
			return
		}
		if created {
			metrics.CollectionOp(metrics.CollectionSurfaceSite, "create")
		}
	}
	if _, err := models.AddCollectionItems(ctx, db, u.ID, col.ID, rIDs); err != nil {
		web.RedirectWithError(c, err)
		return
	}
	metrics.CollectionOp(metrics.CollectionSurfaceSite, "add")
	web.RedirectWithSuccessAndMessage(c, "toast.addedToCollection")
}

// collectionRemove takes the form's rows out of the user's collection c,
// never out of the library: the resource page's menu and select mode in a
// collection. A c that is not the user's (deleted in another tab, someone
// else's, none) has nothing of theirs in it: the redirect re-renders the
// menu without it, where a 404 would leave #library-button empty (an async
// swap of the error page's blank fragment).
func (s *Handler) collectionRemove(c *gin.Context) {
	u, db := s.collectionUser(c)
	if u == nil {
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
	// Scoped to the user's own collection by the model.
	n, err := models.RemoveCollectionItems(c.Request.Context(), db, u.ID, formCollectionID(c), rIDs)
	if err != nil {
		web.RedirectWithError(c, err)
		return
	}
	metrics.CollectionOp(metrics.CollectionSurfaceSite, "remove")
	// A toast only for a change that happened: nothing of the user's taken
	// out (someone else's collection, one deleted in another tab, rows
	// already out) says nothing, as add does for a collection not theirs.
	if n == 0 {
		web.RedirectWithSuccess(c)
		return
	}
	web.RedirectWithSuccessAndMessage(c, "toast.removedFromCollection")
}
