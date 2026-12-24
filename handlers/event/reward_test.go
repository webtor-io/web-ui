package event

import (
	"context"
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
