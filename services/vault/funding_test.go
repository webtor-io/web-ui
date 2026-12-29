package vault

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"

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

	if _, err := e.s.RemovePledge(context.Background(), pa); err != nil {
		t.Fatal(err)
	}
	e.wantFunding(t, "a removed its pledge", 1, true)

	if _, err := e.s.RemovePledge(context.Background(), pb); err != nil {
		t.Fatal(err)
	}
	e.wantFunding(t, "nobody pays", 0, false)
}

// Points that came back do not always fund a pledge again by themselves. Its
// owner pledges anew: the new pledge takes the old one's place, and the ledger
// has the old one returned. Nobody else's pledge, none on another resource and
// no funded one gives way.
func TestPledgeAnewWhereTheOldOneLostItsPoints(t *testing.T) {
	e := newUIDsEnv(t)
	ctx := context.Background()
	a, b := e.user(t), e.user(t)
	elsewhere := e.pledge(t, a, privateHash)
	old, other := e.pledge(t, a, publicHash), e.pledge(t, b, publicHash)
	e.defund(t, a)
	e.defund(t, b)
	e.wantFunding(t, "nobody has the points", 0, false)

	p := e.pledge(t, a, publicHash)
	e.wantFunding(t, "pledged anew", 1, true)
	funded := func(when string, want map[uuid.UUID]bool) {
		t.Helper()
		var ps []vaultModels.Pledge
		if err := e.db.Model(&ps).Select(); err != nil {
			t.Fatal(err)
		}
		got := map[uuid.UUID]bool{}
		for _, p := range ps {
			got[p.PledgeID] = p.Funded
		}
		if !maps.Equal(got, want) {
			t.Errorf("%s: pledges %v, want %v", when, got, want)
		}
	}
	want := map[uuid.UUID]bool{p.PledgeID: true, elsewhere.PledgeID: false, other.PledgeID: false}
	funded("pledged anew", want)
	var ledger []float64
	if err := e.db.Model((*vaultModels.TxLog)(nil)).Column("balance").
		Where("user_id = ? AND resource_id = ?", a.ID, publicHash).Order("created_at", "balance DESC").Select(&ledger); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ledger, []float64{-old.Amount, old.Amount, -p.Amount}) {
		t.Errorf("ledger %v, want the old pledge, its return and the new one", ledger)
	}

	if _, err := e.s.CreatePledge(ctx, a, e.resource(t)); err == nil {
		t.Error("a second pledge beside a funded one")
	}
	funded("a second click", want)
}

// The owner pledges anew while the old pledge is being removed, by them or by
// the reaper: both go through.
func TestPledgeAnewWhileTheOldOneIsRemoved(t *testing.T) {
	e := newUIDsEnv(t)
	u := e.user(t)
	old := e.pledge(t, u, publicHash)
	e.defund(t, u)
	res := e.resource(t)

	done := make(chan error, 1)
	err := e.db.RunInTransaction(context.Background(), func(tx *pg.Tx) error {
		// RemovePledge's order: the resource, then the pledge.
		if _, err := vaultModels.LockResource(context.Background(), tx, publicHash); err != nil {
			return err
		}
		go func() {
			_, err := e.s.CreatePledge(context.Background(), u, res)
			done <- err
		}()
		e.waitsForLock(t, "the new pledge")
		_, err := vaultModels.DeletePledge(context.Background(), tx, old.PledgeID)
		return err
	})
	if err != nil {
		t.Errorf("the removal: %v", err)
	}
	if err := <-done; err != nil {
		t.Errorf("the new pledge: %v", err)
	}
	e.wantFunding(t, "pledged anew", 1, true)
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
		status int  // the Vault's before the pledge; -1: it does not know the resource
		other  bool // somebody has a funded pledge by the time of the rollback
		want   int  // DELETEs
	}{
		{"not in the Vault", -1, false, 1},
		{"started, and somebody pledged for it since", -1, true, 0},
		{"somebody's transfer", StatusProcessing, false, 0},
		{"somebody's failed attempt, tried again by itself", StatusFailed, false, 0},
		{"somebody's copy", StatusCompleted, false, 0},
		{"being deleted", StatusDeleting, false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newUIDsEnv(t)
			if c.status >= 0 {
				e.vault.has(publicHash, c.status)
			}
			pledges := 0
			if c.other {
				pledges = 1
				if _, err := e.db.Exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 1, true)`, publicHash, e.user(t).ID); err != nil {
					t.Fatal(err)
				}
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
			if n, err := e.db.Model((*vaultModels.Pledge)(nil)).Count(); err != nil || n != pledges {
				t.Errorf("%d pledges, %v; want %d", n, err, pledges)
			}
		})
	}
}

// A page closed while the transfer is being queued: the pledge rolls back, and
// the transfer the Vault may have taken goes too.
func TestRollbackOfAClosedRequest(t *testing.T) {
	e := newUIDsEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.vault.onPut = func() {
		cancel()
		// No answer: one that outran the cancel would let the pledge through.
		panic(http.ErrAbortHandler)
	}
	if _, err := e.s.CreatePledge(ctx, e.user(t), e.resource(t)); err == nil {
		t.Fatal("the pledge went through")
	}
	if n := len(e.vault.with(http.MethodDelete, "/resource/"+publicHash)); n != 1 {
		t.Errorf("%d DELETEs, want 1", n)
	}
}

// Taking a transfer back and a pledge for the same resource wait for each
// other: the pledge made first keeps the transfer, and one made later comes
// after the DELETE and finds that there is none.
func TestTakeBackAndAPledgeWaitForEachOther(t *testing.T) {
	e := newUIDsEnv(t)
	ctx := context.Background()
	deletes := func(when string, want int) {
		t.Helper()
		if n := len(e.vault.with(http.MethodDelete, "/resource/"+publicHash)); n != want {
			t.Errorf("%s: %d DELETEs, want %d", when, n, want)
		}
	}
	tx, err := e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Close() }()
	if _, err := tx.Exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 1, true)`, publicHash, e.user(t).ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.s.takeBackTransfer(ctx, e.db, publicHash)
	}()
	e.waitsForLock(t, "taking the transfer back")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	<-done
	deletes("the pledge came first", 0)

	if _, err := e.db.Exec(`DELETE FROM vault.pledge`); err != nil {
		t.Fatal(err)
	}
	e.vault.onDelete = func() {
		if _, err := e.db.Exec(`SELECT 1 FROM vault.resource WHERE resource_id = ? FOR KEY SHARE NOWAIT`, publicHash); err == nil {
			t.Error("a pledge can be made while the transfer is being deleted")
		}
	}
	e.s.takeBackTransfer(ctx, e.db, publicHash)
	deletes("nobody's", 1)
}

