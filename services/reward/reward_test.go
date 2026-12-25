package reward

import (
	"context"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
)

const testResource = "4000000000000000000000000000000000000001"

// open are the flags of an instance where nothing closes the gate.
var open = []string{"--rewards", "--claims-provider-host", "cp"}

var (
	free = &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 0, Name: "free"}}}
	paid = &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 2, Name: "silver"}}}
)

// withContext runs f with a cli context parsed from args, the runner's env
// for these flags cleared.
func withContext(t *testing.T, args []string, f func(c *cli.Context)) {
	t.Helper()
	for _, e := range []string{"REWARDS", "CLAIMS_PROVIDER_SERVICE_HOST", "OVERRIDE_USER_EMAIL"} {
		t.Setenv(e, "")
	}
	app := cli.NewApp()
	app.Flags = RegisterFlags(claims.RegisterClientFlags(auth.RegisterFlags(nil)))
	app.Action = func(c *cli.Context) error {
		f(c)
		return nil
	}
	if err := app.Run(append([]string{"x"}, args...)); err != nil {
		t.Fatal(err)
	}
}

func newService(t *testing.T, args []string, p *cs.PG, offers *offer.Service, vaultOn bool) *Service {
	t.Helper()
	var s *Service
	withContext(t, args, func(c *cli.Context) { s = New(c, p, offers, vaultOn) })
	return s
}

type source struct{ cat *payments.Catalog }

func (s source) Catalog(context.Context) (*payments.Catalog, error) { return s.cat, nil }

// promo is a loaded catalog whose promo plan has trialDays of trial.
func promo(trialDays int) *offer.Service {
	o := unloaded(trialDays)
	o.Refresh(context.Background())
	return o
}

func unloaded(trialDays int) *offer.Service {
	rate := int64(50)
	return offer.New(source{&payments.Catalog{
		Tiers:  []payments.Tier{{TierID: 2, Name: "silver", DownloadRate: &rate}},
		Prices: []payments.Price{{TierID: 2, TierName: "silver", PeriodDays: 30, IsPromo: true, TrialDays: trialDays}},
	}}, func(tier string, _ int, _ bool) string { return "https://checkout.example/" + tier })
}

func addUser(t *testing.T, db *pg.DB, email string) *auth.User {
	t.Helper()
	u := &auth.User{Email: email}
	if _, err := db.QueryOne(pg.Scan(&u.ID), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, email); err != nil {
		t.Fatal(err)
	}
	return u
}

