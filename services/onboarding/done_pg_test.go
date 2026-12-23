package onboarding

import (
	"context"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/nextstep"
)

func TestGetMarksDoneOnlyInTreatment(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	s := New(pgtest.CS(t, db), false, nil, false)
	account := func(email string) *auth.User {
		t.Helper()
		mu, _, err := models.GetOrCreateUser(ctx, db, email, nil)
		if err != nil {
			t.Fatal(err)
		}
		return &auth.User{ID: mu.UserID}
	}
	get := func(u *auth.User, arm string) *Checklist {
		t.Helper()
		cl, err := s.Get(ctx, u, nil, arm, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return cl
	}
	marked := func(u *auth.User) bool {
		t.Helper()
		mu, err := models.GetUserByID(ctx, db, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		return mu.OnboardingDoneAt != nil
	}

	// Free, with every step a free account can do done.
	done := account("done@example.com")
	if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, 'r1', 'x')`, done.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := models.AddToMovieWatchlist(ctx, db, done.ID, "tt0000001", "test"); err != nil {
		t.Fatal(err)
	}
	if cl := get(done, nextstep.ArmControl); cl != nil || marked(done) {
		t.Errorf("control: checklist %+v, marked %v, want neither", cl, marked(done))
	}
	if cl := get(done, nextstep.ArmTreatment); cl != nil || !marked(done) {
		t.Errorf("treatment: checklist %+v, marked %v, want no checklist and the mark", cl, marked(done))
	}

	fresh := account("fresh@example.com")
	if cl := get(fresh, nextstep.ArmTreatment); cl == nil || marked(fresh) {
		t.Errorf("steps left: checklist %+v, marked %v, want the checklist and no mark", cl, marked(fresh))
	}
}
