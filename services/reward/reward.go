// Package reward is a paid feature an account uses free for a few days, once:
// whether it is offered here, what an account's reward is now, and its start.
// See docs/rewards.md.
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
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/lazymap"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
)

const (
	flag = "rewards"
	// kindsTimeout bounds one read of reward_kind. No longer than the
	// no-seeders card waits (freeCopyTimeout, jobs/scripts/action.go): the
	// read does not hear its visitor's deadline.
	kindsTimeout = 3 * time.Second
)

// kindsTTL: how soon a page sees a change of reward_kind. A var for the test.
var kindsTTL = time.Minute

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f, cli.BoolFlag{
		Name:   flag,
		Usage:  "offer free accounts a paid feature for a few days, once",
		EnvVar: "REWARDS",
	})
}

// Kind is a reward_kind row's key.
type Kind string

// KindVault keeps one torrent in the Vault.
const KindVault Kind = "vault"

// Kinds are the kinds this code knows. The table is read by these keys: a
// kind without a row is named at start, not lost.
var Kinds = []Kind{KindVault}

// State is what a reward of a kind is for an account now.
type State string

const (
	StateNone      State = "none"      // not offered: anonymous, paid, off here, or the address had one
	StateAvailable State = "available" // can be started
	StatePending   State = "pending"   // started, its days do not run yet
	StateActive    State = "active"
	StateEnded     State = "ended"
)

// Status is an account's reward of a kind. Days and MaxGB are what the kind
// gives, filled for an anonymous visitor too.
type Status struct {
	Kind   Kind
	State  State
	Days   int
	MaxGB  int            // the largest torrent; 0 when the kind takes none
	Reward *models.Reward // nil when the account never started one, or is on a paid plan
}

// ErrUnavailable: the account cannot start this reward (now, or any more).
var ErrUnavailable = errors.New("reward is not available")

// Surfaces are the places that offer a reward: the closed set of the surface
// property and log field.
var Surfaces = []string{"modal", "no-peers"}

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
	cache   *lazymap.LazyMap[map[Kind]models.RewardKind]
	noTrial sync.Once
	// linkPatreon: see SetPatreonLink.
	linkPatreon bool
}

