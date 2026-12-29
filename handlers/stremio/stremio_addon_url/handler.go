package stremio_addon_url

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/redis/go-redis/v9"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"
	hc "github.com/webtor-io/web-ui/handlers/common"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/stremio"
	"github.com/webtor-io/web-ui/services/web"
)

// How many manifests one account may have fetched: probeBurst in a row, then
// probeRPS. Each is a request from this service to an address the user chose.
// The burst is above what one page may ask for at once: Discover refreshes
// every addon with a stale snapshot when it opens, and an account had up to
// 172 addons on 2026-12-27.
const (
	probeRPS   = 6.0 / 60
	probeBurst = 200
)

// errProbeRate is the limiter turning an account away (error.source_rate).
var errProbeRate = errors.New("too many addon checks from this account")

type Handler struct {
	pg        *cs.PG
	validator *stremio.AddonValidator
	domain    string
	// probes is spent by every manifest fetch, per account.
	probes *libapi.RateLimiter
}

func RegisterHandler(c *cli.Context, av *stremio.AddonValidator, r *gin.Engine, pg *cs.PG, rdb redis.UniversalClient) error {
	d := c.String(common.DomainFlag)
	if d != "" {
		u, err := url.Parse(d)
		if err != nil {
			return err
		}
		d = u.Hostname()
	}

	h := &Handler{
		pg:        pg,
		validator: av,
		domain:    d,
		probes:    libapi.NewRateLimiterWith(probeRPS, probeBurst).WithRedis(rdb, "rl:addon-probe"),
	}

	gr := r.Group("/stremio/addon-url")
	gr.Use(auth.HasAuth)
	gr.POST("/add", h.add)
	gr.POST("/batch-add", h.batchAdd)
	gr.POST("/delete/:id", h.delete)
	gr.POST("/update", h.update)
	gr.POST("/:id/refresh-snapshot", h.refreshSnapshot)
	return nil
}

func (s *Handler) add(c *gin.Context) {
	addonUrl := strings.TrimSpace(c.PostForm("url"))
	user := auth.GetUserFromContext(c)
	cla := claims.GetFromContext(c)
	err := s.addAddonUrl(c.Request.Context(), addonUrl, user, cla)
	if err != nil {
		log.WithError(err).Error("failed to add addon URL")
		web.RedirectWithError(c, err)
		return
	}
	web.RedirectWithSuccessAndMessage(c, "toast.addonAdded")
}

type batchAddRequest struct {
	URLs []string `json:"urls"`
}

type batchAddResponse struct {
	Added        int  `json:"added"`
	Skipped      int  `json:"skipped"`
	Limit        int  `json:"limit"`
	LimitReached bool `json:"limitReached"`
}

