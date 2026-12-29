package library

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/onboarding"
	"github.com/webtor-io/web-ui/services/web"
)

func (s *Handler) add(c *gin.Context) {
	u := auth.GetUserFromContext(c)
	if !u.HasAuth() {
		c.Status(http.StatusForbidden)
		return
	}
	step := web.StepPending(c, onboarding.StepLibrary)
	rID := c.PostForm("resource_id")
	err := s.addTorrentToLibrary(c, u, rID)
	var pe *api.PrivateError
	if errors.As(err, &pe) {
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

func (s *Handler) addTorrentToLibrary(c *gin.Context, u *auth.User, rID string) error {
	ctx := c.Request.Context()
	claims := api.GetClaimsFromContext(c)
	it, err := s.api.LibraryTorrent(ctx, claims, rID)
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
	if it.Info == nil {
		return models.AddLinkToLibrary(ctx, db, u.ID, rID, it.Name, it.Size, it.LinkKind, it.LinkHost)
	}
	_, err = models.AddTorrentToLibrary(ctx, db, u.ID, rID, it.Info, "", it.TorrentSize)
	return err
}
