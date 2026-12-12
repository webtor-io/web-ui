package event

import (
	"context"
	"flag"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"
	"google.golang.org/grpc"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/claims"
)

func newUser(t *testing.T, db *pg.DB, email string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if _, err := db.QueryOne(pg.Scan(&id), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, email); err != nil {
		t.Fatalf("insert user %s: %v", email, err)
	}
	return id
}

func reloadUser(t *testing.T, db *pg.DB, id uuid.UUID) *models.User {
	t.Helper()
	u, err := models.GetUserByID(context.Background(), db, id)
	if err != nil || u == nil {
		t.Fatalf("reload user %s: %v", id, err)
	}
	return u
}

func patronClaims(patreonUserID string) *claims.Data {
	return &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Name: "silver"}, PatreonUserId: patreonUserID}}
}

// The patron pressed "Link Patreon" on account a; Patreon's email names
// another account, b. The event belongs to a, and b is not even looked at.
func TestPickAccountPrefersLinkedAccount(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	a := newUser(t, db, "a@example.com")
	if err := models.LinkPatreon(ctx, db, a, "777"); err != nil {
		t.Fatal(err)
	}
	ghost := newUser(t, db, "b@example.com")
	before := reloadUser(t, db, ghost)

	u, linked, isNew, err := pickAccount(ctx, db, userUpdatedMsg{Email: "b@example.com", Source: "patreon"}, patronClaims("777"))
	if err != nil {
		t.Fatal(err)
	}
	if u == nil || u.UserID != a || !linked || isNew {
		t.Fatalf("got user %v linked %v isNew %v, want a (%s), linked, not new", u, linked, isNew, a)
	}
	after := reloadUser(t, db, ghost)
	if after.PatreonUserID != nil || after.PatreonLinkedAt != nil || after.Tier != before.Tier || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("ghost changed: before %+v, after %+v", before, after)
	}
}

// Without a linked account the event goes by email, as before: an existing
// account is found (one that only signed in with Patreon is not "linked"),
// a missing one is created.
func TestPickAccountFallsBackToEmail(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	id := "777"
	signedIn, _, err := models.GetOrCreateUser(ctx, db, "b@example.com", &id)
	if err != nil {
		t.Fatal(err)
	}

	u, linked, isNew, err := pickAccount(ctx, db, userUpdatedMsg{Email: "b@example.com"}, patronClaims("777"))
	if err != nil {
		t.Fatal(err)
	}
	if u == nil || u.UserID != signedIn.UserID || linked || isNew {
		t.Fatalf("existing: got user %v linked %v isNew %v, want the email account, not linked, not new", u, linked, isNew)
	}

	u, linked, isNew, err = pickAccount(ctx, db, userUpdatedMsg{Email: "new@example.com"}, patronClaims(""))
	if err != nil {
		t.Fatal(err)
	}
	if u == nil || u.Email != "new@example.com" || linked || !isNew {
		t.Fatalf("missing: got user %v linked %v isNew %v, want a new account by email", u, linked, isNew)
	}
}

func TestUnlinkedHint(t *testing.T) {
	cases := []struct {
		source                string
		linked, isNew, unused bool
		want                  bool
	}{
		{"patreon", false, true, false, true},
		{"patreon", false, false, true, true},
		{"patreon", false, false, false, false},
		{"patreon", true, true, true, false},
		{"patreon", true, false, true, false},
		{"crypto", false, true, true, false},
		{"", false, true, true, false},
	}
	for _, c := range cases {
		m := userUpdatedMsg{Email: "b@example.com", Source: c.source}
		if got := unlinkedHint(m, c.linked, c.isNew, c.unused); got != c.want {
			t.Errorf("unlinkedHint(source %q, linked %v, isNew %v, unused %v) = %v, want %v",
				c.source, c.linked, c.isNew, c.unused, got, c.want)
		}
	}
}

// fakeClaimsProvider is claims-provider over real gRPC, so the handler runs
// with the real claims cache: every answer has the current tier and the
// Patreon id asked for, or the one it knows for the email.
type fakeClaimsProvider struct {
	proto.UnimplementedClaimsProviderServer
	mu    sync.Mutex
	tier  string
	ids   map[string]string
	fresh []bool // the fresh flag of every request, in order
}

func (f *fakeClaimsProvider) Get(_ context.Context, r *proto.GetRequest) (*proto.GetResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fresh = append(f.fresh, r.Fresh)
	id := r.PatreonUserId
	if id == "" {
		id = f.ids[r.Email]
	}
	return &proto.GetResponse{Context: &proto.Context{Tier: &proto.Tier{Name: f.tier}, PatreonUserId: id}}, nil
}

func (f *fakeClaimsProvider) set(tier, email, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tier = tier
	f.ids[email] = id
}

func claimsFrom(t *testing.T, p proto.ClaimsProviderServer) *claims.Claims {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	proto.RegisterClaimsProviderServer(srv, p)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	host, port, _ := net.SplitHostPort(lis.Addr().String())
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, fl := range claims.RegisterClientFlags(nil) {
		fl.Apply(fs)
	}
	if err := fs.Parse([]string{"--claims-provider-host=" + host, "--claims-provider-port=" + port}); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	cl := claims.NewClient(c)
	t.Cleanup(cl.Close)
	return claims.New(c, cl, &cs.PG{})
}

func welcomeFor(t *testing.T, j *memJournal, id uuid.UUID) string {
	t.Helper()
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, n := range j.rows {
		if n.UserID != nil && *n.UserID == id && strings.HasPrefix(n.Key, "tier-welcome-") {
			return n.Body
		}
	}
	t.Fatalf("no tier welcome for %s", id)
	return ""
}

