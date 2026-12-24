package vault

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/torrent-store/links"

	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/uploads"
)

// ErrRewardStored refuses a reward's pledge on a finished copy: there is
// nothing to fetch.
var ErrRewardStored = errors.New("the Vault has the copy already")

// ErrRewardTooBig refuses a reward's pledge on a torrent larger than the
// reward takes, or of unknown size.
var ErrRewardTooBig = errors.New("torrent is larger than the reward takes")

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

// RewardTorrent: a reward keeps torrents only, neither home-hosted files nor
// links.
func RewardTorrent(resourceID string) bool {
	return !uploads.HomeHosted(resourceID) && !links.Is(resourceID)
}

// RewardFits: the size is known and is at most maxGB. A point is a GiB.
func RewardFits(requiredVP float64, maxGB int) bool {
	return requiredVP > 0 && requiredVP <= float64(maxGB)
}

// RewardOffer is what st means for resource id: st itself when this is the
// reward's own resource, in either arm, or when the free copy can be taken
// here -- the treatment, a torrent, no pledge of the viewer's (own), no finished
// copy (r, nil without a row), a known size within MaxGB; nil otherwise, and
// for an account on a paid plan, whose state is none. A reward still running
// whose pledge the user has removed is nil too: it is spent, and nothing is
// kept until its date.
func RewardOffer(st *reward.Status, id string, own *vaultModels.Pledge, r *vaultModels.Resource, requiredVP float64, arm string) *reward.Status {
	if st == nil {
		return nil
	}
	var show bool
	switch st.State {
	case reward.StateAvailable:
		show = arm != nextstep.ArmControl && own == nil && (r == nil || !r.Vaulted) &&
			RewardTorrent(id) && RewardFits(requiredVP, st.MaxGB)
	case reward.StatePending, reward.StateActive:
		show = own != nil && rewardIsOn(st.Reward, id)
	case reward.StateEnded:
		show = rewardIsOn(st.Reward, id)
	}
	if !show {
		return nil
	}
	return st
}

// CreateRewardPledge pledges resource as the user's Vault reward: no points
// are asked for or taken, and the Vault fetches it at low priority. start
// writes the reward in the pledge's transaction. It comes before the resource
// is judged, so that a second click is told the reward is taken, whatever the
// first did to the resource; its error comes back as it is. The resource is
// read again under its lock into *resource, before the pledge is inserted: the
// insert takes a shared lock on that row, and two pledges asking for the full
// one after it would block each other. Any refusal leaves nothing written,
// ErrRewardStored and ErrRewardTooBig included.
func (s *Vault) CreateRewardPledge(ctx context.Context, user *auth.User, resource *vaultModels.Resource, maxGB int, start func(db pg.DBI) error) (*vaultModels.Pledge, error) {
	// Makes the balance row of an account that never came to the Vault.
	if _, err := s.UpdateUserVP(ctx, user); err != nil {
		return nil, errors.Wrap(err, "failed to update user vault points")
	}
	return s.pledge(ctx, user, resource, true, func(tx *pg.Tx) error {
		if _, err := vaultModels.LockUserVP(ctx, tx, user.ID); err != nil {
			return err
		}
		if err := start(tx); err != nil {
			return err
		}
		fresh, err := vaultModels.LockResource(ctx, tx, resource.ResourceID)
		if err != nil {
			return err
		}
		*resource = *fresh
		if resource.Vaulted {
			return ErrRewardStored
		}
		if !RewardFits(resource.RequiredVP, maxGB) {
			return ErrRewardTooBig
		}
		return nil
	})
}

// SettleRewards dates the rewards whose copy is in and was not dated when it
// arrived, then returns the ones left without a date and without a pledge, and
// takes the funding off those that are over. Nothing else does the last:
// UpdateUserVP recalculates only when the balance changes, and the end of a
// reward changes no balance. One account's failure is logged and the rest go
// on. settled counts the accounts whose funding changed.
func (s *Vault) SettleRewards(ctx context.Context) (dated, settled int, err error) {
	db := s.pg.Get()
	if db == nil {
		return 0, 0, errors.New("database connection is not available")
	}
	if dated, err = models.StampVaultRewardEnds(ctx, db); err != nil {
		return 0, 0, err
	}
	lost, err := models.DeleteVaultRewardsWithoutPledge(ctx, db)
	if err != nil {
		return dated, 0, err
	}
	for _, r := range lost {
		log.WithFields(log.Fields{"user_id": r.UserID, "resource_id": *r.ResourceID}).Info("vault reward returned")
	}
	ids, err := models.GetOverfundedVaultRewardUsers(ctx, db)
	if err != nil {
		return dated, 0, err
	}
	for _, id := range ids {
		changed, err := s.settleRewardUser(ctx, id)
		if err != nil {
			log.WithError(err).WithField("user_id", id).Warn("failed to settle vault reward")
			continue
		}
		if len(changed) > 0 {
			settled++
		}
	}
	return dated, settled, nil
}

// settleRewardUser recalculates one account's pledges on its balance as it is
// under the lock, not as it was when the account was chosen: a trial may have
// raised it since. What no longer fits goes through defundPledge, so the copy
// expires and is kept for the expire period; funding taken off any other way
// would leave a ghost, whose copy is deleted within the hour.
func (s *Vault) settleRewardUser(ctx context.Context, userID uuid.UUID) (changed []string, err error) {
	err = s.pg.Get().RunInTransaction(ctx, func(tx *pg.Tx) error {
		vp, err := vaultModels.LockUserVP(ctx, tx, userID)
		if err != nil {
			return err
		}
		changed, err = s.recalculatePledgeFunding(ctx, tx, &auth.User{ID: userID}, vp.Total)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.syncPrivateUIDs(ctx, changed...)
	return changed, nil
}
