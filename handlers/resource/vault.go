package resource

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/torrent-store/links"
	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/vault"
)

type VaultPledgeAddForm struct {
	Available     *float64
	Total         *float64
	Required      float64
	TorrentSizeGB float64
	Status        string
	ErrKey        string
	Funded        bool
	Vaulted       bool
	ResourceID    string
	// FreezePeriod is how long a new pledge stays frozen, said before the
	// click; FrozenFor what is left of the viewer's own pledge's freeze, 0
	// when it has none or it is over (Remove is offered only then).
	FreezePeriod time.Duration
	FrozenFor    time.Duration
	// Private: a private torrent, whose Store button comes with a warning.
	Private bool
	// UploadEmpty: an upload with no finished file, nothing to save, so no
	// Store button; UploadIncomplete: one with finished files and a part
	// declared beyond them, which the pledge's seal drops -- said above the
	// button.
	UploadEmpty      bool
	UploadIncomplete bool
	// Reason is what a viewer without a plan can have here and why
	// (vault.RewardReason); "" on a plan and in the control group. "own" is
	// said in either: a trial copy that goes when its days are over.
	Reason vault.Reason
	// Reward is the account's Vault reward: the terms, and the copy itself
	// when it is of this resource. nil on a plan or when it was not read.
	Reward *reward.Status
	// RewardSurface is where the form was opened, sent on with the start.
	RewardSurface string
	// Space is read for the framed window alone, nil in the control group's.
	Space *VaultSpace
}

// VaultSpace is what the resource takes of the viewer's Vault. The sizes are
// vault.GB's: down when it fits, else the resource's is up, so what it takes is
// always more than what is free.
type VaultSpace struct {
	Size, Free, Total string // Total "": unlimited
	Used, Takes       int    // percent of the whole
	Fits              bool
	Removable         bool  // it would fit into an empty Vault
	Larger            int64 // GB of the smallest plan on sale with room for it beside the rest, 0: none
}

func newVaultSpace(available, total *float64, required float64, above func(vp float64) int64) *VaultSpace {
	if available == nil || total == nil {
		return &VaultSpace{Size: vault.GB(required, false), Fits: true}
	}
	used := *total - *available
	sp := &VaultSpace{Free: vault.GB(*available, false), Total: vault.GB(*total, false),
		Fits: *available >= required, Removable: *total >= required}
	sp.Size = vault.GB(required, !sp.Fits)
	if *total > 0 {
		sp.Used = int(used / *total * 100)
	}
	if !sp.Fits {
		sp.Larger = above(used + required)
	} else if *total > 0 {
		// A torrent too small to be seen still takes something.
		sp.Takes = max(1, int(required / *total * 100))
	}
	return sp
}

// Link: the pledge is a link's, whose modal says what its Vault copy is
// (url-import Э3).
func (f *VaultPledgeAddForm) Link() bool {
	return links.Is(f.ResourceID)
}

// uploadPledgeState is what the pledge modal says of the owner's upload r
// before the Store button: nothing finished (empty), or a part declared
// beyond the finished files (incomplete). Never either for anything else.
func uploadPledgeState(r *ra.ResourceResponse) (empty, incomplete bool) {
	if r == nil || !uploads.Owned(r.ID) {
		return false, false
	}
	if r.FilesCount == 0 {
		return true, false
	}
	return false, r.Reserved != nil && *r.Reserved > r.Size
}

type VaultButton struct {
	Funded bool
}

type VaultPledgeRemoveForm struct {
	FrozenFor    time.Duration // 0: not frozen
	FreezePeriod time.Duration
	Status       string
	ErrKey       string
	ResourceID   string
	// Removed is what a success says when it gave no points back; "": it did.
	Removed string
}

func (s *Handler) prepareVaultPledgeAddForm(c *gin.Context, args *GetArgs, private bool) (*VaultPledgeAddForm, error) {
	ctx := c.Request.Context()

	// Get user vault stats
	stats, pledges, err := s.vault.GetUserStats(ctx, args.User)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get user vault stats")
	}

	// Get required VP using vault service (1 VP = 1 GB of the torrent's size)
	requiredVP, err := s.vault.GetRequiredVP(ctx, args.Claims, args.ID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get required VP")
	}

	vaultForm := &VaultPledgeAddForm{
		Available:     stats.Available,
		Total:         stats.Total,
		Required:      requiredVP,
		TorrentSizeGB: requiredVP,
		Funded:        false,
		Vaulted:       false,
		ResourceID:    args.ID,
		FreezePeriod:  s.vault.GetFreezePeriod(),
		Private:       private,
	}

	// Check if user is supporting this torrent
	resource, err := s.vault.GetResource(ctx, args.ID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get vault resource")
	}

	// The viewer's own pledge, read whenever there is a row: only over one,
	// funded or not, does the modal say anything of the resource in Vault
	// (the saved view). Anyone else gets the plain form, whoever else keeps
	// it (owner, 2026-12-18; vaultShown), and with a trial left is told only
	// that the torrent is cached, as the page's badge says already.
	var pledge *vaultModels.Pledge
	if resource != nil {
		// What the pledge compares the points with (CreatePledge), so the
		// modal says the same. An upload's row has it from after its seal.
		vaultForm.Required = resource.RequiredVP
		vaultForm.Vaulted = resource.Vaulted

		pledge, err = s.vault.GetPledge(ctx, args.User, resource)
		if err != nil {
			return nil, errors.Wrap(err, "failed to get user pledge")
		}
		if pledge != nil {
			vaultForm.Funded = resource.Funded && pledge.Funded
			vaultForm.FrozenFor = s.vault.FrozenFor(pledge)
		}
	}

	var trial *models.Reward
	for _, p := range pledges {
		if p.Pledge.ResourceID == args.ID {
			trial = p.Reward
		}
	}
	s.addReward(ctx, vaultForm, args.User, claims.GetFromContext(c), c.Query("surface"), pledge, resource, trial)

	// Handle redirect from vault handler. Success only over a pledge of the
	// viewer's: the query alone is anyone's to type.
	if c.Query("from") == "/vault/add" {
		status := c.Query("status")
		if key := c.Query("err"); status == "error" && !vaultForm.saysWhy(key) {
			vaultForm.Status = "error"
			vaultForm.ErrKey = key
		} else if status == "success" && pledge != nil {
			vaultForm.Status = "success"
		}
	}
	return vaultForm, nil
}

