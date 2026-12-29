// Package onboarding builds the checklist of steps shown to signed-in users on
// the home page: in the control arm to new accounts only (ActivationWindow), in
// treatment to an account of any age until nothing is left that it can do or
// the person hides the checklist.
//
// Why a checklist and not a post-signup wizard: most people register mid-task
// (the sign-in page usually has a return-url). An interstitial would interrupt
// the very thing the user signed up to do; a passive card on the home page
// costs them nothing and is still there when they come back.
//
// The tier does not decide who gets it, but two of the five steps are unusable
// on the free tier and render locked. Vault shows an upsell instead of
// contents, and while a free user can install the Stremio addon, webtor itself
// is not offered as a streaming backend — link_resolver.CheckAvailability
// returns nothing for unpaid users when requiresPayment is set, which is how
// the addon calls it. A try that is left opens its row (SetTries). See
// docs/onboarding.md.
package onboarding

import (
	"context"
	"time"

	"github.com/pkg/errors"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
)

// ActivationWindow bounds how long the checklist follows a new account in the
// control arm, which keeps the checklist as it was before the experiment: it
// expires, and no one is asked to dismiss it.
//
// Treatment has no window. Two marks stand in for it: User.OnboardingDoneAt
// (nothing left to do) and UserSettings.OnboardingHiddenAt (the person hid it).
// Both come with rows the request has read already, so an old account that is
// done or has hidden the checklist costs no more than the window did.
const ActivationWindow = 14 * 24 * time.Hour

// The checklist types live in models so services/web can carry them on
// Context for the navbar counter without importing this package back.
type (
	StepKey   = models.OnboardingStepKey
	Step      = models.OnboardingStep
	Checklist = models.OnboardingChecklist
)

const (
	StepAccount  StepKey = "account"
	StepLibrary  StepKey = "library"
	StepDiscover StepKey = "discover"
	StepVault    StepKey = "vault"
	StepStremio  StepKey = "stremio"
)

// Deliberately uncached. The obvious optimisation — a short lazymap TTL, as
// user_settings does — makes the checklist lie: the user completes a step and
// the card, the counter and the modal keep showing it outstanding until the
// entry expires. A checklist that does not tick when you tick it is worse than
// an extra query.
//
// The query is cheap to skip rather than cheap to cache, and the middleware
// (services/web.loadOnboarding) skips it with what the request has already
// read: in control for accounts past the activation window, in treatment for
// accounts with either mark. So this runs only for those the card may be shown
// to.
type Service struct {
	pg           *cs.PG
	vaultEnabled bool
	// trials is the storefront's promo plan: when it starts with a free
	// trial, locked rows invite the user to try the feature instead of
	// asking them to buy it sight unseen.
	trials TrialOffer
	// tries is what an account may still try without a plan. nil: nothing.
	tries Tries
}

// Try is what a free account may still try of the paid steps.
type Try struct {
	Titles             int // movies or episodes in Stremio
	VaultGB, VaultDays int // a copy in Vault: the largest torrent, 0 for none, and how long it is kept
}

// Tries reads what u, a free account, may still try.
type Tries func(ctx context.Context, u *auth.User, d *claims.Data) (Try, error)

// TrialOffer is the promo plan the checklist may invite to (offer.Service).
type TrialOffer interface {
	Promo() *offer.Offer
}

func New(pg *cs.PG, vaultEnabled bool, trials TrialOffer) *Service {
	return &Service{pg: pg, vaultEnabled: vaultEnabled, trials: trials}
}

// SetTries opens the paid rows to the accounts tries finds a try of them for.
func (s *Service) SetTries(tries Tries) { s.tries = tries }

// trialDays is the promo plan's trial, 0 without one (or without a catalog).
func (s *Service) trialDays() int {
	if s.trials == nil {
		return 0
	}
	if o := s.trials.Promo(); o != nil {
		return o.TrialDays
	}
	return 0
}