// The whole event, through the real claims cache. A linked patron whose
// Patreon email names a ghost account: the linked account gets the tier —
// its own, fresh, not the answer its page views cached before the event —
// and a welcome without the link hint; the ghost stays as it was. Then a
// patron with no account at all: one is made by email, and its welcome
// says how to link Patreon to the account they use.
func TestUserUpdatedGoesToLinkedAccount(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	a := newUser(t, db, "a@example.com")
	if err := models.LinkPatreon(ctx, db, a, "777"); err != nil {
		t.Fatal(err)
	}
	ghost := newUser(t, db, "b@example.com")
	p := &fakeClaimsProvider{ids: map[string]string{}}
	p.set("free", "b@example.com", "777")
	cl := claimsFrom(t, p)
	id := "777"
	if _, err := cl.Get(&claims.Request{Email: "a@example.com", PatreonUserID: &id}); err != nil {
		t.Fatal(err)
	}
	p.set("silver", "b@example.com", "777")
	journal := &memJournal{}
	h := &Handler{
		pg:          pgtest.CS(t, db),
		claims:      cl,
		ns:          newTestNotificationService(t, journal, &recordingMailer{}),
		patreonLink: true,
	}

	if err := h.userUpdated([]byte(`{"email":"b@example.com","source":"patreon"}`)); err != nil {
		t.Fatal(err)
	}
	if got := reloadUser(t, db, a).Tier; got != "silver" {
		t.Errorf("linked account has tier %q, want silver", got)
	}
	if g := reloadUser(t, db, ghost); !freeTier(g.Tier) {
		t.Errorf("ghost got tier %q", g.Tier)
	}
	if body := welcomeFor(t, journal, a); strings.Contains(body, "/profile/patreon/link") {
		t.Errorf("a linked account is told to link:\n%s", body)
	}

	p.set("silver", "new@example.com", "888")
	if err := h.userUpdated([]byte(`{"email":"new@example.com","source":"patreon"}`)); err != nil {
		t.Fatal(err)
	}
	u, created, err := models.GetOrCreateUser(ctx, db, "new@example.com", nil)
	if err != nil || created {
		t.Fatalf("the event made no account by its email (err %v)", err)
	}
	body := welcomeFor(t, journal, u.UserID)
	for _, want := range []string{"/profile/patreon/link", "new@example.com"} {
		if !strings.Contains(body, want) {
			t.Errorf("new patron's welcome lacks %q:\n%s", want, body)
		}
	}
}

// An account that existed before the event gets the hint only when it has
// no trace of use (models.AccountUnused): a watched file is a trace.
func TestUserUpdatedHintsUnusedAccountOnly(t *testing.T) {
	db := pgtest.Start(t)
	unused := newUser(t, db, "unused@example.com")
	used := newUser(t, db, "used@example.com")
	if _, err := db.Exec(`INSERT INTO watch_history (user_id, resource_id, path) VALUES (?, 'r', 'p')`, used); err != nil {
		t.Fatal(err)
	}
	p := &fakeClaimsProvider{ids: map[string]string{}}
	p.set("silver", "unused@example.com", "901")
	p.set("silver", "used@example.com", "902")
	journal := &memJournal{}
	h := &Handler{
		pg:          pgtest.CS(t, db),
		claims:      claimsFrom(t, p),
		ns:          newTestNotificationService(t, journal, &recordingMailer{}),
		patreonLink: true,
	}

	for _, email := range []string{"unused@example.com", "used@example.com"} {
		if err := h.userUpdated([]byte(`{"email":"` + email + `","source":"patreon"}`)); err != nil {
			t.Fatal(err)
		}
	}
	if body := welcomeFor(t, journal, unused); !strings.Contains(body, "/profile/patreon/link") {
		t.Errorf("unused account's welcome lacks the link hint:\n%s", body)
	}
	if body := welcomeFor(t, journal, used); strings.Contains(body, "/profile/patreon/link") {
		t.Errorf("used account's welcome has the link hint:\n%s", body)
	}
}

// The event comes right after the membership changed, while the payer's own
// page views may have cached "free" in web-ui and in claims-provider. The
// handler reads past both: the account gets the new tier and its welcome, and
// every question it asks the provider is marked fresh.
func TestUserUpdatedReadsPastTheCaches(t *testing.T) {
	db := pgtest.Start(t)
	u := newUser(t, db, "payer@example.com")
	p := &fakeClaimsProvider{ids: map[string]string{}}
	p.set("free", "payer@example.com", "")
	cl := claimsFrom(t, p)
	if _, err := cl.Get(&claims.Request{Email: "payer@example.com"}); err != nil { // a page view
		t.Fatal(err)
	}
	p.set("silver", "payer@example.com", "903") // the payment lands
	p.mu.Lock()
	p.fresh = nil
	p.mu.Unlock()
	journal := &memJournal{}
	h := &Handler{
		pg:     pgtest.CS(t, db),
		claims: cl,
		ns:     newTestNotificationService(t, journal, &recordingMailer{}),
	}
	if err := h.userUpdated([]byte(`{"email":"payer@example.com","source":"patreon"}`)); err != nil {
		t.Fatal(err)
	}
	if got := reloadUser(t, db, u).Tier; got != "silver" {
		t.Errorf("tier %q, want silver", got)
	}
	welcomeFor(t, journal, u)
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.fresh) == 0 {
		t.Fatal("the event asked the provider nothing")
	}
	for i, f := range p.fresh {
		if !f {
			t.Errorf("request %d of the event was not fresh: the provider may answer from its cache", i)
		}
	}
}
