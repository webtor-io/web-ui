package user_settings

import (
	"context"
	"testing"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
)

// A person who hides the checklist, or shows it again, sees that on the next
// page: the write drops the cached row.
func TestSetOnboardingHiddenIsSeenAtOnce(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Start(t)
	u, _, err := models.GetOrCreateUser(ctx, db, "hide@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := New(pgtest.CS(t, db))
	hidden := func() bool {
		t.Helper()
		us, err := s.Get(ctx, u.UserID)
		if err != nil {
			t.Fatal(err)
		}
		return us.OnboardingHiddenAt != nil
	}
	if hidden() {
		t.Fatal("hidden before anyone hid it")
	}
	for _, want := range []bool{true, false} {
		if err := s.SetOnboardingHidden(ctx, u.UserID, want); err != nil {
			t.Fatal(err)
		}
		if hidden() != want {
			t.Errorf("hidden = %v after SetOnboardingHidden(%v)", !want, want)
		}
	}
}
