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