func exec(t *testing.T, db *pg.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func rewardsOf(t *testing.T, db *pg.DB, u *auth.User) []models.Reward {
	t.Helper()
	rs, err := models.GetUserRewards(context.Background(), db, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// start is Start as the pledge calls it, in a transaction of its own.
func start(ctx context.Context, s *Service, db *pg.DB, u *auth.User, d *claims.Data, resourceID string) (r *models.Reward, err error) {
	err = db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		r, err = s.Start(ctx, tx, u, d, KindVault, resourceID)
		return err
	})
	return r, err
}

func TestNormEmail(t *testing.T) {
	for in, want := range map[string]string{
		" Foo.Bar+news@Gmail.COM ":       "foobar@gmail.com",
		"f.o.o@googlemail.com":           "foo@gmail.com",
		"A.B+c@example.com":              "a.b@example.com",
		"a.b+c+d@example.com":            "a.b@example.com",
		"X.Y+z@privaterelay.appleid.com": "x.y@privaterelay.appleid.com",
		"a.b@gmail.com.example.com":      "a.b@gmail.com.example.com",
		// Nothing before the tag: not one mailbox for all of them.
		"+x@example.com": "+x@example.com",
		"+x@gmail.com":   "+x@gmail.com",
		"no-at+sign":     "no-at+sign",
	} {
		if got := NormEmail(in); got != want {
			t.Errorf("NormEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSurfaceOf(t *testing.T) {
	for in, want := range map[string]string{"modal": "modal", "no-peers": "no-peers", "": "other", "profile": "other", "Modal": "other"} {
		if got := SurfaceOf(in); got != want {
			t.Errorf("SurfaceOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// One line at start says what is on and names every gap of what is off.
func TestNewSaysWhichRewardsAreOn(t *testing.T) {
	const catalog = "no catalog client (USE_PAYMENTS, WEBHOOK_SERVICE_HOST)"
	const shared = "per-user accounts (OVERRIDE_USER_EMAIL is set)"
	for _, c := range []struct {
		name    string
		args    []string
		noOffer bool
		noDB    bool
		noVault bool
		sql     string
		on, off string
	}{
		{name: "open", args: open, on: "vault"},
		{name: "no flag", args: open[1:], off: "vault: REWARDS"},
		{name: "no vault", args: open, noVault: true, off: "vault: no Vault"},
		{name: "no catalog", args: open, noOffer: true, off: "vault: " + catalog},
		{name: "no database", args: open, noDB: true, off: "vault: no database"},
		{name: "no claims", args: open[:1], off: "vault: no claims provider"},
		{name: "one account", args: append([]string{"--override-user-email", "x@example.com"}, open...), off: "vault: " + shared},
		{name: "disabled", args: open, sql: `UPDATE reward_kind SET enabled = false`, off: "vault: disabled in reward_kind"},
		{name: "no row", args: open, sql: `DELETE FROM reward_kind`, off: "vault: no row in reward_kind"},
		// Nothing there: no gap hides another.
		{name: "nothing", args: []string{"--override-user-email", "x@example.com"}, noOffer: true, noDB: true, noVault: true,
			off: "vault: REWARDS, " + catalog + ", no database, no claims provider, " + shared + ", no Vault"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &cs.PG{}
			if !c.noDB {
				db := pgtest.Start(t)
				if c.sql != "" {
					exec(t, db, c.sql)
				}
				p = pgtest.CS(t, db)
				p.Get() // the connection logs a line of its own on macOS
			}
			offers := promo(7)
			if c.noOffer {
				offers = nil
			}
			hook := logtest.NewGlobal()
			defer hook.Reset()
			newService(t, c.args, p, offers, !c.noVault)
			es := hook.AllEntries()
			if len(es) != 1 || es[0].Level != log.InfoLevel || es[0].Message != "rewards" {
				t.Fatalf("log: %+v, want one info line", es)
			}
			if es[0].Data["on"] != c.on || es[0].Data["off"] != c.off {
				t.Errorf("on %q off %q, want on %q off %q", es[0].Data["on"], es[0].Data["off"], c.on, c.off)
			}
		})
	}
}

// An unreadable table is a failure, not a kind that is off.
func TestNewDoesNotCallAFailedReadOff(t *testing.T) {
	db := pgtest.Start(t)
	exec(t, db, `ALTER TABLE reward_kind RENAME TO gone`)
	p := pgtest.CS(t, db)
	p.Get()
	hook := logtest.NewGlobal()
	defer hook.Reset()
	newService(t, open, p, promo(7), true)
	es := hook.AllEntries()
	if len(es) != 2 || es[0].Level != log.WarnLevel || es[0].Message != "rewards: failed to read reward_kind at start" ||
		es[1].Message != "rewards" || es[1].Data["on"] != "vault" || es[1].Data["off"] != "" {
		t.Errorf("log: %+v", es)
	}
}

func TestStatus(t *testing.T) {
	const own = "ab@gmail.com"
	startedBy := func(ends string) string {
		return `INSERT INTO reward (user_id, kind, ends_at, email_norm) SELECT user_id, 'vault', ` + ends + `, 'ab@gmail.com' FROM "user" WHERE email = 'ab@gmail.com'`
	}
	for _, c := range []struct {
		name    string
		args    []string
		offers  *offer.Service
		noVault bool
		anon    bool
		claims  *claims.Data
		sql     string
		want    State
		reward  bool
		offered bool
	}{
		{name: "free, all open", want: StateAvailable, offered: true},
		{name: "anonymous", anon: true, want: StateNone, offered: true},
		{name: "paid", claims: paid, want: StateNone, offered: true},
		{name: "paid, its reward active", claims: paid, sql: startedBy(`now() + interval '1 hour'`), want: StateNone, offered: true},
		{name: "no flag", args: open[1:], want: StateNone},
		{name: "no vault", noVault: true, want: StateNone},
		{name: "disabled", sql: `UPDATE reward_kind SET enabled = false`, want: StateNone},
		{name: "no trial", offers: promo(0), want: StateNone},
		{name: "catalog not loaded", offers: unloaded(7), want: StateNone},
		{name: "a gmail alias took it", sql: `INSERT INTO reward (user_id, kind, email_norm) SELECT user_id, 'vault', 'ab@gmail.com' FROM "user" WHERE email = 'a.b+x@googlemail.com'`,
			want: StateNone, offered: true},
		{name: "pending", sql: startedBy(`NULL`), want: StatePending, reward: true, offered: true},
		{name: "active", sql: startedBy(`now() + interval '1 hour'`), want: StateActive, reward: true, offered: true},
		{name: "ended", sql: startedBy(`now() - interval '1 hour'`), want: StateEnded, reward: true, offered: true},
		// What is started runs to its end, whatever closes the offer.
		{name: "active, no flag", args: open[1:], offers: promo(0), sql: startedBy(`now() + interval '1 hour'`), want: StateActive, reward: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := pgtest.Start(t)
			ctx := context.Background()
			u := addUser(t, db, own)
			addUser(t, db, "a.b+x@googlemail.com")
			if c.sql != "" {
				exec(t, db, c.sql)
			}
			args, offers, d := c.args, c.offers, c.claims
			if args == nil {
				args = open
			}
			if offers == nil {
				offers = promo(7)
			}
			if d == nil {
				d = free
			}
			if c.anon {
				u, d = &auth.User{}, nil
			}
			s := newService(t, args, pgtest.CS(t, db), offers, !c.noVault)
			st, err := s.Status(ctx, u, d, KindVault)
			if err != nil {
				t.Fatal(err)
			}
			if st.Kind != KindVault || st.State != c.want || st.Days != 3 || st.MaxGB != 20 || (st.Reward != nil) != c.reward {
				t.Errorf("status %+v, want %s with 3 days, 20 GB, reward %v", st, c.want, c.reward)
			}
			if ok, err := s.Offered(ctx, KindVault); err != nil || ok != c.offered {
				t.Errorf("offered %v, %v; want %v", ok, err, c.offered)
			}
		})
	}
}

// An anonymous visitor has no rows to read, and an account on a plan has none
// that matter: not even a broken table fails them.
func TestStatusReadsRewardsOfFreeAccountsOnly(t *testing.T) {
	db := pgtest.Start(t)
	exec(t, db, `ALTER TABLE reward RENAME TO gone`)
	s := newService(t, open, pgtest.CS(t, db), promo(7), true)
	if st, err := s.Status(context.Background(), &auth.User{}, nil, KindVault); err != nil || st.State != StateNone || st.Days != 3 {
		t.Errorf("anonymous: %+v, %v", st, err)
	}
	if st, err := s.Status(context.Background(), &auth.User{ID: uuid.NewV4()}, paid, KindVault); err != nil || st.State != StateNone || st.Days != 3 {
		t.Errorf("paid: %+v, %v", st, err)
	}
	if _, err := s.Status(context.Background(), &auth.User{ID: uuid.NewV4()}, free, KindVault); err == nil {
		t.Error("an account whose rewards cannot be read must be an error, not none")
	}
}

// No database is a configuration, not a failure.
func TestStatusWithoutADatabase(t *testing.T) {
	s := newService(t, open, &cs.PG{}, promo(7), true)
	if st, err := s.Status(context.Background(), &auth.User{ID: uuid.NewV4()}, free, KindVault); err != nil || st.State != StateNone {
		t.Errorf("status: %+v, %v", st, err)
	}
	if ok, err := s.Offered(context.Background(), KindVault); ok || err != nil {
		t.Errorf("offered: %v, %v", ok, err)
	}
}

// The switch in reward_kind: a running process sees it when kindsTTL is over,
// a start at once.
func TestKindsAreReadOncePerMinute(t *testing.T) {
	db := pgtest.Start(t)
	u := addUser(t, db, "a@example.com")
	p := pgtest.CS(t, db)
	s := newService(t, open, p, promo(7), true)
	ttl := kindsTTL
	defer func() { kindsTTL = ttl }()
	if ttl > time.Minute {
		t.Errorf("the kinds are kept for %s, docs/rewards.md promises a minute", ttl)
	}
	kindsTTL = 50 * time.Millisecond
	short := newService(t, open, p, promo(7), true)
	state := func(s *Service) State {
		t.Helper()
		st, err := s.Status(context.Background(), u, free, KindVault)
		if err != nil {
			t.Fatal(err)
		}
		return st.State
	}
	for _, s := range []*Service{s, short} {
		if got := state(s); got != StateAvailable {
			t.Fatalf("before: %s", got)
		}
	}
	exec(t, db, `UPDATE reward_kind SET enabled = false`)
	if got := state(s); got != StateAvailable {
		t.Errorf("within the minute: %s, want the kinds read before", got)
	}
	if _, err := start(context.Background(), s, db, u, free, testResource); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a start within the minute: %v, want ErrUnavailable", err)
	}
	for deadline := time.Now().Add(5 * time.Second); state(short) != StateNone; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a running service never read the kinds again")
		}
	}
}

// The read of the kinds is shared, so it outlives the visitor who caused it.
func TestKindsAreReadForAVisitorWhoLeft(t *testing.T) {
	s := newService(t, open, pgtest.CS(t, pgtest.Start(t)), promo(7), true)
	s.cache.Drop("") // New has read them
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, err := s.Offered(ctx, KindVault); !ok || err != nil {
		t.Errorf("offered %v, %v", ok, err)
	}
}

// The no-seeders card waits for a visitor's reads for 3 s (docs/warmup.md), and
// the read of the kinds does not hear the visitor's deadline: its own is no longer.
func TestKindsDoNotOutwaitTheCard(t *testing.T) {
	db := pgtest.Start(t)
	s := newService(t, open, pgtest.CS(t, db), promo(7), true)
	s.cache.Drop("") // New has read them
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Close() }()
	if _, err := tx.Exec(`LOCK TABLE reward_kind IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	if _, err := s.Offered(context.Background(), KindVault); err == nil {
		t.Error("the kinds were read from a locked table")
	}
	if d := time.Since(begin); d > 4*time.Second {
		t.Errorf("waited %s for the kinds, want 3 s", d)
	}
}

func TestStatusSaysOnceThatThePromoPlanHasNoTrial(t *testing.T) {
	db := pgtest.Start(t)
	u := addUser(t, db, "a@example.com")
	p := pgtest.CS(t, db)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	for name, c := range map[string]struct {
		offers *offer.Service
		want   int
	}{"no trial": {promo(0), 1}, "not loaded": {unloaded(0), 0}} {
		s := newService(t, open, p, c.offers, true)
		hook.Reset()
		for range 3 {
			if _, err := s.Status(context.Background(), u, free, KindVault); err != nil {
				t.Fatal(err)
			}
		}
		n := 0
		for _, e := range hook.AllEntries() {
			if e.Level == log.InfoLevel && e.Message == "rewards: promo plan has no trial, offers hidden" {
				n++
			}
		}
		if n != c.want {
			t.Errorf("%s: %d lines, want %d", name, n, c.want)
		}
	}
}

func TestStart(t *testing.T) {
	db := pgtest.Start(t)
	s := newService(t, open, pgtest.CS(t, db), promo(7), true)
	bg := context.Background()
	bucket := func(v int) *int { return &v }
	for _, c := range []struct {
		email string
		ctx   context.Context
		want  *int
	}{
		{"Bucket.0@gmail.com", nextstep.WithAssignment(bg, nextstep.Assignment{Bucket: 0, Arm: nextstep.ArmControl}), bucket(0)},
		{"b42@example.com", nextstep.WithAssignment(bg, nextstep.Assignment{Bucket: 42, Arm: nextstep.ArmTreatment}), bucket(42)},
		{"none@example.com", bg, nil},
	} {
		u := addUser(t, db, c.email)
		r, err := start(c.ctx, s, db, u, free, testResource)
		if err != nil {
			t.Fatalf("%s: %v", c.email, err)
		}
		rs := rewardsOf(t, db, u)
		if len(rs) != 1 || rs[0].RewardID != r.RewardID {
			t.Fatalf("%s: rows %+v, want the one started, %+v", c.email, rs, r)
		}
		got := rs[0]
		if got.Kind != "vault" || got.ResourceID == nil || *got.ResourceID != testResource || got.EndsAt != nil ||
			got.EmailNorm != NormEmail(c.email) || time.Since(got.StartedAt).Abs() > time.Minute {
			t.Errorf("%s: %+v", c.email, got)
		}
		if (got.NxBucket == nil) != (c.want == nil) || c.want != nil && *got.NxBucket != *c.want {
			t.Errorf("%s: bucket %v, want %v", c.email, got.NxBucket, c.want)
		}
		if st, err := s.Status(bg, u, free, KindVault); err != nil || st.State != StatePending {
			t.Errorf("%s: %+v, %v; want pending", c.email, st, err)
		}
		if _, err := start(bg, s, db, u, free, testResource); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s again: %v, want ErrUnavailable", c.email, err)
		}
	}
}

func TestStartRefuses(t *testing.T) {
	db := pgtest.Start(t)
	s := newService(t, open, pgtest.CS(t, db), promo(7), true)
	ctx := context.Background()
	for _, email := range []string{"ab@gmail.com", "a.b+1@example.com"} {
		if _, err := start(ctx, s, db, addUser(t, db, email), free, testResource); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name     string
		u        *auth.User
		d        *claims.Data
		resource string
		unavail  bool
	}{
		{"an address that took it", addUser(t, db, "a.b+1@gmail.com"), free, testResource, true},
		{"an address that took it, not Gmail", addUser(t, db, "a.b+2@example.com"), free, testResource, true},
		{"paid", addUser(t, db, "paid@example.com"), paid, testResource, true},
		{"no claims", addUser(t, db, "nil@example.com"), nil, testResource, true},
		{"no resource", addUser(t, db, "none@example.com"), free, "", false},
	} {
		if _, err := start(ctx, s, db, c.u, c.d, c.resource); err == nil || errors.Is(err, ErrUnavailable) != c.unavail {
			t.Errorf("%s: %v, want an error, unavailable %v", c.name, err, c.unavail)
		}
		if rs := rewardsOf(t, db, c.u); len(rs) != 0 {
			t.Errorf("%s: rows %+v", c.name, rs)
		}
	}
	if _, err := start(ctx, s, db, &auth.User{}, nil, testResource); !errors.Is(err, ErrUnavailable) {
		t.Errorf("anonymous: %v, want ErrUnavailable", err)
	}
}

// Start reads and writes in the caller's transaction, never on a connection of
// its own: a second one there sees the first and leaves the transaction
// usable, and a rollback takes the reward with it.
func TestStartStaysInTheTransaction(t *testing.T) {
	db := pgtest.Start(t)
	p := pgtest.CS(t, db)
	s := newService(t, open, p, promo(7), true)
	u := addUser(t, db, "a@example.com")
	if err := p.Get().Close(); err != nil { // the service's own pool: any read there fails
		t.Fatal(err)
	}
	ctx := context.Background()
	boom := errors.New("boom")
	err := db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		if _, err := s.Start(ctx, tx, u, free, KindVault, testResource); err != nil {
			return err
		}
		if _, err := s.Start(ctx, tx, u, free, KindVault, testResource); !errors.Is(err, ErrUnavailable) {
			t.Errorf("the second: %v, want ErrUnavailable", err)
		}
		if _, err := tx.Exec(`SELECT 1`); err != nil {
			t.Errorf("the second start broke the transaction: %v", err)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if rs := rewardsOf(t, db, u); len(rs) != 0 {
		t.Errorf("after the rollback: %+v", rs)
	}
}

// Two tabs at once: the second does not see the first one's row, waits for it
// on the unique index and is refused like any later start.
func TestStartIsOncePerAccountUnderARace(t *testing.T) {
	db := pgtest.Start(t)
	s := newService(t, open, pgtest.CS(t, db), promo(7), true)
	u := addUser(t, db, "a@example.com")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	second := make(chan error, 1)
	err := db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		if _, err := s.Start(ctx, tx, u, free, KindVault, testResource); err != nil {
			return err
		}
		go func() {
			_, err := start(ctx, s, db, u, free, testResource)
			second <- err
		}()
		for waiting := 0; waiting == 0; time.Sleep(5 * time.Millisecond) {
			if _, err := db.QueryOneContext(ctx, pg.Scan(&waiting),
				`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`); err != nil {
				return errors.Wrap(err, "the second start never waited")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, ErrUnavailable) {
		t.Errorf("the second: %v, want ErrUnavailable", err)
	}
	if rs := rewardsOf(t, db, u); len(rs) != 1 {
		t.Errorf("rows %+v, want one", rs)
	}
}

func TestStateOf(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	at := func(d time.Duration) *time.Time { e := now.Add(d); return &e }
	for _, c := range []struct {
		ends *time.Time
		want State
	}{{nil, StatePending}, {at(time.Second), StateActive}, {at(0), StateEnded}, {at(-time.Second), StateEnded}} {
		if got := StateOf(&models.Reward{EndsAt: c.ends}, now); got != c.want {
			t.Errorf("ends %v: %q, want %q", c.ends, got, c.want)
		}
	}
}
