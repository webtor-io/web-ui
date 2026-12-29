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
	return slices.DeleteFunc(rs, func(r models.Reward) bool { return r.Kind != reward.KindVault }), err
}

// rewardOf is the one of rs that p is the pledge of, or nil. The two are written
// in one transaction and carry its time: the same torrent saved again on points
// is an ordinary pledge, with days of the trial left or without.
func rewardOf(rs []models.Reward, p *vaultModels.Pledge) *models.Reward {
	for i, r := range rs {
		if r.ResourceID != nil && *r.ResourceID == p.ResourceID && r.StartedAt.Equal(p.CreatedAt) {
			return &rs[i]
		}
	}
	return nil
}

// onTrial: one of rs pays for p now: the copy is still on its way, or the days run.
func onTrial(rs []models.Reward, p *vaultModels.Pledge) bool {
	r := rewardOf(rs, p)
	return r != nil && reward.StateOf(r, time.Now()) != reward.StateUsed
}

// freeLast is pledges, oldest first, in the order points are spent: those
// started as a trial go last, in the order their days end, those whose days do
// not run yet at the very end. So a copy kept on points once its own days were
// over keeps them.
func freeLast(pledges []vaultModels.Pledge, rs []models.Reward) []vaultModels.Pledge {
	var paid, free []vaultModels.Pledge
	for _, p := range pledges {
		if rewardOf(rs, &p) == nil {
			paid = append(paid, p)
		} else {
			free = append(free, p)
		}
	}
	slices.SortStableFunc(free, func(a, b vaultModels.Pledge) int {
		x, y := rewardOf(rs, &a).EndsAt, rewardOf(rs, &b).EndsAt
		switch {
		case x != nil && y != nil:
			return x.Compare(*y)
		case x == y:
			return 0
		case x == nil:
			return 1
		}
		return -1
	})
	return append(paid, free...)
}

// spendingOrder reads the user's pledges, in the order points are spent
// (freeLast), and Vault rewards. The rewards first: a removal or a ban does not
// wait for the balance's lock, and a trial's pledge read before its reward went
// would pass for an ordinary one and take the points of another copy.
func spendingOrder(ctx context.Context, db pg.DBI, userID uuid.UUID) ([]vaultModels.Pledge, []models.Reward, error) {
	rs, err := vaultRewards(ctx, db, userID)
	if err != nil {
		return nil, nil, err
	}
	pledges, err := vaultModels.GetUserPledgesOrderedByCreation(ctx, db, userID)
	if err != nil {
		return nil, nil, err
	}
	return freeLast(pledges, rs), rs, nil
}

// planFunding says which of the pledges, given in the order points are spent,
// are funded. Those one of rs pays for (onTrial) are, and take no points. The
// others are while total lasts: one that does not fit is skipped and the next
// tried. A nil total is unlimited.
func planFunding(pledges []vaultModels.Pledge, total *float64, rs []models.Reward) []bool {
	plan := make([]bool, len(pledges))
	var taken float64
	for i, p := range pledges {
		switch {
		case onTrial(rs, &p):
			plan[i] = true
		case total == nil || taken+p.Amount <= *total:
			plan[i] = true
			taken += p.Amount
		}
	}
	return plan
}

// heldBy says which of the pledges, in the same order, total holds as they are:
// one without funding takes no points and is not held.
func heldBy(pledges []vaultModels.Pledge, total *float64, rs []models.Reward) []bool {
	var funded []vaultModels.Pledge
	for _, p := range pledges {
		if p.Funded {
			funded = append(funded, p)
		}
	}
	plan, held := planFunding(funded, total, rs), make([]bool, len(pledges))
	for i, p := range pledges {
		if p.Funded {
			held[i], plan = plan[0], plan[1:]
		}
	}
	return held
}

