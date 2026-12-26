// Package reward is a paid feature an account tries free for a few days, on one
// content at a time: whether it is offered here, what an account's reward is
// now, and its start. How many tries, of how many days and how large, are the
// terms of the account's tier, from its claims. See docs/rewards.md.
package reward

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
)

const flag = "rewards"

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f, cli.BoolFlag{
		Name:   flag,
		Usage:  "offer free accounts a paid feature for a few days",
		EnvVar: "REWARDS",
	})
}

// Kind is what is tried: reward.kind, and by the same number the kind of the
// terms in the claims.
type Kind = models.RewardKind

const (
	KindVault   = models.RewardVault
	KindFilm    = models.RewardFilm
	KindStremio = models.RewardStremio
)

// Kinds are the kinds this build offers. A kind joins with its surface.
var Kinds = []Kind{KindVault, KindFilm, KindStremio}

// State is what a reward of a kind is for an account now, on a Ref.
type State string

const (
	StateNone      State = "none"      // nothing to say: not offered here, or a paid plan
	StateAvailable State = "available" // a try is left; for a guest, what a new account gets
	StatePending   State = "pending"   // on this content; its days do not run yet
	StateActive    State = "active"    // on this content
	StateUsed      State = "used"      // this content's try is over, or no tries are left
)

// Ref is what a try is on. Vault: the torrent. Film: the torrent and the item.
// Stremio: the title alone. The zero Ref asks about no content in particular.
type Ref struct{ ResourceID, ContentID string }

// has: r was taken for this content, both parts of it. The zero Ref has
// nothing: a banned reward has neither part and would match it.
func (f Ref) has(r *models.Reward) bool {
	return f != Ref{} && f == Ref{deref(r.ResourceID), deref(r.ContentID)}
}

func deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}

// Status is an account's reward of a kind on a Ref.
type Status struct {
	Kind      Kind
	State     State
	Resources int            // tries the terms give; 0 without terms
	Used      int            // tries this account and this address took
	Days      int            // the reward's own when there is one, else the terms'
	MaxGB     int            // the largest torrent; 0: none set, and the Vault then offers nothing
	Rate      uint64         // Mbit/s, as Days; 0: none set, and a film is then not offered
	Reward    *models.Reward // the account's own on this Ref; nil otherwise

	latest *models.Reward // the account's own of the kind, on any Ref; for Title
}

// keep makes r what the status is about, on the terms it was started on.
func (st *Status) keep(r *models.Reward) {
	st.Reward, st.State, st.Days, st.Rate = r, StateOf(r, time.Now()), r.Days, deref(r.Rate)
}

// ErrUnavailable: the account cannot start this reward (now, or any more).
var ErrUnavailable = errors.New("reward is not available")

// Surfaces are the places that offer a reward: the closed set of the surface
// property and log field.
var Surfaces = []string{"modal", "no-peers", "grace"}

// SurfaceOf bounds a client-supplied surface: one of Surfaces as is, anything
// else "other".
func SurfaceOf(v string) string {
	if slices.Contains(Surfaces, v) {
		return v
	}
	return "other"
}

// Service answers for every kind. The gate, open, is settled at start from
// the configuration; it closes only the offers, never what is started.
type Service struct {
	pg      *cs.PG
	offers  *offer.Service
	open    map[Kind]bool
	noTrial sync.Once
}

// New settles the gate and says at start which kinds are on and what keeps
// the others off, by configuration: the terms are the claims' to give.
// offers == nil means there is no catalog client. It never returns nil: a
// closed gate still reads what is started.
func New(c *cli.Context, pg *cs.PG, offers *offer.Service, vaultOn bool) *Service {
	s := &Service{pg: pg, offers: offers, open: map[Kind]bool{}}
	var on, off []string
	for _, k := range Kinds {
		m := missing(c, pg, offers)
		if k == KindVault && !vaultOn {
			m = append(m, "no Vault")
		}
		// The whole film at full speed is that window, only longer.
		if k == KindFilm && !c.Bool(common.GraceRulesEnabledFlag) {
			m = append(m, "GRACE_RULES_ENABLED")
		}
		s.open[k] = len(m) == 0
		if len(m) == 0 {
			on = append(on, k.String())
		} else {
			off = append(off, k.String()+": "+strings.Join(m, ", "))
		}
	}
	log.WithFields(log.Fields{"on": strings.Join(on, ", "), "off": strings.Join(off, "; ")}).Info("rewards")
	return s
}

// missing names what every kind needs and this instance lacks, by
// configuration.
func missing(c *cli.Context, pg *cs.PG, offers *offer.Service) []string {
	var m []string
	if !c.Bool(flag) {
		m = append(m, "REWARDS")
	}
	if offers == nil {
		m = append(m, "no catalog client (USE_PAYMENTS, WEBHOOK_SERVICE_HOST)")
	}
	if pg.Get() == nil {
		m = append(m, "no database")
	}
	if claims.NewClient(c) == nil {
		m = append(m, "no claims provider")
	}
	if auth.SharedAccount(c) {
		m = append(m, "per-user accounts (OVERRIDE_USER_EMAIL is set)")
	}
	return m
}

