package library

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/onboarding"
	"github.com/webtor-io/web-ui/services/web"
)

// add saves a torrent: into the library of the signed-in user, or else into the
// guest library.
func (s *Handler) add(c *gin.Context) {
	u := auth.GetUserFromContext(c)
	rID := c.PostForm("resource_id")
	if !u.HasAuth() && !s.mayGuestAdd(c, rID) {
		return
	}
	step := web.StepPending(c, onboarding.StepLibrary)
	err := s.addTorrentToLibrary(c, u.ID, rID)
	// After the resource row: an item without one is dropped at sign-in.
	if err == nil && !u.HasAuth() {
		_, err = s.links.Guest.Add(c.Request.Context(), session.ID(c), rID)
	}
	// A guest's failure is a redirect, not an abort, for the reason in remove:
	// an empty answer would be swapped in where the button was.
	var pe *api.PrivateError
	if errors.As(err, &pe) || (err != nil && !u.HasAuth()) {
		web.RedirectWithError(c, err)
		return
	}
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to add torrent to library"))
		return
	}
	if s.jobs != nil {
		_, _ = s.jobs.Enrich(web.NewContext(c), rID)
	}
	web.RedirectWithStepDone(c, "toast.addedToLibrary", step)
}

// mayGuestAdd says whether a visitor without an account may save rID, and
// answers the request when not. A guest saves only what they may already open:
// what is saved opens for them under RESOURCE_LINKS_REQUIRE_SIGN_IN, so a save
// of anything else would be a way around it. The next-steps control group saves
// nothing.
func (s *Handler) mayGuestAdd(c *gin.Context, rID string) bool {
	if !web.GuestLibraryWrites(c, s.links.Guest) {
		c.Status(http.StatusForbidden)
		return false
	}
	if !guestlib.ValidID(rID) {
		c.Status(http.StatusBadRequest)
		return false
	}
	// Ahead of the slow calls below, see KeepAlive.
	session.KeepAlive(c)
	if !s.links.MayOpen(c, rID) {
		session.LogRefusal(session.ReasonResourceLinks, "library", http.StatusForbidden)
		c.Status(http.StatusForbidden)
		return false
	}
	return true
}

// addTorrentToLibrary stores the resource's row and, for a user, their library
// row. uuid.Nil is a guest, whose library is not in the database.
func (s *Handler) addTorrentToLibrary(c *gin.Context, userID uuid.UUID, rID string) error {
	clms := api.GetClaimsFromContext(c)
	ctx := c.Request.Context()
	it, err := s.api.LibraryTorrent(ctx, clms, rID)
	if err != nil {
		return err
	}
	if it == nil {
		return errors.New("torrent not found")
	}
	db := s.pg.Get()
	if db == nil {
		return errors.New("no db")
	}
	switch {
	case userID == uuid.Nil && it.Info == nil:
		return models.AddLinkResource(ctx, db, rID, it.Name, it.Size, it.LinkKind, it.LinkHost)
	case userID == uuid.Nil:
		_, err = models.AddTorrentResource(ctx, db, rID, it.Info, it.TorrentSize)
	case it.Info == nil:
		return models.AddLinkToLibrary(ctx, db, userID, rID, it.Name, it.Size, it.LinkKind, it.LinkHost)
	default:
		_, err = models.AddTorrentToLibrary(ctx, db, userID, rID, it.Info, "", it.TorrentSize)
	}
	return err
}