// RewardStays: on the balance as it is (vault.user_vp; no row: 0) the account
// keeps r's copy once its days are over, as settleRewardUser will decide it. The
// copies still on trial at that moment take nothing: they come after it in
// freeLast. False without a funded pledge on its torrent.
func RewardStays(ctx context.Context, db pg.DBI, r *models.Reward) (bool, error) {
	if r.ResourceID == nil {
		return false, nil
	}
	pledges, _, err := spendingOrder(ctx, db, r.UserID)
	if err != nil {
		return false, err
	}
	vp, err := vaultModels.GetUserVP(ctx, db, r.UserID)
	if err != nil {
		return false, err
	}
	if vp == nil {
		vp = &vaultModels.UserVP{Total: new(float64)}
	}
	for i, held := range heldBy(pledges, vp.Total, nil) {
		if pledges[i].ResourceID == *r.ResourceID {
			return held, nil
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

// Reason is why a page offers a viewer without a plan what it does. "" is the
// control group's: the surface as it was.
type Reason string

const (
	ReasonTry    Reason = "try"     // the trial copy can be taken here
	ReasonOwn    Reason = "own"     // theirs is of this torrent, on its way or in
	ReasonTooBig Reason = "too-big" // larger than the trial takes
	ReasonUsed   Reason = "used"    // no try is left
	ReasonPlan   Reason = "plan"    // no trial here: only a plan keeps the torrent
)

// RewardReason says it from st, the status on resource id ("": of no torrent in
// particular), nil when it was not read. own is the viewer's pledge there, r the
// resource's row, nil without one, requiredVP the size, 0 when unknown. A trial
// that is on is said in either arm. A finished copy of somebody else's leaves
// nothing to fetch: the window says the torrent is cached, never whose copy it is.
func RewardReason(st *reward.Status, id string, own *vaultModels.Pledge, r *vaultModels.Resource, requiredVP float64, arm string) Reason {
	switch {
	case own != nil && st != nil && (st.State == reward.StatePending || st.State == reward.StateActive):
		return ReasonOwn
	case arm == nextstep.ArmControl:
		return ""
	case !RewardTorrent(id), st == nil, st.State == reward.StateNone, st.Resources == 0:
		return ReasonPlan
	case st.State != reward.StateAvailable:
		return ReasonUsed
	case own != nil, st.MaxGB == 0:
		return ReasonPlan
	case id == "":
		return ReasonTry
	case requiredVP <= 0:
		return ReasonPlan
	case !RewardFits(requiredVP, st.MaxGB):
		return ReasonTooBig
	case r != nil && r.Vaulted:
		return ReasonPlan
	}
	return ReasonTry
}

// Copy is what a card says of the Vault on one torrent to its viewer. On a plan
// it is the copy their points pay for, try or own alone, with no trial's terms.
type Copy struct {
	Reason   Reason
	Status   *reward.Status
	Required float64 // the torrent's size, 0 when it is not read
	// Private: the Save to Vault window has something to say before the start,
	// so the card does not start it. True as well when it could not be read.
	Private bool
}

// Size is the torrent's for people.
func (c *Copy) Size() string {
	return GB(c.Required, true)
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
// ends those that are over and that the balance does not cover: their pledge
// goes at once, and with it the copy. So only accounts whose balance is known to
// be what their claims give are touched: a trial nobody has told us of would
// lose its copy. The others wait for the next run, funded. One account's failure
// is logged and the rest go on. settled counts the accounts whose funding
// changed.
func (s *Vault) SettleRewards(ctx context.Context, known map[uuid.UUID]bool) (dated, settled int, err error) {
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
	left := 0
	for _, id := range ids {
		if !known[id] {
			left++
			continue
		}
		changed, err := s.settleRewardUser(ctx, id)
		if err != nil {
			log.WithError(err).WithField("user_id", id).Warn("failed to settle vault reward")
			continue
		}
		if len(changed) > 0 {
			settled++
		}
	}
	if left > 0 {
		log.WithField("count", left).Warn("vault rewards left: balance not known")
	}
	return dated, settled, nil
}

// settleRewardUser ends the account's trial copies that are past their days and
// not held by its balance as it is under the lock, not as it was when the account
// was chosen: a plan may have raised it since. The other pledges keep what they
// have: no copy paid for makes room here for one that waits for points. A trial
// copy that had lost its funding before stays: a plan paid for it, and what a
// plan leaves behind is kept for the expire period.
func (s *Vault) settleRewardUser(ctx context.Context, userID uuid.UUID) (changed []string, err error) {
	err = s.pg.Get().RunInTransaction(ctx, func(tx *pg.Tx) error {
		vp, err := vaultModels.LockUserVP(ctx, tx, userID)
		if err != nil {
			return err
		}
		pledges, rs, err := spendingOrder(ctx, tx, userID)
		if err != nil {
			return err
		}
		for i, held := range heldBy(pledges, vp.Total, rs) {
			p := &pledges[i]
			r := rewardOf(rs, p)
			if held || !p.Funded || r == nil {
				continue
			}
			resource := &vaultModels.Resource{}
			err := tx.ModelContext(ctx, resource).Where("resource_id = ?", p.ResourceID).For("UPDATE").Select()
			if errors.Is(err, pg.ErrNoRows) {
				continue // banned while this waited, its pledges with it
			}
			if err != nil {
				return errors.Wrap(err, "failed to lock resource")
			}
			if err := s.defundPledge(ctx, tx, p, resource); err != nil {
				return errors.Wrap(err, "failed to defund pledge")
			}
			if err := vaultModels.EndFreeCopy(ctx, tx, userID, p.ResourceID, *r.EndsAt); err != nil {
				return err
			}
			changed = append(changed, p.ResourceID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.syncPrivateUIDs(ctx, changed...)
	return changed, nil
}

// TrialOf is the trial that holds p instead of points, or nil: taking p out gives
// none back. It is so for an account that has bought a plan meanwhile, too.
func (s *Vault) TrialOf(ctx context.Context, p *vaultModels.Pledge) (*models.Reward, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("database connection is not available")
	}
	rs, err := vaultRewards(ctx, db, p.UserID)
	if err != nil {
		return nil, err
	}
	if !onTrial(rs, p) {
		if end, err := overdue(ctx, db, p); err != nil || end == nil {
			return nil, err
		}
	}
	return rewardOf(rs, p), nil
}

// overdue is when the days of the trial copy p holds ended, if they have and
// nothing but the next pass is left to end it. nil for any other pledge.
func overdue(ctx context.Context, db pg.DBI, p *vaultModels.Pledge) (*time.Time, error) {
	rs, err := vaultRewards(ctx, db, p.UserID)
	if err != nil {
		return nil, err
	}
	r := rewardOf(rs, p)
	if r == nil || !p.Funded || onTrial(rs, p) {
		return nil, nil
	}
	if stays, err := RewardStays(ctx, db, r); err != nil || stays {
		return nil, err
	}
	return r.EndsAt, nil
}
