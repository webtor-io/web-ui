package models

import (
	"context"
	"testing"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
)

func reloadUser(t *testing.T, db *pg.DB, id uuid.UUID) *User {
	t.Helper()
	u, err := GetUserByID(context.Background(), db, id)
	if err != nil || u == nil {
		t.Fatalf("reload user %s: %v", id, err)
	}
	return u
}

func TestLinkPatreonMovesLinkFromOtherAccount(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	a := createTestUser(t, db, "a@example.com")
	b, _, err := GetOrCreateUser(ctx, db, "b@example.com", strPtr("777"))
	if err != nil {
		t.Fatal(err)
	}
	if err := LinkPatreon(ctx, db, a, "777"); err != nil {
		t.Fatal(err)
	}
	ua := reloadUser(t, db, a)
	if ua.PatreonUserID == nil || *ua.PatreonUserID != "777" || ua.PatreonLinkedAt == nil {
		t.Fatalf("a not linked: %+v", ua)
	}
	ub := reloadUser(t, db, b.UserID)
	if ub.PatreonUserID != nil || ub.PatreonLinkedAt != nil {
		t.Fatalf("b keeps link: %+v", ub)
	}
}

func TestLinkPatreonIsIdempotent(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	a := createTestUser(t, db, "a@example.com")
	for i := 0; i < 2; i++ {
		if err := LinkPatreon(ctx, db, a, "777"); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	ua := reloadUser(t, db, a)
	if ua.PatreonUserID == nil || *ua.PatreonUserID != "777" {
		t.Fatalf("not linked: %+v", ua)
	}
}

func TestPatreonUserIDIsUnique(t *testing.T) {
	db := startTestPostgres(t)
	a := createTestUser(t, db, "a@example.com")
	b := createTestUser(t, db, "b@example.com")
	if _, err := db.Exec(`UPDATE "user" SET patreon_user_id='5' WHERE user_id = ?`, a); err != nil {
		t.Fatal(err)
	}
	_, err := db.Exec(`UPDATE "user" SET patreon_user_id='5' WHERE user_id = ?`, b)
	if !isUniqueViolation(err) {
		t.Fatalf("want unique violation, got %v", err)
	}
}

func TestGetOrCreateUserKeepsEmailOfLinkedAccount(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	a := createTestUser(t, db, "a@example.com")
	if err := LinkPatreon(ctx, db, a, "777"); err != nil {
		t.Fatal(err)
	}
	u, isNew, err := GetOrCreateUser(ctx, db, "b@example.com", strPtr("777"))
	if err != nil {
		t.Fatal(err)
	}
	if u.UserID != a || isNew || u.Email != "a@example.com" {
		t.Fatalf("got %+v isNew=%v", u, isNew)
	}
	if got := reloadUser(t, db, a).Email; got != "a@example.com" {
		t.Fatalf("email rewritten to %s", got)
	}
}

// A Patreon sign-in with another Patreon account (X) that carries the linked
// account's email finds it in step 2. The link the user chose (Y) must stay.
func TestGetOrCreateUserKeepsLinkOnSignInByEmail(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	a := createTestUser(t, db, "a@example.com")
	if err := LinkPatreon(ctx, db, a, "777"); err != nil {
		t.Fatal(err)
	}
	before := reloadUser(t, db, a).PatreonLinkedAt
	u, isNew, err := GetOrCreateUser(ctx, db, "a@example.com", strPtr("999"))
	if err != nil {
		t.Fatal(err)
	}
	if u.UserID != a || isNew {
		t.Fatalf("got %+v isNew=%v", u, isNew)
	}
	ua := reloadUser(t, db, a)
	if ua.PatreonUserID == nil || *ua.PatreonUserID != "777" || u.PatreonUserID == nil || *u.PatreonUserID != "777" {
		t.Fatalf("link replaced: row=%q returned=%q, want 777", *ua.PatreonUserID, *u.PatreonUserID)
	}
	if ua.PatreonLinkedAt == nil || !ua.PatreonLinkedAt.Equal(*before) {
		t.Fatalf("patreon_linked_at changed: %v -> %v", before, ua.PatreonLinkedAt)
	}
}

func TestGetOrCreateUserStillRewritesEmailOfPatreonAccount(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	p, _, err := GetOrCreateUser(ctx, db, "old@example.com", strPtr("888"))
	if err != nil {
		t.Fatal(err)
	}
	u, _, err := GetOrCreateUser(ctx, db, "new@example.com", strPtr("888"))
	if err != nil {
		t.Fatal(err)
	}
	if u.UserID != p.UserID || u.Email != "new@example.com" {
		t.Fatalf("got %+v", u)
	}
}

func TestGetUserByLinkedPatreonID(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	if _, _, err := GetOrCreateUser(ctx, db, "p@example.com", strPtr("888")); err != nil {
		t.Fatal(err)
	}
	u, err := GetUserByLinkedPatreonID(ctx, db, "888")
	if err != nil || u != nil {
		t.Fatalf("sign-in account must not count as linked: %v %v", u, err)
	}
	a := createTestUser(t, db, "a@example.com")
	if err := LinkPatreon(ctx, db, a, "777"); err != nil {
		t.Fatal(err)
	}
	u, err = GetUserByLinkedPatreonID(ctx, db, "777")
	if err != nil || u == nil || u.UserID != a {
		t.Fatalf("got %v %v", u, err)
	}
}

func TestAccountUnused(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	fresh := createTestUser(t, db, "fresh@example.com")
	if ok, err := AccountUnused(ctx, db, fresh); err != nil || !ok {
		t.Fatalf("fresh: %v %v", ok, err)
	}
	w := createTestUser(t, db, "w@example.com")
	if _, err := db.Exec(`INSERT INTO watch_history (user_id, resource_id, path) VALUES (?, 'r', 'p')`, w); err != nil {
		t.Fatal(err)
	}
	if ok, err := AccountUnused(ctx, db, w); err != nil || ok {
		t.Fatalf("watch_history: %v %v", ok, err)
	}
	s := createTestUser(t, db, "s@example.com")
	if _, err := db.Exec(`INSERT INTO stremio_settings (user_id, settings) VALUES (?, '{}')`, s); err != nil {
		t.Fatal(err)
	}
	if ok, err := AccountUnused(ctx, db, s); err != nil || ok {
		t.Fatalf("stremio_settings: %v %v", ok, err)
	}
}

func TestUnlinkPatreonClearsOnlyALinkMadeWithTheButton(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	a := createTestUser(t, db, "a@example.com")
	if err := LinkPatreon(ctx, db, a, "777"); err != nil {
		t.Fatal(err)
	}
	// An id a Patreon sign-in attached is not a link: the next sign-in would
	// attach it again by email.
	s, _, err := GetOrCreateUser(ctx, db, "s@example.com", strPtr("888"))
	if err != nil {
		t.Fatal(err)
	}

	if id, err := UnlinkPatreon(ctx, db, s.UserID); err != nil || id != "" {
		t.Fatalf("unlink of a sign-in account = (%q, %v), want nothing cleared", id, err)
	}
	if us := reloadUser(t, db, s.UserID); us.PatreonUserID == nil || *us.PatreonUserID != "888" {
		t.Fatalf("sign-in account lost its id: %+v", us)
	}

	if id, err := UnlinkPatreon(ctx, db, a); err != nil || id != "777" {
		t.Fatalf("unlink = (%q, %v), want 777 cleared", id, err)
	}
	if ua := reloadUser(t, db, a); ua.PatreonUserID != nil || ua.PatreonLinkedAt != nil {
		t.Fatalf("a still linked: %+v", ua)
	}
	if id, err := UnlinkPatreon(ctx, db, a); err != nil || id != "" {
		t.Fatalf("second unlink = (%q, %v), want nothing cleared", id, err)
	}
}
