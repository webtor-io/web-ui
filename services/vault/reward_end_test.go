package vault

import (
	"context"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
)

// oldCopy is newFreeEnv whose reward on publicHash is over and, unless funded,
// already without its funding.
func oldCopy(t *testing.T, funded bool) *passEnv {
	t.Helper()
	e := newFreeEnv(t)
	e.rewardPledge(t, e.u, publicHash)
	e.arrived(t, 4*24*time.Hour)
	e.endReward(t)
	if !funded {
		e.settle(t, "over", 0, 1)
	}
	return e
}

// The end is offered while there is something to keep and a trial that keeps
// it: the days are over, the account's own pledge lost its funding, the copy is
// in the Vault and not deleted yet.
func TestLoadRewardEnd(t *testing.T) {
	const week = 7 * 24 * time.Hour
	trial := &offer.Offer{Tier: "silver", TrialDays: 7, HasVault: true, VaultPoints: 1}
	load := func(t *testing.T, e *passEnv, promo *offer.Offer) *RewardEnd {
		t.Helper()
		got, err := LoadRewardEnd(context.Background(), e.db, e.u.ID, promo, week, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	t.Run("still funded", func(t *testing.T) {
		if got := load(t, oldCopy(t, true), trial); got != nil {
			t.Errorf("%+v, want nothing before the funding is taken off", got)
		}
	})

	e := oldCopy(t, false)
	offered := func(when string) {
		t.Helper()
		got := load(t, e, trial)
		if got == nil {
			t.Fatalf("%s: nothing offered", when)
		}
		if want := e.resource(t).ExpiredAt.Add(week); got.ResourceID != publicHash || got.Name != "n" || !got.KeptUntil.Equal(want) {
			t.Errorf("%s: %+v, want %s kept until %v", when, got, publicHash, want)
		}
	}
	offered("over")

	// An older one with nothing to offer does not hide it: one that still runs,
	// and one that is over with no copy in the Vault.
	if _, err := e.db.Exec(`INSERT INTO reward (user_id, kind, resource_id, email_norm, days, started_at, ends_at)
		SELECT user_id, kind, '` + privateHash + `', email_norm, days, started_at - interval '1 day', now() + interval '1 hour' FROM reward`); err != nil {
		t.Fatal(err)
	}
	offered("beside one that runs")
	e.endReward(t)
	offered("beside one without a copy")
	if _, err := e.db.Exec(`DELETE FROM reward WHERE resource_id = ?`, privateHash); err != nil {
		t.Fatal(err)
	}

	for name, promo := range map[string]*offer.Offer{
		"no catalog":           nil,
		"no trial":             {Tier: "silver", HasVault: true, VaultPoints: 1},
		"a plan without Vault": {Tier: "silver", TrialDays: 7},
	} {
		if got := load(t, e, promo); got != nil {
			t.Errorf("%s: %+v, want nothing", name, got)
		}
	}
	if load(t, e, &offer.Offer{Tier: "silver", TrialDays: 7, HasVault: true}) == nil {
		t.Error("an unlimited plan keeps any copy, nothing offered")
	}

	for _, c := range []struct{ name, do, undo string }{
		{"the days run", `UPDATE reward SET ends_at = now() + interval '1 hour'`, `UPDATE reward SET ends_at = now() - interval '1 hour'`},
		{"the days have not started", `UPDATE reward SET ends_at = NULL`, `UPDATE reward SET ends_at = now() - interval '1 hour'`},
		{"another kind", `UPDATE reward SET kind = 'another'`, `UPDATE reward SET kind = 'vault'`},
		{"the plan's points are not enough", `UPDATE vault.pledge SET amount = 2`, `UPDATE vault.pledge SET amount = 1`},
		{"an older pledge takes the points",
			`INSERT INTO vault.pledge (user_id, resource_id, amount, funded, created_at) SELECT user_id, '` + privateHash + `', 1, false, now() - interval '1 year' FROM reward`,
			`DELETE FROM vault.pledge WHERE resource_id = '` + privateHash + `'`},
		{"the copy is due for deletion", `UPDATE vault.resource SET expired_at = now() - interval '169 hours'`, `UPDATE vault.resource SET expired_at = now()`},
		{"the copy is gone", `UPDATE vault.resource SET vaulted = false`, `UPDATE vault.resource SET vaulted = true`},
		{"somebody else pays for it", `UPDATE vault.resource SET expired = false, expired_at = NULL, funded = true`, `UPDATE vault.resource SET expired = true, expired_at = now(), funded = false`},
		{"banned", `UPDATE reward SET resource_id = NULL`, `UPDATE reward SET resource_id = '` + publicHash + `'`},
		{"the pledge is removed", `DELETE FROM vault.pledge`, ``},
		{"the resource is removed", `DELETE FROM vault.resource`, ``},
	} {
		if _, err := e.db.Exec(c.do); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := load(t, e, trial); got != nil {
			t.Errorf("%s: %+v, want nothing", c.name, got)
		}
		if c.undo == "" {
			continue
		}
		if _, err := e.db.Exec(c.undo); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		offered("after " + c.name)
	}
}

type trialCatalog struct{}

func (trialCatalog) Catalog(context.Context) (*payments.Catalog, error) {
	points := int64(50)
	return &payments.Catalog{
		Tiers:  []payments.Tier{{TierID: 2, Name: "silver", VaultPoints: &points}},
		Prices: []payments.Price{{TierID: 2, TierName: "silver", PeriodDays: 30, IsPromo: true, TrialDays: 7}},
	}, nil
}

// The strip is for a signed-in free account, on an instance with Vault. What
// cannot be read is a Warn and no strip.
func TestRewardEndStrip(t *testing.T) {
	e := oldCopy(t, false)
	offers := offer.New(trialCatalog{}, func(string, int, bool) string { return "https://checkout.example/" })
	offers.Refresh(context.Background())
	answer := func(tier uint32) *claims.Data {
		return &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: tier}}}
	}
	h := &Helper{on: true, pg: e.s.pg, offers: offers, expirePeriod: 7 * 24 * time.Hour}
	if got := h.RewardEndStrip(e.u, answer(0)); got == nil || got.ResourceID != publicHash {
		t.Fatalf("%+v, want the free copy", got)
	}
	for _, c := range []struct {
		name string
		h    *Helper
		u    *auth.User
		d    *claims.Data
	}{
		{"paid", h, e.u, answer(2)},
		{"no claims", h, e.u, nil},
		{"anonymous", h, &auth.User{}, answer(0)},
		{"nobody", h, nil, answer(0)},
		{"another account", h, e.free(t), answer(0)},
		{"no Vault", &Helper{pg: h.pg, offers: offers, expirePeriod: h.expirePeriod}, e.u, answer(0)},
		{"no database", &Helper{on: true, pg: &cs.PG{}, offers: offers, expirePeriod: h.expirePeriod}, e.u, answer(0)},
	} {
		if got := c.h.RewardEndStrip(c.u, c.d); got != nil {
			t.Errorf("%s: %+v, want no strip", c.name, got)
		}
	}

	if _, err := e.db.Exec(`ALTER TABLE reward RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	hook := logtest.NewGlobal()
	defer hook.Reset()
	h.RewardEndStrip(&auth.User{}, answer(0))
	h.RewardEndStrip(e.u, answer(2))
	if n := len(hook.AllEntries()); n != 0 {
		t.Errorf("%d lines: the database is read for an anonymous visitor or a paid plan", n)
	}
	if got := h.RewardEndStrip(e.u, answer(0)); got != nil {
		t.Errorf("an unread reward: %+v", got)
	}
	if last := hook.LastEntry(); last == nil || last.Level != log.WarnLevel || last.Data["user_id"] != e.u.ID {
		t.Errorf("an unread reward leaves no Warn with the account: %+v", last)
	}
}