// addReward says what the viewer can have here: Reason, the reward itself, and
// how much of their Vault the resource takes. trial is the reward their pledge
// is on and goes with (vault.EnrichedPledge.Reward), nil when it stays.
func (s *Handler) addReward(ctx context.Context, f *VaultPledgeAddForm, u *auth.User, d *claims.Data, surface string, own *vaultModels.Pledge, r *vaultModels.Resource, trial *models.Reward) {
	f.RewardSurface = "modal"
	if surface != "" {
		f.RewardSurface = reward.SurfaceOf(surface)
	}
	// Only an offer of the trial copy writes no-peers. The arm is a browser's,
	// and such a link may be opened in another one: the promise holds there
	// too.
	arm := nextstep.FromContext(ctx).Arm
	if f.RewardSurface == "no-peers" {
		arm = nextstep.ArmTreatment
	}
	switch {
	case trial != nil:
		f.Reason, f.Reward = vault.ReasonOwn, &reward.Status{State: reward.StateOf(trial, time.Now()), Reward: trial}
	case !claims.Paid(d):
		st, err := s.rewards.Status(ctx, u, d, reward.KindVault, reward.Ref{ResourceID: f.ResourceID})
		if err != nil {
			log.WithError(err).Warn("failed to read the vault reward")
		}
		f.Reward, f.Reason = st, vault.RewardReason(st, f.ResourceID, own, r, f.Required, arm)
	}
	if arm != nextstep.ArmControl {
		f.Space = newVaultSpace(f.Available, f.Total, f.Required, s.offers.VaultAbove)
	}
}

// saysWhy: the window's own words answer this refusal of a trial copy, with the
// numbers and the way on, better than an error does. A viewer who has taken the
// plan meanwhile gets their own space in it (none is read for the control group).
func (f *VaultPledgeAddForm) saysWhy(errKey string) bool {
	switch f.Reason {
	case vault.ReasonTooBig, vault.ReasonUsed, vault.ReasonPlan:
		return errKey == "vault.reward.unavailable" || errKey == "vault.reward.tooBig"
	case "":
		return f.Space != nil && errKey == "vault.reward.unavailable"
	}
	return false
}

func (s *Handler) prepareVaultButton(ctx context.Context, args *GetArgs) (*VaultButton, error) {
	vaultButton := &VaultButton{
		Funded: false,
	}

	// Get resource from vault using service
	resource, err := s.vault.GetResource(ctx, args.ID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get vault resource")
	}

	// If resource doesn't exist or not funded, return default
	if resource == nil || !resource.Funded {
		return vaultButton, nil
	}

	// Get user's pledge for this resource using service
	pledge, err := s.vault.GetPledge(ctx, args.User, resource)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get user pledge")
	}

	// If user has no pledge, return default
	if pledge == nil {
		return vaultButton, nil
	}

	// Set Funded to true only if both resource and pledge are funded
	if resource.Funded && pledge.Funded {
		vaultButton.Funded = true
	}

	return vaultButton, nil
}

// removedKey says a removal that gave no points back. A trial copy took none and
// is not to be had twice; one taken out before it was in has left its trial to
// the account, which the window offers again.
func (s *Handler) removedKey(ctx context.Context, u *auth.User, d *claims.Data, id string) string {
	st, err := s.rewards.Status(ctx, u, d, reward.KindVault, reward.Ref{ResourceID: id})
	switch {
	case err != nil:
		log.WithError(err).Warn("failed to read the vault reward")
		return "toast.removedFromVault"
	case st.Reward != nil:
		return "vault.reward.removed"
	case st.State == reward.StateAvailable && nextstep.FromContext(ctx).Arm != nextstep.ArmControl:
		return "toast.removedFromVault"
	}
	return ""
}

func (s *Handler) prepareVaultPledgeRemoveForm(c *gin.Context, args *GetArgs) (*VaultPledgeRemoveForm, error) {
	ctx := c.Request.Context()

	form := &VaultPledgeRemoveForm{
		FreezePeriod: s.vault.GetFreezePeriod(),
		ResourceID:   args.ID,
	}

	// Handle redirect from vault handler
	if c.Query("from") == "/vault/remove" {
		status := c.Query("status")
		if status == "error" {
			form.Status = "error"
			form.ErrKey = c.Query("err")
		} else if status == "success" {
			form.Status = "success"
			form.Removed = s.removedKey(ctx, args.User, claims.GetFromContext(c), args.ID)
		}
		return form, nil
	}

	// Get vault resource
	resource, err := s.vault.GetResource(ctx, args.ID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get vault resource")
	}

	// If resource doesn't exist, return form with nothing frozen
	if resource == nil {
		return form, nil
	}

	// Get user's pledge for this resource
	pledge, err := s.vault.GetPledge(ctx, args.User, resource)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get user pledge")
	}

	// If pledge doesn't exist, return form with nothing frozen
	if pledge == nil {
		return form, nil
	}

	form.FrozenFor = s.vault.FrozenFor(pledge)
	return form, nil
}
