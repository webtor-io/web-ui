package j

import (
	"context"

	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"

	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

// rewardReads are the reads of reward.Service a start makes.
type rewardReads interface {
	Status(ctx context.Context, u *auth.User, d *claims.Data, kind reward.Kind) (*reward.Status, error)
	Offered(ctx context.Context, kind reward.Kind) (bool, error)
}

// vaultReads are the reads of vault.Vault a start makes.
type vaultReads interface {
	GetResource(ctx context.Context, resourceID string) (*vaultModels.Resource, error)
	GetPledge(ctx context.Context, user *auth.User, resource *vaultModels.Resource) (*vaultModels.Pledge, error)
	GetRequiredVP(ctx context.Context, claims *api.Claims, resourceID string) (float64, error)
}

// freeCopy is WarmupSettings.FreeCopy for one start. It is read when the card
// is drawn, a minute after the click. What cannot be read is no free copy: the
// card is then the one without it.
func (s *Jobs) freeCopy(c *web.Context, resourceID string) func(context.Context) *reward.Status {
	if s.vault == nil || c.Arm == nextstep.ArmControl {
		return nil
	}
	return func(ctx context.Context) *reward.Status {
		st, err := s.readFreeCopy(ctx, c, resourceID)
		if err != nil {
			log.WithError(err).WithField("resource_id", resourceID).Warn("failed to read the free vault copy")
			return nil
		}
		return st
	}
}

// readFreeCopy is vault.RewardOffer without the over state, about which the
// card has nothing to say. A visitor without an account is offered what a new
// one gets.
func (s *Jobs) readFreeCopy(ctx context.Context, c *web.Context, resourceID string) (*reward.Status, error) {
	st, err := s.rewards.Status(ctx, c.User, c.Claims, reward.KindVault)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get reward status")
	}
	if !c.User.HasAuth() {
		offered, err := s.rewards.Offered(ctx, reward.KindVault)
		if err != nil {
			return nil, errors.Wrap(err, "failed to get reward kind")
		}
		if offered {
			st.State = reward.StateAvailable
		}
	}
	switch st.State {
	case reward.StateAvailable, reward.StatePending, reward.StateActive:
	default:
		return nil, nil
	}
	r, err := s.vault.GetResource(ctx, resourceID)
	if err != nil {
		return nil, err
	}
	if r == nil {
		if st.State != reward.StateAvailable {
			return nil, nil // no row, so no pledge: not taken here, or removed
		}
		vp, err := s.vault.GetRequiredVP(ctx, c.ApiClaims, resourceID)
		if err != nil {
			return nil, err
		}
		return vault.RewardOffer(st, resourceID, nil, nil, vp, c.Arm), nil
	}
	var own *vaultModels.Pledge
	if c.User.HasAuth() {
		if own, err = s.vault.GetPledge(ctx, c.User, r); err != nil {
			return nil, err
		}
	}
	return vault.RewardOffer(st, resourceID, own, r, r.RequiredVP, c.Arm), nil
}
