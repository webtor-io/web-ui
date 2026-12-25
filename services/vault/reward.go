package vault

import (
	"context"
	"math"
	"slices"
	"strconv"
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

// vaultRewards are the user's Vault rewards, oldest first. Their rows hold
// whatever REWARDS and the claims say: those close the offers, not what is
// started.
func vaultRewards(ctx context.Context, db pg.DBI, userID uuid.UUID) ([]models.Reward, error) {
	rs, err := models.GetUserRewards(ctx, db, userID)
	return slices.DeleteFunc(rs, func(r models.Reward) bool { return r.Kind != string(reward.KindVault) }), err
}

// rewardOn is the one of rs taken for this resource, or nil. A banned one is no
// longer known.
func rewardOn(rs []models.Reward, resourceID string) *models.Reward {
	for i, r := range rs {
		if r.ResourceID != nil && *r.ResourceID == resourceID {
			return &rs[i]
		}
	}
	return nil
}

// rewardFunding is the resources whose pledges rs pay for now: the copy is
// still on its way, or the days run.
func rewardFunding(rs []models.Reward, now time.Time) map[string]bool {
	free := map[string]bool{}
	for i, r := range rs {
		if r.ResourceID != nil && reward.StateOf(&rs[i], now) != reward.StateUsed {
			free[*r.ResourceID] = true
		}
	}
	return free
}

// planFunding says which of the pledges, given oldest first, are funded. Those
// on free (rewardFunding) are, and take no points. The others are while total
// lasts: one that does not fit is skipped and the next tried. A nil total is
// unlimited.
func planFunding(pledges []vaultModels.Pledge, total *float64, free map[string]bool) []bool {
	plan := make([]bool, len(pledges))
	var taken float64
	for i, p := range pledges {
		switch {
		case free[p.ResourceID]:
			plan[i] = true
		case total == nil || taken+p.Amount <= *total:
			plan[i] = true
			taken += p.Amount
		}
	}
	return plan
}

// RewardKeptByTrial: a trial with trialVP points would keep the user's free copy
// of the resource once no reward pays for anything. False without its pledge.
func RewardKeptByTrial(ctx context.Context, db pg.DBI, userID uuid.UUID, resourceID string, trialVP float64) (bool, error) {
	pledges, err := vaultModels.GetUserPledgesOrderedByCreation(ctx, db, userID)
	if err != nil {
		return false, err
	}
	plan := planFunding(pledges, &trialVP, nil)
	for i := range pledges {
		if pledges[i].ResourceID == resourceID {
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

// GB is a size for people (a point is a GiB): whole from 10, one decimal below,
// rounded up or down. Something is never "0".
func GB(v float64, up bool) string {
	parts := 10.0
	if v >= 10 {
		parts = 1
	}
	round := math.Floor
	if up {
		round = math.Ceil
	}
	r := round(v*parts) / parts
	if v > 0 && r == 0 {
		r = 0.1
	}
	return strconv.FormatFloat(r, 'f', -1, 64)
}

// RewardOffer is what st, the status on resource id, means for a page: st itself
// when a reward of the account's was taken here, in either arm, or when the free
// copy can be taken here -- the treatment, a torrent, no pledge of the viewer's
// (own), no finished copy (r, nil without a row), a known size within MaxGB; nil
// otherwise, and for an account on a paid plan, whose state is none. A reward
// still running whose pledge the user has removed is nil too: it is spent, and
// nothing is kept until its date.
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
		show = own != nil
	case reward.StateUsed:
		show = st.Reward != nil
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
func (s *Vault) CreateRewardPledge(ctx context.Context, user *auth.User, resource *vaultModels.Resource, maxGB int, start func(tx *pg.Tx) error) (*vaultModels.Pledge, error) {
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
