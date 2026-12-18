package patreonlink

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	proto "github.com/webtor-io/claims-provider/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
)

const testRedirectURI = "https://webtor.example/profile/patreon/callback"

// fakeTiers answers tier; with real set, a gift pass gave that tier and the
// account really has real.
type fakeTiers struct {
	tier string
	real string
	err  error
	got  *claims.Request
}

func (f *fakeTiers) Refresh(r *claims.Request) (*claims.Data, error) {
	f.got = r
	if f.err != nil {
		return nil, f.err
	}
	d := &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Name: f.tier}}}
	if f.real != "" {
		d.Context.Pass = &proto.Pass{
			ExpiresAt: timestamppb.New(time.Now().Add(14 * 24 * time.Hour)),
			RealTier:  &proto.Tier{Name: f.real},
		}
	}
	return d, nil
}

// patreon stands in for both Patreon endpoints: a token server that checks
// the exchange form and answers tokenStatus, and an identity server that
// answers with id 777 for the token it issued. tokenCalls counts exchanges.
type patreon struct {
	tokenStatus int
	tokenCalls  int
}

func startPatreon(t *testing.T, p *patreon) {
	t.Helper()
	token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.tokenCalls++
		if err := r.ParseForm(); err != nil {
			t.Errorf("token form: %v", err)
		}
		want := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"c1"},
			"client_id":     {"cid"},
			"client_secret": {"csecret"},
			"redirect_uri":  {testRedirectURI},
		}
		for k, v := range want {
			if r.PostForm.Get(k) != v[0] {
				t.Errorf("token form %s = %q, want %q", k, r.PostForm.Get(k), v[0])
			}
		}
		if p.tokenStatus != 0 && p.tokenStatus != http.StatusOK {
			w.WriteHeader(p.tokenStatus)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"tok"}`))
	}))
	identity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"id":"777","attributes":{}}}`))
	}))
	oldToken, oldIdentity := patreonTokenURL, auth.PatreonIdentityURL
	patreonTokenURL, auth.PatreonIdentityURL = token.URL, identity.URL
	t.Cleanup(func() {
		patreonTokenURL, auth.PatreonIdentityURL = oldToken, oldIdentity
		token.Close()
		identity.Close()
	})
}

// fakeSignIns records the Patreon ids whose sign-in services/auth was told
// to forget, and runs onForget, when set, at each.
type fakeSignIns struct {
	forgot   []string
	onForget func()
}

func (f *fakeSignIns) ForgetPatreonSignIn(id string) error {
	f.forgot = append(f.forgot, id)
	if f.onForget != nil {
		f.onForget()
	}
	return nil
}

// sameIDs compares forgotten ids as sets: the order and a repeat are not
// behaviour.
func sameIDs(got []string, want ...string) bool {
	set := map[string]bool{}
	for _, id := range got {
		set[id] = true
	}
	if len(set) != len(want) {
		return false
	}
	for _, id := range want {
		if !set[id] {
			return false
		}
	}
	return true
}

func newTestLinker(db *pg.DB, tiers tierSource) *linker {
	return &linker{
		clientID:     "cid",
		clientSecret: "csecret",
		redirectURI:  testRedirectURI,
		cl:           http.DefaultClient,
		db:           db,
		tiers:        tiers,
		signIns:      &fakeSignIns{},
	}
}