func (s *Handler) batchAdd(c *gin.Context) {
	var req batchAddRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	user := auth.GetUserFromContext(c)
	cla := claims.GetFromContext(c)
	resp, err := s.batchAddAddonUrls(c.Request.Context(), req.URLs, user, cla)
	if err != nil {
		log.WithError(err).Error("failed to batch add addon URLs")
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (s *Handler) batchAddAddonUrls(ctx context.Context, urls []string, user *auth.User, cla *claims.Data) (*batchAddResponse, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("no db")
	}

	maxLimit := 0 // 0 = unlimited (paid tier)
	if cla.Context.Tier.Id == 0 {
		maxLimit = 3
	}

	currentCount, err := models.CountUserStremioAddonUrls(ctx, db, user.ID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to count addon URLs")
	}

	resp := &batchAddResponse{Limit: maxLimit}
	for i, addonUrl := range urls {
		addonUrl = strings.TrimSpace(addonUrl)
		if addonUrl == "" {
			continue
		}

		// Validate URL format
		parsedUrl, err := url.Parse(addonUrl)
		if err != nil {
			resp.Skipped++
			continue
		}
		if parsedUrl.Scheme != "http" && parsedUrl.Scheme != "https" {
			resp.Skipped++
			continue
		}
		if !strings.HasSuffix(parsedUrl.Path, "/manifest.json") && !strings.HasSuffix(parsedUrl.Path, "manifest.json") {
			resp.Skipped++
			continue
		}
		if s.domain != "" && (parsedUrl.Hostname() == s.domain || parsedUrl.Hostname() == "localhost" || parsedUrl.Hostname() == "127.0.0.1") {
			resp.Skipped++
			continue
		}

		// Check tier limit
		if maxLimit > 0 && currentCount >= maxLimit {
			resp.LimitReached = true
			resp.Skipped++
			continue
		}

		// Skip duplicates
		exists, err := models.StremioAddonUrlExists(ctx, db, user.ID, addonUrl)
		if err != nil {
			return nil, errors.Wrap(err, "failed to check addon URL existence")
		}
		if exists {
			resp.Skipped++
			continue
		}

		// Out of fetches: the rest of the list is skipped, not saved
		// without a snapshot, or the list's length would be its own limit.
		if _, ok := s.probes.Take(user.ID.String()); !ok {
			log.WithField("user_id", user.ID).Warn("batch-add: too many addon checks, the rest is skipped")
			resp.Skipped += len(urls) - i
			break
		}

		// Snapshot the manifest so the UI gets a name + capabilities up
		// front without waiting for a client-side fetch. Failures are
		// tolerated here: wizard items come from curated lists, and a
		// transient outage shouldn't block the user from binding the
		// addon to their account. The lazy refresh on Discover will
		// pick the snapshot up once the addon recovers.
		snapshot, snapErr := s.validator.ValidateAndFetch(addonUrl)
		if snapErr != nil {
			log.WithError(snapErr).WithField("host", parsedUrl.Host).Warn("batch-add: addon manifest unreachable, saving URL without snapshot")
			snapshot = nil
		}

		if err := models.CreateStremioAddonUrl(ctx, db, user.ID, addonUrl, snapshot); err != nil {
			return nil, errors.Wrap(err, "failed to create addon URL")
		}
		resp.Added++
		currentCount++
	}

	return resp, nil
}

func (s *Handler) delete(c *gin.Context) {
	id := c.Param("id")
	user := auth.GetUserFromContext(c)
	err := s.deleteAddonUrl(c.Request.Context(), id, user)
	if err != nil {
		log.WithError(err).Error("failed to delete addon URL")
		web.RedirectWithError(c, err)
		return
	}
	web.RedirectWithSuccessAndMessage(c, "toast.addonDeleted")
}

func (s *Handler) addAddonUrl(ctx context.Context, addonUrl string, user *auth.User, cla *claims.Data) (err error) {
	// Get URL from form data
	if addonUrl == "" {
		return errors.New("no addon URL provided")
	}

	// Validate URL format
	parsedUrl, err := url.Parse(addonUrl)
	if err != nil {
		return errors.New("invalid URL format")
	}

	// Ensure it's HTTP or HTTPS
	if parsedUrl.Scheme != "http" && parsedUrl.Scheme != "https" {
		return errors.New("URL must use http or https protocol")
	}

	// Ensure it ends with manifest.json for Stremio addons
	if !strings.HasSuffix(parsedUrl.Path, "/manifest.json") && !strings.HasSuffix(parsedUrl.Path, "manifest.json") {
		return errors.New("URL must point to a Stremio addon manifest.json file")
	}

	// Prevent users from adding Webtor's own manifest URL
	if s.domain != "" && (parsedUrl.Hostname() == s.domain || parsedUrl.Hostname() == "localhost" || parsedUrl.Hostname() == "127.0.0.1") {
		return errors.New("cannot add Webtor's own manifest URL")
	}

	if _, ok := s.probes.Take(user.ID.String()); !ok {
		return web.NewUserError("error.source_rate", errProbeRate)
	}

	// Validate addon URL availability and manifest structure, capturing
	// the snapshot so we don't waste the work the validator already did.
	snapshot, err := s.validator.ValidateAndFetch(addonUrl)
	if err != nil {
		return err
	}

	db := s.pg.Get()
	if db == nil {
		return errors.New("no db")
	}

	if cla.Context.Tier.Id == 0 {
		// Check current addon URL count for user
		currentCount, err := models.CountUserStremioAddonUrls(ctx, db, user.ID)
		if err != nil {
			return err
		}

		// Restrict to maximum 3 addon URLs for free tier (more than domains since they're just URLs)
		if currentCount >= 3 {
			return errors.New("maximum 3 addon URLs allowed for free tier")
		}
	}

	// Check if URL already exists
	urlExists, err := models.StremioAddonUrlExists(ctx, db, user.ID, addonUrl)
	if err != nil {
		return
	}
	if urlExists {
		return errors.New("addon URL already exists")
	}

	// Create new addon URL
	return models.CreateStremioAddonUrl(ctx, db, user.ID, addonUrl, snapshot)
}

func (s *Handler) update(c *gin.Context) {
	user := auth.GetUserFromContext(c)

	// Parse form data
	deletedAddonsStr := c.PostForm("deleted_addons")
	addonOrder := c.PostForm("addon_order")

	enabled := func(id uuid.UUID) bool {
		return c.PostForm("addon_"+id.String()+"_enabled") == "on"
	}
	err := s.updateAddonUrls(c.Request.Context(), deletedAddonsStr, addonOrder, enabled, user)
	if err != nil {
		log.WithError(err).Error("failed to update addon URLs")
		web.RedirectWithError(c, err)
		return
	}
	web.RedirectWithSuccessAndMessage(c, "toast.settingsSaved")
}

// updateAddonUrls applies the three things the list form can change:
// deletions, per-addon enable state and priority order. isEnabled is passed
// in so this stays free of gin.Context, and the form-field parsing is shared
// with the Torznab indexer list, which submits the same shape.
func (s *Handler) updateAddonUrls(ctx context.Context, deletedAddonsStr, addonOrder string, isEnabled func(uuid.UUID) bool, user *auth.User) error {
	db := s.pg.Get()
	if db == nil {
		return errors.New("no database connection available")
	}

	for _, idStr := range hc.SplitIDs(deletedAddonsStr) {
		if err := s.deleteAddonUrl(ctx, idStr, user); err != nil {
			log.WithError(err).
				WithField("user_id", user.ID).
				WithField("addon_id", idStr).
				Error("failed to delete addon URL")
		}
	}

	addons, err := models.GetAllUserStremioAddonUrls(ctx, db, user.ID)
	if err != nil {
		return errors.Wrap(err, "failed to get user addon URLs")
	}

	// One UPDATE per row that changed, rather than one per changed field:
	// a reorder that also toggles a row used to write it twice.
	order := hc.NewListOrder(addonOrder)
	for i := range addons {
		addon := &addons[i]
		changed := false

		if enabled := isEnabled(addon.ID); addon.Enabled != enabled {
			addon.Enabled = enabled
			changed = true
		}
		if priority, ok := order.Priority(addon.ID.String()); ok && addon.Priority != priority {
			addon.Priority = priority
			changed = true
		}
		if !changed {
			continue
		}
		if err := models.UpdateStremioAddonUrl(ctx, db, addon); err != nil {
			return errors.Wrap(err, "failed to update addon URL")
		}
	}

	log.WithField("user_id", user.ID).Info("addon URLs updated successfully")
	return nil
}

// refreshSnapshot re-fetches an addon's manifest server-side and updates
// the cached fields. Used by:
//   - the lazy backfill from the Discover client (POST after a fresh
//     manifest fetch lands on an addon with stale or NULL fields)
//   - the per-addon "Refresh" button in the profile UI
//
// Returns the new snapshot in JSON so the caller can update its UI
// without an extra round-trip. 404 if the addon doesn't belong to the
// user; 502 if the upstream manifest fetch fails (so the client can keep
// the existing snapshot rather than nuking it); 429 past the account's limit.
type refreshSnapshotResponse struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	Logo              string    `json:"logo"`
	ManifestID        string    `json:"manifestId"`
	ManifestVersion   string    `json:"manifestVersion"`
	ManifestResources []string  `json:"resources"`
	ManifestTypes     []string  `json:"types"`
	ManifestFetchedAt time.Time `json:"fetchedAt"`
}

