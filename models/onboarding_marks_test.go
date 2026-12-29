package models

import (
	"context"
	"fmt"
	"testing"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
)

func TestMarkOnboardingDoneKeepsTheFirstMark(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	id := createTestUser(t, db, "done@example.com")
	other := createTestUser(t, db, "other@example.com")
	if at := reloadUser(t, db, id).OnboardingDoneAt; at != nil {
		t.Fatalf("a new account is marked done at %v", at)
	}
	if err := MarkOnboardingDone(ctx, db, id, ""); err != nil {
		t.Fatal(err)
	}
	first := reloadUser(t, db, id).OnboardingDoneAt
	if first == nil {
		t.Fatal("not marked")
	}
	if err := MarkOnboardingDone(ctx, db, id, ""); err != nil {
		t.Fatal(err)
	}
	if at := reloadUser(t, db, id).OnboardingDoneAt; at == nil || !at.Equal(*first) {
		t.Errorf("the second call moved the mark from %v to %v", first, at)
	}
	if at := reloadUser(t, db, other).OnboardingDoneAt; at != nil {
		t.Errorf("another account is marked done at %v", at)
	}
}

// The mark says nothing is left for the tier it was decided on. A tier written
// while the page rendered makes it void, and nothing would clear it later.
func TestMarkOnboardingDoneNeedsTheSameTier(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	for i, c := range []struct {
		row    any
		tier   string
		marked bool
	}{
		{"silver", "free", false},
		{"silver", "", false},
		{"free", "silver", false},
		{"silver", "silver", true},
		{"free", "free", true},
		{nil, "", true},
	} {
		id := createTestUser(t, db, fmt.Sprintf("tier%d@example.com", i))
		if _, err := db.Exec(`UPDATE "user" SET tier = ? WHERE user_id = ?`, c.row, id); err != nil {
			t.Fatal(err)
		}
		if err := MarkOnboardingDone(ctx, db, id, c.tier); err != nil {
			t.Errorf("row %v, decided on %q: %v", c.row, c.tier, err)
		}
		if got := reloadUser(t, db, id).OnboardingDoneAt != nil; got != c.marked {
			t.Errorf("row %v, decided on %q: marked %v, want %v", c.row, c.tier, got, c.marked)
		}
	}
}

func reloadSettings(t *testing.T, db *pg.DB, id uuid.UUID) *UserSettings {
	t.Helper()
	us, err := GetUserSettings(context.Background(), db, id)
	if err != nil {
		t.Fatal(err)
	}
	return us
}

func TestOnboardingHiddenRoundTrip(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	id := createTestUser(t, db, "hidden@example.com")
	if us := reloadSettings(t, db, id); us != nil {
		t.Fatalf("a new account has settings: %+v", us)
	}
	for _, hidden := range []bool{true, true, false} {
		if err := SetUserSettingsOnboardingHidden(ctx, db, id, hidden); err != nil {
			t.Fatal(err)
		}
		us := reloadSettings(t, db, id)
		if us == nil || (us.OnboardingHiddenAt != nil) != hidden || us.ShowAdult || us.Lang != nil {
			t.Fatalf("hidden = %v: got %+v, want only that mark", hidden, us)
		}
	}
	if err := SetUserSettingsOnboardingHidden(ctx, db, uuid.Nil, true); err == nil {
		t.Error("no error without an account")
	}
}

// Every writer of user_settings touches only its own column: a full-row
// upsert from the profile toggle would bring a hidden checklist back.
func TestAdultToggleKeepsTheChecklistHidden(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	id := createTestUser(t, db, "toggle@example.com")
	if err := SetUserSettingsOnboardingHidden(ctx, db, id, true); err != nil {
		t.Fatal(err)
	}
	if err := SetUserSettingsLang(ctx, db, id, "ru"); err != nil {
		t.Fatal(err)
	}
	if err := UpsertUserSettings(ctx, db, &UserSettings{UserID: id, ShowAdult: true}); err != nil {
		t.Fatal(err)
	}
	us := reloadSettings(t, db, id)
	if us.OnboardingHiddenAt == nil || !us.ShowAdult || us.GetLang() != "ru" {
		t.Fatalf("after hide, language and adult toggle: %+v, want all three", us)
	}
	// And the other way: showing the checklist again leaves the other two.
	if err := SetUserSettingsOnboardingHidden(ctx, db, id, false); err != nil {
		t.Fatal(err)
	}
	us = reloadSettings(t, db, id)
	if us.OnboardingHiddenAt != nil || !us.ShowAdult || us.GetLang() != "ru" {
		t.Fatalf("after show: %+v, want the adult toggle and the language kept", us)
	}
}