// offered: the gate is open, the account's tier has terms for the kind, and the
// promo plan has a trial to go on with when the free days end. Terms without a
// speed give a film nothing.
func (s *Service) offered(kind Kind, terms *proto.Trial) bool {
	if !s.open[kind] || terms == nil || kind == KindFilm && terms.GetRate() == 0 {
		return false
	}
	// Read before the promo plan: a catalog that arrives in between is not
	// one without a trial.
	loaded := s.offers.Catalog() != nil
	if offer.StartsTrial(s.offers.Promo()) {
		return true
	}
	if loaded {
		s.noTrial.Do(func() { log.Info("rewards: promo plan has no trial, offers hidden") })
	}
	return false
}

// Status is u's reward of the kind on ref. u is never nil (a guest is a user
// without an ID), d may be.
func (s *Service) Status(ctx context.Context, u *auth.User, d *claims.Data, kind Kind, ref Ref) (*Status, error) {
	db := s.pg.Get()
	if db == nil {
		return &Status{Kind: kind, State: StateNone}, nil
	}
	return s.status(ctx, db, u, d, kind, ref)
}

// status is Status read in db. The account's own reward goes before what
// closes the offers: what is started runs to its end, on the terms it was
// started on.
func (s *Service) status(ctx context.Context, db pg.DBI, u *auth.User, d *claims.Data, kind Kind, ref Ref) (*Status, error) {
	st := &Status{Kind: kind, State: StateNone}
	if claims.Paid(d) {
		return st, nil
	}
	terms := claims.TrialTerms(d, proto.TrialKind(kind))
	st.Resources, st.Days = int(terms.GetResources()), int(terms.GetDays())
	st.MaxGB, st.Rate = int(terms.GetMaxGb()), terms.GetRate()
	if u.HasAuth() {
		rs, err := models.GetKindRewards(ctx, db, u.ID, NormEmail(u.Email), kind)
		if err != nil {
			return nil, err
		}
		st.Used = len(rs)
		// One of another account with this address counts and is not shown.
		own := slices.DeleteFunc(rs, func(r models.Reward) bool { return r.UserID != u.ID })
		if len(own) > 0 {
			st.latest = &own[len(own)-1]
		}
		if i := slices.IndexFunc(own, func(r models.Reward) bool { return ref.has(&r) }); i >= 0 {
			st.keep(&own[i])
			return st, nil
		}
	}
	if !s.offered(kind, terms) {
		return st, nil
	}
	st.State = StateUsed
	if st.Used < st.Resources {
		st.State = StateAvailable
	}
	return st, nil
}

// StateOf is where a started reward is at now, whoever's it is: Status says
// none for an account on a paid plan.
func StateOf(r *models.Reward, now time.Time) State {
	switch {
	case r.EndsAt == nil:
		return StatePending
	case r.EndsAt.After(now):
		return StateActive
	default:
		return StateUsed
	}
}

// Start writes u's reward for ref in tx, the transaction of what the reward
// pays for. It locks the address first and counts after, in a statement of its
// own that sees what the lock waited for: two windows, and two accounts of one
// mailbox, take no more tries than the terms give. Everything is read in tx: an
// open transaction must not wait for another connection, or enough of them
// exhaust the pool. ErrUnavailable when Status is not available, and tx stays
// usable. A Vault reward's days start when its copy is in, any other's now. ctx
// is the request's: the next-steps bucket is taken from it.
func (s *Service) Start(ctx context.Context, tx *pg.Tx, u *auth.User, d *claims.Data, kind Kind, ref Ref) (*models.Reward, error) {
	if ref == (Ref{}) {
		return nil, errors.Errorf("reward: %s on nothing", kind)
	}
	if !u.HasAuth() {
		return nil, ErrUnavailable
	}
	email := NormEmail(u.Email)
	if err := models.AdvisoryXactLock(ctx, tx, "reward:"+email); err != nil {
		return nil, err
	}
	st, err := s.status(ctx, tx, u, d, kind, ref)
	if err != nil {
		return nil, err
	}
	if st.State != StateAvailable {
		return nil, ErrUnavailable
	}
	r := &models.Reward{UserID: u.ID, Kind: kind, EmailNorm: email, Days: st.Days}
	if ref.ResourceID != "" {
		r.ResourceID = &ref.ResourceID
	}
	if ref.ContentID != "" {
		r.ContentID = &ref.ContentID
	}
	if st.Rate > 0 {
		r.Rate = &st.Rate
	}
	if kind != KindVault {
		r.EndsAt = new(time.Now().Add(time.Duration(st.Days) * 24 * time.Hour))
	}
	if b := nextstep.FromContext(ctx).Bucket; b >= 0 {
		r.NxBucket = &b
	}
	if err := models.CreateReward(ctx, tx, r); err != nil {
		return nil, err
	}
	return r, nil
}

// NormEmail folds the addresses of one mailbox into one: case, spaces and the
// +tag for any domain, dots and googlemail.com for Gmail. It is only the key
// tries are counted by: no mail goes there.
func NormEmail(email string) string {
	email = strings.ToLower(strings.TrimSpace(email))
	local, domain, ok := strings.Cut(email, "@")
	if !ok {
		return email
	}
	if i := strings.Index(local, "+"); i > 0 {
		local = local[:i]
	}
	if domain == "gmail.com" || domain == "googlemail.com" {
		local, domain = strings.ReplaceAll(local, ".", ""), "gmail.com"
	}
	return local + "@" + domain
}
