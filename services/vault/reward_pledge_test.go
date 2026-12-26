package vault

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
)

const lowBody = `{"uids":null,"low_priority":true}`

// startReward is the start CreateRewardPledge is given: it writes u's reward,
// one to an account, as reward.Service on terms of one try.
func startReward(u *auth.User, hash string) func(*pg.Tx) error {
	return func(tx *pg.Tx) error {
		rs, err := models.GetUserRewards(context.Background(), tx, u.ID)
		if err != nil {
			return err
		}
		if len(rs) > 0 {
			return reward.ErrUnavailable
		}
		return models.CreateReward(context.Background(), tx, &models.Reward{
			UserID: u.ID, Kind: reward.KindVault, ResourceID: &hash, EmailNorm: u.ID.String(), Days: 3})
	}
}

// newFreeEnv is newPassEnv with claims that give nobody points.
func newFreeEnv(t *testing.T) *passEnv {
	e := newPassEnv(t)
	e.answer(t, 0, false)
	return e
}

// free is a new account with an email to read claims by.
func (e *passEnv) free(t *testing.T) *auth.User {
	t.Helper()
	u := e.user(t)
	u.Email = u.ID.String() + "@example.com"
	return u
}

func (e *passEnv) rewardPledge(t *testing.T, u *auth.User, hash string) *vaultModels.Pledge {
	t.Helper()
	r, err := vaultModels.GetResource(context.Background(), e.db, hash)
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.s.CreateRewardPledge(context.Background(), u, r, 20, startReward(u, hash))
	if err != nil {
		t.Fatalf("CreateRewardPledge: %v", err)
	}
	return p
}

// written is how many pledges and rewards u has.
func (e *uidsEnv) written(t *testing.T, u *auth.User) (pledges, rewards int) {
	t.Helper()
	return e.count(t, `SELECT count(*) FROM vault.pledge WHERE user_id = ?`, u.ID),
		e.count(t, `SELECT count(*) FROM reward WHERE user_id = ?`, u.ID)
}

// queued is the PUTs of hash the Vault got.
func (e *uidsEnv) queued(hash string) []vaultCall {
	return e.vault.with(http.MethodPut, "/resource/"+hash)
}

// waitsForLock returns once a query waits for a lock, and fails the test when
// none does.
func (e *uidsEnv) waitsForLock(t *testing.T, what string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for waiting := 0; waiting == 0; time.Sleep(10 * time.Millisecond) {
		if _, err := e.db.QueryOne(pg.Scan(&waiting), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s does not wait for the row", what)
		}
	}
}

// A free account's copy: funded without a point, queued at low priority, and
// the reward written with it, its days not started. The balance row is made on
// the way, and is held before the reward starts.
func TestRewardPledgeAtZeroPoints(t *testing.T) {
	e := newFreeEnv(t)
	if _, err := e.db.Exec(`DELETE FROM vault.user_vp`); err != nil {
		t.Fatal(err)
	}
	start := func(tx *pg.Tx) error {
		if _, err := e.db.Exec(`SELECT 1 FROM vault.user_vp FOR UPDATE NOWAIT`); err == nil {
			t.Error("the balance row is free while the reward starts")
		}
		return startReward(e.u, publicHash)(tx)
	}
	p, err := e.s.CreateRewardPledge(context.Background(), e.u, e.resource(t), 20, start)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Funded || p.Amount != 1 || p.ResourceID != publicHash {
		t.Errorf("pledge %+v, want a funded one of 1 VP", p)
	}
	e.wantFunding(t, "pledged", 1, true)
	e.update(t, "the balance", 0, true)
	rs, err := models.GetUserRewards(context.Background(), e.db, e.u.ID)
	if err != nil || len(rs) != 1 || *rs[0].ResourceID != publicHash || rs[0].EndsAt != nil {
		t.Errorf("rewards %+v, %v; want one on the resource, without a date", rs, err)
	}
	wantCalls(t, e.queued(publicHash), vaultCall{http.MethodPut, "/resource/" + publicHash, lowBody})
}

// A private torrent's low transfer has its pledger's uid as any other.
func TestPrivateRewardPledgeCarriesUIDsAndLow(t *testing.T) {
	e := newFreeEnv(t)
	e.rewardPledge(t, e.u, privateHash)
	body := uidsBody(e.u)
	wantCalls(t, e.queued(privateHash), vaultCall{http.MethodPut, "/resource/" + privateHash, body[:len(body)-1] + `,"low_priority":true}`})
}

// Refused on the row as it is under the lock, not as the page saw it: nothing
// is written and the Vault hears nothing. The start's own refusal comes first.
func TestRewardPledgeRefusals(t *testing.T) {
	taken := func(*pg.Tx) error { return reward.ErrUnavailable }
	for _, c := range []struct {
		name  string
		set   string // changes the resource after it was read
		start func(*pg.Tx) error
		want  error
	}{
		{"a finished copy", `vaulted = true, vaulted_at = now()`, nil, ErrRewardStored},
		{"too big", `required_vp = 20.000000001`, nil, ErrRewardTooBig},
		{"unknown size", `required_vp = 0`, nil, ErrRewardTooBig},
		{"taken", `vaulted = true, vaulted_at = now()`, taken, reward.ErrUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newFreeEnv(t)
			stale := e.resource(t)
			if _, err := e.db.Exec(`UPDATE vault.resource SET ` + c.set); err != nil {
				t.Fatal(err)
			}
			if c.start == nil {
				c.start = startReward(e.u, publicHash)
			}
			if _, err := e.s.CreateRewardPledge(context.Background(), e.u, stale, 20, c.start); !errors.Is(err, c.want) {
				t.Errorf("%v, want %v", err, c.want)
			}
			if p, r := e.written(t, e.u); p != 0 || r != 0 {
				t.Errorf("%d pledges, %d rewards; want none", p, r)
			}
			if calls := e.vault.since(0); len(calls) != 0 {
				t.Errorf("Vault got %v", calls)
			}
		})
	}
}

// The resource is read under its lock: a copy that arrives while the pledge
// waits refuses it.
func TestRewardPledgeWaitsForTheRow(t *testing.T) {
	e := newFreeEnv(t)
	stale := e.resource(t)
	tx, err := e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Close() }()
	if _, err := tx.Exec(`UPDATE vault.resource SET vaulted = true, vaulted_at = now() WHERE resource_id = ?`, publicHash); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.s.CreateRewardPledge(context.Background(), e.u, stale, 20, startReward(e.u, publicHash))
		done <- err
	}()
	e.waitsForLock(t, "the pledge")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrRewardStored) {
		t.Errorf("%v, want %v", err, ErrRewardStored)
	}
}

