package vault

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"

	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
)

const lowBody = `{"uids":null,"low_priority":true}`

// startReward is the start CreateRewardPledge is given: it writes u's reward.
func startReward(u *auth.User, hash string) func(pg.DBI) error {
	return func(db pg.DBI) error {
		return models.CreateReward(context.Background(), db, &models.Reward{
			UserID: u.ID, Kind: string(reward.KindVault), ResourceID: &hash, EmailNorm: u.ID.String()})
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

// A free account's copy: funded without a point, queued at low priority, and
// the reward written with it, its days not started. The balance row is made on
// the way, and is held before the reward starts.
func TestRewardPledgeAtZeroPoints(t *testing.T) {
	e := newFreeEnv(t)
	if _, err := e.db.Exec(`DELETE FROM vault.user_vp`); err != nil {
		t.Fatal(err)
	}
	start := func(db pg.DBI) error {
		if _, err := e.db.Exec(`SELECT 1 FROM vault.user_vp FOR UPDATE NOWAIT`); err == nil {
			t.Error("the balance row is free while the reward starts")
		}
		return startReward(e.u, publicHash)(db)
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
	taken := func(pg.DBI) error { return models.ErrRewardTaken }
	for _, c := range []struct {
		name  string
		set   string // changes the resource after it was read
		start func(pg.DBI) error
		want  error
	}{
		{"a finished copy", `vaulted = true, vaulted_at = now()`, nil, ErrRewardStored},
		{"too big", `required_vp = 20.000000001`, nil, ErrRewardTooBig},
		{"unknown size", `required_vp = 0`, nil, ErrRewardTooBig},
		{"taken", `vaulted = true, vaulted_at = now()`, taken, models.ErrRewardTaken},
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
	deadline := time.Now().Add(20 * time.Second)
	for waiting := 0; waiting == 0; time.Sleep(10 * time.Millisecond) {
		if _, err := e.db.QueryOne(pg.Scan(&waiting), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("the pledge does not wait for the row")
		}
	}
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
		case !errors.Is(err, models.ErrRewardTaken):
			t.Errorf("%v, want %v", err, models.ErrRewardTaken)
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
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.vault.onPut = cancel
	if _, err := e.s.CreatePledge(ctx, e.user(t), e.resource(t)); err == nil {
		t.Fatal("the pledge of a closed request went through")
	}
	if n := len(e.queued(publicHash)); n != 2 {
		t.Errorf("%d PUTs, want the reward's and the payer's", n)
	}
	if n := len(e.vault.with(http.MethodDelete, "/resource/"+publicHash)); n != 0 {
		t.Errorf("%d DELETEs, want none", n)
	}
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

// What a page shows of the account's reward on a torrent.
func TestRewardOffer(t *testing.T) {
	id, other := publicHash, privateHash
	const link = "a71016d62482fedcba9876543210fedcba987654"
	on := func(state reward.State, id *string) *reward.Status {
		return &reward.Status{State: state, MaxGB: 20, Reward: &models.Reward{ResourceID: id}}
	}
	available := &reward.Status{State: reward.StateAvailable, MaxGB: 20}
	mine := &vaultModels.Pledge{}
	copied := &vaultModels.Resource{Funded: true, Vaulted: true}
	const treatment, control = nextstep.ArmTreatment, nextstep.ArmControl
	for _, c := range []struct {
		name string
		st   *reward.Status
		id   string
		own  *vaultModels.Pledge
		r    *vaultModels.Resource
		vp   float64
		arm  string
		show bool
	}{
		{"nothing in the Vault", available, id, nil, nil, 1, treatment, true},
		{"the largest size", available, id, nil, nil, 20, treatment, true},
		{"larger", available, id, nil, nil, 20 + 1./(1<<30), treatment, false},
		{"unknown size", available, id, nil, nil, 0, treatment, false},
		{"somebody's transfer", available, id, nil, &vaultModels.Resource{Funded: true}, 1, treatment, true},
		{"a finished copy", available, id, nil, copied, 1, treatment, false},
		{"a pledge of one's own", available, id, mine, nil, 1, treatment, false},
		{"an upload", available, uploadHash, nil, nil, 1, treatment, false},
		{"a link", available, link, nil, nil, 1, treatment, false},
		{"control", available, id, nil, nil, 1, control, false},
		{"not offered", &reward.Status{State: reward.StateNone, MaxGB: 20}, id, nil, nil, 1, treatment, false},
		{"no status", nil, id, nil, nil, 1, treatment, false},
		{"pending here", on(reward.StatePending, &id), id, mine, &vaultModels.Resource{Funded: true}, 1, treatment, true},
		{"running here", on(reward.StateActive, &id), id, mine, copied, 1, treatment, true},
		{"running here, control", on(reward.StateActive, &id), id, mine, copied, 1, control, true},
		{"over here", on(reward.StateEnded, &id), id, mine, copied, 1, treatment, true},
		{"running elsewhere", on(reward.StateActive, &other), id, nil, nil, 1, treatment, false},
		{"spent on a banned torrent", on(reward.StateEnded, nil), id, nil, nil, 1, treatment, false},
		{"had here, on a paid plan now", on(reward.StateNone, &id), id, mine, copied, 1, treatment, false},
	} {
		want := c.st
		if !c.show {
			want = nil
		}
		if got := RewardOffer(c.st, c.id, c.own, c.r, c.vp, c.arm); got != want {
			t.Errorf("%s: %+v, want %+v", c.name, got, want)
		}
	}
}
