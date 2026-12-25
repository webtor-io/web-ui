package models

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
)

// vaultReward writes a new user's reward of the kind on a resource, of 3 days.
func vaultReward(t *testing.T, db *pg.DB, kind RewardKind, resourceID string, endsAt *time.Time) uuid.UUID {
	t.Helper()
	return rewardOf(t, db, kind, resourceID, 3, endsAt)
}

func rewardOf(t *testing.T, db *pg.DB, kind RewardKind, resourceID string, days int, endsAt *time.Time) uuid.UUID {
	t.Helper()
	email := uuid.NewV4().String() + "@example.com"
	u := createTestUser(t, db, email)
	if err := CreateReward(context.Background(), db, &Reward{UserID: u, Kind: kind, ResourceID: &resourceID, EmailNorm: email, Days: days, EndsAt: endsAt}); err != nil {
		t.Fatal(err)
	}
	return u
}

// rewardOfUser is the user's only reward.
func rewardOfUser(t *testing.T, db *pg.DB, u uuid.UUID) Reward {
	t.Helper()
	rs, err := GetUserRewards(context.Background(), db, u)
	if err != nil || len(rs) != 1 {
		t.Fatalf("rewards %+v, %v; want one", rs, err)
	}
	return rs[0]
}

func execSQL(t *testing.T, db *pg.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

// A reward's days run from the moment its copy is in the Vault, as many as it
// was started on, and a date once set stays.
func TestStampVaultRewardEnds(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	execSQL(t, db, `INSERT INTO vault.resource (resource_id, name, required_vp, funded_vp, funded, vaulted, vaulted_at)
		VALUES ('ready', '', 1, 1, true, true, ?0), ('loading', '', 1, 1, true, false, NULL)`, at)
	dated := at.Add(12 * time.Hour)
	five, two := rewardOf(t, db, RewardVault, "ready", 5, nil), rewardOf(t, db, RewardVault, "ready", 2, nil)
	loading := vaultReward(t, db, RewardVault, "loading", nil)
	before, another := vaultReward(t, db, RewardVault, "ready", &dated), vaultReward(t, db, RewardFilm, "ready", nil)

	if n, err := StampVaultRewardEnds(ctx, db); err != nil || n != 2 {
		t.Fatalf("stamped %d, %v; want 2", n, err)
	}
	inFive, inTwo := at.AddDate(0, 0, 5), at.AddDate(0, 0, 2)
	for _, c := range []struct {
		name string
		user uuid.UUID
		want *time.Time
	}{
		{"the copy is in, 5 days", five, &inFive},
		{"the copy is in, 2 days", two, &inTwo},
		{"the copy is on its way", loading, nil},
		{"dated before", before, &dated},
		{"another kind", another, nil},
	} {
		got := rewardOfUser(t, db, c.user).EndsAt
		if (got == nil) != (c.want == nil) || got != nil && !got.Equal(*c.want) {
			t.Errorf("%s: ends at %v, want %v", c.name, got, c.want)
		}
	}
	if n, err := StampVaultRewardEnds(ctx, db); err != nil || n != 0 {
		t.Errorf("again: stamped %d, %v; want 0", n, err)
	}
}

// Only the reward on this torrent that never got its date goes.
func TestDeletePendingVaultReward(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	past := time.Now().Add(-time.Hour)
	for _, c := range []struct {
		name     string
		kind     RewardKind
		resource string
		endsAt   *time.Time
		want     bool
	}{
		{"pending", RewardVault, "r", nil, true},
		{"spent", RewardVault, "r", &past, false},
		{"on another torrent", RewardVault, "other", nil, false},
		{"another kind", RewardFilm, "r", nil, false},
	} {
		u := vaultReward(t, db, c.kind, c.resource, c.endsAt)
		if got, err := DeletePendingVaultReward(ctx, db, u, "r"); err != nil || got != c.want {
			t.Errorf("%s: %v, %v; want %v", c.name, got, err, c.want)
		}
		if rs, err := GetUserRewards(ctx, db, u); err != nil || (len(rs) == 0) != c.want {
			t.Errorf("%s: left %+v, %v", c.name, rs, err)
		}
	}
	u := vaultReward(t, db, RewardVault, "r", nil)
	if got, err := DeletePendingVaultReward(ctx, db, uuid.NewV4(), "r"); err != nil || got {
		t.Errorf("somebody else: %v, %v; want nothing", got, err)
	}
	rewardOfUser(t, db, u)
}

// Only a vault reward without a date and without a pledge of its account on its
// torrent goes.
func TestDeleteVaultRewardsWithoutPledge(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	execSQL(t, db, `INSERT INTO vault.resource (resource_id, name, required_vp, funded_vp) VALUES ('r', '', 1, 1), ('other', '', 1, 1)`)
	past := time.Now().Add(-time.Hour)
	var want []uuid.UUID
	for _, c := range []struct {
		name   string
		kind   RewardKind
		endsAt *time.Time
		pledge string // the resource the account has a pledge on
		gone   bool
	}{
		{"on its way", RewardVault, nil, "r", false},
		{"no pledge", RewardVault, nil, "", true},
		{"a pledge on another torrent", RewardVault, nil, "other", true},
		{"spent", RewardVault, &past, "", false},
		{"another kind", RewardFilm, nil, "", false},
	} {
		u := vaultReward(t, db, c.kind, "r", c.endsAt)
		if c.pledge != "" {
			execSQL(t, db, `INSERT INTO vault.pledge (resource_id, user_id, amount) VALUES (?, ?, 1)`, c.pledge, u)
		}
		if c.gone {
			want = append(want, u)
		}
	}
	rs, err := DeleteVaultRewardsWithoutPledge(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var got []uuid.UUID
	for _, r := range rs {
		got = append(got, r.UserID)
		if r.ResourceID == nil || *r.ResourceID != "r" {
			t.Errorf("deleted %+v, want its torrent told", r)
		}
	}
	if !sameUsers(got, want) {
		t.Errorf("deleted %v, want those without a pledge: %v", got, want)
	}
	var left []uuid.UUID
	if _, err := db.Query(&left, `SELECT user_id FROM reward WHERE kind = ?`, RewardVault); err != nil || len(left) != 2 {
		t.Errorf("left %v, %v; want the first and the spent", left, err)
	}
}

// Who the end pass has to take funding from: the ended reward's pledge is
// still funded, and the balance does not cover the funded pledges.
func TestGetOverfundedVaultRewardUsers(t *testing.T) {
	db := startTestPostgres(t)
	past, ahead := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	zero, one, two := 0., 1., 2.
	execSQL(t, db, `INSERT INTO vault.resource (resource_id, name, required_vp, funded_vp) VALUES ('r', '', 1, 1), ('other', '', 1, 1)`)
	var want []uuid.UUID
	for _, c := range []struct {
		name   string
		kind   RewardKind
		endsAt *time.Time
		funded bool // the reward's pledge
		other  bool // the other one
		total  *float64
		in     bool
	}{
		{"over, no points", RewardVault, &past, true, true, &zero, true},
		{"over, points for one of the two", RewardVault, &past, true, true, &one, true},
		{"over, points for one, the other has no funding", RewardVault, &past, true, false, &one, false},
		{"over, points for both", RewardVault, &past, true, true, &two, false},
		{"over, unlimited", RewardVault, &past, true, true, nil, false},
		{"over, its pledge has lost its funding", RewardVault, &past, false, true, &zero, false},
		{"still running", RewardVault, &ahead, true, true, &zero, false},
		{"the copy is on its way", RewardVault, nil, true, true, &zero, false},
		{"another kind", RewardFilm, &past, true, true, &zero, false},
	} {
		u := vaultReward(t, db, c.kind, "r", c.endsAt)
		execSQL(t, db, `INSERT INTO vault.user_vp (user_id, total) VALUES (?, ?)`, u, c.total)
		execSQL(t, db, `INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES ('r', ?0, 1, ?1), ('other', ?0, 1, ?2)`, u, c.funded, c.other)
		if c.in {
			want = append(want, u)
		}
	}
	// Two copies over at once: one user, once.
	both := vaultReward(t, db, RewardVault, "r", &past)
	other := "other"
	if err := CreateReward(context.Background(), db, &Reward{UserID: both, Kind: RewardVault, ResourceID: &other, EmailNorm: "both", Days: 3, EndsAt: &past}); err != nil {
		t.Fatal(err)
	}
	execSQL(t, db, `INSERT INTO vault.user_vp (user_id, total) VALUES (?, 0)`, both)
	execSQL(t, db, `INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES ('r', ?0, 1, true), ('other', ?0, 1, true)`, both)
	want = append(want, both)
	got, err := GetOverfundedVaultRewardUsers(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if !sameUsers(got, want) {
		t.Errorf("got %v, want the first two and the last, each once: %v", got, want)
	}
}

func sameUsers(a, b []uuid.UUID) bool {
	set := func(ids []uuid.UUID) map[uuid.UUID]int {
		m := map[uuid.UUID]int{}
		for _, id := range ids {
			m[id]++
		}
		return m
	}
	return reflect.DeepEqual(set(a), set(b))
}

// Those with their own pledge: not when it is removed, nor when the torrent was
// saved again on points.
func TestGetVaultRewardsOf(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	past := time.Now().Add(-time.Hour)
	execSQL(t, db, `INSERT INTO vault.resource (resource_id, name, required_vp, funded_vp) VALUES ('r1', '', 1, 1), ('r2', '', 1, 1), ('r3', '', 1, 1)`)
	pledged := func(kind RewardKind, id string, endsAt *time.Time) uuid.UUID {
		u := vaultReward(t, db, kind, id, endsAt)
		execSQL(t, db, `INSERT INTO vault.pledge (resource_id, user_id, amount, created_at) SELECT resource_id, user_id, 1, started_at FROM reward WHERE user_id = ?`, u)
		return u
	}
	a, b := pledged(RewardVault, "r1", nil), pledged(RewardVault, "r2", &past)
	pledged(RewardVault, "r3", nil)
	pledged(RewardFilm, "r1", nil)
	vaultReward(t, db, RewardVault, "r1", nil)
	execSQL(t, db, `UPDATE vault.pledge SET created_at = created_at + interval '1 second' WHERE user_id = ?`, pledged(RewardVault, "r1", nil))

	rs, err := GetVaultRewardsOf(ctx, db, []string{"r1", "r2", "nobody's"})
	if err != nil {
		t.Fatal(err)
	}
	var got []uuid.UUID
	for _, r := range rs {
		got = append(got, r.UserID)
	}
	if !sameUsers(got, []uuid.UUID{a, b}) {
		t.Errorf("rewards of r1 and r2: %+v, want those of %v and %v", rs, a, b)
	}
	if rs, err := GetVaultRewardsOf(ctx, db, nil); err != nil || len(rs) != 0 {
		t.Errorf("rewards of nothing: %+v, %v", rs, err)
	}
}

// A banned torrent leaves neither its hash nor its file in the reward table,
// and the reward is spent: the row stays and is over. Another torrent's reward
// is not touched.
func TestPurgeSpendsTheReward(t *testing.T) {
	db := startTestPostgres(t)
	past, ahead := time.Now().Add(-time.Hour).Truncate(time.Second), time.Now().Add(time.Hour).Truncate(time.Second)
	execSQL(t, db, `INSERT INTO vault.resource (resource_id, name, required_vp, funded_vp) VALUES ('banned', '', 1, 1), ('kept', '', 1, 1)`)
	loading, running := vaultReward(t, db, RewardVault, "banned", nil), vaultReward(t, db, RewardVault, "banned", &ahead)
	over, kept := vaultReward(t, db, RewardVault, "banned", &past), vaultReward(t, db, RewardVault, "kept", nil)
	for u, r := range map[uuid.UUID]string{loading: "banned", running: "banned", over: "banned", kept: "kept"} {
		execSQL(t, db, `INSERT INTO vault.pledge (resource_id, user_id, amount) VALUES (?, ?, 1)`, r, u)
	}
	film := vaultReward(t, db, RewardFilm, "banned", &ahead)
	execSQL(t, db, `UPDATE reward SET content_id = 'file' WHERE user_id IN (?, ?)`, film, kept)
	if err := PurgeResourceByID(context.Background(), db, "banned"); err != nil {
		t.Fatal(err)
	}
	soon := time.Now().Add(time.Minute) // the server's clock is not this one
	for name, u := range map[string]uuid.UUID{"loading": loading, "running": running, "over": over, "film": film} {
		r := rewardOfUser(t, db, u)
		if r.ResourceID != nil || r.ContentID != nil || r.EndsAt == nil || r.EndsAt.After(soon) {
			t.Errorf("%s: resource %v, content %v, ends at %v; want none, over", name, r.ResourceID, r.ContentID, r.EndsAt)
		}
		if u == over && !r.EndsAt.Equal(past) {
			t.Errorf("over: ends at %v, want the old %v", r.EndsAt, past)
		}
	}
	if r := rewardOfUser(t, db, kept); r.ResourceID == nil || r.ContentID == nil || r.EndsAt != nil {
		t.Errorf("another torrent's reward: %+v, want it untouched", r)
	}
}