// Every click after the first, in turn or at once, is told the reward is
// taken, and there is one of each.
func TestRewardPledgeTwiceKeepsOne(t *testing.T) {
	e := newFreeEnv(t)
	r := e.resource(t)
	errs := make([]error, 4)
	var wg sync.WaitGroup
	for i := range errs {
		own := *r
		wg.Go(func() {
			_, errs[i] = e.s.CreateRewardPledge(context.Background(), e.u, &own, 20, startReward(e.u, publicHash))
		})
	}
	wg.Wait()
	_, err := e.s.CreateRewardPledge(context.Background(), e.u, r, 20, startReward(e.u, publicHash))
	ok := 0
	for _, err := range append(errs, err) {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, reward.ErrUnavailable):
			t.Errorf("%v, want %v", err, reward.ErrUnavailable)
		}
	}
	if p, r := e.written(t, e.u); ok != 1 || p != 1 || r != 1 {
		t.Errorf("%d went through, %d pledges, %d rewards; want one of each", ok, p, r)
	}
	if n := len(e.queued(publicHash)); n != 1 {
		t.Errorf("%d PUTs, want 1", n)
	}
}

// Rewards and paid pledges on one resource at the same time wait for each
// other and all count.
func TestRewardAndPaidPledgesAtOnce(t *testing.T) {
	e := newFreeEnv(t)
	r := e.resource(t)
	var wg sync.WaitGroup
	for i := range 8 {
		u, own := e.free(t), *r
		wg.Go(func() {
			var err error
			if i%2 == 0 {
				_, err = e.s.CreateRewardPledge(context.Background(), u, &own, 20, startReward(u, publicHash))
			} else {
				_, err = e.s.CreatePledge(context.Background(), u, &own)
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	e.wantFunding(t, "all of them", 8, true)
}

// A reward that joins a transfer on its way leaves the transfer's deadline
// where it is; a paid pledge moves it, and a reward starts a new one where
// there was none.
func TestRewardPledgeKeepsTheTransferDeadline(t *testing.T) {
	e := newFreeEnv(t)
	ago := func() time.Duration {
		r := e.resource(t)
		if r.FundedAt == nil {
			t.Fatal("no funded_at")
		}
		return time.Since(*r.FundedAt)
	}
	first := e.user(t)
	e.pledge(t, first, publicHash)
	if _, err := e.db.Exec(`UPDATE vault.resource SET funded_at = now() - interval '5 days'`); err != nil {
		t.Fatal(err)
	}
	e.rewardPledge(t, e.u, publicHash)
	e.wantFunding(t, "a reward joined", 2, true)
	if d := ago(); d < 119*time.Hour {
		t.Errorf("a reward joined: funded %v ago, want 5 days", d)
	}
	e.pledge(t, e.user(t), publicHash)
	if d := ago(); d > time.Hour {
		t.Errorf("a payer joined: funded %v ago, want now", d)
	}

	if _, err := e.db.Exec(`DELETE FROM vault.pledge; UPDATE vault.resource SET funded = false, funded_vp = 0, funded_at = NULL, expired = true, expired_at = now()`); err != nil {
		t.Fatal(err)
	}
	e.rewardPledge(t, e.free(t), publicHash)
	e.wantFunding(t, "a reward on an expired one", 1, true)
	if d := ago(); d > time.Hour {
		t.Errorf("a reward on an expired one: funded %v ago, want now", d)
	}
}

// The end of a reward takes nothing from a copy somebody else pays for.
func TestRewardEndLeavesThePayersCopy(t *testing.T) {
	e := newFreeEnv(t)
	e.rewardPledge(t, e.u, publicHash)
	payer := e.user(t)
	e.pledge(t, payer, publicHash)
	e.wantFunding(t, "both", 2, true)
	e.endReward(t)
	e.recalculate(t, e.u, 0)
	e.wantPledge(t, "over", e.u, publicHash, false)
	e.wantPledge(t, "over", payer, publicHash, true)
	e.wantFunding(t, "over", 1, true)
}

// A paid pledge on a reward's transfer puts it again without low_priority,
// once; another reward does not.
func TestPayersPledgeRaisesALowTransfer(t *testing.T) {
	e := newFreeEnv(t)
	low := vaultCall{http.MethodPut, "/resource/" + publicHash, lowBody}
	e.rewardPledge(t, e.free(t), publicHash)
	e.rewardPledge(t, e.free(t), publicHash)
	wantCalls(t, e.queued(publicHash), low)
	e.pledge(t, e.user(t), publicHash)
	e.pledge(t, e.user(t), publicHash)
	wantCalls(t, e.queued(publicHash), low, vaultCall{http.MethodPut, "/resource/" + publicHash, ""})
}

// The transfer a payer raised is not the payer's: when that pledge fails, the
// Vault is told to delete nothing, whoever is left on the resource.
func TestFailedRaiseDeletesNothing(t *testing.T) {
	e := newFreeEnv(t)
	e.rewardPledge(t, e.u, publicHash)
	if _, err := e.db.Exec(`DELETE FROM vault.pledge`); err != nil {
		t.Fatal(err)
	}
	e.vault.refuse = true
	if _, err := e.s.CreatePledge(context.Background(), e.user(t), e.resource(t)); err == nil {
		t.Fatal("the pledge went through without the Vault")
	}
	if n := len(e.queued(publicHash)); n != 2 {
		t.Errorf("%d PUTs, want the reward's and the payer's", n)
	}
	if n := len(e.vault.with(http.MethodDelete, "/resource/"+publicHash)); n != 0 {
		t.Errorf("%d DELETEs, want none", n)
	}
}

// arrived puts publicHash's copy into the Vault this long ago, as our row knows
// it.
func (e *uidsEnv) arrived(t *testing.T, ago time.Duration) {
	t.Helper()
	if _, err := e.db.Exec(`UPDATE vault.resource SET vaulted = true, vaulted_at = ? WHERE resource_id = ?`, time.Now().Add(-ago), publicHash); err != nil {
		t.Fatal(err)
	}
}

// settle runs SettleRewards with every account's balance known, and checks its
// counts.
func (e *uidsEnv) settle(t *testing.T, when string, dated, settled int) {
	t.Helper()
	var ids []uuid.UUID
	if _, err := e.db.Query(&ids, `SELECT user_id FROM vault.user_vp`); err != nil {
		t.Fatal(err)
	}
	known := map[uuid.UUID]bool{}
	for _, id := range ids {
		known[id] = true
	}
	if d, n, err := e.s.SettleRewards(context.Background(), known); err != nil || d != dated || n != settled {
		t.Errorf("%s: dated %d, settled %d, %v; want %d and %d", when, d, n, err, dated, settled)
	}
}

// wantReaped checks what the reaper would delete now, on its ordinary periods.
func (e *uidsEnv) wantReaped(t *testing.T, when string, want ...string) {
	t.Helper()
	const day = 24 * time.Hour
	rs, err := vaultModels.GetExpiredResources(context.Background(), e.db, 7*day, day, 7*day)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rs {
		got = append(got, r.ResourceID)
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s: %v goes, want %v", when, got, want)
	}
}

func (e *uidsEnv) wantNoPledge(t *testing.T, when string, u *auth.User, hash string) {
	t.Helper()
	if p, err := vaultModels.GetUserResourcePledge(context.Background(), e.db, u.ID, hash); err != nil || p != nil {
		t.Errorf("%s: pledge %+v, %v; want none", when, p, err)
	}
}

// wantKeptFromNow: the copy has just lost its funding and lives out the expire
// period.
func (e *uidsEnv) wantKeptFromNow(t *testing.T, when string) {
	t.Helper()
	if r := e.resource(t); !r.Expired || r.ExpiredAt == nil || time.Since(*r.ExpiredAt).Abs() > time.Minute {
		t.Errorf("%s: expired %v at %v, want the copy kept from now", when, r.Expired, r.ExpiredAt)
	}
	e.wantReaped(t, when)
}

// size makes the resource take this many points.
func (e *uidsEnv) size(t *testing.T, hash string, vp float64) {
	t.Helper()
	if _, err := e.db.Exec(`UPDATE vault.resource SET required_vp = ? WHERE resource_id = ?`, vp, hash); err != nil {
		t.Fatal(err)
	}
}

// secondTry is rewardPledge for an account that had one before.
func (e *passEnv) secondTry(t *testing.T, u *auth.User, hash string) {
	t.Helper()
	r, err := vaultModels.GetResource(context.Background(), e.db, hash)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.s.CreateRewardPledge(context.Background(), u, r, 20, func(tx *pg.Tx) error {
		return models.CreateReward(context.Background(), tx, &models.Reward{
			UserID: u.ID, Kind: reward.KindVault, ResourceID: &hash, EmailNorm: u.ID.String(), Days: 3})
	})
	if err != nil {
		t.Fatalf("CreateRewardPledge: %v", err)
	}
}

// endOf dates the end of the rewards on hash, this long ago.
func (e *uidsEnv) endOf(t *testing.T, hash string, ago time.Duration) {
	t.Helper()
	if _, err := e.db.Exec(`UPDATE public.reward SET ends_at = ? WHERE resource_id = ?`, time.Now().Add(-ago), hash); err != nil {
		t.Fatal(err)
	}
}

// A reward whose copy never came goes back with the pledge, and the account can
// take it on another torrent. One whose copy is in stays, dated or not: it is
// spent, also when the copy was lost since and is on its way again.
func TestRemovePledgeReturnsAnUnfinishedReward(t *testing.T) {
	const ready = `UPDATE vault.resource SET vaulted = true, vaulted_at = now();`
	for _, c := range []struct {
		name     string
		set      string
		returned bool
	}{
		{"on its way", ``, true},
		{"ready, not dated yet", ready, false},
		{"running", ready + `UPDATE public.reward SET ends_at = now() + interval '1 hour'`, false},
		{"over, fetched anew", `UPDATE public.reward SET ends_at = now() - interval '1 hour'`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			hook := logtest.NewGlobal()
			defer hook.Reset()
			e := newFreeEnv(t)
			p := e.rewardPledge(t, e.u, publicHash)
			other := e.free(t)
			e.rewardPledge(t, other, publicHash)
			if _, err := e.db.Exec(c.set); err != nil && c.set != "" {
				t.Fatal(err)
			}
			returned, err := e.s.RemovePledge(context.Background(), p)
			if err != nil || returned != c.returned {
				t.Errorf("returned %v, %v; want %v", returned, err, c.returned)
			}
			left := 1
			if c.returned {
				left = 0
			}
			if p, r := e.written(t, e.u); p != 0 || r != left {
				t.Errorf("%d pledges, %d rewards left; want 0 and %d", p, r, left)
			}
			if p, r := e.written(t, other); p != 1 || r != 1 {
				t.Errorf("the other account: %d pledges, %d rewards; want one of each", p, r)
			}
			lines := 0
			for _, en := range hook.AllEntries() {
				if en.Message == "vault reward returned" {
					lines++
					if en.Data["user_id"] != e.u.ID || en.Data["resource_id"] != publicHash {
						t.Errorf("logged %v", en.Data)
					}
				}
			}
			if lines != 1-left {
				t.Errorf("%d lines about a return, want %d", lines, 1-left)
			}
			if c.returned {
				e.rewardPledge(t, e.u, privateHash)
			}
		})
	}
}

// Removed by hand between the end of the days and the next pass, a trial copy
// goes with that pass all the same. One the points keep, one a plan has left and
// one somebody else waits for points for are removed as any other.
func TestRemovingATrialCopyPastItsDays(t *testing.T) {
	for name, c := range map[string]struct {
		ends   time.Duration // from now
		plan   []uint64      // the balances since the end
		other  bool          // somebody's pledge without its points
		reaped bool
	}{
		"nothing keeps it":      {ends: -time.Hour, reaped: true},
		"the days still run":    {ends: time.Hour},
		"the points keep it":    {ends: -time.Hour, plan: []uint64{250}},
		"a plan has left it":    {ends: -time.Hour, plan: []uint64{250, 0}},
		"somebody else's waits": {ends: -time.Hour, other: true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFreeEnv(t)
			if c.other {
				other := e.user(t)
				e.pledge(t, other, publicHash)
				e.defund(t, other)
			}
			e.rewardPledge(t, e.u, publicHash)
			e.arrived(t, 4*24*time.Hour)
			e.endOf(t, publicHash, -c.ends)
			for _, points := range c.plan {
				e.answer(t, points, false)
				if _, err := e.s.UpdateUserVP(context.Background(), e.u); err != nil {
					t.Fatal(err)
				}
			}
			p, err := vaultModels.GetUserResourcePledge(context.Background(), e.db, e.u.ID, publicHash)
			if err != nil {
				t.Fatal(err)
			}
			if returned, err := e.s.RemovePledge(context.Background(), p); err != nil || returned {
				t.Fatalf("returned %v, %v; want the reward spent", returned, err)
			}
			if c.reaped {
				e.wantReaped(t, "removed", publicHash)
			} else {
				e.wantKeptFromNow(t, "removed")
			}
		})
	}
}

// A pledge that is gone already is removed once more, by a parallel request or
// a list read earlier: nothing changes, whatever the account pledged for on the
// same torrent since.
func TestRemovingAPledgeTwice(t *testing.T) {
	e := newFreeEnv(t)
	old := e.rewardPledge(t, e.u, publicHash)
	if returned, err := e.s.RemovePledge(context.Background(), old); err != nil || !returned {
		t.Fatalf("returned %v, %v; want true", returned, err)
	}
	e.rewardPledge(t, e.u, publicHash)
	if returned, err := e.s.RemovePledge(context.Background(), old); err != nil || returned {
		t.Errorf("again: returned %v, %v; want false", returned, err)
	}
	if p, r := e.written(t, e.u); p != 1 || r != 1 {
		t.Errorf("%d pledges, %d rewards; want the new ones", p, r)
	}
	e.wantFunding(t, "again", 1, true)
	if n := e.count(t, `SELECT count(*) FROM vault.tx_log WHERE op_type = ?`, vaultModels.OpTypeClaim); n != 1 {
		t.Errorf("%d claims in tx_log, want 1", n)
	}
}

// The pledge and its reward go together or not at all, whichever of the two
// fails.
func TestRemovePledgeReturnsTheRewardOrNothing(t *testing.T) {
	for _, table := range []string{"vault.tx_log", "public.reward"} {
		t.Run(table, func(t *testing.T) {
			e := newFreeEnv(t)
			p := e.rewardPledge(t, e.u, publicHash)
			if _, err := e.db.Exec(`ALTER TABLE ` + table + ` RENAME TO away`); err != nil {
				t.Fatal(err)
			}
			if returned, err := e.s.RemovePledge(context.Background(), p); err == nil || returned {
				t.Errorf("returned %v, %v; want an error", returned, err)
			}
			_, name, _ := strings.Cut(table, ".")
			if _, err := e.db.Exec(`ALTER TABLE ` + strings.TrimSuffix(table, name) + `away RENAME TO ` + name); err != nil {
				t.Fatal(err)
			}
			if p, r := e.written(t, e.u); p != 1 || r != 1 {
				t.Errorf("%d pledges, %d rewards; want one of each", p, r)
			}
		})
	}
}

// Past its end a balance that did not change leaves the trial copy's pledge
// funded: only the pass ends it. The pledge goes, its points are back in the log,
// the reward stays spent, and the copy goes with the same run, for as many runs
// as it takes. It is never a ghost on the way.
func TestFreeCopyEndsWithItsDays(t *testing.T) {
	e := newFreeEnv(t)
	ctx := context.Background()
	e.rewardPledge(t, e.u, publicHash)
	e.arrived(t, 4*24*time.Hour)
	e.endReward(t)
	e.update(t, "the balance has not changed", 0, true)
	e.wantReaped(t, "before the pass")

	e.settle(t, "over", 0, 1)
	if p, r := e.written(t, e.u); p != 0 || r != 1 {
		t.Errorf("%d pledges, %d rewards; want the reward alone", p, r)
	}
	rs, err := models.GetUserRewards(ctx, e.db, e.u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r := e.resource(t); !r.Vaulted || !r.Expired || r.ExpiredAt == nil || !r.ExpiredAt.Equal(*rs[0].EndsAt) || r.FundedVP != 0 {
		t.Errorf("resource %+v; want it expired since %v", r, rs[0].EndsAt)
	}
	var sum float64
	if _, err := e.db.QueryOne(pg.Scan(&sum), `SELECT sum(balance) FROM vault.tx_log`); err != nil || sum != 0 {
		t.Errorf("tx_log sums to %v, %v; want 0", sum, err)
	}
	ghosts, err := vaultModels.GetGhostResources(ctx, e.db)
	if err != nil || len(ghosts) != 0 {
		t.Errorf("ghosts %+v, %v", ghosts, err)
	}
	e.wantReaped(t, "over", publicHash)
	e.settle(t, "again", 0, 0)
	e.wantReaped(t, "again", publicHash)

	if err := e.s.RemoveResource(ctx, publicHash); err != nil {
		t.Fatal(err)
	}
	if n := len(e.vault.with(http.MethodDelete, "/resource/"+publicHash)); n != 1 {
		t.Errorf("%d DELETEs, want 1", n)
	}
	e.wantReaped(t, "deleted")
}

// Points that cover the copy keep it once its days are over, whenever the plan
// began. When the plan ends too, the copy is kept for the expire period as
// anything a plan paid for, and a plan taken meanwhile funds the same pledge
// again.
func TestTrialKeepsTheFreeCopy(t *testing.T) {
	e := newFreeEnv(t)
	p := e.rewardPledge(t, e.u, publicHash)
	e.arrived(t, 4*24*time.Hour)
	e.endReward(t)
	e.answer(t, 250, false)
	e.update(t, "a plan", 250, true)
	e.settle(t, "a plan", 0, 0)
	e.wantPledge(t, "a plan", e.u, publicHash, true)
	e.wantFunding(t, "a plan", 1, true)

	e.answer(t, 0, false)
	e.update(t, "the plan is over", 0, false)
	e.settle(t, "the plan is over", 0, 0)
	e.wantPledge(t, "the plan is over", e.u, publicHash, false)
	e.wantKeptFromNow(t, "the plan is over")

	e.answer(t, 250, false)
	e.update(t, "a plan again", 250, true)
	if got, err := vaultModels.GetUserResourcePledge(context.Background(), e.db, e.u.ID, publicHash); err != nil || got.PledgeID != p.PledgeID {
		t.Errorf("pledge %+v, %v; want the same one", got, err)
	}
}

// A balance that changes between the end of the days and the pass, and holds the
// copy neither before nor after, does not make it a plan's: the pass ends it, and
// the pledges the new points do hold are funded at once.
func TestABalanceThatNeverHeldTheCopyLeavesItToThePass(t *testing.T) {
	for name, c := range map[string]struct {
		before, after uint64
		own           bool // a pledge of 45 from an earlier plan waits for points
	}{
		"a plan too small for it":         {before: 0, after: 10},
		"such a plan is over":             {before: 10, after: 0},
		"the points go to the older ones": {before: 0, after: 50, own: true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFreeEnv(t)
			e.size(t, publicHash, 15)
			e.size(t, privateHash, 45)
			balance := func(points uint64) {
				t.Helper()
				e.answer(t, points, false)
				if _, err := e.s.UpdateUserVP(context.Background(), e.u); err != nil {
					t.Fatal(err)
				}
			}
			if c.own {
				balance(50)
				e.pledge(t, e.u, privateHash)
			}
			balance(c.before)
			e.rewardPledge(t, e.u, publicHash)
			e.arrived(t, 4*24*time.Hour)
			e.endReward(t)

			balance(c.after)
			e.wantPledge(t, "before the pass", e.u, publicHash, true)
			if c.own {
				e.wantPledge(t, "before the pass", e.u, privateHash, true)
			}
			e.settle(t, "the pass", 0, 1)
			e.wantNoPledge(t, "the pass", e.u, publicHash)
			e.wantReaped(t, "the pass", publicHash)
			if c.own {
				e.wantPledge(t, "the pass", e.u, privateHash, true)
			}
		})
	}
}

// keptOnAPlan is an account whose trial copy of 15 has been kept on a plan of 50
// since its days ended a week ago, beside an older pledge of 45 that waits: the
// points it would fit in now were free only after the plan had shrunk.
func keptOnAPlan(t *testing.T) (e *passEnv, balance func(points uint64)) {
	t.Helper()
	const gone = "00112233445566778899aabbccddeeff00112233"
	e = newFreeEnv(t)
	if _, err := vaultModels.CreateResource(context.Background(), e.db, gone, 30, "n"); err != nil {
		t.Fatal(err)
	}
	e.size(t, publicHash, 15)
	e.size(t, privateHash, 45)
	balance = func(points uint64) {
		t.Helper()
		e.answer(t, points, false)
		if _, err := e.s.UpdateUserVP(context.Background(), e.u); err != nil {
			t.Fatal(err)
		}
	}
	e.rewardPledge(t, e.u, publicHash)
	e.arrived(t, 10*24*time.Hour)
	balance(100)
	p := e.pledge(t, e.u, gone)
	e.pledge(t, e.u, privateHash)
	e.endOf(t, publicHash, 7*24*time.Hour)
	balance(50)
	if _, err := e.s.RemovePledge(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	e.wantPledge(t, "kept on a plan", e.u, publicHash, true)
	e.wantPledge(t, "waits", e.u, privateHash, false)
	return e, balance
}

// A trial copy a plan has paid for is the plan's to lose, whatever older pledge
// waits for points: it lives out the expire period when the balance changes.
func TestACopyKeptOnAPlanIsNotEndedAtOnce(t *testing.T) {
	for _, after := range []uint64{0, 10, 55} {
		t.Run(fmt.Sprintf("50 to %d", after), func(t *testing.T) {
			e, balance := keptOnAPlan(t)
			balance(after)
			e.settle(t, "the pass", 0, 0)
			e.wantPledge(t, "the pass", e.u, publicHash, false)
			e.wantPledge(t, "the pass", e.u, privateHash, after == 55)
			if r := e.resource(t); r.ExpiredAt == nil || time.Since(*r.ExpiredAt).Abs() > time.Minute {
				t.Errorf("expired at %v, want the copy kept from now", r.ExpiredAt)
			}
		})
	}
}

// What the letters and the pages say of such a copy is what the pass does: it
// stays, also when it ends another trial of the account.
func TestThePassLeavesACopyKeptOnAPlan(t *testing.T) {
	e, _ := keptOnAPlan(t)
	const second = "4400112233445566778899aabbccddeeff001122"
	if _, err := vaultModels.CreateResource(context.Background(), e.db, second, 20, "n"); err != nil {
		t.Fatal(err)
	}
	e.secondTry(t, e.u, second)
	for when, end := range map[string]time.Duration{"the second runs": -time.Hour, "the second is over": time.Hour} {
		e.endOf(t, second, end)
		rs, err := vaultRewards(context.Background(), e.db, e.u.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stays, err := RewardStays(context.Background(), e.db, &rs[0]); err != nil || !stays {
			t.Errorf("%s: stays %v, %v; want true", when, stays, err)
		}
	}
	e.endOf(t, second, -time.Hour)
	e.settle(t, "the second runs", 0, 0)
	e.wantPledge(t, "the second runs", e.u, publicHash, true)
	e.endOf(t, second, time.Hour)
	e.settle(t, "the second is over", 0, 0)
	e.wantPledge(t, "the second is over", e.u, publicHash, true)

	e.size(t, second, 40)
	if _, err := e.db.Exec(`UPDATE vault.pledge SET amount = 40 WHERE resource_id = ?`, second); err != nil {
		t.Fatal(err)
	}
	e.settle(t, "no room for the second", 0, 1)
	e.wantPledge(t, "no room for the second", e.u, publicHash, true)
	e.wantPledge(t, "no room for the second", e.u, privateHash, false)
	e.wantNoPledge(t, "no room for the second", e.u, second)
}

// beforeQuery runs do once, before the n-th query to come.
type beforeQuery struct {
	n  int
	do func()
}

func (b *beforeQuery) BeforeQuery(ctx context.Context, _ *pg.QueryEvent) (context.Context, error) {
	if b.n--; b.n == 0 {
		b.do()
	}
	return ctx, nil
}

func (b *beforeQuery) AfterQuery(context.Context, *pg.QueryEvent) error { return nil }

// A trial removed by hand while the account's pledges and rewards are being read
// is not taken for an ordinary pledge, which would come before the copy the
// points hold.
func TestATrialRemovedMeanwhileIsNoOrdinaryPledge(t *testing.T) {
	e := newFreeEnv(t)
	ctx := context.Background()
	e.rewardPledge(t, e.u, publicHash)
	e.secondTry(t, e.u, privateHash)
	second, err := vaultModels.GetUserResourcePledge(ctx, e.db, e.u.ID, privateHash)
	if err != nil {
		t.Fatal(err)
	}
	e.db.AddQueryHook(&beforeQuery{n: 2, do: func() {
		if back, err := e.s.RemovePledge(ctx, second); err != nil || !back {
			t.Errorf("removed: the try is back %v, %v", back, err)
		}
	}})
	pledges, rs, err := spendingOrder(ctx, e.db, e.u.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pledges {
		if rewardOf(rs, &p) == nil {
			t.Errorf("the pledge on %s is no trial's", p.ResourceID)
		}
	}
	e.wantNoPledge(t, "removed", e.u, privateHash)
}

// A torrent banned while the pass waits for its row costs the account's other
// copies nothing: they end in the same pass.
func TestSettleGoesOnWhenATorrentIsBannedMeanwhile(t *testing.T) {
	e := newFreeEnv(t)
	e.rewardPledge(t, e.u, publicHash)
	e.secondTry(t, e.u, privateHash)
	e.endOf(t, publicHash, 2*time.Hour) // the first of the two in the pass
	e.endOf(t, privateHash, time.Hour)
	tx, err := e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Close() }()
	if _, err := tx.Exec(`DELETE FROM vault.pledge WHERE resource_id = ?0; DELETE FROM vault.resource WHERE resource_id = ?0`, publicHash); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.settle(t, "one is banned", 0, 1)
	}()
	e.waitsForLock(t, "the pass")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	<-done
	e.wantNoPledge(t, "one is banned", e.u, privateHash)
	e.wantReaped(t, "one is banned", privateHash)
}

// The points of a plan smaller than a trial copy past its days are free at once,
// before the pass takes the copy away.
func TestATrialCopyAboutToGoTakesNoPoints(t *testing.T) {
	e := newFreeEnv(t)
	e.size(t, publicHash, 15)
	e.rewardPledge(t, e.u, publicHash)
	e.endReward(t)
	check := func(points uint64, free, funded float64) {
		t.Helper()
		e.answer(t, points, false)
		if _, err := e.s.UpdateUserVP(context.Background(), e.u); err != nil {
			t.Fatal(err)
		}
		st, _, err := e.s.GetUserStats(context.Background(), e.u)
		if err != nil {
			t.Fatal(err)
		}
		if *st.Available != free || st.Funded != funded {
			t.Errorf("%d points: %v free, %v taken; want %v and %v", points, *st.Available, st.Funded, free, funded)
		}
		if err := requireVP(context.Background(), e.db, e.u.ID, free); err != nil {
			t.Errorf("%d points: %v refused: %v", points, free, err)
		}
		if err := requireVP(context.Background(), e.db, e.u.ID, free+1); !errors.Is(err, ErrInsufficientVP) {
			t.Errorf("%d points: %v, want %v refused", points, err, free+1)
		}
	}
	check(10, 10, 0)
	check(20, 5, 15) // these hold it
}

// Only a trial copy waits for the pass: an ordinary pledge funded out of its turn,
// past an older one still without points, loses them with the balance.
func TestALoweredBalanceTakesAPledgeOutOfItsTurn(t *testing.T) {
	e := newPassEnv(t)
	e.pledge(t, e.u, privateHash)
	e.defund(t, e.u)
	e.setTotal(t, e.u, 1)
	e.pledge(t, e.u, publicHash)
	e.answer(t, 0, false)
	e.update(t, "no points", 0, false)
}

// A balance that is not known to be what the claims give ends no copy: a trial
// may have begun, and its points not have come. The rest of the pass runs.
func TestSettleWaitsForAKnownBalance(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	e := newFreeEnv(t)
	e.rewardPledge(t, e.u, publicHash)
	e.arrived(t, 4*24*time.Hour)
	for when, known := range map[string]map[uuid.UUID]bool{
		"the claims unread":  nil,
		"another one's read": {e.user(t).ID: true},
	} {
		if _, err := e.db.Exec(`UPDATE public.reward SET ends_at = NULL`); err != nil {
			t.Fatal(err)
		}
		hook.Reset()
		if dated, settled, err := e.s.SettleRewards(context.Background(), known); err != nil || dated != 1 || settled != 0 {
			t.Errorf("%s: dated %d, settled %d, %v; want 1 and 0", when, dated, settled, err)
		}
		e.wantPledge(t, when, e.u, publicHash, true)
		e.wantFunding(t, when, 1, true)
		left := 0
		for _, en := range hook.AllEntries() {
			if en.Message == "vault rewards left: balance not known" {
				left++
				if en.Data["count"] != 1 {
					t.Errorf("%s: %v, want count 1", when, en.Data)
				}
			}
		}
		if left != 1 {
			t.Errorf("%s: %d lines about those left, want 1", when, left)
		}
	}
	e.settle(t, "known", 0, 1)
	e.wantNoPledge(t, "known", e.u, publicHash)
}

// The pass leaves alone the reward that still runs and the copy somebody else
// pays for.
func TestSettleTakesOnlyWhatIsOver(t *testing.T) {
	e := newFreeEnv(t)
	running, payer := e.free(t), e.user(t)
	e.rewardPledge(t, e.u, publicHash)
	e.rewardPledge(t, running, publicHash)
	e.pledge(t, payer, publicHash)
	e.endReward(t)
	if _, err := e.db.Exec(`UPDATE public.reward SET ends_at = now() + interval '1 hour' WHERE user_id = ?`, running.ID); err != nil {
		t.Fatal(err)
	}
	e.settle(t, "one is over", 0, 1)
	e.wantNoPledge(t, "over", e.u, publicHash)
	e.wantPledge(t, "running", running, publicHash, true)
	e.wantPledge(t, "paid", payer, publicHash, true)
	e.wantFunding(t, "one is over", 2, true)
	e.wantReaped(t, "one is over")
}

// Two tries of one account: the end of one leaves the other's copy.
func TestSettleEndsOneOfTwoTries(t *testing.T) {
	e := newFreeEnv(t)
	e.rewardPledge(t, e.u, publicHash)
	e.secondTry(t, e.u, privateHash)
	e.endOf(t, publicHash, time.Hour)
	e.endOf(t, privateHash, -time.Hour)
	e.settle(t, "one is over", 0, 1)
	e.wantNoPledge(t, "one is over", e.u, publicHash)
	e.wantPledge(t, "one is over", e.u, privateHash, true)
	e.wantReaped(t, "one is over", publicHash)

	// One on its way is not the pass's, even without its funding.
	e = newFreeEnv(t)
	e.rewardPledge(t, e.u, publicHash)
	e.secondTry(t, e.u, privateHash)
	e.endOf(t, publicHash, time.Hour)
	if _, err := e.db.Exec(`UPDATE vault.pledge SET funded = false WHERE resource_id = ?`, privateHash); err != nil {
		t.Fatal(err)
	}
	e.settle(t, "one is on its way", 0, 1)
	e.wantNoPledge(t, "one is on its way", e.u, publicHash)
	e.wantPledge(t, "one is on its way", e.u, privateHash, false)
}

// A copy living out the expire period after a plan is not the pass's: only the
// pledge that lost its funding in it goes.
func TestSettleEndsOnlyWhatChanged(t *testing.T) {
	e := newFreeEnv(t)
	e.rewardPledge(t, e.u, publicHash)
	e.endOf(t, publicHash, time.Hour)
	e.answer(t, 250, false)
	e.update(t, "a plan", 250, true)
	e.answer(t, 0, false)
	e.update(t, "the plan is over", 0, false)
	e.secondTry(t, e.u, privateHash)
	e.endOf(t, privateHash, time.Hour)

	e.settle(t, "the second is over", 0, 1)
	e.wantNoPledge(t, "the second is over", e.u, privateHash)
	e.wantPledge(t, "the second is over", e.u, publicHash, false)
	e.wantReaped(t, "the second is over", privateHash)
}

// Somebody's pledge that lost its points keeps the copy for the expire period
// from the moment nobody pays for it.
func TestSettleLeavesSomebodysUnfundedPledge(t *testing.T) {
	e := newFreeEnv(t)
	other := e.user(t)
	e.pledge(t, other, publicHash)
	e.rewardPledge(t, e.u, publicHash)
	e.defund(t, other)
	e.wantFunding(t, "the trial pays", 1, true)
	e.endReward(t)
	e.settle(t, "over", 0, 1)
	e.wantNoPledge(t, "over", e.u, publicHash)
	e.wantPledge(t, "over", other, publicHash, false)
	e.wantKeptFromNow(t, "over")
}

// The account whose reward is over leaves the pledgers a private torrent is
// signed with.
func TestSettleSendsOnlyUIDs(t *testing.T) {
	e := newFreeEnv(t)
	payer := e.user(t)
	e.rewardPledge(t, e.u, privateHash)
	e.pledge(t, payer, privateHash)
	e.endReward(t)
	n := len(e.vault.since(0))
	e.settle(t, "over", 0, 1)
	wantCalls(t, e.vault.since(n), vaultCall{http.MethodPut, "/resource/" + privateHash + "/uids", uidsBody(payer)})
}

// One account that cannot be settled does not keep the others from it.
func TestSettleGoesOnAfterAFailure(t *testing.T) {
	e := newFreeEnv(t)
	stuck := e.free(t)
	e.rewardPledge(t, stuck, publicHash)
	e.rewardPledge(t, e.u, privateHash)
	e.endReward(t)
	if _, err := e.db.Exec(`CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
		CREATE TRIGGER refuse BEFORE UPDATE ON vault.pledge FOR EACH ROW WHEN (OLD.resource_id = '` + publicHash + `') EXECUTE FUNCTION refuse()`); err != nil {
		t.Fatal(err)
	}
	e.settle(t, "one refused", 0, 1)
	e.wantPledge(t, "one refused", stuck, publicHash, true)
	e.wantNoPledge(t, "one refused", e.u, privateHash)
}

// The points go to what was saved on them, whichever is older: a trial copy
// they do not hold as well goes, one they do hold stays.
func TestSettleKeepsThePaidPledge(t *testing.T) {
	for _, trialFirst := range []bool{true, false} {
		for points, stays := range map[uint64]bool{50: false, 60: true} {
			when := fmt.Sprintf("%d points, the trial first %v", points, trialFirst)
			e := newFreeEnv(t)
			e.size(t, publicHash, 15)
			e.size(t, privateHash, 45)
			paid := func() {
				e.answer(t, points, false)
				if _, err := e.s.UpdateUserVP(context.Background(), e.u); err != nil {
					t.Fatal(err)
				}
				e.pledge(t, e.u, privateHash)
			}
			if trialFirst {
				e.rewardPledge(t, e.u, publicHash)
				paid()
			} else {
				paid()
				e.rewardPledge(t, e.u, publicHash)
			}
			e.endReward(t)
			if stays {
				e.settle(t, when, 0, 0)
				e.wantPledge(t, when, e.u, publicHash, true)
				e.wantReaped(t, when)
			} else {
				e.settle(t, when, 0, 1)
				e.wantNoPledge(t, when, e.u, publicHash)
				e.wantReaped(t, when, publicHash)
			}
			e.wantPledge(t, when, e.u, privateHash, true)
		}
	}
}

// Of two trial copies the points keep the one whose days ended first, though its
// pledge is the newer: it has been kept on them since, and the end of the other
// does not take it away.
func TestSettleKeepsTheCopyThePointsHold(t *testing.T) {
	e := newFreeEnv(t)
	e.rewardPledge(t, e.u, publicHash)
	e.secondTry(t, e.u, privateHash)
	e.endOf(t, privateHash, 48*time.Hour)
	e.endOf(t, publicHash, time.Hour)
	e.setTotal(t, e.u, 1)
	e.settle(t, "points for one", 0, 1)
	e.wantPledge(t, "points for one", e.u, privateHash, true)
	e.wantNoPledge(t, "points for one", e.u, publicHash)
	e.wantReaped(t, "points for one", publicHash)
}

// The same torrent saved again on points after its trial is an ordinary pledge:
// it is first in the queue for them, and what it loses it keeps for the expire
// period.
func TestSettleTakesAPledgeMadeAfterTheEndForAPaidOne(t *testing.T) {
	e := newFreeEnv(t)
	e.reward(t, e.u, publicHash, nil)
	e.endOf(t, publicHash, 24*time.Hour)
	e.answer(t, 1, false)
	e.setTotal(t, e.u, 1)
	e.pledge(t, e.u, publicHash)
	e.secondTry(t, e.u, privateHash)
	e.endOf(t, privateHash, time.Hour)
	e.settle(t, "points for the paid one", 0, 1)
	e.wantPledge(t, "points for the paid one", e.u, publicHash, true)
	e.wantNoPledge(t, "points for the paid one", e.u, privateHash)
	if err := e.s.RemoveResource(context.Background(), privateHash); err != nil {
		t.Fatal(err)
	}

	e.answer(t, 0, false)
	e.update(t, "no points", 0, false)
	e.settle(t, "no points", 0, 0)
	e.wantPledge(t, "no points", e.u, publicHash, false)
	e.wantKeptFromNow(t, "no points")
}

// The same while the trial's days still run: the pledge made on points takes
// them, is shown as the ordinary one it is, and outlives the trial's date.
func TestATorrentSavedAgainOnPointsIsNoTrial(t *testing.T) {
	e := newFreeEnv(t)
	ctx := context.Background()
	e.size(t, publicHash, 15)
	e.size(t, privateHash, 45)
	trial := e.rewardPledge(t, e.u, publicHash)
	e.arrived(t, time.Hour)
	e.settle(t, "in", 1, 0)
	if _, err := e.s.RemovePledge(ctx, trial); err != nil {
		t.Fatal(err)
	}
	e.answer(t, 50, false)
	if _, err := e.s.UpdateUserVP(ctx, e.u); err != nil {
		t.Fatal(err)
	}
	e.pledge(t, e.u, publicHash)

	st, ps, err := e.s.GetUserStats(ctx, e.u)
	if err != nil {
		t.Fatal(err)
	}
	if st.Funded != 15 || *st.Available != 35 || len(ps) != 1 || ps[0].Reward != nil {
		t.Errorf("funded %v, available %v, pledges %+v; want 15, 35 and one without a reward", st.Funded, *st.Available, ps)
	}
	other, err := vaultModels.GetResource(ctx, e.db, privateHash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CreatePledge(ctx, e.u, other); !errors.Is(err, ErrInsufficientVP) {
		t.Errorf("45 beside the 15 of 50: %v, want %v", err, ErrInsufficientVP)
	}

	// The points end with the trial's days: the copy is the plan's.
	if _, err := e.db.Exec(`UPDATE public.reward SET ends_at = now() - interval '1 minute'`); err != nil {
		t.Fatal(err)
	}
	e.settle(t, "the trial's date", 0, 0)
	e.wantPledge(t, "the trial's date", e.u, publicHash, true)
	e.answer(t, 0, false)
	e.update(t, "the plan is over", 0, false)
	e.settle(t, "the plan is over", 0, 0)
	e.wantKeptFromNow(t, "the plan is over")
}

// Who is overfunded is a snapshot: the balance a trial is raising at that moment
// is waited for and is the one that counts, and nothing is defunded.
func TestSettleReadsTheBalanceUnderTheLock(t *testing.T) {
	e := newFreeEnv(t)
	e.rewardPledge(t, e.u, publicHash)
	e.endReward(t)
	tx, err := e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Close() }()
	if _, err := tx.Exec(`UPDATE vault.user_vp SET total = 250 WHERE user_id = ?`, e.u.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.settle(t, "a trial", 0, 0)
	}()
	e.waitsForLock(t, "the pass")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	<-done
	e.wantPledge(t, "a trial", e.u, publicHash, true)
	e.wantFunding(t, "a trial", 1, true)
}

// A copy whose reward was not dated when it arrived is dated by the next pass,
// from its arrival, and ended by the same one when the days are over already.
func TestSettleDatesWhatWasMissed(t *testing.T) {
	e := newFreeEnv(t)
	e.rewardPledge(t, e.u, publicHash)
	e.settle(t, "on its way", 0, 0)
	e.arrived(t, time.Hour)
	e.settle(t, "arrived", 1, 0)
	rs, err := models.GetUserRewards(context.Background(), e.db, e.u.ID)
	if err != nil || len(rs) != 1 || rs[0].EndsAt == nil || !rs[0].EndsAt.After(time.Now()) {
		t.Fatalf("rewards %+v, %v; want one running", rs, err)
	}
	e.wantPledge(t, "arrived", e.u, publicHash, true)

	if _, err := e.db.Exec(`UPDATE public.reward SET ends_at = NULL`); err != nil {
		t.Fatal(err)
	}
	e.arrived(t, 30*24*time.Hour)
	e.settle(t, "arrived long ago", 1, 1)
	e.wantNoPledge(t, "arrived long ago", e.u, publicHash)
	e.wantReaped(t, "arrived long ago", publicHash)
}

// A reward that lost its pledge without getting a date goes back: the reaper
// deleted a copy that arrived while it was timing the transfer out, or a
// release that knows no rewards removed the pledge. One whose copy is still
// there is dated first, and so is spent.
func TestSettleReturnsARewardWithoutItsPledge(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	e := newFreeEnv(t)
	ctx := context.Background()
	p := e.rewardPledge(t, e.u, publicHash)
	e.arrived(t, time.Hour)
	if returned, err := e.s.RemovePledge(ctx, p); err != nil || returned {
		t.Fatalf("returned %v, %v; want false", returned, err)
	}
	e.settle(t, "the copy is there", 1, 0)
	if _, r := e.written(t, e.u); r != 1 {
		t.Fatalf("the copy is there: %d rewards, want the spent one", r)
	}

	if _, err := e.db.Exec(`UPDATE public.reward SET ends_at = NULL`); err != nil {
		t.Fatal(err)
	}
	if err := e.s.RemoveResource(ctx, publicHash); err != nil {
		t.Fatal(err)
	}
	e.settle(t, "the copy is gone", 0, 0)
	if _, r := e.written(t, e.u); r != 0 {
		t.Errorf("the copy is gone: %d rewards, want none", r)
	}
	var lines []string
	for _, en := range hook.AllEntries() {
		if en.Message == "vault reward returned" {
			lines = append(lines, fmt.Sprint(en.Data["user_id"], " ", en.Data["resource_id"]))
		}
	}
	if want := []string{e.u.ID.String() + " " + publicHash}; !slices.Equal(lines, want) {
		t.Errorf("logged returns %v, want %v", lines, want)
	}
	e.rewardPledge(t, e.u, privateHash)
}

func TestRewardFits(t *testing.T) {
	for _, c := range []struct {
		bytes float64
		maxGB int
		want  bool
	}{
		{1, 20, true},
		{20 << 30, 20, true},
		{20<<30 + 1, 20, false},
		{0, 20, false},
		{1 << 30, 0, false},
	} {
		if got := RewardFits(c.bytes/(1<<30), c.maxGB); got != c.want {
			t.Errorf("%v bytes of %d GB: %v, want %v", c.bytes, c.maxGB, got, c.want)
		}
	}
}

func TestRewardTorrent(t *testing.T) {
	for id, want := range map[string]bool{
		publicHash:                              true,
		uploadHash:                              false,
		uploadHash[:12] + "1" + uploadHash[13:]: false, // home-hosted, nobody's
		"a71016d62482fedcba9876543210fedcba987654": false, // a link
	} {
		if got := RewardTorrent(id); got != want {
			t.Errorf("%s: %v, want %v", id, got, want)
		}
	}
}

// Why a page offers what it does, first answer first.
func TestRewardReason(t *testing.T) {
	const id = publicHash
	const link = "a71016d62482fedcba9876543210fedcba987654"
	const byte1 = 1. / (1 << 30)
	st := func(state reward.State) *reward.Status {
		return &reward.Status{State: state, Resources: 1, MaxGB: 20}
	}
	available := st(reward.StateAvailable)
	mine := &vaultModels.Pledge{}
	copied, coming := &vaultModels.Resource{Funded: true, Vaulted: true}, &vaultModels.Resource{Funded: true}
	noTerms, noLimit := st(reward.StateUsed), st(reward.StateAvailable)
	noTerms.Resources, noLimit.MaxGB = 0, 0
	const treatment, control = nextstep.ArmTreatment, nextstep.ArmControl
	for _, c := range []struct {
		name string
		st   *reward.Status
		id   string
		own  *vaultModels.Pledge
		r    *vaultModels.Resource
		vp   float64
		want Reason
	}{
		{"nothing in the Vault", available, id, nil, nil, 1, ReasonTry},
		{"the largest size", available, id, nil, nil, 20, ReasonTry},
		{"a byte larger", available, id, nil, nil, 20 + byte1, ReasonTooBig},
		{"unknown size", available, id, nil, nil, 0, ReasonPlan},
		{"no size in the terms", noLimit, id, nil, nil, 1, ReasonPlan},
		{"somebody's transfer", available, id, nil, coming, 1, ReasonTry},
		{"a finished copy", available, id, nil, copied, 1, ReasonPlan},
		{"a finished copy, too big", available, id, nil, copied, 21, ReasonTooBig},
		{"a pledge of one's own, a former member", available, id, mine, nil, 1, ReasonPlan},
		{"a pledge of one's own, too big", available, id, mine, nil, 21, ReasonPlan},
		{"an upload", available, uploadHash, nil, nil, 1, ReasonPlan},
		{"a link", available, link, nil, nil, 1, ReasonPlan},
		{"REWARDS is off", st(reward.StateNone), id, nil, nil, 1, ReasonPlan},
		{"the terms are gone", noTerms, id, nil, nil, 1, ReasonPlan},
		{"not read", nil, id, nil, nil, 1, ReasonPlan},

		{"pending here", st(reward.StatePending), id, mine, coming, 1, ReasonOwn},
		{"running here", st(reward.StateActive), id, mine, copied, 1, ReasonOwn},
		{"running here, too big for the terms of today", st(reward.StateActive), id, mine, copied, 21, ReasonOwn},
		{"over here, not deleted yet", st(reward.StateUsed), id, mine, copied, 1, ReasonUsed},
		{"pending here, its pledge gone", st(reward.StatePending), id, nil, &vaultModels.Resource{}, 1, ReasonUsed},
		{"running here, its pledge gone", st(reward.StateActive), id, nil, copied, 1, ReasonUsed},
		{"on another torrent, or over", st(reward.StateUsed), id, nil, nil, 1, ReasonUsed},
		{"on another torrent, this one too big", st(reward.StateUsed), id, nil, nil, 21, ReasonUsed},

		{"no torrent in particular", available, "", nil, nil, 0, ReasonTry},
		{"no torrent in particular, spent", st(reward.StateUsed), "", nil, nil, 0, ReasonUsed},
		{"no torrent in particular, no size in the terms", noLimit, "", nil, nil, 0, ReasonPlan},
	} {
		if got := RewardReason(c.st, c.id, c.own, c.r, c.vp, treatment); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		// Only a trial that is on is said to the control group.
		want := c.want
		if want != ReasonOwn {
			want = ""
		}
		if got := RewardReason(c.st, c.id, c.own, c.r, c.vp, control); got != want {
			t.Errorf("%s, control: %q, want %q", c.name, got, want)
		}
	}
}
