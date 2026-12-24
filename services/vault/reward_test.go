package vault

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"

	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/reward"
)

// reward writes u's Vault reward on hash.
func (e *uidsEnv) reward(t *testing.T, u *auth.User, hash string, endsAt *time.Time) {
	t.Helper()
	err := models.CreateReward(context.Background(), e.db, &models.Reward{
		UserID: u.ID, Kind: string(reward.KindVault), ResourceID: &hash, EmailNorm: u.ID.String(), EndsAt: endsAt})
	if err != nil {
		t.Fatal(err)
	}
}

// endReward puts the end of every reward in the past.
func (e *uidsEnv) endReward(t *testing.T) {
	t.Helper()
	if _, err := e.db.Exec(`UPDATE public.reward SET ends_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
}

// recalculate is recalculatePledgeFunding for u at total, in a transaction.
func (e *uidsEnv) recalculate(t *testing.T, u *auth.User, total float64) {
	t.Helper()
	err := e.db.RunInTransaction(context.Background(), func(tx *pg.Tx) error {
		_, err := e.s.recalculatePledgeFunding(context.Background(), tx, u, &total)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (e *uidsEnv) wantPledge(t *testing.T, when string, u *auth.User, hash string, funded bool) {
	t.Helper()
	p, err := vaultModels.GetUserResourcePledge(context.Background(), e.db, u.ID, hash)
	if err != nil || p == nil {
		t.Fatalf("%s: pledge %v, %v", when, p, err)
	}
	if p.Funded != funded {
		t.Errorf("%s: pledge on %s funded %v, want %v", when, hash, p.Funded, funded)
	}
}

// The oldest pledges the total covers are funded, one that does not fit
// skipped and the next tried; the free one is funded and takes nothing.
func TestPlanFunding(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		amounts []float64
		total   *float64
		free    string
		want    []bool
	}{
		{[]float64{1, 1, 1}, nil, "", []bool{true, true, true}},
		{[]float64{1, 1, 1}, f(2), "", []bool{true, true, false}},
		{[]float64{2, 1}, f(1.5), "", []bool{false, true}},
		{[]float64{1, 5, 1}, f(2), "", []bool{true, false, true}},
		{[]float64{1, 5, 1}, f(2), "r2", []bool{true, true, true}},
		{[]float64{5}, f(0), "r1", []bool{true}},
		{[]float64{5}, f(0), "", []bool{false}},
	} {
		var pledges []vaultModels.Pledge
		for i, a := range c.amounts {
			pledges = append(pledges, vaultModels.Pledge{ResourceID: []string{"r1", "r2", "r3"}[i], Amount: a})
		}
		if got := planFunding(pledges, c.total, c.free); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v, free %q: %v, want %v", c.amounts, c.free, got, c.want)
		}
	}
}

// A reward funds its pledge from the start, before its copy is in, to its end.
func TestRewardFunding(t *testing.T) {
	now := time.Now()
	id, ahead, past := publicHash, now.Add(time.Hour), now.Add(-time.Second)
	for _, c := range []struct {
		name string
		r    *models.Reward
		want string
	}{
		{"no reward", nil, ""},
		{"the copy is on its way", &models.Reward{ResourceID: &id}, id},
		{"running", &models.Reward{ResourceID: &id, EndsAt: &ahead}, id},
		{"over", &models.Reward{ResourceID: &id, EndsAt: &past}, ""},
		{"its torrent is banned", &models.Reward{EndsAt: &ahead}, ""},
	} {
		if got := rewardFunding(c.r, now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Without a point the reward's pledge stays funded while the reward runs, and
// only that one: a reward of another kind pays for no pledge. Once it is over
// the pledge is like any other.
func TestActiveRewardPledgeStaysFundedAtZero(t *testing.T) {
	e := newUIDsEnv(t)
	u := e.user(t)
	e.pledge(t, u, privateHash)
	e.pledge(t, u, publicHash)
	e.reward(t, u, publicHash, nil)
	if _, err := e.db.Exec(`INSERT INTO reward_kind (kind, days) VALUES ('another', 1);
		INSERT INTO reward (user_id, kind, resource_id, email_norm) VALUES (?, 'another', ?, '')`, u.ID, privateHash); err != nil {
		t.Fatal(err)
	}

	e.recalculate(t, u, 0)
	e.wantPledge(t, "running", u, publicHash, true)
	e.wantPledge(t, "running", u, privateHash, false)
	e.wantFunding(t, "running", 1, true)

	e.endReward(t)
	e.recalculate(t, u, 0)
	e.wantPledge(t, "over", u, publicHash, false)
	e.wantFunding(t, "over", 0, false)
}

// The points of a balance are free for other pledges while the reward pays
// for its own.
func TestRequireVPLeavesTheRewardOut(t *testing.T) {
	e := newUIDsEnv(t)
	ctx := context.Background()
	u := e.user(t)
	e.pledge(t, u, publicHash)
	e.setTotal(t, u, 1)
	e.reward(t, u, publicHash, nil)
	if err := requireVP(ctx, e.db, u.ID, 1); err != nil {
		t.Errorf("running: %v, want the point free", err)
	}
	e.endReward(t)
	if err := requireVP(ctx, e.db, u.ID, 1); !errors.Is(err, ErrInsufficientVP) {
		t.Errorf("over: %v, want %v", err, ErrInsufficientVP)
	}
}

// The points a page shows leave out the pledge the reward pays for, and that
// pledge carries the reward, running or over.
func TestStatsLeaveTheRewardOut(t *testing.T) {
	e := newPassEnv(t)
	e.s.freezePeriod = time.Hour
	e.setTotal(t, e.u, 1)
	e.pledge(t, e.u, publicHash)
	e.reward(t, e.u, publicHash, nil)
	e.answer(t, 1, false)
	check := func(when string, freeze time.Duration, frozen, funded, claimable, available float64) {
		t.Helper()
		e.s.freezePeriod = freeze
		st, ps, err := e.s.GetUserStats(context.Background(), e.u)
		if err != nil {
			t.Fatal(err)
		}
		if st.Frozen != frozen || st.Funded != funded || st.FundedTorrents != funded || st.Claimable != claimable || *st.Available != available || st.LoadingCount != 1 {
			t.Errorf("%s: %+v, available %v", when, *st, *st.Available)
		}
		if len(ps) != 1 || ps[0].Reward == nil {
			t.Errorf("%s: pledges %+v, want one with its reward", when, ps)
		}
	}
	check("running, frozen", time.Hour, 0, 0, 0, 1)
	check("running", 0, 0, 0, 0, 1)
	e.endReward(t)
	check("over, frozen", time.Hour, 1, 1, 0, 0)
	check("over", 0, 0, 1, 1, 0)

	// Another pledge is no reward's.
	if _, err := e.db.Exec(`UPDATE public.reward SET resource_id = ?`, privateHash); err != nil {
		t.Fatal(err)
	}
	if _, ps, err := e.s.GetUserStats(context.Background(), e.u); err != nil || len(ps) != 1 || ps[0].Reward != nil {
		t.Errorf("the reward of another torrent: %+v, %v", ps, err)
	}
}

// What the points of a trial would do to the reward's pledge, asked while the
// reward still runs.
func TestRewardKeptByTrial(t *testing.T) {
	e := newUIDsEnv(t)
	u, other := e.user(t), e.user(t)
	e.pledge(t, u, privateHash) // older than the reward's
	e.pledge(t, u, publicHash)
	e.reward(t, u, publicHash, nil)
	e.pledge(t, other, publicHash)
	check := func(when string, u *auth.User, points float64, want bool) {
		t.Helper()
		if got, err := RewardKeptByTrial(context.Background(), e.db, u.ID, points); err != nil || got != want {
			t.Errorf("%s: %v, %v; want %v", when, got, err, want)
		}
	}
	check("points for both", u, 2, true)
	check("the older one takes the points", u, 1, false)
	check("no reward", other, 2, false)
	if _, err := e.db.Exec(`UPDATE vault.pledge SET amount = 5 WHERE resource_id = ?`, privateHash); err != nil {
		t.Fatal(err)
	}
	check("the older one does not fit and is skipped", u, 2, true)
	if _, err := e.db.Exec(`DELETE FROM vault.pledge WHERE user_id = ? AND resource_id = ?`, u.ID, publicHash); err != nil {
		t.Fatal(err)
	}
	check("the pledge is removed", u, 250, false)
}
