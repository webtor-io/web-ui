package reward

import (
	"context"
	"slices"
	"strings"
	"sync"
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
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
)

const (
	testResource  = "4000000000000000000000000000000000000001"
	otherResource = "4000000000000000000000000000000000000002"
)

// open are the flags of an instance where nothing closes the gate.
var open = []string{"--rewards", "--grace-rules-enabled", "--claims-provider-host", "cp"}

// without is open less one flag.
func without(flag string) []string {
	return slices.DeleteFunc(slices.Clone(open), func(a string) bool { return a == flag })
}

// terms are what the claims of a free account say of the kind: vault up to 20
// GB, any other at 50 Mbit/s, for 3 days.
func terms(kind Kind, resources uint32) *proto.Trial {
	t := &proto.Trial{Kind: proto.TrialKind(kind), Resources: resources, Days: 3}
	if kind == KindVault {
		t.MaxGb = new(uint32(20))
	} else {
		t.Rate = new(uint64(50))
	}
	return t
}

var (
	free    = claimstest.Free(terms(KindVault, 1))
	noTerms = claimstest.Free()
	// A plan says none even if somebody gives its tier terms.
	paid = &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 2, Name: "silver"}}, Claims: free.Claims}
	here = Ref{ResourceID: testResource}
)

// The stored kinds are the kinds of the terms, number by number and by name: a
// kind added on one side only fails here.
func TestKindsAreTheTermsKinds(t *testing.T) {
	for n, name := range proto.TrialKind_name {
		if n == 0 {
			continue
		}
		if got := "TRIAL_KIND_" + strings.ToUpper(Kind(n).String()); got != name {
			t.Errorf("kind %d is %s here and %s in the terms", n, got, name)
		}
	}
}

