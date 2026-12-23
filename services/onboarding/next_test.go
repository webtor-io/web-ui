package onboarding

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
)

var cardSurfaces = []Surface{SurfaceDownload, SurfaceVideoEnd}

func next(t *testing.T, s *Service, u *auth.User, d *claims.Data, surface Surface, saveHere bool) NextSteps {
	t.Helper()
	n, err := s.Next(context.Background(), u, d, surface, saveHere)
	if err != nil {
		t.Fatalf("Next(%s, saveHere=%v): %v", surface, saveHere, err)
	}
	return n
}

// wantOnly fails unless n is the single card key; "" means no card at all.
func wantOnly(t *testing.T, n NextSteps, key StepKey, surface Surface) {
	t.Helper()
	if key == "" {
		if !reflect.DeepEqual(n, NextSteps{}) {
			t.Errorf("%s: want no card, got %+v", surface, n)
		}
		return
	}
	if n.Main == nil || !reflect.DeepEqual(*n.Main, Step{Key: key}) || len(n.Quiet) != 0 {
		t.Errorf("%s: want only %q, got main %+v, quiet %+v", surface, key, n.Main, n.Quiet)
	}
}

// A service built on a nil *cs.PG panics on any database read, so these tests
// also pin who is answered without one.

func TestNextGuest(t *testing.T) {
	guest := &auth.User{}
	off := New(nil, withVault, nil, false)
	on := New(nil, withVault, nil, true)
	for _, surface := range cardSurfaces {
		for _, saveHere := range []bool{true, false} {
			wantOnly(t, next(t, off, guest, nil, surface, saveHere), "", surface)
		}
		wantOnly(t, next(t, on, guest, nil, surface, true), StepSave, surface)
		wantOnly(t, next(t, on, guest, nil, surface, false), StepSignIn, surface)
	}
}

func TestNextFreeReadsNothing(t *testing.T) {
	s := New(nil, withVault, nil, true)
	u := &auth.User{ID: uuid.NewV4()}
	// Absent claims are free too.
	for _, d := range []*claims.Data{claimsWithTier(0), nil} {
		for _, surface := range cardSurfaces {
			wantOnly(t, next(t, s, u, d, surface, true), StepSave, surface)
			wantOnly(t, next(t, s, u, d, surface, false), "", surface)
		}
	}
}

func TestNextPaidVideoEndReadsNothing(t *testing.T) {
	s := New(nil, withVault, nil, true)
	u := &auth.User{ID: uuid.NewV4()}
	wantOnly(t, next(t, s, u, claimsWithTier(2), SurfaceVideoEnd, true), StepSave, SurfaceVideoEnd)
	wantOnly(t, next(t, s, u, claimsWithTier(2), SurfaceVideoEnd, false), "", SurfaceVideoEnd)
}

func TestNextPaidWithoutDatabase(t *testing.T) {
	// No host configured: Get() returns nil.
	s := New(&cs.PG{}, withVault, nil, true)
	u := &auth.User{ID: uuid.NewV4()}
	wantOnly(t, next(t, s, u, claimsWithTier(2), SurfaceDownload, true), StepSave, SurfaceDownload)
	wantOnly(t, next(t, s, u, claimsWithTier(2), SurfaceDownload, false), "", SurfaceDownload)
}

func TestRegistryMatchesChecklist(t *testing.T) {
	want := map[StepKey]bool{}
	seen := map[StepKey]bool{}
	for _, def := range Registry {
		if seen[def.Key] {
			t.Errorf("%q is registered twice", def.Key)
		}
		seen[def.Key] = true
		if slices.Contains(def.Surfaces, SurfaceChecklist) {
			want[def.Key] = true
		}
	}
	got := map[StepKey]bool{}
	p, now := progress(time.Hour, false, false, false, false)
	for _, arm := range []string{nextstep.ArmControl, nextstep.ArmTreatment} {
		for _, paid := range []bool{paidUser, freeUser} {
			for _, s := range build(p, withVault, paid, trialOn, arm, now).Steps {
				got[s.Key] = true
			}
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("checklist rows %v, registry says %v", got, want)
	}
}