func (s *Handler) refreshSnapshot(c *gin.Context) {
	user := auth.GetUserFromContext(c)
	idStr := c.Param("id")
	addonID, err := uuid.FromString(idStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid addon id"})
		return
	}

	db := s.pg.Get()
	if db == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "no db"})
		return
	}

	addon, err := models.GetStremioAddonUrlByID(c.Request.Context(), db, addonID)
	if err != nil {
		log.WithError(err).Error("failed to load addon for refresh-snapshot")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "lookup failed"})
		return
	}
	if addon == nil || addon.UserID != user.ID {
		c.JSON(http.StatusNotFound, gin.H{"error": "addon not found"})
		return
	}

	if retryAfter, ok := s.probes.Take(user.ID.String()); !ok {
		web.TooManyRequests(c, retryAfter, "error.source_rate")
		return
	}

	snapshot, err := s.validator.ValidateAndFetch(addon.Url)
	if err != nil {
		log.WithError(err).WithField("addon_id", addonID).Info("refresh-snapshot: upstream manifest fetch failed")
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}

	if err := models.UpdateStremioAddonUrlSnapshot(c.Request.Context(), db, addonID, user.ID, snapshot); err != nil {
		log.WithError(err).Error("refresh-snapshot: db update failed")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "update failed"})
		return
	}

	now := time.Now()
	c.JSON(http.StatusOK, refreshSnapshotResponse{
		ID:                addonID.String(),
		Name:              snapshot.Name,
		Logo:              snapshot.Logo,
		ManifestID:        snapshot.ID,
		ManifestVersion:   snapshot.Version,
		ManifestResources: snapshot.Resources,
		ManifestTypes:     snapshot.Types,
		ManifestFetchedAt: now,
	})
}

func (s *Handler) deleteAddonUrl(ctx context.Context, idStr string, user *auth.User) (err error) {
	id, err := uuid.FromString(idStr)
	if err != nil {
		return
	}

	db := s.pg.Get()
	if db == nil {
		return errors.New("no db")
	}

	// Delete addon URL owned by the current user
	return models.DeleteUserStremioAddonUrl(ctx, db, id, user.ID)
}