// withContext runs f with a cli context parsed from args, the runner's env
// for these flags cleared.
func withContext(t *testing.T, args []string, f func(c *cli.Context)) {
	t.Helper()
	for _, e := range []string{"REWARDS", "GRACE_RULES_ENABLED", "CLAIMS_PROVIDER_SERVICE_HOST", "OVERRIDE_USER_EMAIL"} {
		t.Setenv(e, "")
	}
	app := cli.NewApp()
	app.Flags = RegisterFlags(common.RegisterFlags(claims.RegisterClientFlags(auth.RegisterFlags(nil))))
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

// newOpen is a service nothing closes.
func newOpen(t *testing.T, db *pg.DB) *Service {
	t.Helper()
	return newService(t, open, pgtest.CS(t, db), promo(7), true)
}

// add writes a reward of u's under the address.
func add(t *testing.T, db *pg.DB, u *auth.User, email string, r models.Reward) {
	t.Helper()
	r.UserID, r.EmailNorm = u.ID, NormEmail(email)
	if r.Days == 0 {
		r.Days = 3
	}
	if err := models.CreateReward(context.Background(), db, &r); err != nil {
		t.Fatal(err)
	}
}

func in(d time.Duration) *time.Time { return new(time.Now().Add(d)) }

// start is Start as the pledge calls it, in a transaction of its own.
func start(ctx context.Context, s *Service, db *pg.DB, u *auth.User, d *claims.Data, kind Kind, ref Ref) (r *models.Reward, err error) {
	err = db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		r, err = s.Start(ctx, tx, u, d, kind, ref)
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
	for in, want := range map[string]string{"modal": "modal", "no-peers": "no-peers", "grace": "grace", "": "other", "profile": "other", "Modal": "other"} {
		if got := SurfaceOf(in); got != want {
			t.Errorf("SurfaceOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// One line at start says what is on and names every gap of what is off.
func TestNewSaysWhichRewardsAreOn(t *testing.T) {
	const catalog = "no catalog client (USE_PAYMENTS, WEBHOOK_SERVICE_HOST)"
	const shared = "per-user accounts (OVERRIDE_USER_EMAIL is set)"
	const all = "REWARDS, " + catalog + ", no database, no claims provider, " + shared
	for _, c := range []struct {
		name    string
		args    []string
		noOffer bool
		noDB    bool
		noVault bool
		on, off string
	}{
		{name: "open", args: open, on: "vault, film, stremio"},
		{name: "no flag", args: without("--rewards"), off: "vault: REWARDS; film: REWARDS; stremio: REWARDS"},
		{name: "no vault", args: open, noVault: true, on: "film, stremio", off: "vault: no Vault"},
		{name: "no window", args: without("--grace-rules-enabled"), on: "vault, stremio", off: "film: GRACE_RULES_ENABLED"},
		{name: "no catalog", args: open, noOffer: true, off: "vault: " + catalog + "; film: " + catalog + "; stremio: " + catalog},
		{name: "no database", args: open, noDB: true, off: "vault: no database; film: no database; stremio: no database"},
		{name: "no claims", args: open[:2], off: "vault: no claims provider; film: no claims provider; stremio: no claims provider"},
		{name: "one account", args: append([]string{"--override-user-email", "x@example.com"}, open...), off: "vault: " + shared + "; film: " + shared + "; stremio: " + shared},
		// Nothing there: no gap hides another.
		{name: "nothing", args: []string{"--override-user-email", "x@example.com"}, noOffer: true, noDB: true, noVault: true,
			off: "vault: " + all + ", no Vault; film: " + all + ", GRACE_RULES_ENABLED; stremio: " + all},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &cs.PG{}
			if !c.noDB {
				p = pgtest.CS(t, pgtest.Start(t))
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

func TestStatus(t *testing.T) {
	type want struct {
		state   State
		used    int
		reward  bool
		noTerms bool
	}
	on := func(id string, ends *time.Time) *models.Reward {
		return &models.Reward{Kind: KindVault, ResourceID: &id, EndsAt: ends}
	}
	none := want{state: StateNone}
	for _, c := range []struct {
		name    string
		args    []string
		offers  *offer.Service
		noVault bool
		guest   bool
		claims  *claims.Data
		own     *models.Reward
		alias   *models.Reward // taken by another account with the same address
		want    want
	}{
		{name: "free", want: want{state: StateAvailable}},
		{name: "a guest", guest: true, want: want{state: StateAvailable}},
		{name: "on a plan", claims: paid, want: want{state: StateNone, noTerms: true}},
		{name: "on a plan, its reward active", claims: paid, own: on(testResource, in(time.Hour)), want: want{state: StateNone, noTerms: true}},
		{name: "no claims", claims: &claims.Data{}, want: want{state: StateNone, noTerms: true}},
		{name: "no terms", claims: noTerms, want: want{state: StateNone, noTerms: true}},
		{name: "a guest, no terms", guest: true, claims: noTerms, want: want{state: StateNone, noTerms: true}},
		{name: "no flag", args: without("--rewards"), want: none},
		{name: "a guest, no flag", guest: true, args: without("--rewards"), want: none},
		{name: "no Vault", noVault: true, want: none},
		{name: "no trial", offers: promo(0), want: none},
		{name: "catalog not loaded", offers: unloaded(7), want: none},
		{name: "its mailbox took it on another account, here", alias: on(testResource, in(time.Hour)), want: want{state: StateUsed, used: 1}},
		{name: "running on another torrent", own: on(otherResource, in(time.Hour)), want: want{state: StateUsed, used: 1}},
		{name: "pending", own: on(testResource, nil), want: want{state: StatePending, used: 1, reward: true}},
		{name: "active", own: on(testResource, in(time.Hour)), want: want{state: StateActive, used: 1, reward: true}},
		{name: "over", own: on(testResource, in(-time.Hour)), want: want{state: StateUsed, used: 1, reward: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := pgtest.Start(t)
			u, other := addUser(t, db, "a.b+x@googlemail.com"), addUser(t, db, "ab@gmail.com")
			if c.own != nil {
				add(t, db, u, u.Email, *c.own)
			}
			if c.alias != nil {
				add(t, db, other, other.Email, *c.alias)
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
			if c.guest {
				u = &auth.User{}
			}
			s := newService(t, args, pgtest.CS(t, db), offers, !c.noVault)
			st, err := s.Status(context.Background(), u, d, KindVault, here)
			if err != nil {
				t.Fatal(err)
			}
			if st.Kind != KindVault || st.State != c.want.state || st.Used != c.want.used || (st.Reward != nil) != c.want.reward {
				t.Errorf("status %+v, want %+v", st, c.want)
			}
			if c.want.noTerms {
				if st.Resources != 0 || st.Days != 0 || st.MaxGB != 0 {
					t.Errorf("status %+v, want no terms", st)
				}
			} else if st.Resources != 1 || st.Days != 3 || st.MaxGB != 20 || st.Rate != 0 {
				t.Errorf("status %+v, want one try of 3 days, 20 GB, no rate", st)
			}
		})
	}
}

// What is started runs on what it was started on, whatever the terms say now
// and whatever closes the offers.
func TestStatusKeepsTheStartedTerms(t *testing.T) {
	db := pgtest.Start(t)
	p := pgtest.CS(t, db)
	u := addUser(t, db, "a@example.com")
	id, rate := testResource, uint64(40)
	add(t, db, u, u.Email, models.Reward{Kind: KindVault, ResourceID: &id, EndsAt: in(time.Hour), Days: 5, Rate: &rate})
	for name, c := range map[string]struct {
		args   []string
		offers *offer.Service
		d      *claims.Data
	}{
		"other terms":                 {open, promo(7), free},
		"no terms":                    {open, promo(7), noTerms},
		"no terms, no flag, no trial": {without("--rewards"), promo(0), noTerms},
		"no terms, no catalog at all": {open, nil, noTerms},
	} {
		s := newService(t, c.args, p, c.offers, true)
		st, err := s.Status(context.Background(), u, c.d, KindVault, here)
		if err != nil {
			t.Fatal(err)
		}
		if st.State != StateActive || st.Days != 5 || st.Rate != 40 || st.Reward == nil {
			t.Errorf("%s: %+v, want active for 5 days at 40", name, st)
		}
	}
}

// A film is played fast by the free window alone: without the window its try would
// be spent on nothing, so it is neither offered nor started. A copy in the Vault
// has nothing to do with the window.
func TestFilmNeedsTheWindow(t *testing.T) {
	db := pgtest.Start(t)
	d := claimstest.Free(terms(KindVault, 1), terms(KindFilm, 1))
	file := Ref{testResource, "file"}
	for _, c := range []struct {
		name        string
		args        []string
		film, vault State
	}{
		{"no window", without("--grace-rules-enabled"), StateNone, StateAvailable},
		{"the window", open, StateAvailable, StateAvailable},
	} {
		s := newService(t, c.args, pgtest.CS(t, db), promo(7), true)
		u := addUser(t, db, strings.ReplaceAll(c.name, " ", "")+"@example.com")
		for kind, want := range map[Kind]State{KindFilm: c.film, KindVault: c.vault} {
			ref := here
			if kind == KindFilm {
				ref = file
			}
			if st, err := s.Status(context.Background(), u, d, kind, ref); err != nil || st.State != want {
				t.Errorf("%s: %s is %+v, %v; want %s", c.name, kind, st, err, want)
			}
		}
		_, err := start(context.Background(), s, db, u, d, KindFilm, file)
		if want := c.film == StateAvailable; (err == nil) != want || err != nil && !errors.Is(err, ErrUnavailable) || (len(rewardsOf(t, db, u)) == 1) != want {
			t.Errorf("%s: a start gives %v, rows %+v", c.name, err, rewardsOf(t, db, u))
		}
	}
}

// Terms that name no speed have nothing to play a film at.
func TestFilmNeedsARate(t *testing.T) {
	db := pgtest.Start(t)
	s := newOpen(t, db)
	u := addUser(t, db, "a@example.com")
	file := Ref{testResource, "file"}
	noRate := terms(KindFilm, 1)
	noRate.Rate = nil
	d := claimstest.Free(noRate)
	for name, who := range map[string]*auth.User{"account": u, "guest": {}} {
		if st, err := s.Status(context.Background(), who, d, KindFilm, file); err != nil || st.State != StateNone {
			t.Errorf("%s: %+v, %v; want none", name, st, err)
		}
	}
	if _, err := start(context.Background(), s, db, u, d, KindFilm, file); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a start: %v, want ErrUnavailable", err)
	}
	if rs := rewardsOf(t, db, u); len(rs) != 0 {
		t.Errorf("rows %+v, want none", rs)
	}
}

// Tries are counted by the account and its address, whoever took them, a kind
// apart from another.
func TestStatusCountsTries(t *testing.T) {
	db := pgtest.Start(t)
	s := newOpen(t, db)
	twice := claimstest.Free(terms(KindVault, 2))
	one, two := otherResource, "4000000000000000000000000000000000000003"
	vault := func(id string) models.Reward {
		return models.Reward{Kind: KindVault, ResourceID: &id, EndsAt: in(-time.Hour)}
	}
	film := vault(one)
	film.Kind = KindFilm
	for n, c := range []struct {
		name  string
		own   []models.Reward
		alias []models.Reward
		state State
		used  int
	}{
		{"none", nil, nil, StateAvailable, 0},
		{"one", []models.Reward{vault(one)}, nil, StateAvailable, 1},
		{"one of another kind", []models.Reward{vault(one), film}, nil, StateAvailable, 1},
		{"two", []models.Reward{vault(one), vault(two)}, nil, StateUsed, 2},
		{"one and an alias's", []models.Reward{vault(one)}, []models.Reward{vault(two)}, StateUsed, 2},
	} {
		name := string(rune('a' + n))
		u, alias := addUser(t, db, name+"@example.com"), addUser(t, db, name+"+1@example.com")
		for _, r := range c.own {
			add(t, db, u, u.Email, r)
		}
		for _, r := range c.alias {
			add(t, db, alias, alias.Email, r)
		}
		st, err := s.Status(context.Background(), u, twice, KindVault, here)
		if err != nil {
			t.Fatal(err)
		}
		if st.State != c.state || st.Used != c.used || st.Resources != 2 || st.Reward != nil {
			t.Errorf("%s: %+v, want %s, %d of 2 used", c.name, st, c.state, c.used)
		}
	}
}

// A try is on one content: another file of the torrent is not it, and a
// question about nothing in particular finds nothing, a banned one, which is on
// nothing any more, included.
func TestStatusIsAboutThisContent(t *testing.T) {
	db := pgtest.Start(t)
	s := newOpen(t, db)
	u, banned := addUser(t, db, "a@example.com"), addUser(t, db, "b@example.com")
	id, file, title := testResource, "file", "title"
	add(t, db, u, u.Email, models.Reward{Kind: KindFilm, ResourceID: &id, ContentID: &file, EndsAt: in(time.Hour)})
	add(t, db, u, u.Email, models.Reward{Kind: KindStremio, ContentID: &title, EndsAt: in(time.Hour)})
	add(t, db, banned, banned.Email, models.Reward{Kind: KindFilm, EndsAt: in(-time.Hour)})
	d := claimstest.Free(terms(KindFilm, 1), terms(KindStremio, 1))
	for _, c := range []struct {
		name  string
		u     *auth.User
		kind  Kind
		ref   Ref
		state State
		found bool
	}{
		{"this file", u, KindFilm, Ref{id, file}, StateActive, true},
		{"another file", u, KindFilm, Ref{id, "other"}, StateUsed, false},
		{"the file of another torrent", u, KindFilm, Ref{otherResource, file}, StateUsed, false},
		{"the torrent alone", u, KindFilm, Ref{ResourceID: id}, StateUsed, false},
		{"nothing in particular", u, KindFilm, Ref{}, StateUsed, false},
		{"nothing in particular, banned", banned, KindFilm, Ref{}, StateUsed, false},
		{"the title", u, KindStremio, Ref{ContentID: title}, StateActive, true},
		{"the title with a torrent", u, KindStremio, Ref{id, title}, StateUsed, false},
	} {
		st, err := s.Status(context.Background(), c.u, d, c.kind, c.ref)
		if err != nil {
			t.Fatal(err)
		}
		if st.State != c.state || (st.Reward != nil) != c.found || st.Used != 1 {
			t.Errorf("%s: %+v, want %s, found %v", c.name, st, c.state, c.found)
		}
	}
}

// A guest has no rows to read, and an account on a plan has none that matter:
// not even a broken table fails them.
func TestStatusReadsRewardsOfFreeAccountsOnly(t *testing.T) {
	db := pgtest.Start(t)
	exec(t, db, `ALTER TABLE reward RENAME TO gone`)
	s := newOpen(t, db)
	account := &auth.User{ID: uuid.NewV4()}
	if st, err := s.Status(context.Background(), &auth.User{}, free, KindVault, here); err != nil || st.State != StateAvailable {
		t.Errorf("a guest: %+v, %v", st, err)
	}
	if st, err := s.Status(context.Background(), account, paid, KindVault, here); err != nil || st.State != StateNone {
		t.Errorf("paid: %+v, %v", st, err)
	}
	if st, err := s.Status(context.Background(), account, nil, KindVault, here); err != nil || st.State != StateNone {
		t.Errorf("no claims: %+v, %v", st, err)
	}
	if _, err := s.Status(context.Background(), account, free, KindVault, here); err == nil {
		t.Error("an account whose rewards cannot be read must be an error, not none")
	}
}

// No database is a configuration, not a failure.
func TestStatusWithoutADatabase(t *testing.T) {
	s := newService(t, open, &cs.PG{}, promo(7), true)
	for name, u := range map[string]*auth.User{"account": {ID: uuid.NewV4()}, "guest": {}} {
		if st, err := s.Status(context.Background(), u, free, KindVault, here); err != nil || st.State != StateNone {
			t.Errorf("%s: %+v, %v", name, st, err)
		}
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
			if _, err := s.Status(context.Background(), u, free, KindVault, here); err != nil {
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
	s := newOpen(t, db)
	bg := context.Background()
	bucket := func(v int) *int { return &v }
	d := claimstest.Free(terms(KindVault, 1), terms(KindFilm, 1))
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
		r, err := start(c.ctx, s, db, u, d, KindVault, here)
		if err != nil {
			t.Fatalf("%s: %v", c.email, err)
		}
		rs := rewardsOf(t, db, u)
		if len(rs) != 1 || rs[0].RewardID != r.RewardID {
			t.Fatalf("%s: rows %+v, want the one started, %+v", c.email, rs, r)
		}
		got := rs[0]
		if got.Kind != KindVault || got.ResourceID == nil || *got.ResourceID != testResource || got.ContentID != nil || got.EndsAt != nil ||
			got.Days != 3 || got.Rate != nil || got.EmailNorm != NormEmail(c.email) || time.Since(got.StartedAt).Abs() > time.Minute {
			t.Errorf("%s: %+v", c.email, got)
		}
		if (got.NxBucket == nil) != (c.want == nil) || c.want != nil && *got.NxBucket != *c.want {
			t.Errorf("%s: bucket %v, want %v", c.email, got.NxBucket, c.want)
		}
		if st, err := s.Status(bg, u, d, KindVault, here); err != nil || st.State != StatePending {
			t.Errorf("%s: %+v, %v; want pending", c.email, st, err)
		}
		if _, err := start(bg, s, db, u, d, KindVault, here); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s again: %v, want ErrUnavailable", c.email, err)
		}
	}

	// Another kind is another try, and its days run from the start.
	u := addUser(t, db, "film@example.com")
	if _, err := start(bg, s, db, u, d, KindVault, here); err != nil {
		t.Fatal(err)
	}
	r, err := start(bg, s, db, u, d, KindFilm, Ref{testResource, "file"})
	if err != nil {
		t.Fatal(err)
	}
	rs := rewardsOf(t, db, u)
	if len(rs) != 2 || rs[1].RewardID != r.RewardID {
		t.Fatalf("rows %+v, want the vault's and the film's", rs)
	}
	if got := rs[1]; got.EndsAt == nil || time.Until(*got.EndsAt)-72*time.Hour > time.Minute || time.Until(*got.EndsAt)-72*time.Hour < -time.Minute ||
		*got.ResourceID != testResource || got.ContentID == nil || *got.ContentID != "file" || got.Days != 3 || got.Rate == nil || *got.Rate != 50 {
		t.Errorf("film: %+v, want 3 days from now at 50 on the file", got)
	}
	// A title alone leaves no torrent behind, not an empty one.
	if r, err := start(bg, s, db, u, claimstest.Free(terms(KindStremio, 1)), KindStremio, Ref{ContentID: "title"}); err != nil || r.ResourceID != nil || *r.ContentID != "title" {
		t.Errorf("stremio: %+v, %v", r, err)
	}
}

func TestStartRefuses(t *testing.T) {
	db := pgtest.Start(t)
	s := newOpen(t, db)
	ctx := context.Background()
	for _, email := range []string{"ab@gmail.com", "a.b+1@example.com"} {
		if _, err := start(ctx, s, db, addUser(t, db, email), free, KindVault, here); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name    string
		u       *auth.User
		d       *claims.Data
		ref     Ref
		unavail bool
	}{
		{"an address that took it", addUser(t, db, "a.b+1@gmail.com"), free, here, true},
		{"an address that took it, not Gmail", addUser(t, db, "a.b+2@example.com"), free, here, true},
		{"paid", addUser(t, db, "paid@example.com"), paid, here, true},
		{"no claims", addUser(t, db, "nil@example.com"), nil, here, true},
		{"no terms", addUser(t, db, "terms@example.com"), noTerms, here, true},
		{"on nothing", addUser(t, db, "none@example.com"), free, Ref{}, false},
	} {
		if _, err := start(ctx, s, db, c.u, c.d, KindVault, c.ref); err == nil || errors.Is(err, ErrUnavailable) != c.unavail {
			t.Errorf("%s: %v, want an error, unavailable %v", c.name, err, c.unavail)
		}
		if rs := rewardsOf(t, db, c.u); len(rs) != 0 {
			t.Errorf("%s: rows %+v", c.name, rs)
		}
	}
	if _, err := start(ctx, s, db, &auth.User{}, free, KindVault, here); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a guest: %v, want ErrUnavailable", err)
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
		if _, err := s.Start(ctx, tx, u, free, KindVault, here); err != nil {
			return err
		}
		for name, ref := range map[string]Ref{"here": here, "elsewhere": {ResourceID: otherResource}} {
			if _, err := s.Start(ctx, tx, u, free, KindVault, ref); !errors.Is(err, ErrUnavailable) {
				t.Errorf("the second, %s: %v, want ErrUnavailable", name, err)
			}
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

// Two accounts of one mailbox at once: the second waits for the first, sees its
// row and is refused, and its transaction goes on.
func TestStartIsOncePerMailboxUnderARace(t *testing.T) {
	db := pgtest.Start(t)
	s := newOpen(t, db)
	one, two := addUser(t, db, "a+1@example.com"), addUser(t, db, "a+2@example.com")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	second := make(chan error, 1)
	err := db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		if _, err := s.Start(ctx, tx, one, free, KindVault, here); err != nil {
			return err
		}
		go func() {
			second <- db.RunInTransaction(ctx, func(tx *pg.Tx) error {
				if _, err := s.Start(ctx, tx, two, free, KindVault, here); !errors.Is(err, ErrUnavailable) {
					return errors.Errorf("the second start: %v, want ErrUnavailable", err)
				}
				_, err := tx.Exec(`SELECT 1`)
				return errors.Wrap(err, "after the refusal")
			})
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
	if err := <-second; err != nil {
		t.Error(err)
	}
	if a, b := rewardsOf(t, db, one), rewardsOf(t, db, two); len(a) != 1 || len(b) != 0 {
		t.Errorf("rows %+v and %+v, want the first's one", a, b)
	}
}

// Starts at once take as many tries as the terms give, and one content takes
// one.
func TestStartGivesAsManyAsTheTerms(t *testing.T) {
	db := pgtest.Start(t)
	s := newOpen(t, db)
	twice := claimstest.Free(terms(KindVault, 2))
	for name, c := range map[string]struct {
		refs []Ref
		want int
	}{
		"three torrents":     {[]Ref{here, {ResourceID: otherResource}, {ResourceID: "third"}}, 2},
		"one torrent, twice": {[]Ref{here, here}, 1},
	} {
		u := addUser(t, db, name+"@example.com")
		errs := make([]error, len(c.refs))
		var wg sync.WaitGroup
		for i, ref := range c.refs {
			wg.Go(func() { _, errs[i] = start(context.Background(), s, db, u, twice, KindVault, ref) })
		}
		wg.Wait()
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
			} else if !errors.Is(err, ErrUnavailable) {
				t.Errorf("%s: %v, want ErrUnavailable", name, err)
			}
		}
		if rs := rewardsOf(t, db, u); ok != c.want || len(rs) != c.want {
			t.Errorf("%s: %d started, rows %+v; want %d", name, ok, rs, c.want)
		}
	}
}

func TestStateOf(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	at := func(d time.Duration) *time.Time { e := now.Add(d); return &e }
	for _, c := range []struct {
		ends *time.Time
		want State
	}{{nil, StatePending}, {at(time.Second), StateActive}, {at(0), StateUsed}, {at(-time.Second), StateUsed}} {
		if got := StateOf(&models.Reward{EndsAt: c.ends}, now); got != c.want {
			t.Errorf("ends %v: %q, want %q", c.ends, got, c.want)
		}
	}
}
