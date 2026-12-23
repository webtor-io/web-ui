package session

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/guestlib"
)

// resourcesKey holds the infohashes this browser session added itself (the
// form's POST /, the /magnet:?… route where MayFollowMagnet lets it through,
// and the resource page given the ?own= token a link's load signed for this
// session, AddOwnFromToken), the last 50.
const resourcesKey = "resources"

// AddResource records that this session added the torrent id.
func AddResource(c *gin.Context, id string) {
	s := sessions.Default(c)
	ids, _ := s.Get(resourcesKey).([]string)
	if slices.Contains(ids, id) {
		return
	}
	// Bounded so the list cannot crowd out the rest of the session.
	ids = append(ids, id)
	if len(ids) > 50 {
		ids = ids[len(ids)-50:]
	}
	s.Set(resourcesKey, ids)
	if err := s.Save(); err != nil {
		log.WithError(err).Warn("failed to save the session's own adds")
	}
}

// AddedResource says this session added the torrent id itself.
func AddedResource(c *gin.Context, id string) bool {
	ids, _ := sessions.Default(c).Get(resourcesKey).([]string)
	return slices.Contains(ids, id)
}

// ResourceLinks is RESOURCE_LINKS_REQUIRE_SIGN_IN and
// MAGNET_LINKS_REQUIRE_SIGN_IN. The zero value is both flags off: every
// resource opens and every magnet link loads for everyone.
type ResourceLinks struct {
	RequireSignIn bool
	// MagnetRequireSignIn is MAGNET_LINKS_REQUIRE_SIGN_IN: who may follow a
	// magnet link (MayFollowMagnet). Independent of RequireSignIn.
	MagnetRequireSignIn bool
	// DemoHash is DEMO_MAGNET's infohash, open to anyone: the home page's
	// demo is for visitors without an account. "" exempts nothing.
	DemoHash string
	// Guest is the guest library; nil without the Redis session store. What a
	// guest saved opens even with writes to the library turned off: never ask
	// Writes here.
	Guest *guestlib.Store
}

// The reason a refusal is logged with (LogRefusal): the flag behind it.
const (
	ReasonResourceLinks = "resource_links_require_sign_in"
	ReasonMagnetLinks   = "magnet_links_require_sign_in"
)

// NewResourceLinks reads the flags and, with either on, DEMO_MAGNET. Called
// once at start: it logs a DEMO_MAGNET without an infohash.
func NewResourceLinks(c *cli.Context) ResourceLinks {
	l := ResourceLinks{
		RequireSignIn:       c.Bool(common.ResourceLinksRequireSignIn),
		MagnetRequireSignIn: c.Bool(common.MagnetLinksRequireSignIn),
	}
	if !l.RequireSignIn && !l.MagnetRequireSignIn {
		return l
	}
	if m := c.String(common.DemoMagnetFlag); m != "" {
		h, _, err := common.ResolveQueryHash(m)
		if err != nil {
			log.WithError(err).Warn("DEMO_MAGNET has no infohash: the demo torrent is not exempt from RESOURCE_LINKS_REQUIRE_SIGN_IN or MAGNET_LINKS_REQUIRE_SIGN_IN")
		}
		l.DemoHash = h
	}
	return l
}

// LogRefusal records one refusal by MayOpen or MayFollowMagnet, the way other
// refusals are counted ("user error shown"): why (reason: the flag), where
// (surface: page, action, magnet, ext, library) and what was answered (status).
// Nothing of the resource or the magnet.
func LogRefusal(reason, surface string, status int) {
	log.WithField("err_key", "error.unauthorized").
		WithField("reason", reason).
		WithField("surface", surface).
		WithField("status", status).
		Info("user error shown")
}

// MayOpen answers whether this visitor may open the resource id and act on
// it: with RESOURCE_LINKS_REQUIRE_SIGN_IN on, anyone signed in, anyone for
// the demo torrent, and an anonymous visitor who added it in this session or
// has it in their guest library.
func (l ResourceLinks) MayOpen(c *gin.Context, id string) bool {
	return !l.RequireSignIn || l.exempt(c, id)
}

// MayFollowMagnet answers whether this visitor may load the torrent hash
// from a magnet someone else put in a URL (/magnet:?…, /ext/magnet): with
// MAGNET_LINKS_REQUIRE_SIGN_IN on, the same visitors MayOpen lets in.
func (l ResourceLinks) MayFollowMagnet(c *gin.Context, hash string) bool {
	return !l.MagnetRequireSignIn || l.exempt(c, hash)
}

// exempt: the demo torrent, anyone signed in, the session's own add and the
// guest library. Redis is asked last, only when nothing else let them in.
func (l ResourceLinks) exempt(c *gin.Context, id string) bool {
	return (l.DemoHash != "" && strings.EqualFold(id, l.DemoHash)) ||
		auth.GetUserFromContext(c).HasAuth() ||
		AddedResource(c, id) ||
		l.GuestSaved(c, id)
}

// GuestSaved: this session's guest library holds id, in any case of its
// letters: rest-api lower-cases it, so a page opens by an upper-case URL too. A
// failed read is no, logged unless the visitor left (services/web clientGone,
// out of reach from here: that package imports this one).
func (l ResourceLinks) GuestSaved(c *gin.Context, id string) bool {
	ctx := c.Request.Context()
	ok, err := l.Guest.Has(ctx, ID(c), strings.ToLower(id))
	if err != nil {
		if ctx.Err() == nil || !errors.Is(err, context.Canceled) {
			log.WithError(err).Warn("guest library read failed")
		}
		return false
	}
	return ok
}
