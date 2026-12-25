package vault

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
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
		UserID: u.ID, Kind: string(reward.KindVault), ResourceID: &hash, EmailNorm: u.ID.String(), Days: 3, EndsAt: endsAt})
	if err != nil {
		t.Fatal(err)
	}
}

// endReward puts the end of every reward in the past, and every pledge long
// before it.
func (e *uidsEnv) endReward(t *testing.T) {
	t.Helper()
	if _, err := e.db.Exec(`UPDATE public.reward SET ends_at = now() - interval '1 hour';
		UPDATE vault.pledge SET created_at = created_at - interval '30 days'`); err != nil {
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
// skipped and the next tried; the free ones are funded and take nothing.
func TestPlanFunding(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		amounts []float64
		total   *float64
		free    map[string]bool
		want    []bool
	}{
		{[]float64{1, 1, 1}, nil, nil, []bool{true, true, true}},
		{[]float64{1, 1, 1}, f(2), nil, []bool{true, true, false}},
		{[]float64{2, 1}, f(1.5), nil, []bool{false, true}},
		{[]float64{1, 5, 1}, f(2), nil, []bool{true, false, true}},
		{[]float64{1, 5, 1}, f(2), map[string]bool{"r2": true}, []bool{true, true, true}},
		{[]float64{5}, f(0), map[string]bool{"r1": true}, []bool{true}},
		{[]float64{5}, f(0), nil, []bool{false}},
		{[]float64{5, 1, 5}, f(0), map[string]bool{"r1": true, "r3": true}, []bool{true, false, true}},
	} {
		var pledges []vaultModels.Pledge
		for i, a := range c.amounts {
			pledges = append(pledges, vaultModels.Pledge{ResourceID: []string{"r1", "r2", "r3"}[i], Amount: a})
		}
		if got := planFunding(pledges, c.total, c.free); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v, free %v: %v, want %v", c.amounts, c.free, got, c.want)
		}
	}
}

