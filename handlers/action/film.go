package action

import (
	"context"
	"net/http"
	"regexp"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/reward"
)

// filmIDRe is a torrent's or a file's id as the pages carry it. A try written on
// anything else is spent on what no start asks about.
var filmIDRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

type filmHandler struct {
	pg      *cs.PG
	rewards *reward.Service
}

// RegisterFilm is the button of the popup at the end of the free window: it
// spends the account's try on the file being played (docs/rewards.md, "The film
// reward"). No answer has a body: the page starts the stream again, and that
// start reads what is true.
func RegisterFilm(r *gin.Engine, pg *cs.PG, rewards *reward.Service) {
	h := &filmHandler{pg: pg, rewards: rewards}
	r.POST("/stream-video/film", auth.HasAuth, h.post)
}

func (h *filmHandler) post(c *gin.Context) {
	db := h.pg.Get()
	if db == nil {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	ref := reward.Ref{ResourceID: c.PostForm("resource-id"), ContentID: c.PostForm("item-id")}
	if !filmIDRe.MatchString(ref.ResourceID) || !filmIDRe.MatchString(ref.ContentID) {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	u, d := auth.GetUserFromContext(c), claims.GetFromContext(c)
	// The plan's own speed is what the next start gives.
	if claims.Paid(d) {
		c.Status(http.StatusNoContent)
		return
	}
	started, err := h.start(c.Request.Context(), db, u, d, ref)
	if errors.Is(err, reward.ErrUnavailable) {
		c.AbortWithStatus(http.StatusConflict)
		return
	}
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to start the try of a film"))
		return
	}
	if started {
		log.WithFields(log.Fields{"kind": reward.KindFilm, "surface": "grace", "user_id": u.ID}).Info("reward started")
	}
	c.Status(http.StatusNoContent)
}

// start spends the try. A second press, in turn or at once with the first, is no
// error: started is false when the try was already running on this file. ctx is
// the request's (reward.Service.Start).
func (h *filmHandler) start(ctx context.Context, db *pg.DB, u *auth.User, d *claims.Data, ref reward.Ref) (started bool, err error) {
	err = db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		_, err := h.rewards.Start(ctx, tx, u, d, reward.KindFilm, ref)
		return err
	})
	if !errors.Is(err, reward.ErrUnavailable) {
		return err == nil, err
	}
	st, serr := h.rewards.Status(ctx, u, d, reward.KindFilm, ref)
	if serr != nil {
		return false, serr
	}
	if st.State != reward.StateActive {
		return false, err
	}
	return false, nil
}
