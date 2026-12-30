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

// rewardReads is what a start reads of reward.Service.
type rewardReads interface {
	Status(ctx context.Context, u *auth.User, d *claims.Data, kind reward.Kind, ref reward.Ref) (*reward.Status, error)
}

// vaultReads are the reads of vault.Vault a start makes.
type vaultReads interface {
	GetResource(ctx context.Context, resourceID string) (*vaultModels.Resource, error)
	GetPledge(ctx context.Context, user *auth.User, resource *vaultModels.Resource) (*vaultModels.Pledge, error)
	GetRequiredVP(ctx context.Context, claims *api.Claims, resourceID string) (float64, error)
	IsPrivate(ctx context.Context, claims *api.Claims, resourceID string) (bool, error)
}

// freeCopy is WarmupSettings.FreeCopy for one start. It is read when the card
// is drawn, a minute or more after the click. What cannot be read is nil: the card is
// then the one that says nothing of a trial.
func (s *Jobs) freeCopy(c *web.Context, resourceID string) func(context.Context) *vault.Copy {
	if s.vault == nil || c.Arm == nextstep.ArmControl {
		return nil
	}
	return func(ctx context.Context) *vault.Copy {
		// By name, as the card tells them apart: the claims made up without a
		// provider are named "free".
		read := s.readFreeCopy
		if tier := c.Claims.GetContext().GetTier().GetName(); tier != "" && tier != "free" {
			read = s.readPlanCopy
		}
		cp, err := read(ctx, c, resourceID)
		if err != nil {
			log.WithError(err).WithField("resource_id", resourceID).Warn("failed to read the vault copy")
			return nil
		}
		return cp
	}
}

// readFreeCopy says why a free viewer can or cannot have the trial copy
// (vault.RewardReason). The size is read whatever the reward says: the plan's
// button depends on it.
func (s *Jobs) readFreeCopy(ctx context.Context, c *web.Context, resourceID string) (*vault.Copy, error) {
	st, err := s.rewards.Status(ctx, c.User, c.Claims, reward.KindVault, reward.Ref{ResourceID: resourceID})
	if err != nil {
		return nil, errors.Wrap(err, "failed to get reward status")
	}
	r, own, err := s.readPledge(ctx, c, resourceID)
	if err != nil {
		return nil, err
	}
	cp := &vault.Copy{Status: st}
	if r != nil {
		cp.Required = r.RequiredVP
	} else if cp.Required, err = s.vault.GetRequiredVP(ctx, c.ApiClaims, resourceID); err != nil {
		return nil, err
	}
	cp.Reason = vault.RewardReason(st, resourceID, own, r, cp.Required, c.Arm)
	if cp.Reason == vault.ReasonTry {
		if cp.Private, err = s.vault.IsPrivate(ctx, c.ApiClaims, resourceID); err != nil {
			log.WithError(err).WithField("resource_id", resourceID).Warn("failed to read whether the torrent is private")
			cp.Private = true
		}
	}
	return cp, nil
}

// readPlanCopy is the viewer's own copy, or one to be asked for in the Save to
// Vault window, which says whether the points suffice.
func (s *Jobs) readPlanCopy(ctx context.Context, c *web.Context, resourceID string) (*vault.Copy, error) {
	if !c.User.HasAuth() || !vault.RewardTorrent(resourceID) {
		return nil, nil
	}
	r, own, err := s.readPledge(ctx, c, resourceID)
	if err != nil {
		return nil, err
	}
	// A pledge that lost its points while nobody fetches the torrent is none,
	// as to the page's own button.
	switch {
	case own != nil && r.Vaulted:
		return &vault.Copy{Reason: vault.ReasonOwn, Status: &reward.Status{State: reward.StateActive}}, nil
	case own != nil && r.Loading():
		return &vault.Copy{Reason: vault.ReasonOwn, Status: &reward.Status{State: reward.StatePending}}, nil
	}
	return &vault.Copy{Reason: vault.ReasonTry}, nil
}

// readPledge is the torrent's row and the viewer's pledge on it, nil for none.
func (s *Jobs) readPledge(ctx context.Context, c *web.Context, resourceID string) (*vaultModels.Resource, *vaultModels.Pledge, error) {
	r, err := s.vault.GetResource(ctx, resourceID)
	if err != nil || r == nil || !c.User.HasAuth() {
		return r, nil, err
	}
	own, err := s.vault.GetPledge(ctx, c.User, r)
	return r, own, err
}