// Get returns the checklist for a signed-in user, or nil when it should not be
// rendered: no DB, unknown account, every step the user can actually complete
// is already done, or, in control only, an account older than ActivationWindow.
//
// With the progress read, nil in treatment means nothing is left that this
// account can do. That is when the done mark is written, once: from the next
// request on, the middleware sees it and does not call Get. The mark is for
// u.Tier, the stored tier; if that changed meanwhile, the next request decides
// anew.
//
// The tier does not decide visibility. It decides which steps are actionable
// and which render locked.
func (s *Service) Get(ctx context.Context, u *auth.User, d *claims.Data, arm string, now time.Time) (*Checklist, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, nil
	}
	p, err := models.GetOnboardingProgress(ctx, db, u.ID, s.vaultEnabled)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get onboarding progress")
	}
	if p == nil {
		return nil, nil
	}
	// Asked only when the answer can change the row. A failure is not "none":
	// that could leave nothing to do, and the mark below is for good.
	paid, try := PaidTier(d), Try{}
	if s.tries != nil && arm != nextstep.ArmControl && !paid && (!p.HasStremio || s.vaultEnabled && !p.HasVault) {
		if try, err = s.tries(ctx, u, d); err != nil {
			return nil, errors.Wrap(err, "failed to read what is left to try")
		}
	}
	days := s.trialDays()
	if arm != nextstep.ArmControl && claims.HadTrial(d) {
		days = 0 // the plan's trial is not given twice
	}
	cl := buildWithTries(p, s.vaultEnabled, paid, days, try, arm, now)
	if cl == nil && arm != nextstep.ArmControl {
		if err := models.MarkOnboardingDone(ctx, db, u.ID, u.Tier); err != nil {
			return nil, err
		}
	}
	return cl, nil
}

// Preview renders the checklist exactly as a freshly registered account of the
// given tier sees it: pristine progress, no database, no window and no marks.
// It exists for the dev-only `?onboarding=free|paid` override — the real
// resolver is useless for review on a developer's own account, which has every
// step done, so the card would be nil whatever the tier.
func (s *Service) Preview(paid bool, arm string, now time.Time) *Checklist {
	return build(&models.OnboardingProgress{CreatedAt: now}, s.vaultEnabled, paid, s.trialDays(), arm, now)
}

// paidOnlySteps are the steps a free account cannot complete, each only while it
// has no try of it left. Vault shows an
// upsell instead of contents, and while a free user can install the Stremio
// addon, webtor itself is not offered as a streaming backend —
// link_resolver.CheckAvailability returns nothing for unpaid users when
// requiresPayment is set, which is how the addon calls it.
var paidOnlySteps = map[StepKey]bool{
	StepVault:   true,
	StepStremio: true,
}

// stremioRow is the Stremio row as not yet done: the checklist and Next show
// the same one.
func stremioRow() Step {
	return Step{
		Key:      StepStremio,
		TitleKey: "onboarding.stremio.title",
		DescKey:  "onboarding.stremio.desc",
		CTAKey:   "onboarding.stremio.cta",
		Path:     "/profile",
		Fragment: "#stremio",
		// Fragment-bearing, so no async navigation.
		UmamiEvent: "onboarding-stremio",
	}
}

// build is what the progress decides, kept pure so it can be tested without a
// DB. In treatment nil must only ever mean that no step is left which the
// account can do: Get stores it.
func build(p *models.OnboardingProgress, vaultEnabled, paid bool, trialDays int, arm string, now time.Time) *Checklist {
	return buildWithTries(p, vaultEnabled, paid, trialDays, Try{}, arm, now)
}

