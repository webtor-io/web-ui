package data_export

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
)

// Design test 15 (library-collections-2026-12-12 §6, §5.7): the export
// carries the user's collections, an empty one too, each with its rows in
// the order they were put in, and nothing of another user's.
func TestExportCollections(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Start(t)
	const r1, r2 = "4000000000000000000000000000000000000001", "4000000000000000000000000000000000000002"
	var me, them uuid.UUID
	for _, u := range []*uuid.UUID{&me, &them} {
		if _, err := db.QueryOne(pg.Scan(u), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{r1, r2} {
			if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'n', 1, 1) ON CONFLICT DO NOTHING`, id); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, 'n')`, *u, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	create := func(uid uuid.UUID, name string, ids ...string) *models.Collection {
		t.Helper()
		c, _, err := models.CreateCollection(ctx, db, uid, name)
		if err != nil {
			t.Fatal(err)
		}
		// One at a time, each a minute after the last: the order they
		// were put in.
		for i, id := range ids {
			if _, err := models.AddCollectionItems(ctx, db, uid, c.ID, []string{id}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`UPDATE collection_item SET created_at = now() - make_interval(mins => ?) WHERE collection_id = ? AND resource_id = ?`, 10-i, c.ID, id); err != nil {
				t.Fatal(err)
			}
		}
		return c
	}
	kids := create(me, "Kids", r2, r1)
	create(me, "Empty")
	create(them, "Theirs", r1)

	exp, err := Build(ctx, db, &models.User{UserID: me})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(exp)
	if err != nil {
		t.Fatal(err)
	}
	var top struct {
		Collections []map[string]json.RawMessage `json:"collections"`
	}
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range top.Collections {
		keys := make([]string, 0, len(c))
		for k := range c {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if want := []string{"created_at", "id", "items", "name"}; !reflect.DeepEqual(keys, want) {
			t.Errorf("a collection's fields: %v, want %v", keys, want)
		}
		var name string
		_ = json.Unmarshal(c["name"], &name)
		names = append(names, name)
	}
	// By name; the other user's never.
	if !reflect.DeepEqual(names, []string{"Empty", "Kids"}) {
		t.Fatalf("collections: %v, want Empty, Kids", names)
	}
	if got := string(top.Collections[0]["items"]); got != "[]" {
		t.Errorf("the empty collection's items: %s, want []", got)
	}
	var id string
	var items []struct {
		ResourceID string    `json:"resource_id"`
		AddedAt    time.Time `json:"added_at"`
	}
	_ = json.Unmarshal(top.Collections[1]["id"], &id)
	if err := json.Unmarshal(top.Collections[1]["items"], &items); err != nil {
		t.Fatal(err)
	}
	if id != kids.ID.String() {
		t.Errorf("Kids' id: %s, want %s", id, kids.ID)
	}
	if len(items) != 2 || items[0].ResourceID != r2 || items[1].ResourceID != r1 || !items[0].AddedAt.Before(items[1].AddedAt) {
		t.Errorf("Kids' items: %+v, want r2, then r1", items)
	}
}

// The onboarding marks are in the export when the account has them, and are
// left out when it does not.
func TestExportCarriesTheOnboardingMarks(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Start(t)
	for _, marked := range []bool{true, false} {
		u, _, err := models.GetOrCreateUser(ctx, db, uuid.NewV4().String()+"@example.com", nil)
		if err != nil {
			t.Fatal(err)
		}
		// The settings row is there either way.
		if err := models.SetUserSettingsOnboardingHidden(ctx, db, u.UserID, marked); err != nil {
			t.Fatal(err)
		}
		if marked {
			if err := models.MarkOnboardingDone(ctx, db, u.UserID, u.Tier); err != nil {
				t.Fatal(err)
			}
		}
		if u, err = models.GetUserByID(ctx, db, u.UserID); err != nil {
			t.Fatal(err)
		}
		exp, err := Build(ctx, db, u)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(exp)
		if err != nil {
			t.Fatal(err)
		}
		var top struct {
			User         map[string]json.RawMessage `json:"user"`
			UserSettings map[string]json.RawMessage `json:"user_settings"`
		}
		if err := json.Unmarshal(b, &top); err != nil {
			t.Fatal(err)
		}
		if top.UserSettings == nil {
			t.Fatalf("marked %v: no user_settings in the export", marked)
		}
		if _, ok := top.User["onboarding_done_at"]; ok != marked {
			t.Errorf("marked %v: user.onboarding_done_at present = %v", marked, ok)
		}
		if _, ok := top.UserSettings["onboarding_hidden_at"]; ok != marked {
			t.Errorf("marked %v: user_settings.onboarding_hidden_at present = %v", marked, ok)
		}
	}
}

// The export carries the account's own rewards. Bucket 0 is a bucket, not a
// missing one; an account without rewards has an empty list, not null.
func TestExportRewards(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Start(t)
	ends := time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)
	id, file, zero, rate := "4000000000000000000000000000000000000001", "c1", 0, uint64(40)
	for _, c := range []struct {
		name string
		r    *models.Reward
		want map[string]any
	}{
		{"finished, on a file, at a rate", &models.Reward{ResourceID: &id, ContentID: &file, EndsAt: &ends, NxBucket: &zero, Days: 3, Rate: &rate}, map[string]any{
			"kind": "vault", "resource_id": id, "content_id": file, "ends_at": "2027-01-05T12:00:00Z", "nx_bucket": 0.0, "days": 3.0, "rate": 40.0}},
		{"not ready, no bucket", &models.Reward{ResourceID: &id, Days: 3}, map[string]any{"kind": "vault", "resource_id": id, "days": 3.0}},
		{"none", nil, nil},
	} {
		u, _, err := models.GetOrCreateUser(ctx, db, uuid.NewV4().String()+"@example.com", nil)
		if err != nil {
			t.Fatal(err)
		}
		if c.r != nil {
			c.r.UserID, c.r.Kind, c.r.EmailNorm = u.UserID, models.RewardVault, u.Email
			if err := models.CreateReward(ctx, db, c.r); err != nil {
				t.Fatal(err)
			}
			c.want["email_norm"] = u.Email
		}
		exp, err := Build(ctx, db, u)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(exp)
		if err != nil {
			t.Fatal(err)
		}
		var top struct {
			Rewards []map[string]any `json:"rewards"`
		}
		if err := json.Unmarshal(b, &top); err != nil {
			t.Fatal(err)
		}
		if c.r == nil {
			if top.Rewards == nil || len(top.Rewards) != 0 {
				t.Errorf("%s: rewards %v, want []", c.name, top.Rewards)
			}
			continue
		}
		if len(top.Rewards) != 1 {
			t.Errorf("%s: rewards %v, want the account's one", c.name, top.Rewards)
			continue
		}
		got := top.Rewards[0]
		if at, err := time.Parse(time.RFC3339, fmt.Sprint(got["started_at"])); err != nil || !at.Equal(c.r.StartedAt) {
			t.Errorf("%s: started_at %v, want %v", c.name, got["started_at"], c.r.StartedAt)
		}
		delete(got, "started_at")
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
