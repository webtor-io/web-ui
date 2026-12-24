package models

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
)

func TestRewardKindsAreSeeded(t *testing.T) {
	db := startTestPostgres(t)
	kinds, err := GetRewardKinds(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	gb := 20
	if want := []RewardKind{{Kind: "vault", Enabled: true, Days: 3, MaxGB: &gb}}; !reflect.DeepEqual(kinds, want) {
		t.Errorf("kinds: %+v, want %+v", kinds, want)
	}
}

// One reward of a kind per account, and one per address: an alias of the same
// mailbox on another account does not get a second one. Any other failure is
// not ErrRewardTaken.
func TestCreateRewardIsOncePerAccountAndPerEmail(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO reward_kind (kind, days) VALUES ('another', 1)`); err != nil {
		t.Fatal(err)
	}
	a, b := createTestUser(t, db, "a.b@gmail.com"), createTestUser(t, db, "ab+1@gmail.com")
	const norm = "ab@gmail.com"
	id := "4000000000000000000000000000000000000001"
	ends := time.Now().Add(72 * time.Hour).Truncate(time.Second)
	bucket := func(v int) *int { return &v }

	first := &Reward{UserID: a, Kind: "vault", ResourceID: &id, EmailNorm: norm, NxBucket: bucket(0)}
	if err := CreateReward(ctx, db, first); err != nil {
		t.Fatal(err)
	}
	if first.RewardID == uuid.Nil || first.StartedAt.IsZero() {
		t.Errorf("the created reward has no id or start: %+v", first)
	}
	for _, c := range []struct {
		name  string
		r     Reward
		taken bool // ErrRewardTaken; else a failure of another kind
	}{
		{"the account again, another address", Reward{UserID: a, Kind: "vault", EmailNorm: "other@example.com"}, true},
		{"the address again, another account", Reward{UserID: b, Kind: "vault", EmailNorm: norm}, true},
		{"a kind that does not exist", Reward{UserID: b, Kind: "none", EmailNorm: "x@example.com"}, false},
		{"a bucket out of range", Reward{UserID: b, Kind: "vault", EmailNorm: "x@example.com", NxBucket: bucket(100)}, false},
	} {
		if err := CreateReward(ctx, db, &c.r); err == nil || errors.Is(err, ErrRewardTaken) != c.taken {
			t.Errorf("%s: %v, want taken %v", c.name, err, c.taken)
		}
	}
	// Another kind is another reward.
	if err := CreateReward(ctx, db, &Reward{UserID: b, Kind: "another", EmailNorm: norm, EndsAt: &ends}); err != nil {
		t.Fatal(err)
	}

	got, err := GetUserRewards(ctx, db, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("a's rewards: %+v, want one", got)
	}
	if r := got[0]; r.RewardID != first.RewardID || r.Kind != "vault" || r.ResourceID == nil || *r.ResourceID != id ||
		r.EndsAt != nil || r.EmailNorm != norm || r.NxBucket == nil || *r.NxBucket != 0 {
		t.Errorf("a's reward: %+v", r)
	}
	if got, err = GetUserRewards(ctx, db, b); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].EndsAt == nil || !got[0].EndsAt.Equal(ends) || got[0].ResourceID != nil || got[0].NxBucket != nil {
		t.Errorf("b's rewards: %+v, want one that ends at %v, without a resource or a bucket", got, ends)
	}

	kinds, err := RewardKindsTakenByEmail(ctx, db, norm)
	if err != nil || !reflect.DeepEqual(kinds, []string{"another", "vault"}) {
		t.Errorf("taken by %s: %v, %v; want another, vault", norm, kinds, err)
	}
	if kinds, err = RewardKindsTakenByEmail(ctx, db, "nobody@example.com"); err != nil || len(kinds) != 0 {
		t.Errorf("taken by nobody: %v, %v", kinds, err)
	}
}

func TestRewardGoesWithTheAccount(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	a := createTestUser(t, db, "gone@example.com")
	if err := CreateReward(ctx, db, &Reward{UserID: a, Kind: "vault", EmailNorm: "gone@example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM "user" WHERE user_id = ?`, a); err != nil {
		t.Fatal(err)
	}
	if got, err := GetUserRewards(ctx, db, a); err != nil || len(got) != 0 {
		t.Errorf("rewards after the account: %+v, %v", got, err)
	}
}