// buildWithTries is build for an account with that left to try.
func buildWithTries(p *models.OnboardingProgress, vaultEnabled, paid bool, trialDays int, try Try, arm string, now time.Time) *Checklist {
	if arm == nextstep.ArmControl && now.Sub(p.CreatedAt) >= ActivationWindow {
		return nil
	}

	steps := []Step{
		{
			// Always done: the goal-gradient effect — a list that is already
			// underway gets finished more often than one starting at zero.
			// It is the only step without a destination; there is nothing
			// left to do about it.
			Key:      StepAccount,
			Done:     true,
			TitleKey: "onboarding.account.title",
			DescKey:  "onboarding.account.desc",
		},
		{
			Key:      StepLibrary,
			Done:     p.HasLibrary,
			TitleKey: "onboarding.library.title",
			DescKey:  "onboarding.library.desc",
			CTAKey:   "onboarding.library.cta",
			// "/lib/", not "/library" — the route group is /lib and the index
			// is registered on "/", so the trailing slash matters. Matches the
			// navbar link.
			Path:       "/lib/",
			Async:      true,
			UmamiEvent: "onboarding-library",
		},
		{
			Key:        StepDiscover,
			Done:       p.HasWatchlist,
			TitleKey:   "onboarding.discover.title",
			DescKey:    "onboarding.discover.desc",
			CTAKey:     "onboarding.discover.cta",
			Path:       "/discover",
			Async:      true,
			UmamiEvent: "onboarding-discover",
		},
	}

	// /vault is only routed when the Vault service is configured, so without
	// it this step would link to a 404. (The schema itself always exists —
	// web-ui creates it in migration 24.)
	if vaultEnabled {
		steps = append(steps, Step{
			Key:        StepVault,
			Done:       p.HasVault,
			TitleKey:   "onboarding.vault.title",
			DescKey:    "onboarding.vault.desc",
			CTAKey:     "onboarding.vault.cta",
			Path:       "/vault",
			Async:      true,
			UmamiEvent: "onboarding-vault",
		})
	}

	stremio := stremioRow()
	stremio.Done = p.HasStremio
	if paid {
		// Right after the account row for paying users: connecting the
		// addon is the strongest retention action we have measured, and
		// paid cohorts were converting to it WORSE than free ones with the
		// row parked last. For free users the row is locked and stays at
		// the end — a card that opens with a padlock reads as an advert.
		rest := append([]Step{stremio}, steps[1:]...)
		steps = append(steps[:1], rest...)
	} else {
		steps = append(steps, stremio)
	}

	// A step already done is never locked — the user demonstrably had access,
	// and greying out something they have finished would read as a bug.
	done := 0
	outstanding := 0
	for i := range steps {
		if steps[i].Done {
			done++
			continue
		}
		// With a try left it is an ordinary row, where the locked one stands.
		if try.Titles > 0 && steps[i].Key == StepStremio {
			steps[i].DescKey = "stremio.try.offer"
			steps[i].DescCount = try.Titles
			outstanding++
			continue
		}
		if try.VaultGB > 0 && steps[i].Key == StepVault {
			steps[i].TryGB, steps[i].TryDays = try.VaultGB, try.VaultDays
			outstanding++
			continue
		}
		if !paid && paidOnlySteps[steps[i].Key] {
			// A locked step points at /donate (or straight at the trial,
			// below) instead of its own section: following it to a page that
			// would only show another upsell is a detour. The link is
			// deliberately quiet in the template — the checklist is an
			// onboarding aid first and an upsell second.
			// Its own analytics event keeps upsell clicks separable from
			// genuine step completions.
			steps[i].Locked = true
			steps[i].Path = "/donate"
			steps[i].Fragment = ""
			steps[i].Async = true
			// The row keeps its PRO badge either way; only the invitation
			// changes. When a trial is configured the CTA leads with it —
			// "try it" outsells "buy it" for a feature the user has never
			// touched, and the 2026-09 cohort measure showed trial-first
			// payers retain at least as well as direct ones.
			steps[i].CTAKey = "onboarding.proCta"
			if trialDays > 0 {
				// "Try free for 7 days" starts the trial, through /trial
				// like every trial button (docs/offers.md) — not a detour
				// via /donate to find it there. A full page load: async
				// navigation cannot follow /trial's redirect to the
				// provider's checkout.
				steps[i].CTAKey = "offer.trialCta"
				steps[i].CTACount = trialDays
				steps[i].Path = offer.TrialPath(offer.FromOnboarding)
				steps[i].Async = false
			}
			steps[i].UmamiEvent = "onboarding-pro-" + string(steps[i].Key)
			continue
		}
		outstanding++
	}

	// Hide once nothing actionable is left. Locked steps are deliberately not
	// counted here: keeping the card alive on steps the user cannot complete
	// would turn a checklist into a permanent advert.
	if outstanding == 0 {
		return nil
	}

	// Total counts only what this user can actually complete. Including locked
	// steps would give a free account a target it can never reach — the counter
	// would stall at 2/5 and then the card would vanish, never showing done.
	return &Checklist{
		Steps: steps,
		Done:  done,
		Total: done + outstanding,
		Arm:   arm,
	}
}
