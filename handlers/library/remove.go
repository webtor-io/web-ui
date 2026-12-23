package library

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/web"
)

// remove takes one resource_id (the resource page's button) or several (the
// library page's "remove selected", partials/bulk_select.html).
//
// A visitor without an account removes from the guest library. That asks
// neither GUEST_LIBRARY nor anything else about the ids: a removal only takes
// access away, and what was saved must stay removable with writes off.
func (s *Handler) remove(c *gin.Context) {
	u := auth.GetUserFromContext(c)
	if !u.HasAuth() && (s.links.Guest == nil || session.ID(c) == "") {
		c.Status(http.StatusForbidden)
		return
	}
	rIDs, err := web.FormBulkIDs(c)
	kept := 0
	switch {
	case err != nil:
	case u.HasAuth():
		kept, err = s.removeFromLibrary(c.Request.Context(), u, rIDs)
	default:
		// Nothing was saved in this browser: the page is an account's from before
		// it signed out, or the library has run out. No success, by which /lib
		// would show itself empty instead of the sign-in (guest).
		var n int
		if n, err = s.links.Guest.Count(c.Request.Context(), session.ID(c)); err == nil && n == 0 {
			c.Redirect(http.StatusFound, c.GetHeader("X-Return-Url"))
			return
		}
		if err == nil {
			err = s.removeFromGuestLibrary(c, rIDs)
		}
	}
	// A redirect, not an abort: the forms post async into an element (main,
	// #library-button), and an aborted request answers an empty body that
	// lib/async.js swaps in -- a blank page. The library page shows ?err=.
	if err != nil {
		web.RedirectWithError(c, errors.Wrap(err, "failed to remove from library"))
		return
	}
	// Nothing failed when an upload stayed: the rest is removed, and the
	// toast adds where the own files are.
	msg := "toast.removedFromLibrary"
	if kept > 0 {
		msg = "library.uploadKept"
	}
	web.RedirectWithSuccessAndMessage(c, msg)
}

func (s *Handler) removeFromGuestLibrary(c *gin.Context, rIDs []string) error {
	for _, id := range rIDs {
		if err := s.links.Guest.Remove(c.Request.Context(), session.ID(c), id); err != nil {
			return err
		}
	}
	return nil
}

// removeFromLibrary removes the rows of rIDs but an upload's, and says how many
// uploads it kept. An upload is deleted as a whole, by "Delete all": taking
// only its library row away would leave its files, its Vault copy and its
// quota with no link to them.
func (s *Handler) removeFromLibrary(ctx context.Context, u *auth.User, rIDs []string) (kept int, err error) {
	db := s.pg.Get()
	if db == nil {
		return 0, errors.New("no db")
	}
	ids := rIDs[:0]
	for _, id := range rIDs {
		if uploads.Owned(id) {
			kept++
			continue
		}
		ids = append(ids, id)
	}
	return kept, models.RemoveFromLibrary(ctx, db, u.ID, ids...)
}
