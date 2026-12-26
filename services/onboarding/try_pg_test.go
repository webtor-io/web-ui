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
	"github.com/webtor-io/web-ui/services/offer"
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
		"the addon is there": {connected, free, nextstep.ArmTreatment, 1, 1, false},
	} {
		plain := New(pgtest.CS(t, db), withVault, fakeTrials{days: 7})
		s := New(pgtest.CS(t, db), withVault, fakeTrials{days: 7})
		asked := 0
		s.SetTries(func(_ context.Context, u *auth.User, d *claims.Data) (Try, error) {
			if u != c.u || d != c.d {
				t.Errorf("%s: asked about %v with %v", name, u, d)
			}
			asked++
			return Try{Titles: c.tries}, nil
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

// A trial copy opens the Vault row, which says its terms, to the same accounts.
// With one there already, or one that is spent, the row is as it was.
func TestATryUnlocksVault(t *testing.T) {
	db := pgtest.Start(t)
	stored := account(t, db, "stored@example.com", "free")
	if _, err := db.Exec(`INSERT INTO vault.resource (resource_id, required_vp, name) VALUES ('r', 2, 'n');
		INSERT INTO vault.pledge (resource_id, user_id, amount) VALUES ('r', ?, 2)`, stored.ID); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		u    *auth.User
		arm  string
		try  Try
		open bool
	}{
		"one is left": {account(t, db, "free@example.com", "free"), nextstep.ArmTreatment, Try{VaultGB: 20, VaultDays: 3}, true},
		"none is":     {account(t, db, "none@example.com", "free"), nextstep.ArmTreatment, Try{}, false},
		"control":     {account(t, db, "control@example.com", "free"), nextstep.ArmControl, Try{VaultGB: 20, VaultDays: 3}, false},
		"it is there": {stored, nextstep.ArmTreatment, Try{VaultGB: 20, VaultDays: 3}, false},
	} {
		s := New(pgtest.CS(t, db), withVault, fakeTrials{days: 7})
		today := get(t, s, c.u, claimsWithTier(0), c.arm)
		s.SetTries(func(context.Context, *auth.User, *claims.Data) (Try, error) { return c.try, nil })
		got := get(t, s, c.u, claimsWithTier(0), c.arm)
		if !c.open {
			if !reflect.DeepEqual(got, today) {
				t.Errorf("%s: %+v, want today's %+v", name, got, today)
			}
			continue
		}
		row := got.Steps[3]
		if row.Key != StepVault || row.Locked || row.Path != "/vault" || got.Total != today.Total+1 || got.LockedCount() != 1 {
			t.Errorf("%s: %+v, want the Vault row open and counted", name, got)
		}
		tmpl := newRenderer(t)
		for _, lang := range i18n.SupportedLangs {
			out := html.UnescapeString(render(t, tmpl, lang, got))
			if !strings.Contains(out, "20") || strings.Contains(out, "<no value>") || strings.Contains(out, "vault.reward") || strings.Contains(out, "onboarding-pro-vault") {
				t.Errorf("%s %s: no open row with the terms:\n%s", name, lang, out)
			}
			if lang == "ru" && !strings.Contains(out, "сидеров не осталось. Пробная загрузка — до 20\u00a0ГБ, хранится 3\u00a0дня.<") {
				t.Errorf("%s: the terms are not said:\n%s", name, out)
			}
		}
	}
}

// Whoever has had the plan's trial is not promised another one. Control keeps
// its checklist as it was.
func TestAFormerTrialistIsNotPromisedATrial(t *testing.T) {
	db := pgtest.Start(t)
	u := account(t, db, "former@example.com", "free")
	d := claimsWithTier(0)
	d.Context.HadTrial = true
	s := New(pgtest.CS(t, db), withVault, fakeTrials{days: 7})
	for arm, want := range map[string]string{nextstep.ArmTreatment: "/donate", nextstep.ArmControl: offer.TrialPath(offer.FromOnboarding)} {
		for _, row := range get(t, s, u, d, arm).Steps[3:] {
			if !row.Locked || row.Path != want || (row.CTACount > 0) != (arm == nextstep.ArmControl) {
				t.Errorf("%s: %+v, want a locked row to %s", arm, row, want)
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
	tries, failure := Try{}, errors.New("database down")
	s.SetTries(func(context.Context, *auth.User, *claims.Data) (Try, error) { return tries, failure })
	if cl, err := s.Get(context.Background(), u, claimsWithTier(0), nextstep.ArmTreatment, time.Now()); cl != nil || !errors.Is(err, failure) || marked(t, db, u) {
		t.Errorf("not read: %+v, %v, marked %v; want the error and no mark", cl, err, marked(t, db, u))
	}
	for _, tries = range []Try{{Titles: 1}, {VaultGB: 20, VaultDays: 3}} {
		failure = nil
		if cl := get(t, s, u, claimsWithTier(0), nextstep.ArmTreatment); cl == nil || cl.Total != cl.Done+1 || marked(t, db, u) {
			t.Errorf("%+v is left: %+v, marked %v; want one row to do and no mark", tries, cl, marked(t, db, u))
		}
	}
	tries = Try{}
	if cl := get(t, s, u, claimsWithTier(0), nextstep.ArmTreatment); cl != nil || !marked(t, db, u) {
		t.Errorf("none is: %+v, marked %v; want no checklist and the mark", cl, marked(t, db, u))
	}
}