// The copy goes only with its row: a pledge made meanwhile keeps both, and a
// Vault that does not answer keeps the row for the next try.
func TestRemoveResourceKeepsAPledgedCopy(t *testing.T) {
	for _, c := range []struct {
		name            string
		pledged, refuse bool
		deletes         int
		gone            bool
	}{
		{"nobody's", false, false, 1, true},
		{"somebody pledged", true, false, 0, false},
		{"the Vault fails", false, true, 1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newUIDsEnv(t)
			e.vault.has(publicHash, StatusCompleted)
			e.vault.refuse = c.refuse
			if c.pledged {
				e.pledge(t, e.user(t), publicHash)
			}
			if err := e.s.RemoveResource(context.Background(), publicHash); (err == nil) != c.gone {
				t.Errorf("err = %v", err)
			}
			if n := len(e.vault.with(http.MethodDelete, "/resource/"+publicHash)); n != c.deletes {
				t.Errorf("%d DELETEs, want %d", n, c.deletes)
			}
			if r, err := vaultModels.GetResource(context.Background(), e.db, publicHash); err != nil || (r == nil) != c.gone {
				t.Errorf("row %v, %v; want gone %v", r, err, c.gone)
			}
		})
	}
}

// A copy the Vault is deleting is no copy: the pledge asks for it again, and
// the row forgets the old one.
func TestPledgeRequeuesADeletedCopy(t *testing.T) {
	for status, puts := range map[int]int{
		-1: 1, StatusQueued: 0, StatusProcessing: 0, StatusCompleted: 0, StatusFailed: 0,
		StatusQueuedForDeletion: 1, StatusDeleting: 1, StatusDeleteFailed: 1,
	} {
		e := newUIDsEnv(t)
		if status >= 0 {
			e.vault.has(publicHash, status)
		}
		if _, err := e.db.Exec(`UPDATE vault.resource SET vaulted = true, vaulted_at = now()`); err != nil {
			t.Fatal(err)
		}
		e.pledge(t, e.user(t), publicHash)
		if n := len(e.vault.with(http.MethodPut, "/resource/"+publicHash)); n != puts {
			t.Errorf("status %d: %d PUTs, want %d", status, n, puts)
		}
		if r := e.resource(t); r.Vaulted != (puts == 0) || (r.VaultedAt == nil) != (puts == 1) {
			t.Errorf("status %d: vaulted = %v at %v", status, r.Vaulted, r.VaultedAt)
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
		_, err := e.s.recalculatePledgeFunding(context.Background(), tx, a, nil, nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	e.wantFunding(t, "points again", 1, true)
}
