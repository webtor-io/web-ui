package event

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/notification"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/vault"
)

// giftOver makes an answer's tier come from a gift pass that runs for a
// week more, over the tier the account really has.
func giftOver(real string) func(*proto.GetResponse) {
	return func(r *proto.GetResponse) {
		r.Context.Pass = &proto.Pass{
			ExpiresAt: timestamppb.New(time.Now().Add(7 * 24 * time.Hour)),
			RealTier:  &proto.Tier{Name: real},
		}
	}
}

// noPass is the answer of a provider that knows Friends Pass for an account
// without a pass: the pass part is there and empty. An answer with no pass
// part at all is a provider older than Friends Pass.
func noPass(r *proto.GetResponse) { r.Context.Pass = &proto.Pass{} }

// vaultPoints gives an answer n Vault points.
func vaultPoints(n uint64) func(*proto.GetResponse) {
	return func(r *proto.GetResponse) { r.Claims = &proto.Claims{Vault: &proto.Vault{Points: &n}} }
}

// answer applies edits in order.
func answer(edits ...func(*proto.GetResponse)) func(*proto.GetResponse) {
	return func(r *proto.GetResponse) {
		for _, e := range edits {
			e(r)
		}
	}
}

// claimsVault is Vault's balance update over the real claims cache. It reads
// the claims by the same key as the real UpdateUserVP (services/vault, email
// and Patreon id), records the points it read and for whom, and writes them
// to vault.user_vp, creating the row when there is none.
// UpdateUserVPIfExists is the real one's: no row, nothing done.
type claimsVault struct {
	cl    *claims.Claims
	db    *pg.DB
	got   []*float64
	users []*auth.User
}

func (v *claimsVault) UpdateUserVP(ctx context.Context, u *auth.User) (*vaultModels.UserVP, error) {
	d, err := v.cl.Get(&claims.Request{Email: u.Email, PatreonUserID: u.PatreonUserID})
	if err != nil {
		return nil, err
	}
	vp := &vaultModels.UserVP{UserID: u.ID, Total: vault.PointsFromClaims(d)}
	v.got = append(v.got, vp.Total)
	v.users = append(v.users, u)
	if _, err := v.db.WithContext(ctx).Exec(`INSERT INTO vault.user_vp (user_id, total) VALUES (?, ?)
		ON CONFLICT (user_id) DO UPDATE SET total = EXCLUDED.total`, vp.UserID, vp.Total); err != nil {
		return nil, err
	}
	return vp, nil
}

func (v *claimsVault) UpdateUserVPIfExists(ctx context.Context, u *auth.User) (*vaultModels.UserVP, error) {
	vp, err := vaultModels.GetUserVP(ctx, v.db, u.ID)
	if err != nil || vp == nil {
		return nil, err
	}
	return v.UpdateUserVP(ctx, u)
}

func pointsSeen(ps []*float64) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = "nil"
		if p != nil {
			s[i] = fmt.Sprint(*p)
		}
	}
	return "[" + strings.Join(s, " ") + "]"
}

