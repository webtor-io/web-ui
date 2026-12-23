package library

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/handlers/library/shared"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/web"
)

// GuestData is /lib of a visitor without an account: the rows of the guest
// library in the library's row list (IndexData, Section all), whether the banner
// shows and whether it is one line. Without the banner the saved rows still show.
type GuestData struct {
	*IndexData
	Banner, Compact bool
}

// guestIndex answers /lib/ and /lib/:type of a visitor without an account
// wherever the guest store exists: what they saved shows with GUEST_LIBRARY off
// and in the next-steps control group too. Nothing to show is the sign-in, as
// without the store: the visitor may be an account's owner who is signed out.
func (s *Handler) guestIndex(c *gin.Context, sid string) {
	// One browser's own list: no cache keeps it, no index lists it, whatever
	// the answer below is.
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Robots-Tag", "noindex")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	saved, err := s.links.Guest.List(ctx, sid)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to show the guest library"))
		return
	}
	var rows []*models.Library
	if db := s.pg.Get(); db != nil {
		items := make([]*models.Library, len(saved))
		for i, it := range saved {
			items[i] = &models.Library{ResourceID: it.ResourceID, CreatedAt: it.AddedAt}
		}
		if rows, err = models.GetGuestLibraryRows(ctx, db, items); err != nil {
			_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to show the guest library"))
			return
		}
		s.dropPurged(ctx, sid, saved, rows)
	}
	if len(rows) == 0 {
		web.RedirectToSignIn(c, "library")
		return
	}
	data := &GuestData{
		IndexData: &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeAll}, Items: make([]any, len(rows))},
		Banner:    web.GuestLibraryWrites(c, s.links.Guest),
	}
	for i, r := range rows {
		data.Items[i] = r
	}
	// After the reads, not before them as KeepAlive asks: only they tell a guest
	// with a library from everyone else, for whom no session is written.
	session.KeepAlive(c)
	// A hidden banner does not use up its two full shows.
	data.Compact = data.Banner && bannerCompact(c)
	s.tb.Build("library/guest").HTML(http.StatusOK, web.NewContext(c).WithData(data))
}

// dropPurged removes the saved ids that have no torrent_resource row among
// rows: a save writes the row before the id, so a missing one means the torrent
// was purged. Left in the key, it would be counted by the nav and the sign-in
// line but never listed. A failed removal is left for the next visit.
func (s *Handler) dropPurged(ctx context.Context, sid string, saved []guestlib.Item, rows []*models.Library) {
	listed := make(map[string]bool, len(rows))
	for _, r := range rows {
		listed[r.ResourceID] = true
	}
	for _, it := range saved {
		if listed[it.ResourceID] {
			continue
		}
		if err := s.links.Guest.Remove(ctx, sid, it.ResourceID); err != nil {
			log.WithError(err).Warn("failed to drop a purged torrent from the guest library")
		}
	}
}

// guestShownKey counts the banner's full shows in the session; from the third
// on it is one line.
const guestShownKey = "guest-library-shown"

// bannerCompact says whether the banner is one line by now, and counts this show
// when it is not. A failed save is logged: the banner shows in full once more.
func bannerCompact(c *gin.Context) bool {
	s := sessions.Default(c)
	n, _ := s.Get(guestShownKey).(int)
	if n >= 2 {
		return true
	}
	s.Set(guestShownKey, n+1)
	if err := s.Save(); err != nil {
		log.WithError(err).Warn("failed to count a show of the guest library banner")
	}
	return false
}
