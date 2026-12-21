package gift

import (
	"context"
	"slices"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
)

// withContext runs f with a cli context parsed from args, the runner's env
// for these flags cleared.
func withContext(t *testing.T, args []string, f func(c *cli.Context)) {
	t.Helper()
	for _, e := range []string{"FRIENDS_PASS", "CLAIMS_PROVIDER_SERVICE_HOST", "OVERRIDE_USER_EMAIL", "WEBHOOK_SERVICE_HOST", "USE_PAYMENTS"} {
		t.Setenv(e, "")
	}
	app := cli.NewApp()
	app.Flags = RegisterFlags(payments.RegisterFlags(claims.RegisterClientFlags(auth.RegisterFlags(nil))))
	app.Action = func(c *cli.Context) error {
		f(c)
		return nil
	}
	if err := app.Run(append([]string{"x"}, args...)); err != nil {
		t.Fatal(err)
	}
}

func TestGateNamesWhatIsMissing(t *testing.T) {
	for _, c := range []struct {
		args []string
		pass bool
		want []string
	}{
		{[]string{"--friends-pass", "--claims-provider-host", "cp"}, true, nil},
		{[]string{"--claims-provider-host", "cp"}, true, []string{"FRIENDS_PASS"}},
		{[]string{"--friends-pass", "--claims-provider-host", "cp"}, false, []string{"webhook host (WEBHOOK_SERVICE_HOST)"}},
		{[]string{"--friends-pass"}, true, []string{"claims provider"}},
		{[]string{"--friends-pass", "--claims-provider-host", "cp", "--override-user-email", "x@example.com"}, true, []string{"per-user accounts (OVERRIDE_USER_EMAIL is set)"}},
		// Nothing there: every gap is named, none hides another, in this order.
		{[]string{"--override-user-email", "x@example.com"}, false, []string{"FRIENDS_PASS", "webhook host (WEBHOOK_SERVICE_HOST)", "claims provider", "per-user accounts (OVERRIDE_USER_EMAIL is set)"}},
	} {
		var pass *payments.PassClient
		if c.pass {
			pass = payments.NewPassWith("http://webhook.test")
		}
		var got []string
		withContext(t, c.args, func(cc *cli.Context) { got = missing(cc, pass) })
		if !slices.Equal(got, c.want) {
			t.Errorf("%v pass=%v: missing = %q, want %q", c.args, c.pass, got, c.want)
		}
	}
}

// A closed gate is said once at start; /gift then answers "unavailable".
func TestClosedGateIsSaidAtStart(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	pass := payments.NewPassWith("http://webhook.test")
	newGifts := func(args []string, offers *offer.Service) *Gifts {
		hook.Reset()
		var g *Gifts
		withContext(t, args, func(c *cli.Context) { g = New(c, pass, offers) })
		return g
	}

	g := newGifts([]string{"--claims-provider-host", "cp"}, offer.New(nil, nil))
	if e := hook.AllEntries(); len(e) != 1 || e[0].Level != log.InfoLevel ||
		e[0].Message != "friends pass is off: /gift answers unavailable, no giver block or announce" ||
		e[0].Data["missing"] != "FRIENDS_PASS" {
		t.Errorf("closed gate log: %+v", e)
	}
	if g.On() || g.Giving() {
		t.Errorf("closed gate: On=%v Giving=%v", g.On(), g.Giving())
	}

	// Several gaps: one log line, the names joined with ", ".
	newGifts(nil, offer.New(nil, nil))
	if e := hook.AllEntries(); len(e) != 1 || e[0].Data["missing"] != "FRIENDS_PASS, claims provider" {
		t.Errorf("several gaps log: %+v", e)
	}

	open := []string{"--friends-pass", "--claims-provider-host", "cp"}
	g = newGifts(open, nil)
	if e := hook.AllEntries(); len(e) != 1 || e[0].Level != log.InfoLevel ||
		e[0].Message != "friends pass: no catalog client (USE_PAYMENTS), giver block and announce hidden" {
		t.Errorf("no catalog client log: %+v", e)
	}
	if !g.On() || g.Giving() {
		t.Errorf("no catalog client: On=%v Giving=%v", g.On(), g.Giving())
	}

	g = newGifts(open, offer.New(nil, nil))
	if e := hook.AllEntries(); len(e) != 0 {
		t.Errorf("open gate with a catalog client logs: %+v", e)
	}
	if !g.On() || !g.Giving() {
		t.Errorf("open gate: On=%v Giving=%v", g.On(), g.Giving())
	}

	var none *Gifts
	if none.On() || none.Giving() {
		t.Error("nil Gifts must be off")
	}
}

// A loaded catalog without friends_pass is said once per process, not per read.
func TestCatalogWithoutTheKeyWarnsOnce(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	g := giving(&payments.Catalog{Tiers: tiers()}, true)
	for range 2 {
		if cat, fp := g.catalog(); cat == nil || fp != nil {
			t.Fatalf("catalog() = %v, %v", cat, fp)
		}
	}
	var warns int
	for _, e := range hook.AllEntries() {
		if e.Level == log.WarnLevel && e.Message == "friends pass: the catalog has no friends_pass, giver block and announce hidden" {
			warns++
		}
	}
	if warns != 1 {
		t.Errorf("%d warnings, want 1", warns)
	}

	// Not loaded is not "no key": nothing to warn about.
	hook.Reset()
	if cat, fp := giving(&payments.Catalog{Tiers: tiers()}, false).catalog(); cat != nil || fp != nil {
		t.Errorf("not loaded: catalog() = %v, %v", cat, fp)
	}
	if e := hook.AllEntries(); len(e) != 0 {
		t.Errorf("not loaded logs: %+v", e)
	}
}

type fakeSource struct{ c *payments.Catalog }

func (f fakeSource) Catalog(context.Context) (*payments.Catalog, error) { return f.c, nil }

func tiers() []payments.Tier {
	return []payments.Tier{{TierID: 1, Name: "bronze"}, {TierID: 2, Name: "silver"}, {TierID: 3, Name: "gold"}}
}

// giving is an open gate over cat, loaded or not.
func giving(cat *payments.Catalog, load bool) *Gifts {
	s := offer.New(fakeSource{cat}, nil)
	if load {
		s.Refresh(context.Background())
	}
	return &Gifts{pass: payments.NewPassWith("http://webhook.test"), offers: s, now: func() time.Time { return now }}
}
