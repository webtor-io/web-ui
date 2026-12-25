package onboarding

import (
	"context"
	"html"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pkg/errors"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
)

// A title to try opens the Stremio row to a free account in treatment, and
// nothing else asks how many there are.
func TestATryUnlocksStremio(t *testing.T) {
	db := pgtest.Start(t)
	free, paid := claimsWithTier(0), claimsWithTier(2)
	connected := account(t, db, "connected@example.com", "free")
	if _, err := models.MakeAccessToken(context.Background(), db, connected.ID, "stremio", nil); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		u     *auth.User
		d     *claims.Data
		arm   string
		tries int
		asked int
		open  bool
	}{
		"a try is left":      {account(t, db, "free@example.com", "free"), free, nextstep.ArmTreatment, 1, 1, true},
		"two are":            {account(t, db, "two@example.com", "free"), free, nextstep.ArmTreatment, 2, 1, true},
		"none is":            {account(t, db, "none@example.com", "free"), free, nextstep.ArmTreatment, 0, 1, false},
		"control":            {account(t, db, "control@example.com", "free"), free, nextstep.ArmControl, 1, 0, false},
		"on a plan":          {account(t, db, "paid@example.com", "silver"), paid, nextstep.ArmTreatment, 1, 0, false},
		"the addon is there": {connected, free, nextstep.ArmTreatment, 1, 0, false},
	} {
		plain := New(pgtest.CS(t, db), withVault, fakeTrials{days: 7})
		s := New(pgtest.CS(t, db), withVault, fakeTrials{days: 7})
		asked := 0
		s.SetTries(func(_ context.Context, u *auth.User, d *claims.Data) (int, error) {
			if u != c.u || d != c.d {
				t.Errorf("%s: asked about %v with %v", name, u, d)
			}
			asked++
			return c.tries, nil
		})
		got, today := get(t, s, c.u, c.d, c.arm), get(t, plain, c.u, c.d, c.arm)
		if asked != c.asked {
			t.Errorf("%s: asked %d times, want %d", name, asked, c.asked)
		}
		if !c.open {
			if !reflect.DeepEqual(got, today) {
				t.Errorf("%s: %+v, want today's %+v", name, got, today)
			}
			continue
		}
		last := len(got.Steps) - 1
		want := stremioRow()
		want.DescKey, want.DescCount = "stremio.try.offer", c.tries
		if got.Steps[last] != want || got.Total != today.Total+1 || got.Done != today.Done || !reflect.DeepEqual(got.Steps[:last], today.Steps[:last]) {
			t.Errorf("%s: %+v, want today's %+v with the last row open: %+v", name, got, today, want)
		}
		tmpl, h := newRenderer(t), i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
		for _, lang := range i18n.SupportedLangs {
			words := h.Tnw(lang, "stremio.try.offer", c.tries)
			if out := html.UnescapeString(render(t, tmpl, lang, got)); strings.ContainsAny(words, "0123456789") || strings.Count(out, ">"+words+"<") != 1 || strings.Contains(out, "onboarding-pro-stremio") {
				t.Errorf("%s %s: no open row that says %q:\n%s", name, lang, words, out)
			}
		}
	}
}

// With everything else done the open row keeps the checklist, and a failed read
// is an error: taken for "none left" it would end in the mark, which is for good.
func TestATryKeepsTheChecklistFromBeingDone(t *testing.T) {
	db := pgtest.Start(t)
	s, u := New(pgtest.CS(t, db), withVault, nil), account(t, db, "done@example.com", "free")
	doFreeSteps(t, db, u)
	tries, failure := 0, errors.New("database down")
	s.SetTries(func(context.Context, *auth.User, *claims.Data) (int, error) { return tries, failure })
	if cl, err := s.Get(context.Background(), u, claimsWithTier(0), nextstep.ArmTreatment, time.Now()); cl != nil || !errors.Is(err, failure) || marked(t, db, u) {
		t.Errorf("not read: %+v, %v, marked %v; want the error and no mark", cl, err, marked(t, db, u))
	}
	tries, failure = 1, nil
	if cl := get(t, s, u, claimsWithTier(0), nextstep.ArmTreatment); cl == nil || cl.Total != cl.Done+1 || marked(t, db, u) {
		t.Errorf("a try is left: %+v, marked %v; want one row to do and no mark", cl, marked(t, db, u))
	}
	tries = 0
	if cl := get(t, s, u, claimsWithTier(0), nextstep.ArmTreatment); cl != nil || !marked(t, db, u) {
		t.Errorf("none is: %+v, marked %v; want no checklist and the mark", cl, marked(t, db, u))
	}
}
