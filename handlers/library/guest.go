package library

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/handlers/library/shared"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/web"
)

// GuestData is what the library page of a visitor without an account has on top
// of an account's: whether the banner shows and whether it is one line.
type GuestData struct {
	Banner, Compact bool
	// items are what the page's queries read in place of the library table.
	items []*models.Library
}

// rows is items; none for an account, whose GuestData is nil.
func (d *GuestData) rows() []*models.Library {
	if d == nil {
		return nil
	}
	return d.items
}

// guest prepares /lib/ and /lib/:type for a visitor without an account wherever
// the guest store exists: what they saved shows with GUEST_LIBRARY off and in
// the next-steps control group too. nil: it has answered. That is the sign-in,
// and back to the same view, for the account's own tabs and when nothing is
// saved, as without the store: the visitor may be an account's owner who is
// signed out. Only a removal that has just emptied the library (?status=)
// shows it empty.
func (s *Handler) guest(c *gin.Context, args *shared.IndexArgs) *GuestData {
	sid := session.ID(c)
	if s.links.Guest == nil || sid == "" {
		web.RedirectToSignIn(c, "library")
		return nil
	}
	// One browser's own list: no cache keeps it, no index lists it, whatever
	// the answer below is.
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Robots-Tag", "noindex")
	if args.Section == shared.SectionTypeUploads || args.Section == shared.SectionTypeCollections {
		web.RedirectToSignIn(c, "library")
		return nil
	}
	args.Guest = true
	args.Watched = shared.WatchedFilterAll // what is watched is the account's

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	saved, err := s.links.Guest.List(ctx, sid)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to show the guest library"))
		return nil
	}
	d := &GuestData{}
	if db := s.pg.Get(); db != nil && len(saved) > 0 {
		items := make([]*models.Library, len(saved))
		for i, it := range saved {
			items[i] = &models.Library{ResourceID: it.ResourceID, CreatedAt: it.AddedAt}
		}
		if d.items, err = models.GetLibraryRows(ctx, db, uuid.Nil, models.SortTypeRecentlyAdded, models.LibraryAll, items...); err != nil {
			_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to show the guest library"))
			return nil
		}
		s.dropPurged(ctx, sid, saved, d.items)
	}
	if len(d.items) == 0 {
		if c.Query("status") == "success" && s.pg.Get() != nil {
			return d
		}
		web.RedirectToSignIn(c, "library")
		return nil
	}
	// After the reads, not before them as KeepAlive asks: only they tell a guest
	// with a library from everyone else, for whom no session is written.
	session.KeepAlive(c)
	// A hidden banner does not use up its two full shows.
	d.Banner = web.GuestLibraryWrites(c, s.links.Guest)
	// Tabs, sorting and genres are one visit to the library, one show.
	landed := c.Param("type") == "" && c.Request.URL.RawQuery == ""
	d.Compact = d.Banner && bannerCompact(c, landed)
	return d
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

// bannerCompact says whether the banner is one line by now; with count, a show in
// full is counted. A failed save is logged: the banner shows in full once more.
func bannerCompact(c *gin.Context, count bool) bool {
	s := sessions.Default(c)
	n, _ := s.Get(guestShownKey).(int)
	if n >= 2 {
		return true
	}
	if !count {
		return false
	}
	s.Set(guestShownKey, n+1)
	if err := s.Save(); err != nil {
		log.WithError(err).Warn("failed to count a show of the guest library banner")
	}
	return false
}