// A reward funds its pledge from the start, before its copy is in, to its end,
// each its own.
func TestRewardFunding(t *testing.T) {
	now := time.Now()
	id, other, ahead, past := publicHash, privateHash, now.Add(time.Hour), now.Add(-time.Second)
	loading, running := models.Reward{ResourceID: &id}, models.Reward{ResourceID: &other, EndsAt: &ahead}
	over := models.Reward{ResourceID: &id, EndsAt: &past}
	for _, c := range []struct {
		name string
		rs   []models.Reward
		want map[string]bool
	}{
		{"no reward", nil, map[string]bool{}},
		{"the copy is on its way", []models.Reward{loading}, map[string]bool{id: true}},
		{"running", []models.Reward{running}, map[string]bool{other: true}},
		{"over", []models.Reward{over}, map[string]bool{}},
		{"its torrent is banned", []models.Reward{{EndsAt: &ahead}}, map[string]bool{}},
		{"two", []models.Reward{loading, running}, map[string]bool{id: true, other: true}},
		{"one of the two is over", []models.Reward{over, running}, map[string]bool{other: true}},
	} {
		if got := rewardFunding(c.rs, now); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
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
	if _, err := e.db.Exec(`INSERT INTO reward (user_id, kind, resource_id, email_norm, days) VALUES (?, 'another', ?, '', 1)`, u.ID, privateHash); err != nil {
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

// The points a page shows leave out the pledges the rewards pay for, and each of
// them carries its own reward, running or over.
func TestStatsLeaveTheRewardOut(t *testing.T) {
	e := newPassEnv(t)
	e.s.freezePeriod = time.Hour
	e.setTotal(t, e.u, 2)
	for _, id := range []string{publicHash, privateHash} {
		e.pledge(t, e.u, id)
		e.reward(t, e.u, id, nil)
	}
	e.answer(t, 2, false)
	check := func(when string, freeze time.Duration, frozen, funded, claimable, available float64) {
		t.Helper()
		e.s.freezePeriod = freeze
		st, ps, err := e.s.GetUserStats(context.Background(), e.u)
		if err != nil {
			t.Fatal(err)
		}
		if st.Frozen != frozen || st.Funded != funded || st.FundedTorrents != funded || st.Claimable != claimable || *st.Available != available || st.LoadingCount != 2 {
			t.Errorf("%s: %+v, available %v", when, *st, *st.Available)
		}
		if len(ps) != 2 {
			t.Errorf("%s: %d pledges, want 2", when, len(ps))
		}
		for _, p := range ps {
			if p.Reward == nil || *p.Reward.ResourceID != p.Pledge.ResourceID {
				t.Errorf("%s: the pledge on %s has reward %+v, want its own", when, p.Pledge.ResourceID, p.Reward)
			}
		}
	}
	check("running, frozen", time.Hour, 0, 0, 0, 2)
	check("running", 0, 0, 0, 0, 2)
	e.endReward(t)
	check("over, frozen", time.Hour, 2, 2, 0, 0)
	check("over", 0, 0, 2, 2, 0)

	// A pledge without one of its own is no reward's.
	if _, err := e.db.Exec(`DELETE FROM public.reward WHERE resource_id = ?`, publicHash); err != nil {
		t.Fatal(err)
	}
	_, ps, err := e.s.GetUserStats(context.Background(), e.u)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if (p.Reward != nil) != (p.Pledge.ResourceID == privateHash) {
			t.Errorf("one reward left: the pledge on %s has %+v", p.Pledge.ResourceID, p.Reward)
		}
	}
}

// What the balance does to a trial copy once its days are over, asked at any time
// before or after: the points go to the pledges made on them first, then to the
// copies whose days end earlier, and one still on trial at that moment takes
// none.
func TestRewardStays(t *testing.T) {
	e := newUIDsEnv(t)
	ctx := context.Background()
	total := func(u *auth.User, v any) {
		t.Helper()
		if _, err := e.db.Exec(`UPDATE vault.user_vp SET total = ? WHERE user_id = ?`, v, u.ID); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when string, u *auth.User, hash string, want bool) {
		t.Helper()
		var r models.Reward
		if err := e.db.Model(&r).Where("user_id = ? AND resource_id = ?", u.ID, hash).Select(); err != nil {
			t.Fatal(err)
		}
		if got, err := RewardStays(ctx, e.db, &r); err != nil || got != want {
			t.Errorf("%s: %v, %v; want %v", when, got, err, want)
		}
	}
	ahead := func(d time.Duration) *time.Time { at := time.Now().Add(d); return &at }
	for _, state := range []struct {
		name string
		ends *time.Time
	}{{"on its way", nil}, {"running", ahead(time.Hour)}, {"over", ahead(time.Second)}} {
		for _, trialFirst := range []bool{true, false} {
			when := fmt.Sprintf("%s, the trial first %v", state.name, trialFirst)
			u := e.user(t)
			hashes := []string{privateHash, publicHash}
			if trialFirst {
				slices.Reverse(hashes)
			}
			for _, h := range hashes {
				e.pledge(t, u, h)
			}
			e.reward(t, u, publicHash, state.ends)
			total(u, 2)
			check(when+", points for both", u, publicHash, true)
			total(u, 1)
			check(when+", points for one", u, publicHash, false)
			total(u, nil)
			check(when+", unlimited", u, publicHash, true)
			if _, err := e.db.Exec(`DELETE FROM vault.user_vp WHERE user_id = ?`, u.ID); err != nil {
				t.Fatal(err)
			}
			check(when+", no balance", u, publicHash, false)
		}
	}

	two := e.user(t)
	e.pledge(t, two, publicHash)
	e.pledge(t, two, privateHash)
	e.reward(t, two, publicHash, ahead(2*time.Hour))
	e.reward(t, two, privateHash, ahead(time.Hour))
	total(two, 1)
	check("the other still runs then", two, privateHash, true)
	check("the other is kept by then", two, publicHash, false)
	if _, err := e.db.Exec(`UPDATE public.reward SET ends_at = NULL WHERE user_id = ? AND resource_id = ?`, two.ID, publicHash); err != nil {
		t.Fatal(err)
	}
	check("the older other is on its way", two, privateHash, true)
	if _, err := e.db.Exec(`DELETE FROM vault.pledge WHERE user_id = ? AND resource_id = ?`, two.ID, privateHash); err != nil {
		t.Fatal(err)
	}
	total(two, 250)
	check("the pledge is removed", two, privateHash, false)
	if got, err := RewardStays(ctx, e.db, &models.Reward{UserID: two.ID}); err != nil || got {
		t.Errorf("its torrent is banned: %v, %v; want false", got, err)
	}
}

// What the points of a trial would do to the pledge on a free copy, asked while
// the reward still runs.
func TestRewardKeptByTrial(t *testing.T) {
	e := newUIDsEnv(t)
	u, other := e.user(t), e.user(t)
	e.pledge(t, u, privateHash) // older than the reward's
	e.pledge(t, u, publicHash)
	e.reward(t, u, publicHash, nil)
	e.reward(t, u, privateHash, nil)
	check := func(when string, u *auth.User, id string, points float64, want bool) {
		t.Helper()
		if got, err := RewardKeptByTrial(context.Background(), e.db, u.ID, id, points); err != nil || got != want {
			t.Errorf("%s: %v, %v; want %v", when, got, err, want)
		}
	}
	check("points for both", u, publicHash, 2, true)
	check("the older one takes the points", u, publicHash, 1, false)
	check("the older one", u, privateHash, 1, true)
	check("somebody else's pledge", other, publicHash, 2, false)
	if _, err := e.db.Exec(`UPDATE vault.pledge SET amount = 5 WHERE resource_id = ?`, privateHash); err != nil {
		t.Fatal(err)
	}
	check("the older one does not fit and is skipped", u, publicHash, 2, true)
	if _, err := e.db.Exec(`DELETE FROM vault.pledge WHERE user_id = ? AND resource_id = ?`, u.ID, publicHash); err != nil {
		t.Fatal(err)
	}
	check("the pledge is removed", u, publicHash, 250, false)
}

func TestGB(t *testing.T) {
	for _, c := range []struct {
		v    float64
		up   bool
		want string
	}{
		{20.1, true, "21"}, {20.1, false, "20"}, {11.9, false, "11"}, {10, true, "10"}, {250, false, "250"},
		{5.01, true, "5.1"}, {5.19, false, "5.1"}, {5, true, "5"}, {9.95, true, "10"},
		{0.02, true, "0.1"}, {0.02, false, "0.1"}, {0, false, "0"},
	} {
		if got := GB(c.v, c.up); got != c.want {
			t.Errorf("GB(%v, %v) = %s, want %s", c.v, c.up, got, c.want)
		}
	}
	// A size of one decimal is itself both ways: 1.1*10 is not above 11.
	for i := 1; i < 100; i++ {
		want := strconv.FormatFloat(float64(i)/10, 'f', -1, 64)
		if up, down := GB(float64(i)/10, true), GB(float64(i)/10, false); up != want || down != want {
			t.Errorf("GB(%s) = %s up, %s down", want, up, down)
		}
	}
}
