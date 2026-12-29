package resource

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/redis/go-redis/v9"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/handlers/session"
	j "github.com/webtor-io/web-ui/jobs"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/enrich"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/onboarding"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

type Handler struct {
	api   *api.Api
	jobs  *j.Jobs
	tb    template.Builder[*web.Context]
	pg    *cs.PG
	vault *vault.Vault
	// statusVault is vault for the status stream, nil without one (a nil
	// *vault.Vault in the interface would not be nil).
	statusVault    statusVault
	enricher       *enrich.Enricher
	useDirectLinks bool
	secret         string
	// offers sells the way out of a plan cap in the status's plan box
	// (services/statusview); nil-safe — no catalog, nothing sold.
	offers *offer.Service
	// pics erases an upload's pictures, nil without a thumbnail bucket.
	pics uploads.PictureEraser
	// links is RESOURCE_LINKS_REQUIRE_SIGN_IN and
	// MAGNET_LINKS_REQUIRE_SIGN_IN: who may open a resource (get.go) and
	// follow a magnet link (the /:resource_id router).
	links session.ResourceLinks
	// linksOn is LINKS: the form passes an http(s) link to rest-api.
	linksOn bool
	// linkLimiter is the form's links per visitor (api.VisitorKey), nil
	// without LINKS; the same numbers as rest-api's own limiter.
	linkLimiter *libapi.RateLimiter
	// loadLimiter is the form's magnets, infohashes and .torrent files per
	// visitor (api.VisitorKey); nil only in a Handler built by a test.
	loadLimiter *libapi.RateLimiter
	// demos are the demo menu's examples (DEMO_EXAMPLES) and DEMO_MAGNET's
	// torrent: the page of an example's infohash shows no ads and the
	// example's credit, for anyone (get.go, common.DemoOf).
	demos []common.DemoExample
	// ob says what to offer after a download and at the end of a film; ns
	// says which of the two the page asks about.
	ob *onboarding.Service
	ns *nextstep.Switches
	// rewards offers the free copy in the Save to Vault modal (vault.go).
	rewards *reward.Service
}

// How often one visitor may load a torrent through the form or a magnet link:
// loadBurst in a row, then loadRPS. A load needs no sign-in and no captcha,
// and one of a torrent not seen before searches the swarm and matches its
// files to titles: quotas and a paid model that everybody shares. The numbers
// leave people alone (docs/user_errors.md, "Limits per visitor"): the busiest
// session of 12 sampled hours opened 6 torrents in a minute and 26 in an
// hour, the busiest account of a month added 171 in an hour, and several
// people may stand behind one address.
const (
	loadRPS   = 6.0 / 60
	loadBurst = 60
)