func setBalance(t *testing.T, db *pg.DB, id uuid.UUID, total float64) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO vault.user_vp (user_id, total) VALUES (?, ?)`, id, total); err != nil {
		t.Fatal(err)
	}
}

func setTier(t *testing.T, db *pg.DB, id uuid.UUID, tier string) {
	t.Helper()
	if _, err := db.Exec(`UPDATE "user" SET tier = ? WHERE user_id = ?`, tier, id); err != nil {
		t.Fatal(err)
	}
}

// redeemed is the webhook's pass.redeemed: the email the redeem request
// carried, a Silver gift until 2027-01-08 01:00 UTC.
func redeemed(email string, id uuid.UUID) []byte {
	return []byte(`{"email":"` + email + `","user_id":"` + id.String() + `","source":"pass","event":"pass.redeemed",` +
		`"pass_expires_at":"2027-01-08T01:00:00Z","tier_name":"silver"}`)
}

// ended is the webhook's pass.ended: no email, only the recipient's id.
func ended(id string) []byte {
	return []byte(`{"email":"","user_id":"` + id + `","source":"pass","event":"pass.ended"}`)
}

// A Patreon membership that starts during a gift: the account gets the tier
// it pays for, in "user".tier and in its welcome, not the gift's. Without a
// pass in the answer (a provider older than Friends Pass) it is as before.
func TestPatreonDuringAGiftWelcomesTheRealTier(t *testing.T) {
	db := pgtest.Start(t)
	cases := []struct {
		name     string
		edit     func(*proto.GetResponse)
		wantKey  string
		wantTier string
	}{
		{"same tier: no gift in the answer", nil, "tier-welcome-silver", "silver"},
		{"lower tier under the gift", giftOver("bronze"), "tier-welcome-bronze", "bronze"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			email := fmt.Sprintf("patron%d@example.com", i)
			id := newUser(t, db, email)
			p := &fakeClaimsProvider{ids: map[string]string{}}
			p.set("silver", email, "")
			p.setEdit(tc.edit)
			journal := &memJournal{}
			h := &Handler{
				pg:     pgtest.CS(t, db),
				claims: claimstest.Serve(t, p, &cs.PG{}),
				ns:     newTestNotificationService(t, journal, &recordingMailer{}),
			}

			if err := h.userUpdated([]byte(`{"email":"` + email + `","source":"patreon"}`)); err != nil {
				t.Fatal(err)
			}
			if got := reloadUser(t, db, id).Tier; got != tc.wantTier {
				t.Errorf("tier %q, want %q", got, tc.wantTier)
			}
			var keys []string
			journal.mu.Lock()
			for _, n := range journal.rows {
				if n.UserID != nil && *n.UserID == id && strings.HasPrefix(n.Key, "tier-welcome-") {
					keys = append(keys, n.Key)
				}
			}
			journal.mu.Unlock()
			if len(keys) != 1 || keys[0] != tc.wantKey {
				t.Errorf("tier welcomes %q, want exactly %q", keys, tc.wantKey)
			}
		})
	}
}

// The gift of a recipient who linked Patreon ended. pass.ended names only
// the account; the handler refreshes the claims under the key Vault reads
// them by (email and Patreon id), so the balance falls to the real tier's
// points and not to those of the gift a page view cached. The tier stays
// the real one and nothing is mailed.
func TestPassEndedLowersVaultAndSendsNothing(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	a := newUser(t, db, "r@example.com")
	if err := models.LinkPatreon(ctx, db, a, "777"); err != nil {
		t.Fatal(err)
	}
	setBalance(t, db, a, 250)
	p := &fakeClaimsProvider{ids: map[string]string{}}
	p.set("silver", "r@example.com", "777")
	p.setEdit(answer(giftOver("free"), vaultPoints(250)))
	cl := claimstest.Serve(t, p, &cs.PG{})
	id := "777"
	if _, err := cl.Get(&claims.Request{Email: "r@example.com", PatreonUserID: &id}); err != nil { // a page view during the gift
		t.Fatal(err)
	}
	p.set("free", "r@example.com", "777") // the gift is over
	p.setEdit(answer(noPass, vaultPoints(0)))
	p.mu.Lock()
	p.fresh = nil
	p.mu.Unlock()
	journal := &memJournal{}
	v := &claimsVault{cl: cl, db: db}
	h := &Handler{
		pg:     pgtest.CS(t, db),
		claims: cl,
		ns:     newTestNotificationService(t, journal, &recordingMailer{}),
		vault:  v,
	}

	if err := h.userUpdated(ended(a.String())); err != nil {
		t.Fatal(err)
	}
	if got := pointsSeen(v.got); got != "[0]" {
		t.Errorf("Vault read points %s, want [0]", got)
	}
	if len(v.users) > 0 && v.users[0].ID != a {
		t.Errorf("Vault updated %s, want %s", v.users[0].ID, a)
	}
	if len(journal.rows) != 0 {
		t.Errorf("pass.ended wrote %d notifications, want none", len(journal.rows))
	}
	p.mu.Lock()
	if len(p.fresh) == 0 {
		t.Error("the event asked the provider nothing")
	}
	for i, f := range p.fresh {
		if !f {
			t.Errorf("request %d of the event was not fresh", i)
		}
	}
	p.mu.Unlock()
	if got := reloadUser(t, db, a).Tier; got != "free" {
		t.Errorf("tier %q, want free", got)
	}
}

// pass.redeemed creates the balance row, as the synchronous update after
// /pass/redeem does: should that one have failed, nothing else would.
func TestPassRedeemedCreatesTheBalanceRow(t *testing.T) {
	db := pgtest.Start(t)
	a := newUser(t, db, "r@example.com")
	p := &fakeClaimsProvider{ids: map[string]string{}}
	p.set("silver", "r@example.com", "")
	p.setEdit(answer(giftOver("free"), vaultPoints(250)))
	cl := claimstest.Serve(t, p, &cs.PG{})
	h := &Handler{pg: pgtest.CS(t, db), claims: cl, vault: &claimsVault{cl: cl, db: db}}

	if err := h.userUpdated(redeemed("r@example.com", a)); err != nil {
		t.Fatal(err)
	}
	vp, err := vaultModels.GetUserVP(context.Background(), db, a)
	if err != nil {
		t.Fatal(err)
	}
	if vp == nil || vp.Total == nil || *vp.Total != 250 {
		t.Errorf("balance row %+v, want one with 250", vp)
	}
}

// Any other event only updates a balance that exists: pass.ended on an
// account that never had one leaves it without.
func TestPassEndedCreatesNoBalanceRow(t *testing.T) {
	db := pgtest.Start(t)
	a := newUser(t, db, "r@example.com")
	p := &fakeClaimsProvider{ids: map[string]string{}}
	p.set("free", "r@example.com", "")
	p.setEdit(noPass)
	cl := claimstest.Serve(t, p, &cs.PG{})
	v := &claimsVault{cl: cl, db: db}
	h := &Handler{pg: pgtest.CS(t, db), claims: cl, vault: v}

	if err := h.userUpdated(ended(a.String())); err != nil {
		t.Fatal(err)
	}
	vp, err := vaultModels.GetUserVP(context.Background(), db, a)
	if err != nil {
		t.Fatal(err)
	}
	if vp != nil || len(v.got) != 0 {
		t.Errorf("balance row %+v, Vault read %s; want no row and no update", vp, pointsSeen(v.got))
	}
}

// An id with no account behind it (deleted; the gift outlives it) or one
// that does not parse is acknowledged: an error would redeliver the message
// at once, over and over. Nothing is created and the claims are not asked.
func TestUserUpdatedUnknownAccountAcks(t *testing.T) {
	db := pgtest.Start(t)
	newUser(t, db, "someone@example.com")
	count := func() int {
		var n int
		if _, err := db.QueryOne(pg.Scan(&n), `SELECT count(*) FROM "user"`); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	p := &fakeClaimsProvider{ids: map[string]string{}, tier: "free"}
	cl := claimstest.Serve(t, p, &cs.PG{})
	journal := &memJournal{}
	v := &claimsVault{cl: cl, db: db}
	h := &Handler{
		pg:     pgtest.CS(t, db),
		claims: cl,
		ns:     newTestNotificationService(t, journal, &recordingMailer{}),
		vault:  v,
	}

	for _, id := range []string{uuid.NewV4().String(), "not-a-uuid"} {
		if err := h.userUpdated(ended(id)); err != nil {
			t.Errorf("user_id %q: %v, want an ack", id, err)
		}
	}
	if after := count(); after != before {
		t.Errorf("accounts %d → %d", before, after)
	}
	p.mu.Lock()
	if len(p.fresh) != 0 {
		t.Errorf("the provider was asked %d times", len(p.fresh))
	}
	p.mu.Unlock()
	if len(v.got) != 0 || len(journal.rows) != 0 {
		t.Errorf("Vault updates %d, notifications %d; want none", len(v.got), len(journal.rows))
	}
}

// The end of a crypto period for an email with no account makes none; an
// account that exists drops to the tier the claims now say, unmailed.
func TestBillingExpiredCreatesNoAccount(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	paid := newUser(t, db, "paid@example.com")
	setTier(t, db, paid, "silver")
	p := &fakeClaimsProvider{ids: map[string]string{}}
	p.set("free", "gone@example.com", "")
	journal := &memJournal{}
	h := &Handler{
		pg:     pgtest.CS(t, db),
		claims: claimstest.Serve(t, p, &cs.PG{}),
		ns:     newTestNotificationService(t, journal, &recordingMailer{}),
	}

	for _, email := range []string{"gone@example.com", "paid@example.com"} {
		if err := h.userUpdated([]byte(`{"email":"` + email + `","source":"crypto","event":"billing.expired"}`)); err != nil {
			t.Fatalf("%s: %v", email, err)
		}
	}
	u, err := models.GetUserByEmail(ctx, db, "gone@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if u != nil {
		t.Errorf("billing.expired made an account: %+v", u)
	}
	if got := reloadUser(t, db, paid).Tier; got != "free" {
		t.Errorf("paid account has tier %q, want free", got)
	}
	if len(journal.rows) != 0 {
		t.Errorf("billing.expired wrote %d notifications, want none", len(journal.rows))
	}
}

// pass.redeemed greets the recipient once, however often it is delivered:
// the gift's tier from the event and its end, no billing block and no
// Patreon hint, never a paid welcome. "user".tier keeps the real tier.
func TestPassRedeemedSendsGiftWelcomeOnce(t *testing.T) {
	db := pgtest.Start(t)
	id := newUser(t, db, "r@example.com")
	setTier(t, db, id, "free")
	p := &fakeClaimsProvider{ids: map[string]string{}}
	p.set("silver", "r@example.com", "")
	p.setEdit(giftOver("free"))
	journal := &memJournal{}
	h := &Handler{
		pg:          pgtest.CS(t, db),
		claims:      claimstest.Serve(t, p, &cs.PG{}),
		ns:          newTestNotificationService(t, journal, &recordingMailer{}),
		billing:     notification.Billing{Provider: "Patreon", ManageURL: "https://www.patreon.com/settings/memberships"},
		patreonLink: true,
		offers:      loadedOffers(),
	}

	for i := 1; i <= 2; i++ {
		if err := h.userUpdated(redeemed("r@example.com", id)); err != nil {
			t.Fatalf("delivery %d: %v", i, err)
		}
	}
	var gifts []string
	journal.mu.Lock()
	for _, n := range journal.rows {
		switch {
		case n.Key == "gift-welcome" && n.UserID != nil && *n.UserID == id:
			gifts = append(gifts, n.Body)
		case strings.HasPrefix(n.Key, "tier-welcome-"):
			t.Errorf("a gift recipient got %q", n.Key)
		}
	}
	journal.mu.Unlock()
	if len(gifts) != 1 {
		t.Fatalf("gift welcomes %d, want 1", len(gifts))
	}
	body := gifts[0]
	for _, want := range []string{"A friend gave you Silver until", "2027-01-08\u00a001:00\u00a0UTC"} {
		if !strings.Contains(body, want) {
			t.Errorf("gift welcome lacks %q:\n%s", want, body)
		}
	}
	for _, unwanted := range []string{"patreon.com", "/profile/patreon/link"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("gift welcome has %q:\n%s", unwanted, body)
		}
	}
	if got := reloadUser(t, db, id).Tier; got != "free" {
		t.Errorf("tier %q, want free", got)
	}
}

// A pass.redeemed without the gift's end or its tier greets nobody:
// SendGiftWelcome takes a nil end and would mail the paid heading under the
// gift subject. The event is still acknowledged and syncs the tier. The
// webhook always sends both, so this pins the guard in userUpdatedByID.
func TestMalformedPassRedeemedSendsNoWelcome(t *testing.T) {
	db := pgtest.Start(t)
	for i, c := range []struct{ name, field string }{
		{"no pass_expires_at", `"tier_name":"silver"`},
		{"no tier_name", `"pass_expires_at":"2027-01-08T01:00:00Z"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			email := fmt.Sprintf("r%d@example.com", i)
			id := newUser(t, db, email)
			setTier(t, db, id, "bronze") // stale: the claims' real tier is free
			p := &fakeClaimsProvider{ids: map[string]string{}}
			p.set("silver", email, "")
			p.setEdit(giftOver("free"))
			journal := &memJournal{}
			h := &Handler{
				pg:     pgtest.CS(t, db),
				claims: claimstest.Serve(t, p, &cs.PG{}),
				ns:     newTestNotificationService(t, journal, &recordingMailer{}),
				offers: loadedOffers(),
			}

			msg := `{"email":"` + email + `","user_id":"` + id.String() + `","source":"pass","event":"pass.redeemed",` + c.field + `}`
			if err := h.userUpdated([]byte(msg)); err != nil {
				t.Fatal(err)
			}
			journal.mu.Lock()
			for _, n := range journal.rows {
				t.Errorf("malformed pass.redeemed wrote %q", n.Key)
			}
			journal.mu.Unlock()
			if got := reloadUser(t, db, id).Tier; got != "free" {
				t.Errorf("tier %q, want free", got)
			}
		})
	}
}

