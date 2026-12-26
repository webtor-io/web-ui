package reward

import "github.com/webtor-io/web-ui/services/claims"

// EndCTA is the button after a reward's free days (templates/partials/reward/
// end_cta.html): the promo plan's trial, or /donate for an account that had
// its trial.
type EndCTA struct {
	Kind string // the kind's name, for the events
	// From is the surface, one of offer.FromRewardEnd*.
	From string
	// Former: free, and the trial is spent, so nothing on the button is free.
	Former bool
	// LinkPatreon: Patreon can be linked here, so the hint offers it.
	LinkPatreon bool
}

// SetPatreonLink says whether Patreon can be linked on this instance
// (patreonlink.Enabled). It needs the claims, which are built after the
// template manager; called before the servers start, hence no lock.
func (s *Service) SetPatreonLink(on bool) { s.linkPatreon = on }

// Helper exposes the end of a reward to templates: rewardEnd.
type Helper struct{ s *Service }

func NewHelper(s *Service) *Helper { return &Helper{s: s} }

// RewardEnd: {{ template "reward/end-cta" (withContext $ (rewardEnd $.Claims "vault" "reward-end-vault")) }}
func (h *Helper) RewardEnd(d *claims.Data, kind, from string) EndCTA {
	return EndCTA{Kind: kind, From: from, Former: !claims.Paid(d) && claims.HadTrial(d), LinkPatreon: h.s.linkPatreon}
}
