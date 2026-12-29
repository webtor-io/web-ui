package vault

import (
	"context"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"

	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/vault"
)

// createRewardPledge starts the Vault reward on the resource (Level 2:
// Business logic). A second click, in turn or at once with the first, is no
// error: started is false when the reward was already running here. ctx is the
// request's (reward.Service.Start).
func (h *Handler) createRewardPledge(ctx context.Context, resourceID string, user *auth.User, apiClaims *api.Claims, d *claims.Data) (started bool, err error) {
	err = h.startReward(ctx, resourceID, user, apiClaims, d)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, reward.ErrUnavailable) {
		st, err := h.rewards.Status(ctx, user, d, reward.KindVault, reward.Ref{ResourceID: resourceID})
		if err != nil {
			return false, err
		}
		if st.State == reward.StatePending || st.State == reward.StateActive {
			return false, nil
		}
	}
	return false, pledgeErr(err)
}

// startReward pledges the resource as the user's Vault reward. What cannot be
// one is refused before rest-api, which would seal an upload for its pledge.
func (h *Handler) startReward(ctx context.Context, resourceID string, user *auth.User, apiClaims *api.Claims, d *claims.Data) error {
	if resourceID == "" {
		return errors.New("resource_id is required")
	}
	if apiClaims == nil {
		return errors.New("failed to get claims")
	}
	if !vault.RewardTorrent(resourceID) {
		return reward.ErrUnavailable
	}
	ref := reward.Ref{ResourceID: resourceID}
	st, err := h.rewards.Status(ctx, user, d, reward.KindVault, ref)
	if err != nil {
		return err
	}
	if st.State != reward.StateAvailable {
		return reward.ErrUnavailable
	}
	resource, err := h.vault.GetOrCreateResource(ctx, user, apiClaims, resourceID)
	if err != nil {
		return err
	}
	own, err := h.vault.GetPledge(ctx, user, resource)
	if err != nil {
		return err
	}
	if own != nil {
		return reward.ErrUnavailable
	}
	_, err = h.vault.CreateRewardPledge(ctx, user, resource, st.MaxGB, func(tx *pg.Tx) error {
		_, err := h.rewards.Start(ctx, tx, user, d, reward.KindVault, ref)
		return err
	})
	return err
}