// The done mark only spares the progress query. A free account that has done
// all it can must get the checklist back once it pays: the paid steps unlock
// then.
func TestPaidTierReopensTheChecklist(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	mark := func(id uuid.UUID) {
		t.Helper()
		if err := MarkOnboardingDone(ctx, db, id, reloadUser(t, db, id).Tier); err != nil {
			t.Fatal(err)
		}
		if reloadUser(t, db, id).OnboardingDoneAt == nil {
			t.Fatal("not marked")
		}
	}
	setTier := func(u *User, tier string) {
		t.Helper()
		u.Tier = tier
		if err := UpdateUserTier(ctx, db, u); err != nil {
			t.Fatalf("to %q: %v", tier, err)
		}
		if got := reloadUser(t, db, u.UserID).Tier; got != tier {
			t.Fatalf("tier %q stored, want %q", got, tier)
		}
	}

	a := reloadUser(t, db, createTestUser(t, db, "upgrade@example.com"))
	setTier(a, "free")
	mark(a.UserID)
	// Reloaded, so that a holds the mark: one that holds nil already would
	// pass the check of a below without RETURNING.
	a = reloadUser(t, db, a.UserID)
	setTier(a, "silver")
	if at := reloadUser(t, db, a.UserID).OnboardingDoneAt; at != nil {
		t.Errorf("free to silver keeps the mark %v", at)
	}
	// The claims middleware hands this very row on.
	if a.OnboardingDoneAt != nil {
		t.Errorf("free to silver leaves the mark %v on the row in memory", a.OnboardingDoneAt)
	}

	mark(a.UserID)
	first := reloadUser(t, db, a.UserID).OnboardingDoneAt
	setTier(a, "gold")
	if at := reloadUser(t, db, a.UserID).OnboardingDoneAt; at == nil || !at.Equal(*first) {
		t.Errorf("silver to gold: the mark %v became %v", first, at)
	}
	if a.OnboardingDoneAt == nil || !a.OnboardingDoneAt.Equal(*first) {
		t.Errorf("silver to gold: the row in memory has %v, the table %v", a.OnboardingDoneAt, first)
	}
	setTier(a, "free")
	if at := reloadUser(t, db, a.UserID).OnboardingDoneAt; at == nil || !at.Equal(*first) {
		t.Errorf("gold to free: the mark %v became %v", first, at)
	}

	// A new account's tier is NULL, which is free too.
	b := reloadUser(t, db, createTestUser(t, db, "free@example.com"))
	mark(b.UserID)
	setTier(b, "free")
	if reloadUser(t, db, b.UserID).OnboardingDoneAt == nil {
		t.Error("NULL to free clears the mark")
	}
	// "" is free as well, and is stored as NULL.
	setTier(b, "")
	if reloadUser(t, db, b.UserID).OnboardingDoneAt == nil {
		t.Error("free to an empty tier clears the mark")
	}
	var null bool
	if _, err := db.QueryOne(pg.Scan(&null), `SELECT tier IS NULL FROM "user" WHERE user_id = ?`, b.UserID); err != nil {
		t.Fatal(err)
	}
	if !null {
		t.Error("an empty tier is not stored as NULL")
	}
	c := reloadUser(t, db, createTestUser(t, db, "null@example.com"))
	mark(c.UserID)
	setTier(c, "silver")
	if at := reloadUser(t, db, c.UserID).OnboardingDoneAt; at != nil {
		t.Errorf("NULL to silver keeps the mark %v", at)
	}

	// An account deleted meanwhile is not an error.
	if err := DeleteUser(ctx, db, c.UserID); err != nil {
		t.Fatal(err)
	}
	c.Tier = "gold"
	if err := UpdateUserTier(ctx, db, c); err != nil {
		t.Errorf("the tier of a deleted account: %v", err)
	}
}

// The tier write leaves the rest of the row alone: the caller's copy may be
// older than the row.
func TestUpdateUserTierWritesNothingElse(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	id := createTestUser(t, db, "stale@example.com")
	stale := reloadUser(t, db, id)
	if err := LinkPatreon(ctx, db, id, "777"); err != nil {
		t.Fatal(err)
	}
	stale.Email, stale.Tier = "other@example.com", "silver"
	if err := UpdateUserTier(ctx, db, stale); err != nil {
		t.Fatal(err)
	}
	u := reloadUser(t, db, id)
	if u.Tier != "silver" || u.Email != "stale@example.com" || u.PatreonUserID == nil || u.PatreonLinkedAt == nil {
		t.Errorf("after the tier write: %+v", u)
	}
}