func newTestUser(t *testing.T, db *pg.DB, email string) *auth.User {
	t.Helper()
	u, _, err := models.GetOrCreateUser(context.Background(), db, email, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &auth.User{ID: u.UserID, Email: u.Email}
}

func reload(t *testing.T, db *pg.DB, u *auth.User) *models.User {
	t.Helper()
	mu, err := models.GetUserByID(context.Background(), db, u.ID)
	if err != nil || mu == nil {
		t.Fatalf("reload %s: %v", u.ID, err)
	}
	return mu
}

func TestCompleteLinksAndReportsPaid(t *testing.T) {
	db := pgtest.Start(t)
	startPatreon(t, &patreon{})
	tiers := &fakeTiers{tier: "silver"}
	u := newTestUser(t, db, "viewer@example.com")

	key, err := newTestLinker(db, tiers).complete(context.Background(), u, "c1")
	if err != nil || key != "profile.patreon.linkedPaid" {
		t.Fatalf("complete = (%q, %v), want linkedPaid", key, err)
	}
	mu := reload(t, db, u)
	if mu.PatreonUserID == nil || *mu.PatreonUserID != "777" || mu.PatreonLinkedAt == nil || mu.Tier != "silver" {
		t.Fatalf("user row: patreon=%v linked_at=%v tier=%q", mu.PatreonUserID, mu.PatreonLinkedAt, mu.Tier)
	}
	if tiers.got == nil || tiers.got.Email != u.Email || tiers.got.PatreonUserID == nil || *tiers.got.PatreonUserID != "777" {
		t.Fatalf("claims asked with %+v", tiers.got)
	}
}

// After the link moves id 777 here, a Patreon sign-in with it must resolve
// afresh (it was remembered on the account the id came from), and so must
// one with the id this account held before, which no longer opens it.
func TestCompleteForgetsTheSignInsTheLinkMoved(t *testing.T) {
	db := pgtest.Start(t)
	startPatreon(t, &patreon{})
	u := newTestUser(t, db, "viewer@example.com")
	if err := models.LinkPatreon(context.Background(), db, u.ID, "555"); err != nil {
		t.Fatal(err)
	}
	u.PatreonUserID = reload(t, db, u).PatreonUserID
	l := newTestLinker(db, &fakeTiers{tier: "silver"})

	if _, err := l.complete(context.Background(), u, "c1"); err != nil {
		t.Fatal(err)
	}
	if got := l.signIns.(*fakeSignIns).forgot; !sameIDs(got, "777", "555") {
		t.Fatalf("forgot sign-ins %q, want 777 and 555", got)
	}
}

// The tier is written before SuperTokens is asked to forget: its client has
// no timeout, and a core that hangs must not hold back the tier and Vault
// sync of a link or unlink that is already saved.
func TestTierIsWrittenBeforeSignInsAreForgotten(t *testing.T) {
	db := pgtest.Start(t)
	startPatreon(t, &patreon{})
	ctx := context.Background()
	u := newTestUser(t, db, "viewer@example.com")
	tiers := &fakeTiers{tier: "silver"}
	l := newTestLinker(db, tiers)
	var seen []string
	l.signIns = &fakeSignIns{onForget: func() { seen = append(seen, reload(t, db, u).Tier) }}

	if _, err := l.complete(ctx, u, "c1"); err != nil {
		t.Fatal(err)
	}
	tiers.tier = "free"
	if key, err := l.unlink(ctx, u); err != nil || key != keyUnlinked {
		t.Fatalf("unlink = (%q, %v)", key, err)
	}
	if strings.Join(seen, ",") != "silver,free" {
		t.Fatalf("tier at each forget %q, want silver after the link, free after the unlink", seen)
	}
}

func TestCompleteReportsFreeWhenPatreonHasNoMembership(t *testing.T) {
	db := pgtest.Start(t)
	startPatreon(t, &patreon{})
	u := newTestUser(t, db, "viewer@example.com")

	key, err := newTestLinker(db, &fakeTiers{tier: "free"}).complete(context.Background(), u, "c1")
	if err != nil || key != "profile.patreon.linkedFree" {
		t.Fatalf("complete = (%q, %v), want linkedFree", key, err)
	}
	if mu := reload(t, db, u); mu.PatreonUserID == nil || *mu.PatreonUserID != "777" {
		t.Fatalf("link not saved: %v", mu.PatreonUserID)
	}
}

// A gift pass is not a membership: with only a gift active, the link
// reports the free tier, and "user".tier stays free.
func TestCompleteReportsFreeWhenOnlyAGiftIsActive(t *testing.T) {
	db := pgtest.Start(t)
	startPatreon(t, &patreon{})
	u := newTestUser(t, db, "viewer@example.com")

	key, err := newTestLinker(db, &fakeTiers{tier: "silver", real: "free"}).complete(context.Background(), u, "c1")
	if err != nil || key != "profile.patreon.linkedFree" {
		t.Fatalf("complete = (%q, %v), want linkedFree", key, err)
	}
	if got := reload(t, db, u).Tier; got != "free" {
		t.Fatalf("tier %q, want free", got)
	}
}

// Patreon pays for a tier below the gift's: the link reports paid, and
// "user".tier holds the tier paid for, not the gift's.
func TestCompleteReportsPaidForPatreonBelowTheGift(t *testing.T) {
	db := pgtest.Start(t)
	startPatreon(t, &patreon{})
	u := newTestUser(t, db, "viewer@example.com")

	key, err := newTestLinker(db, &fakeTiers{tier: "silver", real: "bronze"}).complete(context.Background(), u, "c1")
	if err != nil || key != "profile.patreon.linkedPaid" {
		t.Fatalf("complete = (%q, %v), want linkedPaid", key, err)
	}
	if got := reload(t, db, u).Tier; got != "bronze" {
		t.Fatalf("tier %q, want bronze", got)
	}
}

// A claims-provider that does not answer is not "no subscription": the link
// is saved and the banner says the tier is on its way. The error still goes
// up, for the log.
func TestCompleteReportsPendingWhenClaimsFail(t *testing.T) {
	db := pgtest.Start(t)
	startPatreon(t, &patreon{})
	u := newTestUser(t, db, "viewer@example.com")

	key, err := newTestLinker(db, &fakeTiers{err: errors.New("claims down")}).complete(context.Background(), u, "c1")
	if err == nil || !strings.Contains(err.Error(), "claims down") || key != "profile.patreon.linkedPending" {
		t.Fatalf("complete = (%q, %v), want linkedPending with the claims error", key, err)
	}
	if mu := reload(t, db, u); mu.PatreonUserID == nil || *mu.PatreonUserID != "777" {
		t.Fatalf("link not saved: %v", mu.PatreonUserID)
	}
}

func TestCompleteLeavesUserUntouchedWhenTokenExchangeFails(t *testing.T) {
	db := pgtest.Start(t)
	startPatreon(t, &patreon{tokenStatus: http.StatusInternalServerError})
	u := newTestUser(t, db, "viewer@example.com")
	tiers := &fakeTiers{tier: "silver"}

	l := newTestLinker(db, tiers)
	key, err := l.complete(context.Background(), u, "c1")
	if err == nil || key != "profile.patreon.failed" {
		t.Fatalf("complete = (%q, %v), want failed with an error", key, err)
	}
	if mu := reload(t, db, u); mu.PatreonUserID != nil || mu.PatreonLinkedAt != nil {
		t.Fatalf("user changed: patreon=%v linked_at=%v", mu.PatreonUserID, mu.PatreonLinkedAt)
	}
	if tiers.got != nil {
		t.Fatal("claims asked after a failed exchange")
	}
	if got := l.signIns.(*fakeSignIns).forgot; len(got) != 0 {
		t.Fatalf("forgot sign-ins %q after a failed exchange", got)
	}
}

func TestAuthorizeURLCarriesStateScopeAndRedirect(t *testing.T) {
	raw := newTestLinker(nil, nil).authorizeURL("st8")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Scheme + "://" + u.Host + u.Path; got != patreonAuthorizeURL {
		t.Fatalf("endpoint = %q", got)
	}
	q := u.Query()
	want := map[string]string{
		"response_type": "code",
		"client_id":     "cid",
		"scope":         "identity",
		"state":         "st8",
		"redirect_uri":  testRedirectURI,
	}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, q.Get(k), v)
		}
	}
}
