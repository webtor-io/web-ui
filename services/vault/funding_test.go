package vault

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/go-pg/pg/v10"

	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
)

// resource is publicHash's row as it is now.
func (e *uidsEnv) resource(t *testing.T) *vaultModels.Resource {
	t.Helper()
	r, err := vaultModels.GetResource(context.Background(), e.db, publicHash)
	if err != nil || r == nil {
		t.Fatalf("resource = %v, %v", r, err)
	}
	return r
}

func (e *uidsEnv) wantFunding(t *testing.T, when string, vp float64, funded bool) {
	t.Helper()
	r := e.resource(t)
	if r.FundedVP != vp || r.Funded != funded || r.Expired == funded || (r.ExpiredAt == nil) != funded {
		t.Errorf("%s: funded_vp %v, funded %v, expired %v at %v; want %v, funded %v",
			when, r.FundedVP, r.Funded, r.Expired, r.ExpiredAt, vp, funded)
	}
}

// A pledge that lost its points has left funded_vp already: removing it takes
// nothing more, and the copy somebody else still pays for stays.
func TestRemovingAnUnfundedPledgeLeavesTheResource(t *testing.T) {
	e := newUIDsEnv(t)
	a, b := e.user(t), e.user(t)
	pa := e.pledge(t, a, publicHash)
	pb := e.pledge(t, b, publicHash)
	e.wantFunding(t, "two pledges", 2, true)

	e.defund(t, a)
	e.wantFunding(t, "a lost its points", 1, true)

	if err := e.s.RemovePledge(context.Background(), pa); err != nil {
		t.Fatal(err)
	}
	e.wantFunding(t, "a removed its pledge", 1, true)

	if err := e.s.RemovePledge(context.Background(), pb); err != nil {
		t.Fatal(err)
	}
	e.wantFunding(t, "nobody pays", 0, false)
}

// Two pledges made from one stale row both count, one after the other and at
// the same time.
func TestPledgesFromAStaleRowBothCount(t *testing.T) {
	e := newUIDsEnv(t)
	stale := e.resource(t)
	for _, u := range []*auth.User{e.user(t), e.user(t)} {
		if _, err := e.s.CreatePledge(context.Background(), u, stale); err != nil {
			t.Fatal(err)
		}
	}
	e.wantFunding(t, "one after the other", 2, true)

	var wg sync.WaitGroup
	for range 6 {
		u := e.user(t)
		wg.Go(func() {
			if _, err := e.s.CreatePledge(context.Background(), u, stale); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	e.wantFunding(t, "at the same time", 8, true)
}

// A pledge that fails after the Vault step takes back only a transfer it
// started itself.
func TestRollbackKeepsSomebodyElsesCopy(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int // the Vault's before the pledge; -1: it does not know the resource
		want   int // DELETEs
	}{
		{"not in the Vault", -1, 1},
		{"somebody's transfer", StatusProcessing, 0},
		{"somebody's failed attempt, tried again by itself", StatusFailed, 0},
		{"somebody's copy", StatusCompleted, 0},
		{"being deleted", StatusDeleting, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newUIDsEnv(t)
			if c.status >= 0 {
				e.vault.has(publicHash, c.status)
			}
			// Fails the commit: the last thing that can go wrong.
			if _, err := e.db.Exec(`
				CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
				CREATE CONSTRAINT TRIGGER refuse AFTER INSERT ON vault.pledge DEFERRABLE INITIALLY DEFERRED
					FOR EACH ROW EXECUTE FUNCTION refuse()`); err != nil {
				t.Fatal(err)
			}
			if _, err := e.s.CreatePledge(context.Background(), e.user(t), e.resource(t)); err == nil {
				t.Fatal("the pledge went through")
			}
			if n := len(e.vault.with(http.MethodDelete, "/resource/"+publicHash)); n != c.want {
				t.Errorf("%d DELETEs, want %d", n, c.want)
			}
			if n, err := e.db.Model((*vaultModels.Pledge)(nil)).Count(); err != nil || n != 0 {
				t.Errorf("%d pledges, %v; want none", n, err)
			}
		})
	}
}

// A copy the Vault is deleting is no copy: the pledge asks for it again.
func TestPledgeRequeuesADeletedCopy(t *testing.T) {
	for status, puts := range map[int]int{
		StatusQueued: 0, StatusProcessing: 0, StatusCompleted: 0, StatusFailed: 0,
		StatusQueuedForDeletion: 1, StatusDeleting: 1, StatusDeleteFailed: 1,
	} {
		e := newUIDsEnv(t)
		e.vault.has(publicHash, status)
		e.pledge(t, e.user(t), publicHash)
		if n := len(e.vault.with(http.MethodPut, "/resource/"+publicHash)); n != puts {
			t.Errorf("status %d: %d PUTs, want %d", status, n, puts)
		}
		if got := e.resource(t).Vaulted; got != (status == StatusCompleted) {
			t.Errorf("status %d: vaulted = %v", status, got)
		}
	}
}

// Points that come back bring an expired resource back.
func TestFundingComesBack(t *testing.T) {
	e := newUIDsEnv(t)
	a := e.user(t)
	e.pledge(t, a, publicHash)
	e.defund(t, a)
	e.wantFunding(t, "no points", 0, false)
	err := e.db.RunInTransaction(context.Background(), func(tx *pg.Tx) error {
		_, err := e.s.recalculatePledgeFunding(context.Background(), tx, a, nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	e.wantFunding(t, "points again", 1, true)
}
