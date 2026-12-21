package vault

import (
	"context"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"

	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
)

// passEnv is newUIDsEnv with the claims of one user served by f.
type passEnv struct {
	*uidsEnv
	f *claimstest.Fake
	u *auth.User
}

func newPassEnv(t *testing.T) *passEnv {
	e := &passEnv{uidsEnv: newUIDsEnv(t), f: &claimstest.Fake{}}
	e.s.claims = claimstest.Serve(t, e.f, &cs.PG{})
	e.u = e.user(t)
	e.u.Email = "r@example.com"
	return e
}

// answer makes claims grant points to a silver account, the pass unread or
// not, and refreshes the cache UpdateUserVP reads.
func (e *passEnv) answer(t *testing.T, points uint64, unknown bool) {
	t.Helper()
	e.f.Set(func(*proto.GetRequest) *proto.GetResponse {
		return &proto.GetResponse{
			Context: &proto.Context{Tier: &proto.Tier{Name: "silver"}, Pass: &proto.Pass{Unknown: unknown}},
			Claims:  &proto.Claims{Vault: &proto.Vault{Points: &points}},
		}
	})
	if _, err := e.s.claims.Refresh(&claims.Request{Email: e.u.Email}); err != nil {
		t.Fatal(err)
	}
}

// update runs UpdateUserVP and checks the row's total and the pledge's
// funding after it.
func (e *passEnv) update(t *testing.T, step string, total float64, funded bool) {
	t.Helper()
	if _, err := e.s.UpdateUserVP(context.Background(), e.u); err != nil {
		t.Fatalf("%s: UpdateUserVP: %v", step, err)
	}
	vp, err := vaultModels.GetUserVP(context.Background(), e.db, e.u.ID)
	if err != nil || vp == nil || vp.Total == nil {
		t.Fatalf("%s: user_vp %+v, %v", step, vp, err)
	}
	if *vp.Total != total {
		t.Errorf("%s: total %v, want %v", step, *vp.Total, total)
	}
	p, err := vaultModels.GetUserResourcePledge(context.Background(), e.db, e.u.ID, publicHash)
	if err != nil || p == nil {
		t.Fatalf("%s: pledge %+v, %v", step, p, err)
	}
	if p.Funded != funded {
		t.Errorf("%s: pledge funded %v, want %v", step, p.Funded, funded)
	}
}

// An answer whose pass could not be read lowers nothing: a minute's failure
// of the pass read would otherwise defund a live gift's pledges. Raising is
// fine, and without the flag the balance follows the claims as before.
func TestPassUnknownNeverLowersTheBalance(t *testing.T) {
	e := newPassEnv(t)
	e.setTotal(t, e.u, 250)
	// CreatePledge reads no claims: UpdateUserVP is the only reader.
	e.pledge(t, e.u, publicHash)

	hook := logtest.NewGlobal()
	defer hook.Reset()
	e.answer(t, 0, true)
	e.update(t, "unread pass, claims lower", 250, true)
	// The one trace of a kept balance is this line.
	var kept []*log.Entry
	for _, en := range hook.AllEntries() {
		if en.Message == "vault balance kept: claims could not read the gift pass" {
			kept = append(kept, en)
		}
	}
	if len(kept) != 1 || kept[0].Level != log.InfoLevel || kept[0].Data["user_id"] != e.u.ID {
		t.Errorf("balance kept logs %+v, want one Info line with user_id %s", kept, e.u.ID)
	}

	e.answer(t, 1000, true)
	e.update(t, "unread pass, claims higher", 1000, true)

	e.answer(t, 0, false)
	e.update(t, "pass read, claims lower", 0, false)

	e.answer(t, 250, true)
	e.update(t, "unread pass, claims above an unfunded pledge", 250, true)
}

// The first visit to /vault during the failure still gets a balance row, by
// the claims: there is nothing to keep.
func TestPassUnknownWithoutABalanceRowCreatesIt(t *testing.T) {
	e := newPassEnv(t)
	if _, err := e.db.Exec(`DELETE FROM vault.user_vp WHERE user_id = ?`, e.u.ID); err != nil {
		t.Fatal(err)
	}

	e.answer(t, 0, true)
	if _, err := e.s.UpdateUserVP(context.Background(), e.u); err != nil {
		t.Fatalf("UpdateUserVP: %v", err)
	}
	vp, err := vaultModels.GetUserVP(context.Background(), e.db, e.u.ID)
	if err != nil || vp == nil || vp.Total == nil || *vp.Total != 0 {
		t.Fatalf("user_vp %+v, %v; want a row with total 0", vp, err)
	}
}
