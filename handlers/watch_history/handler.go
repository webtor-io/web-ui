package watch_history

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/user_video_status"
	"github.com/webtor-io/web-ui/services/web"
)

type Handler struct {
	pg          *cs.PG
	videoStatus *user_video_status.Service
	guest       *guestlib.Store
}

type PositionRequest struct {
	ResourceID string  `json:"resource_id"`
	Path       string  `json:"path"`
	Position   float32 `json:"position"`
	Duration   float32 `json:"duration"`
	// CreditsAt: where the credits begin, when the player could tell
	// (models.IsWatched validates it). Optional.
	CreditsAt float32 `json:"credits_at"`
}

type PositionResponse struct {
	Position float32 `json:"position"`
	Duration float32 `json:"duration"`
	Watched  bool    `json:"watched"`
}

func RegisterHandler(r *gin.Engine, pg *cs.PG, videoStatus *user_video_status.Service, guest *guestlib.Store) {
	h := &Handler{pg: pg, videoStatus: videoStatus, guest: guest}
	r.PUT("/watch/position", h.updatePosition)
	r.GET("/watch/position", h.getPosition)
}

func (h *Handler) updatePosition(c *gin.Context) {
	user := auth.GetUserFromContext(c)
	// A visitor without an account keeps positions in their guest library,
	// keyed by the session id, as long as it takes this visitor's writes.
	if !user.HasAuth() && !web.GuestLibraryWrites(c, h.guest) {
		// With the flag on, what closed the gate is the control group or a
		// missing session id. The session id is the browser's id for the
		// split, so it has to live as long as the treatment's, which
		// updateGuestPosition renews. With the flag off nothing is written.
		if h.guest.Writes() {
			session.KeepAlive(c)
		}
		c.Status(http.StatusNoContent)
		return
	}

	var req PositionRequest
	if err := c.BindJSON(&req); err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	if req.ResourceID == "" || req.Path == "" || req.Duration <= 0 {
		c.Status(http.StatusBadRequest)
		return
	}

	if !user.HasAuth() {
		h.updateGuestPosition(c, session.ID(c), req)
		return
	}

	db := h.pg.Get()
	if db == nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}

	wh := &models.WatchHistory{
		UserID:     user.ID,
		ResourceID: req.ResourceID,
		Path:       req.Path,
		Position:   req.Position,
		Duration:   req.Duration,
		CreditsAt:  req.CreditsAt,
	}

	transitioned, err := models.UpsertWatchPosition(c.Request.Context(), db, wh)
	if err != nil {
		_ = c.Error(err)
		c.Status(http.StatusInternalServerError)
		return
	}

	// On the false → true transition (user just crossed 90% for the first
	// time), resolve the file to an IMDB video_id and auto-mark it in
	// user_video_status. Failures here are logged but do NOT fail the request:
	// the resume position is the critical path; the IMDB-level profile update
	// is a best-effort side effect.
	if transitioned && h.videoStatus != nil {
		ctx := c.Request.Context()
		ref, rerr := models.ResolveVideoFromResourcePath(ctx, db, req.ResourceID, req.Path)
		if rerr != nil {
			log.WithError(rerr).
				WithField("resource_id", req.ResourceID).
				WithField("path", req.Path).
				Warn("failed to resolve video_id for auto-watched mark")
		} else if ref != nil {
			var merr error
			switch ref.Kind {
			case models.VideoRefKindMovie:
				merr = h.videoStatus.MarkMovieWatched(ctx, user.ID, ref.VideoID, models.UserVideoSourceAuto90pct)
			case models.VideoRefKindEpisode:
				merr = h.videoStatus.MarkEpisodeWatched(ctx, user.ID, ref.VideoID, ref.Season, ref.Episode, models.UserVideoSourceAuto90pct)
			}
			if merr != nil {
				log.WithError(merr).
					WithField("video_id", ref.VideoID).
					WithField("kind", ref.Kind).
					Warn("failed to auto-mark user video status")
			}
		}
	}

	c.Status(http.StatusNoContent)
}

func (h *Handler) updateGuestPosition(c *gin.Context, sid string, req PositionRequest) {
	// Before the Redis work: see KeepAlive. A guest who only finishes what
	// they saved writes the session nowhere else.
	session.KeepAlive(c)

	err := h.guest.PutPosition(c.Request.Context(), sid, guestlib.Position{
		ResourceID: req.ResourceID,
		Path:       req.Path,
		Position:   req.Position,
		Duration:   req.Duration,
		Watched:    models.IsWatched(req.Position, req.Duration, req.CreditsAt),
	})
	if errors.Is(err, guestlib.ErrInvalid) {
		c.Status(http.StatusBadRequest)
		return
	}
	if err != nil {
		_ = c.Error(err)
		c.Status(http.StatusInternalServerError)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) getPosition(c *gin.Context) {
	user := auth.GetUserFromContext(c)
	// Reading asks neither the flag nor the arm: a position saved before writes
	// closed is still found.
	sid := session.ID(c)
	if !user.HasAuth() && (h.guest == nil || sid == "") {
		c.Status(http.StatusNoContent)
		return
	}

	resourceID := c.Query("resource-id")
	path := c.Query("path")
	if resourceID == "" || path == "" {
		c.Status(http.StatusBadRequest)
		return
	}

	if !user.HasAuth() {
		h.getGuestPosition(c, sid, resourceID, path)
		return
	}

	db := h.pg.Get()
	if db == nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}

	wh, err := models.GetWatchPosition(c.Request.Context(), db, user.ID, resourceID, path)
	if err != nil {
		_ = c.Error(err)
		c.Status(http.StatusInternalServerError)
		return
	}

	c.JSON(http.StatusOK, positionBody(wh))
}

func (h *Handler) getGuestPosition(c *gin.Context, sid, resourceID, path string) {
	p, err := h.guest.GetPosition(c.Request.Context(), sid, resourceID, path)
	if err != nil {
		_ = c.Error(err)
		c.Status(http.StatusInternalServerError)
		return
	}
	var wh *models.WatchHistory
	if p != nil {
		wh = &models.WatchHistory{Position: p.Position, Duration: p.Duration, Watched: p.Watched}
	}
	c.JSON(http.StatusOK, positionBody(wh))
}

// positionBody is GET's answer: the saved position, or {} for none. Nothing
// saved is the ordinary case of a first watch, not a missing resource: its
// 404 was a red line in every new viewer's console (2026-12 audit). The
// player takes an answer without a position as none (useWatchHistory.js).
func positionBody(wh *models.WatchHistory) any {
	if wh == nil {
		return struct{}{}
	}
	return &PositionResponse{
		Position: wh.Position,
		Duration: wh.Duration,
		Watched:  wh.Watched,
	}
}
