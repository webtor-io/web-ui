package library

import (
	"bytes"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/poster_resolver"
)

// posterResource is the unified resource-keyed poster endpoint. One
// route, two modes:
//
//	GET /lib/poster/<resource_id>/<width>.jpg   → resized JPEG for UI cards
//	GET /lib/poster/<resource_id>/og.jpg        → 1200x630 OG canvas
//
// Source-resolution (IMDb → thumbnail → default) and caching live in
// services/poster_resolver. This handler is just HTTP packaging.
func (s *Handler) posterResource(c *gin.Context) {
	s.servePoster(c, false)
}

// posterResourceRaw is the auth-gated variant that suppresses the
// adult blur. Sign-in is required (anonymous users can't ever see
// unblurred adult content), but the per-user ShowAdult preference is
// NOT required — that toggle is consumed by the layout-level JS
// rewrite for users who want everything raw by default, while this
// endpoint also backs per-card click-to-reveal where the user opts
// in resource-by-resource without flipping the global switch.
//
//	GET /lib/poster/raw/<resource_id>/<width>.jpg
//	GET /lib/poster/raw/<resource_id>/og.jpg
//
// For non-adult resources the rendered output is byte-identical to
// the default route (no blur to suppress), so the auth check is the
// only behavioural difference. The cache key carries a `raw-` prefix
// so the two variants don't share an S3 object.
func (s *Handler) posterResourceRaw(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	u := auth.GetUserFromContext(c)
	if u == nil || !u.HasAuth() {
		_ = c.AbortWithError(http.StatusUnauthorized, errors.New("raw poster requires authentication"))
		return
	}
	s.servePoster(c, true)
}

// servePoster is the shared HTTP packaging — bind params, ask the
// resolver, set cache headers, copy bytes. allowRaw drives the
// per-resource blur override (see poster_resolver.Service.Get).
func (s *Handler) servePoster(c *gin.Context, allowRaw bool) {
	// Nothing on this route may be cached until the answer is known to be a picture of a resource
	// that is not private: a refusal, a miss and a private resource's picture depend on who asks.
	c.Header("Cache-Control", "private, no-store")
	resourceID := c.Param("resource_id")
	if resourceID == "" {
		_ = c.AbortWithError(http.StatusBadRequest, errors.New("empty resource_id"))
		return
	}

	// ?force=1 bypasses both lazymap and S3 cache so a poster tweak
	// can be previewed without waiting for TTL expiry / S3 invalidation.
	// Gated to non-release builds so prod can't be DoS'd by burning
	// Lanczos cycles on demand.
	force := false
	if gin.Mode() != gin.ReleaseMode {
		q := c.Query("force")
		force = q != "" && q != "0" && q != "false"
	}

	res, err := s.posterResolver.Get(c.Request.Context(), api.GetClaimsFromContext(c), resourceID, c.Param("file"), force, allowRaw)
	if err != nil {
		if errors.Is(err, poster_resolver.ErrNotFound) {
			if errors.Is(err, poster_resolver.ErrNotFoundPublic) {
				// The same 404 for everyone, and every page of the resource asks for it: let the
				// edge keep it, for an hour — enrichment may yet find a poster.
				c.Writer.Header().Del("Set-Cookie")
				c.Header("Cache-Control", "public, max-age=3600")
			}
			// An expected answer, not a failure: the card's placeholder shows through. No c.Error,
			// so no "request failed" line per 404.
			log.WithError(err).Debug("poster not found")
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	// Before the 304 branch, so a revalidated public picture keeps its day.
	if !res.Private && !res.Unknown {
		// Strip Set-Cookie before flushing so Cloudflare actually caches
		// the response. Session + CSRF middleware register a session
		// cookie on each request; CF defaults to bypassing the cache when
		// Set-Cookie is present in the origin response. The picture of a
		// resource that is not private is the same for every caller — safe
		// to drop the cookie so the 24h max-age becomes effective edge-side.
		c.Writer.Header().Del("Set-Cookie")
		c.Header("Cache-Control", "public, max-age=86400")
	}

	if match := c.Request.Header.Get("If-None-Match"); match != "" && match == res.ETag {
		c.Status(http.StatusNotModified)
		return
	}
	c.Header("Content-Type", res.Mime)
	c.Header("Content-Length", strconv.Itoa(len(res.Body)))
	c.Header("ETag", res.ETag)
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, bytes.NewReader(res.Body))
}
