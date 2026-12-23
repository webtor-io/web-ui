package onboarding

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/nextstep"
)

func TestNextPaidOffersStremioUntilConnected(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	s := New(pgtest.CS(t, db), withVault, nil, true)
	mu, _, err := models.GetOrCreateUser(ctx, db, "next-paid@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	u := &auth.User{ID: mu.UserID}
	d := claimsWithTier(2)

	// The card shows the same row as the checklist.
	p, now := progress(time.Hour, false, false, false, false)
	rows := build(p, withVault, paidUser, trialOn, nextstep.ArmTreatment, now).Steps
	i := slices.IndexFunc(rows, func(s Step) bool { return s.Key == StepStremio })
	row := rows[i]

	n := next(t, s, u, d, SurfaceDownload, true)
	if n.Main == nil || n.Main.Key != StepSave || len(n.Quiet) != 1 || !reflect.DeepEqual(n.Quiet[0], row) {
		t.Errorf("save here: want save, then stremio; got main %+v, quiet %+v", n.Main, n.Quiet)
	}
	n = next(t, s, u, d, SurfaceDownload, false)
	if n.Main == nil || !reflect.DeepEqual(*n.Main, row) || len(n.Quiet) != 0 {
		t.Errorf("want stremio alone, got main %+v, quiet %+v", n.Main, n.Quiet)
	}

	if _, err := models.MakeAccessToken(ctx, db, u.ID, "stremio", nil); err != nil {
		t.Fatal(err)
	}
	wantOnly(t, next(t, s, u, d, SurfaceDownload, true), StepSave, SurfaceDownload)
	wantOnly(t, next(t, s, u, d, SurfaceDownload, false), "", SurfaceDownload)
}
