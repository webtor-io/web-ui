package event

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
)

const rewardHash = "fedcba9876543210fedcba9876543210fedcba98"

// pledger is a new account with a pledge on rewardHash and, when reward is
// set, the Vault reward on it.
func pledger(t *testing.T, db *pg.DB, reward bool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var id uuid.UUID
	email := uuid.NewV4().String() + "@example.com"
	if _, err := db.QueryOne(pg.Scan(&id), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, email); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO vault.pledge (user_id, resource_id, amount, funded) VALUES (?, ?, 1, true)`, id, rewardHash); err != nil {
		t.Fatal(err)
	}
	if reward {
		hash := rewardHash
		if err := models.CreateReward(ctx, db, &models.Reward{UserID: id, Kind: "vault", ResourceID: &hash, EmailNorm: email}); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func rewardEnv(t *testing.T) (*Handler, *pg.DB, *memJournal) {
	t.Helper()
	db := pgtest.Start(t)
	if _, err := db.Exec(`INSERT INTO vault.resource (resource_id, name, required_vp, funded_vp, funded) VALUES (?, 'n', 1, 1, true)`, rewardHash); err != nil {
		t.Fatal(err)
	}
	journal := &memJournal{}
	return &Handler{pg: pgtest.CS(t, db), ns: newTestNotificationService(t, journal, &recordingMailer{})}, db, journal
}

// The days of a reward start when its copy is in: resource.vaulted dates it,
// the kind's days from vaulted_at.
func TestResourceVaultedDatesTheVaultReward(t *testing.T) {
	h, db, _ := rewardEnv(t)
	u := pledger(t, db, true)
	if err := h.resourceVaulted([]byte(`{"resource_id":"` + rewardHash + `"}`)); err != nil {
		t.Fatal(err)
	}
	var days int
	var at time.Time
	if _, err := db.QueryOne(pg.Scan(&days, &at), `SELECT k.days, r.vaulted_at FROM reward_kind k, vault.resource r WHERE k.kind = 'vault'`); err != nil {
		t.Fatal(err)
	}
	rs, err := models.GetUserRewards(context.Background(), db, u)
	if err != nil || len(rs) != 1 || rs[0].EndsAt == nil || !rs[0].EndsAt.Equal(at.Add(time.Duration(days)*24*time.Hour)) {
		t.Errorf("rewards %+v, %v; want one ending %d days after %v", rs, err, days, at)
	}
}

// Only the letter to the account whose free days have just begun names their
// end: not the letter to the other pledgers, not to one whose reward is long over
// and whose copy was fetched again, not to one whose plan pays by now.
func TestVaultedLetterNamesTheEndOfTheFreeCopy(t *testing.T) {
	h, db, journal := rewardEnv(t)
	free, payer, over, upgraded := pledger(t, db, true), pledger(t, db, false), pledger(t, db, true), pledger(t, db, true)
	if _, err := db.Exec(`UPDATE reward SET ends_at = now() - interval '1 day' WHERE user_id = ?`, over); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE "user" SET tier = 'silver' WHERE user_id = ?`, upgraded); err != nil {
		t.Fatal(err)
	}
	if err := h.resourceVaulted([]byte(`{"resource_id":"` + rewardHash + `"}`)); err != nil {
		t.Fatal(err)
	}
	rs, err := models.GetUserRewards(context.Background(), db, free)
	if err != nil || len(rs) != 1 || rs[0].EndsAt == nil {
		t.Fatalf("rewards %+v, %v; want one with a date", rs, err)
	}
	until := "kept until " + rs[0].EndsAt.UTC().Format("2006-01-02")
	for name, u := range map[string]uuid.UUID{"free": free, "payer": payer, "over": over, "upgraded": upgraded} {
		rows, _ := journal.ListByUser(context.Background(), u, 10)
		if len(rows) != 1 {
			t.Errorf("%s: %d letters, want 1", name, len(rows))
			continue
		}
		if got := strings.Contains(rows[0].Body, until); got != (u == free) || !got && strings.Contains(rows[0].Body, "free copy") {
			t.Errorf("%s:\n%s", name, rows[0].Body)
		}
	}
}

// The rewards cannot be read: everybody still gets the ordinary letter, and the
// event is not sent again.
func TestResourceVaultedWithoutTheRewards(t *testing.T) {
	h, db, journal := rewardEnv(t)
	u := pledger(t, db, true)
	if _, err := db.Exec(`ALTER TABLE reward RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	if err := h.resourceVaulted([]byte(`{"resource_id":"` + rewardHash + `"}`)); err != nil {
		t.Fatal(err)
	}
	if rows, _ := journal.ListByUser(context.Background(), u, 10); len(rows) != 1 || strings.Contains(rows[0].Body, "free copy") {
		t.Errorf("letters %+v, want one without a date", rows)
	}
}