// New settles the gate and says at start which kinds are on and what keeps
// the others off. offers == nil means there is no catalog client. It never
// returns nil: a closed gate still reads what is started.
func New(c *cli.Context, pg *cs.PG, offers *offer.Service, vaultOn bool) *Service {
	s := &Service{
		pg:     pg,
		offers: offers,
		open:   map[Kind]bool{},
		cache:  lazymap.New[map[Kind]models.RewardKind](&lazymap.Config{Expire: kindsTTL}),
	}
	var rows map[Kind]models.RewardKind
	if db := pg.Get(); db != nil {
		var err error
		if rows, err = s.kinds(context.Background(), db); err != nil {
			log.WithError(err).Warn("rewards: failed to read reward_kind at start")
		}
	}
	var on, off []string
	for _, k := range Kinds {
		m := missing(c, pg, offers)
		if k == KindVault && !vaultOn {
			m = append(m, "no Vault")
		}
		s.open[k] = len(m) == 0
		// rows is nil when the table was not read: that is no reason.
		if r, ok := rows[k]; rows != nil && !ok {
			m = append(m, "no row in reward_kind")
		} else if ok && !r.Enabled {
			m = append(m, "disabled in reward_kind")
		}
		if len(m) == 0 {
			on = append(on, string(k))
		} else {
			off = append(off, string(k)+": "+strings.Join(m, ", "))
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

// kinds is reward_kind by key, read once per kindsTTL. A failed read is not
// kept.
func (s *Service) kinds(ctx context.Context, db pg.DBI) (map[Kind]models.RewardKind, error) {
	return s.cache.Get("", func() (map[Kind]models.RewardKind, error) {
		// Others wait for this read: a visitor who leaves must not fail it.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), kindsTimeout)
		defer cancel()
		return readKinds(ctx, db)
	})
}

func readKinds(ctx context.Context, db pg.DBI) (map[Kind]models.RewardKind, error) {
	ks, err := models.GetRewardKinds(ctx, db)
	if err != nil {
		return nil, err
	}
	m := make(map[Kind]models.RewardKind, len(ks))
	for _, k := range ks {
		m[Kind(k.Kind)] = k
	}
	return m, nil
}

// offered: the gate is open, the kind's row is enabled, and the promo plan
// has a trial to go on with when the free days end.
func (s *Service) offered(k models.RewardKind) bool {
	if !s.open[Kind(k.Kind)] || !k.Enabled {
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

// Offered: the kind is offered on this deployment now. For a page whose
// visitor has no account yet.
func (s *Service) Offered(ctx context.Context, kind Kind) (bool, error) {
	db := s.pg.Get()
	if db == nil {
		return false, nil
	}
	ks, err := s.kinds(ctx, db)
	return err == nil && s.offered(ks[kind]), err
}

// Status is u's reward of the kind. u is never nil (an anonymous visitor is a
// user without an ID), d may be.
func (s *Service) Status(ctx context.Context, u *auth.User, d *claims.Data, kind Kind) (*Status, error) {
	db := s.pg.Get()
	if db == nil {
		return &Status{Kind: kind, State: StateNone}, nil
	}
	ks, err := s.kinds(ctx, db)
	if err != nil {
		return nil, err
	}
	return s.status(ctx, db, u, d, kind, ks[kind])
}

func (s *Service) status(ctx context.Context, db pg.DBI, u *auth.User, d *claims.Data, kind Kind, k models.RewardKind) (*Status, error) {
	st := &Status{Kind: kind, State: StateNone, Days: k.Days}
	if k.MaxGB != nil {
		st.MaxGB = *k.MaxGB
	}
	if !u.HasAuth() || claims.Paid(d) {
		return st, nil
	}
	rs, err := models.GetUserRewards(ctx, db, u.ID)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(rs, func(r models.Reward) bool { return r.Kind == string(kind) }); i >= 0 {
		st.Reward = &rs[i]
	}
	if st.Reward != nil {
		st.State = StateOf(st.Reward, time.Now())
		return st, nil
	}
	if !s.offered(k) {
		return st, nil
	}
	taken, err := models.RewardKindsTakenByEmail(ctx, db, NormEmail(u.Email))
	if err != nil {
		return nil, err
	}
	if !slices.Contains(taken, string(kind)) {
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
		return StateEnded
	}
}

// Start writes u's reward for the resource in db, the transaction of what the
// reward pays for, and reads there too, reward_kind past the cache: an open
// transaction must not wait for another connection, its own or that of a page
// loading the kinds, or enough of them exhaust the pool. ErrUnavailable when
// Status is not available or a parallel start won; the latter has aborted the
// transaction. ctx is the request's: the next-steps bucket is taken from it.
func (s *Service) Start(ctx context.Context, db pg.DBI, u *auth.User, d *claims.Data, kind Kind, resourceID string) (*models.Reward, error) {
	if resourceID == "" {
		return nil, errors.Errorf("reward: %s needs a resource", kind)
	}
	ks, err := readKinds(ctx, db)
	if err != nil {
		return nil, err
	}
	st, err := s.status(ctx, db, u, d, kind, ks[kind])
	if err != nil {
		return nil, err
	}
	if st.State != StateAvailable {
		return nil, ErrUnavailable
	}
	r := &models.Reward{UserID: u.ID, Kind: string(kind), ResourceID: &resourceID, EmailNorm: NormEmail(u.Email)}
	if b := nextstep.FromContext(ctx).Bucket; b >= 0 {
		r.NxBucket = &b
	}
	if err := models.CreateReward(ctx, db, r); errors.Is(err, models.ErrRewardTaken) {
		return nil, ErrUnavailable
	} else if err != nil {
		return nil, err
	}
	return r, nil
}

// NormEmail folds the addresses of one mailbox into one: case, spaces and the
// +tag for any domain, dots and googlemail.com for Gmail. It is only the key
// of "once per address": no mail goes there.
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