// A cancelled trial earns the winback letter ("your speed is capped
// again") only when no gift wins in the claims: under a gift the speed is
// not capped.
func TestWinbackHeldWhileAGiftWins(t *testing.T) {
	db := pgtest.Start(t)
	now := time.Now()
	code := payments.Discount{Code: "SAMPLE50", PercentOff: 50, PeriodDays: 30, ExpiresAt: now.AddDate(0, 6, 0)}
	p := &fakeClaimsProvider{ids: map[string]string{}}
	journal := &memJournal{}
	h := &Handler{
		pg:                    pgtest.CS(t, db),
		claims:                claimstest.Serve(t, p, &cs.PG{}),
		ns:                    newTestNotificationService(t, journal, &recordingMailer{}),
		offers:                loadedOffers(code),
		winbackTrialEndedFrom: now.Add(-24 * time.Hour),
	}
	cases := []struct {
		email, tier string
		edit        func(*proto.GetResponse)
		want        int
	}{
		{"a@example.com", "silver", giftOver("free"), 0},
		{"b@example.com", "free", noPass, 1},
	}
	for _, c := range cases {
		id := newUser(t, db, c.email)
		p.set(c.tier, c.email, "")
		p.setEdit(c.edit)
		msg := `{"email":"` + c.email + `","source":"patreon","event":"members:delete","is_free_trial":true,"lifetime_support_cents":0}`
		if err := h.userUpdated([]byte(msg)); err != nil {
			t.Fatalf("%s: %v", c.email, err)
		}
		got := 0
		journal.mu.Lock()
		for _, n := range journal.rows {
			if n.Key == "winback" && n.UserID != nil && *n.UserID == id {
				got++
			}
		}
		journal.mu.Unlock()
		if got != c.want {
			t.Errorf("%s: winback letters %d, want %d", c.email, got, c.want)
		}
	}
}

// New keeps the interface nil when Vault is off: a nil *vault.Vault in it
// would not be == nil, and every user.updated would call it.
func TestNewWithoutVaultLeavesNoVault(t *testing.T) {
	db := pgtest.Start(t)
	h := New(flags(t, "--use-event-handler=true"), nil, pgtest.CS(t, db), nil, nil, nil,
		notification.Billing{}, nil, nil, nil, nil)
	if h == nil {
		t.Fatal("no handler with --use-event-handler")
	}
	if h.vault != nil {
		t.Fatal("a nil Vault became a non-nil interface")
	}
}
