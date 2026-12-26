package models

import (
	"context"
	"reflect"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
)

// What a reward is started on is read back, and the database refuses one
// without its kind or its days, or with a bucket out of range.
func TestCreateReward(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	a := createTestUser(t, db, "a@example.com")
	id, content, rate, bucket := "4000000000000000000000000000000000000001", "c1", uint64(40), 0
	ends := time.Now().Add(72 * time.Hour).Truncate(time.Second)

	pending := &Reward{UserID: a, Kind: RewardVault, ResourceID: &id, EmailNorm: "a@example.com", Days: 3, NxBucket: &bucket}
	if err := CreateReward(ctx, db, pending); err != nil {
		t.Fatal(err)
	}
	if pending.RewardID == uuid.Nil || pending.StartedAt.IsZero() {
		t.Errorf("the created reward has no id or start: %+v", pending)
	}
	running := &Reward{UserID: a, Kind: RewardFilm, ContentID: &content, EmailNorm: "a@example.com", Days: 5, Rate: &rate, EndsAt: &ends}
	if err := CreateReward(ctx, db, running); err != nil {
		t.Fatal(err)
	}
	outOfRange := 100
	for name, r := range map[string]*Reward{
		"no kind":               {UserID: a, EmailNorm: "a@example.com", Days: 3},
		"no days":               {UserID: a, Kind: RewardVault, EmailNorm: "a@example.com"},
		"a bucket out of range": {UserID: a, Kind: RewardVault, EmailNorm: "a@example.com", Days: 3, NxBucket: &outOfRange},
	} {
		if err := CreateReward(ctx, db, r); err == nil {
			t.Errorf("%s: written", name)
		}
	}

	before := &Reward{UserID: a, Kind: RewardVault, EmailNorm: "a@example.com", Days: 3, StartedAt: time.Now().Add(-time.Hour)}
	if err := CreateReward(ctx, db, before); err != nil {
		t.Fatal(err)
	}

	got, err := GetUserRewards(ctx, db, a)
	if err != nil || len(got) != 3 {
		t.Fatalf("rewards %+v, %v; want three", got, err)
	}
	// By kind, the oldest first.
	if r := got[2]; r.RewardID != running.RewardID || r.ResourceID != nil || r.ContentID == nil || *r.ContentID != content ||
		r.Days != 5 || r.Rate == nil || *r.Rate != rate || r.EndsAt == nil || !r.EndsAt.Equal(ends) || r.NxBucket != nil {
		t.Errorf("running: %+v", r)
	}
	if got[0].RewardID != before.RewardID {
		t.Errorf("first %+v, want the older of the kind", got[0])
	}
	if r := got[1]; r.RewardID != pending.RewardID || r.Kind != RewardVault || r.ResourceID == nil || *r.ResourceID != id || r.ContentID != nil ||
		r.Days != 3 || r.Rate != nil || r.EndsAt != nil || r.EmailNorm != "a@example.com" || r.NxBucket == nil || *r.NxBucket != 0 {
		t.Errorf("pending: %+v", r)
	}
}

// The kind's rewards of the account and of the address, oldest first; the
// account's own with that address is one, not two.
func TestGetKindRewards(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	a, b, c := createTestUser(t, db, "a@example.com"), createTestUser(t, db, "a+1@example.com"), createTestUser(t, db, "c@example.com")
	at := time.Now().Add(-time.Hour)
	add := func(u uuid.UUID, kind RewardKind, norm string, ago time.Duration) uuid.UUID {
		t.Helper()
		r := &Reward{UserID: u, Kind: kind, EmailNorm: norm, Days: 3, StartedAt: at.Add(-ago)}
		if err := CreateReward(ctx, db, r); err != nil {
			t.Fatal(err)
		}
		return r.RewardID
	}
	own := add(a, RewardVault, "a@example.com", 1*time.Minute)
	alias := add(b, RewardVault, "a@example.com", 3*time.Minute)
	before := add(a, RewardVault, "old@example.com", 2*time.Minute) // before the account changed its address
	add(a, RewardFilm, "a@example.com", 0)
	add(c, RewardVault, "c@example.com", 0)

	rs, err := GetKindRewards(ctx, db, a, "a@example.com", RewardVault)
	if err != nil {
		t.Fatal(err)
	}
	var got []uuid.UUID
	for _, r := range rs {
		got = append(got, r.RewardID)
	}
	if want := []uuid.UUID{alias, before, own}; !reflect.DeepEqual(got, want) {
		t.Errorf("rewards %v, want %v", got, want)
	}
	if rs, err := GetKindRewards(ctx, db, uuid.NewV4(), "nobody@example.com", RewardVault); err != nil || len(rs) != 0 {
		t.Errorf("nobody's: %+v, %v", rs, err)
	}
}

func TestRewardGoesWithTheAccount(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	a := createTestUser(t, db, "gone@example.com")
	if err := CreateReward(ctx, db, &Reward{UserID: a, Kind: RewardVault, EmailNorm: "gone@example.com", Days: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM "user" WHERE user_id = ?`, a); err != nil {
		t.Fatal(err)
	}
	if got, err := GetUserRewards(ctx, db, a); err != nil || len(got) != 0 {
		t.Errorf("rewards after the account: %+v, %v", got, err)
	}
}

// A reward moves to another content while it is young, with nothing else about
// it changed; one that is older, or gone, does not.
func TestMoveReward(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	a := createTestUser(t, db, "a@example.com")
	title, rate, ends := "tt1", uint64(50), time.Now().Add(72*time.Hour)
	r := &Reward{UserID: a, Kind: RewardStremio, ContentID: &title, EmailNorm: "a@example.com", Days: 3, Rate: &rate, StartedAt: time.Now().Add(-10 * time.Minute), EndsAt: &ends}
	other := &Reward{UserID: a, Kind: RewardStremio, ContentID: &title, EmailNorm: "a@example.com", Days: 3, StartedAt: time.Now().Add(-time.Hour)}
	for _, r := range []*Reward{r, other} {
		if err := CreateReward(ctx, db, r); err != nil {
			t.Fatal(err)
		}
	}
	rows := func() (young, old Reward) {
		t.Helper()
		rs, err := GetUserRewards(ctx, db, a)
		if err != nil || len(rs) != 2 {
			t.Fatalf("%+v, %v; want two", rs, err)
		}
		return rs[1], rs[0]
	}
	before, old := rows()
	for _, c := range []struct {
		name  string
		id    uuid.UUID
		since time.Duration
		moved bool
	}{
		{"too old", r.RewardID, 5 * time.Minute, false},
		{"gone", uuid.NewV4(), 30 * time.Minute, false},
		{"young", r.RewardID, 30 * time.Minute, true},
	} {
		moved, err := MoveReward(ctx, db, c.id, "tt2", time.Now().Add(-c.since))
		if err != nil || moved != c.moved {
			t.Errorf("%s: %v, %v; want %v", c.name, moved, err, c.moved)
		}
		want := before
		if c.moved {
			want.ContentID = new("tt2")
		}
		if got, gotOld := rows(); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(gotOld, old) {
			t.Errorf("%s: %+v and %+v, want %+v and %+v", c.name, got, gotOld, want, old)
		}
	}
}
