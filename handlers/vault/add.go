package vault

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/onboarding"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

// addPledge handles HTTP request for creating a pledge, with reward=1 the
// account's Vault reward instead of points (Level 1: HTTP interaction)
func (h *Handler) addPledge(c *gin.Context) {
	ctx := c.Request.Context()

	// Extract parameters from form
	resourceID := c.PostForm("resource_id")
	user := auth.GetUserFromContext(c)
	apiClaims := api.GetClaimsFromContext(c)

	step := web.StepPending(c, onboarding.StepVault)

	// Call business logic
	var err error
	if c.PostForm("reward") == "1" {
		var started bool
		started, err = h.createRewardPledge(ctx, resourceID, user, apiClaims, claims.GetFromContext(c))
		if started {
			log.WithFields(log.Fields{
				"kind":    reward.KindVault,
				"surface": reward.SurfaceOf(c.PostForm("surface")),
				"user_id": user.ID,
			}).Info("reward started")
		}
	} else {
		err = h.createPledge(ctx, resourceID, user, apiClaims)
	}
	if err != nil {
		web.RedirectWithError(c, err)
		return
	}

	// Redirect with success
	web.RedirectWithStepDone(c, "toast.addedToVault", step)
}

// createPledge contains the core business logic for pledge creation (Level 2: Business logic)
func (h *Handler) createPledge(ctx context.Context, resourceID string, user *auth.User, apiClaims *api.Claims) error {
	// Validate resource_id
	if resourceID == "" {
		return errors.New("resource_id is required")
	}

	// Validate claims
	if apiClaims == nil {
		return errors.New("failed to get claims")
	}

	// Get or create resource
	resource, err := h.vault.GetOrCreateResource(ctx, user, apiClaims, resourceID)
	if err != nil {
		return pledgeErr(err)
	}

	// Create pledge
	_, err = h.vault.CreatePledge(ctx, user, resource)
	if err != nil {
		return pledgeErr(err)
	}

	return nil
}

// pledgeErr gives a pledge refused for want of the user's own record, of
// points, a link's refused by vault.LinkRefusal or LINK_VAULT, an upload's
// with no finished file, and a reward's, its text. A *api.PrivateError reaches
// ClassifyError as it is: rest-api's private_unavailable reads as
// error.private.unavailable.
func pledgeErr(err error) error {
	if errors.Is(err, vault.ErrInsufficientVP) {
		return web.NewUserError("vault.noPoints", err)
	}
	if errors.Is(err, vault.ErrPrivateNoRecord) {
		return web.NewUserError("error.vault_private_no_record", err)
	}
	if k := vault.LinkRefusalKey(err); k != "" {
		return web.NewUserError(k, err)
	}
	if errors.Is(err, vault.ErrUploadEmpty) {
		return web.NewUserError("vault.uploadEmpty", err)
	}
	// The finished copy is somebody else's: the text does not tell of it.
	if errors.Is(err, reward.ErrUnavailable) || errors.Is(err, vault.ErrRewardStored) {
		return web.NewUserError("vault.reward.unavailable", err)
	}
	if errors.Is(err, vault.ErrRewardTooBig) {
		return web.NewUserError("vault.reward.tooBig", err)
	}
	return err
}