func RegisterHandler(c *cli.Context, r *gin.Engine, tm *template.Manager[*web.Context], api *api.Api, jobs *j.Jobs, pg *cs.PG, v *vault.Vault, en *enrich.Enricher, offers *offer.Service, pics uploads.PictureEraser, links session.ResourceLinks, demos []common.DemoExample, rdb redis.UniversalClient, ob *onboarding.Service, ns *nextstep.Switches, rw *reward.Service) {
	secret := c.String(common.SessionSecretFlag)
	helper := NewHelper(secret)
	h := &Handler{
		api:            api,
		jobs:           jobs,
		tb:             tm.MustRegisterViews("resource/*").WithHelper(helper).WithLayout("main"),
		pg:             pg,
		vault:          v,
		enricher:       en,
		useDirectLinks: c.BoolT(common.UseDirectLinks),
		secret:         secret,
		offers:         offers,
		pics:           pics,
		links:          links,
		linksOn:        common.Links(c),
		demos:          demos,
		ob:             ob,
		ns:             ns,
		rewards:        rw,
		loadLimiter:    libapi.NewRateLimiterWith(loadRPS, loadBurst).WithRedis(rdb, "rl:load"),
	}
	if m := c.String(common.DemoMagnetFlag); m != "" {
		// After the menu's: an example of the same torrent keeps its credit.
		h.demos = append(slices.Clone(demos), common.DemoExample{Kind: "torrent", URL: m})
	}
	if v != nil {
		h.statusVault = v
	}
	if h.linksOn {
		h.linkLimiter = libapi.NewRateLimiterWith(0.1, 10).WithRedis(rdb, "rl:link")
	}
	r.POST("/", h.post)
	r.GET("/share", h.share)
	r.GET("/:resource_id/status", metrics.Streaming, h.status)
	r.GET("/:resource_id", func(c *gin.Context) {
		rid := c.Param("resource_id")
		if strings.HasPrefix(rid, "magnet") {
			// A magnet someone else put in a URL: a site, an app, the OS
			// magnet: handler (MAGNET_LINKS_REQUIRE_SIGN_IN). One without a
			// readable infohash goes on to post's own error.
			if hash, _, err := common.ResolveQueryHash(web.MagnetPathQuery(c.Request.URL)); err == nil && !h.links.MayFollowMagnet(c, hash) {
				web.SignInFirst(c, "magnet", "magnet", session.ReasonMagnetLinks)
				return
			}
			h.post(c)
			return
		}
		if strings.HasSuffix(rid, ".torrent") {
			h.downloadTorrent(c)
			return
		}
		h.get(c)
	})
}

func (s *Handler) downloadTorrent(c *gin.Context) {
	resourceID := strings.TrimSuffix(c.Param("resource_id"), ".torrent")
	claims := api.GetClaimsFromContext(c)

	// The link on the resource page carries a short-lived token bound to
	// the infohash (torrent_link.go). A missing or stale one — a bookmark,
	// a link copied onto a torrent index — lands on the resource page,
	// where a person finds a fresh button and a crawler finds HTML.
	if s.secret != "" {
		if err := CheckTorrentFileToken(s.secret, c.Query("token"), resourceID, time.Now()); err != nil {
			c.Redirect(http.StatusFound, "/"+resourceID)
			return
		}
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()

	torrent, err := s.api.GetTorrentCached(ctx, claims, resourceID)
	// A private torrent's .torrent is served to no one (private_torrent_file):
	// 403. A banned one (403 without a code) and one rest-api does not have
	// are a plain 404 (Р12). A coded 429 or 503 (rate_limited, store_outdated)
	// is a failure, not a refusal: its own status and Retry-After, so a client
	// retries instead of giving up on a 403.
	var pe *api.PrivateError
	if errors.As(err, &pe) {
		status := http.StatusForbidden
		if !api.IsPrivateRefusal(err) {
			status = pe.Status
			if pe.RetryAfter != "" {
				c.Header("Retry-After", pe.RetryAfter)
			}
		}
		c.String(status, "not available")
		return
	}
	if errors.Is(err, api.ErrForbidden) || (err == nil && torrent == nil) {
		c.String(http.StatusNotFound, "not available")
		return
	}
	if err != nil {
		_ = c.Error(errors.Wrap(err, "failed to get torrent"))
		c.String(http.StatusInternalServerError, "failed to get torrent")
		return
	}

	mi, err := metainfo.Load(bytes.NewReader(torrent))
	if err != nil {
		_ = c.Error(errors.Wrap(err, "failed to load torrent metainfo"))
		c.String(http.StatusInternalServerError, "failed to load torrent")
		return
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		_ = c.Error(errors.Wrap(err, "failed to unmarshal torrent metainfo"))
		c.String(http.StatusInternalServerError, "failed to parse torrent")
		return
	}

	filename := info.Name + ".torrent"
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Header("Content-Length", fmt.Sprintf("%d", len(torrent)))
	// Signed per page render — never let an edge cache hand it out by URL.
	c.Header("Cache-Control", "private, no-store")
	c.Data(http.StatusOK, "application/x-bittorrent", torrent)
}
