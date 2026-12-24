package vault

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/reward"
)

// vaultReward is the user's Vault reward, or nil. Its row holds whatever
// REWARDS says: the switch closes the offers, not what is started.
func vaultReward(ctx context.Context, db pg.DBI, userID uuid.UUID) (*models.Reward, error) {
	rs, err := models.GetUserRewards(ctx, db, userID)
	if err != nil {
		return nil, err
	}
	for i := range rs {
		if rs[i].Kind == string(reward.KindVault) {
			return &rs[i], nil
		}
	}
	return nil, nil
}

// rewardIsOn: r was taken for this resource. A banned one is no longer known.
func rewardIsOn(r *models.Reward, resourceID string) bool {
	return r != nil && r.ResourceID != nil && *r.ResourceID == resourceID
}

// rewardFunding is the resource whose pledge r pays for now -- the copy is
// still on its way, or the days run -- or "".
func rewardFunding(r *models.Reward, now time.Time) string {
	if r == nil || r.ResourceID == nil || r.EndsAt != nil && !r.EndsAt.After(now) {
		return ""
	}
	return *r.ResourceID
}

// planFunding says which of the pledges, given oldest first, are funded. The
// one on free (rewardFunding) is, and takes no points. The others are while
// total lasts: one that does not fit is skipped and the next tried. A nil total
// is unlimited.
func planFunding(pledges []vaultModels.Pledge, total *float64, free string) []bool {
	plan := make([]bool, len(pledges))
	var taken float64
	for i, p := range pledges {
		switch {
		case p.ResourceID == free:
			plan[i] = true
		case total == nil || taken+p.Amount <= *total:
			plan[i] = true
			taken += p.Amount
		}
	}
	return plan
}

// RewardKeptByTrial: a trial with trialVP points would keep the copy of the
// user's reward once the reward is over. False without a reward or its pledge.
func RewardKeptByTrial(ctx context.Context, db pg.DBI, userID uuid.UUID, trialVP float64) (bool, error) {
	r, err := vaultReward(ctx, db, userID)
	if err != nil {
		return false, err
	}
	pledges, err := vaultModels.GetUserPledgesOrderedByCreation(ctx, db, userID)
	if err != nil {
		return false, err
	}
	plan := planFunding(pledges, &trialVP, "")
	for i := range pledges {
		if rewardIsOn(r, pledges[i].ResourceID) {
			return plan[i], nil
		}
	}
	return false, nil
}
