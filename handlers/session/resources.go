package session

import (
	"slices"
	"strings"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/common"
)

// resourcesKey holds the infohashes this browser session added itself (the
// form's POST / and the /magnet:?… route), the last 50.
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
	_ = s.Save()
}

// AddedResource says this session added the torrent id itself.
func AddedResource(c *gin.Context, id string) bool {
	ids, _ := sessions.Default(c).Get(resourcesKey).([]string)
	return slices.Contains(ids, id)
}

// ResourceLinks is RESOURCE_LINKS_REQUIRE_SIGN_IN. The zero value is the
// flag off: every resource opens for everyone.
type ResourceLinks struct {
	RequireSignIn bool
	// DemoHash is DEMO_MAGNET's infohash, open to anyone: the home page's
	// demo is for visitors without an account. "" exempts nothing.
	DemoHash string
}

// NewResourceLinks reads the flag and DEMO_MAGNET. Called once at start: it
// logs a DEMO_MAGNET without an infohash.
func NewResourceLinks(c *cli.Context) ResourceLinks {
	l := ResourceLinks{RequireSignIn: c.Bool(common.ResourceLinksRequireSignIn)}
	if m := c.String(common.DemoMagnetFlag); m != "" {
		h, _, err := common.ResolveQueryHash(m)
		if err != nil {
			log.WithError(err).Warn("DEMO_MAGNET has no infohash: the demo torrent is not exempt from RESOURCE_LINKS_REQUIRE_SIGN_IN")
		}
		l.DemoHash = h
	}
	return l
}

// MayOpen answers whether this visitor may open the resource id and act on
// it: with the flag on, anyone signed in, anyone for the demo torrent, and an
// anonymous visitor who added it in this session.
func (l ResourceLinks) MayOpen(c *gin.Context, id string) bool {
	return !l.RequireSignIn ||
		(l.DemoHash != "" && strings.EqualFold(id, l.DemoHash)) ||
		auth.GetUserFromContext(c).HasAuth() ||
		AddedResource(c, id)
}
