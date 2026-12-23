package onboarding

import (
	"context"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
)

// account is a new account as the request sees it: with the tier of its row.
func account(t *testing.T, db *pg.DB, email, tier string) *auth.User {
	t.Helper()
	mu, _, err := models.GetOrCreateUser(context.Background(), db, email, nil)
	if err != nil {
		t.Fatal(err)
	}
	u := &auth.User{ID: mu.UserID}
	setTier(t, db, u, tier)
	u.Tier = tier
	return u
}

// setTier writes the tier of the row and leaves u as it was read.
func setTier(t *testing.T, db *pg.DB, u *auth.User, tier string) {
	t.Helper()
	if err := models.UpdateUserTier(context.Background(), db, &models.User{UserID: u.ID, Tier: tier}); err != nil {
		t.Fatal(err)
	}
}

// doFreeSteps does every step a free account can do.
func doFreeSteps(t *testing.T, db *pg.DB, u *auth.User) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, 'r1', 'x')`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := models.AddToMovieWatchlist(context.Background(), db, u.ID, "tt0000001", "test"); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, s *Service, u *auth.User, d *claims.Data, arm string) *Checklist {
	t.Helper()
	cl, err := s.Get(context.Background(), u, d, arm, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

func marked(t *testing.T, db *pg.DB, u *auth.User) bool {
	t.Helper()
	mu, err := models.GetUserByID(context.Background(), db, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return mu.OnboardingDoneAt != nil
}

func TestGetMarksDoneOnlyInTreatment(t *testing.T) {
	db := pgtest.Start(t)
	s := New(pgtest.CS(t, db), false, nil, false)

	done := account(t, db, "done@example.com", "free")
	doFreeSteps(t, db, done)
	if cl := get(t, s, done, nil, nextstep.ArmControl); cl != nil || marked(t, db, done) {
		t.Errorf("control: checklist %+v, marked %v, want neither", cl, marked(t, db, done))
	}
	if cl := get(t, s, done, nil, nextstep.ArmTreatment); cl != nil || !marked(t, db, done) {
		t.Errorf("treatment: checklist %+v, marked %v, want no checklist and the mark", cl, marked(t, db, done))
	}

	fresh := account(t, db, "fresh@example.com", "free")
	if cl := get(t, s, fresh, nil, nextstep.ArmTreatment); cl == nil || marked(t, db, fresh) {
		t.Errorf("steps left: checklist %+v, marked %v, want the checklist and no mark", cl, marked(t, db, fresh))
	}
}

// The account paid while the page was rendered as free: the tier write found no
// mark to clear, so the page must not leave one after it.
func TestGetDoesNotMarkATierThatChanged(t *testing.T) {
	db := pgtest.Start(t)
	s := New(pgtest.CS(t, db), withVault, nil, false)
	u := account(t, db, "upgrade@example.com", "free")
	doFreeSteps(t, db, u)
	setTier(t, db, u, "silver")
	if cl := get(t, s, u, claimsWithTier(0), nextstep.ArmTreatment); cl != nil || marked(t, db, u) {
		t.Errorf("read as free: checklist %+v, marked %v, want neither", cl, marked(t, db, u))
	}
}

// Vault and Stremio are open to a paid account, so it is not done while either
// is left.
func TestGetDoesNotMarkAPaidAccountWithPaidStepsLeft(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Start(t)
	s := New(pgtest.CS(t, db), withVault, nil, false)
	u := account(t, db, "paid@example.com", "silver")
	doFreeSteps(t, db, u)
	if cl := get(t, s, u, claimsWithTier(2), nextstep.ArmTreatment); cl == nil || marked(t, db, u) {
		t.Errorf("Vault and Stremio left: checklist %+v, marked %v, want the checklist and no mark", cl, marked(t, db, u))
	}
	if _, err := models.MakeAccessToken(ctx, db, u.ID, "stremio", nil); err != nil {
		t.Fatal(err)
	}
	if cl := get(t, s, u, claimsWithTier(2), nextstep.ArmTreatment); cl == nil || marked(t, db, u) {
		t.Errorf("Vault left: checklist %+v, marked %v, want the checklist and no mark", cl, marked(t, db, u))
	}
}
