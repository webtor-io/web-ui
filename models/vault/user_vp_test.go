package vault

import (
	"context"
	"testing"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/models/pgtest"
)

// The balance resync reads everyone with a pledge, funded or not: a balance
// lowered by mistake leaves its pledges unfunded, and only a resync that
// still sees that user can raise it back.
func TestGetUserVPsWithPledgesIncludesUnfunded(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	const hash = "0123456789abcdef0123456789abcdef01234567"
	if _, err := CreateResource(ctx, db, hash, 1, "n"); err != nil {
		t.Fatal(err)
	}
	user := func() uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if _, err := db.QueryOne(pg.Scan(&id), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO vault.user_vp (user_id, total) VALUES (?, 250)`, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Plain SQL: go-pg inserts DEFAULT (true) for a zero Funded, so
	// Pledge{Funded: false} through Insert would land funded.
	pledge := func(id uuid.UUID, funded bool) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 1, ?)`, hash, id, funded); err != nil {
			t.Fatal(err)
		}
	}
	funded, unfunded := user(), user()
	user() // a balance without pledges
	pledge(funded, true)
	pledge(unfunded, false)

	vps, err := GetUserVPsWithPledges(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	got := map[uuid.UUID]bool{}
	for _, vp := range vps {
		if vp.User == nil || vp.User.UserID != vp.UserID {
			t.Errorf("user %s: User not loaded: %+v", vp.UserID, vp.User)
		}
		got[vp.UserID] = true
	}
	if len(vps) != 2 || !got[funded] || !got[unfunded] {
		t.Errorf("got %v, want exactly funded %s and unfunded %s", got, funded, unfunded)
	}
}
