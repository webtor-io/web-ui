package patreonlink

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
)

func fresh(t *testing.T, db *pg.DB, u *models.User) *models.User {
	t.Helper()
	got, err := models.GetUserByID(context.Background(), db, u.UserID)
	if err != nil || got == nil {
		t.Fatalf("reload %s: %v", u.Email, err)
	}
	return got
}

// The owner's case (2026-12-11): B was made by a Patreon sign-in (Patreon
// email, id 777) and A linked 777 with the button, so Patreon sign-in opened
// A. After A unlinks, a Patreon sign-in resolves to B again and attaches 777
// there: the state before the link.
func TestUnlinkGivesPatreonSignInBackToTheEmailAccount(t *testing.T) {
	db := pgtest.Start(t)
	startPatreon(t, &patreon{})
	ctx := context.Background()
	tiers, signIns := &fakeTiers{tier: "free"}, &fakeSignIns{}
	r := newRegisteredRouter(t, db, tiers, signIns)
	patreonSignIn := func() *models.User {
		t.Helper()
		id := "777"
		u, _, err := models.GetOrCreateUser(ctx, db, "patron@example.com", &id)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	b := patreonSignIn()
	a, _, err := models.GetOrCreateUser(ctx, db, "viewer@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}

	w, ck := start(t, r, a)
	w, _ = get(t, r, a, "/profile/patreon/callback?code=c1&state="+stateOf(t, w), ck)
	wantRedirect(t, w, "/profile?err=profile.patreon.linkedFree")
	if got := patreonSignIn(); got.UserID != a.UserID {
		t.Fatalf("after the link Patreon sign-in opens %s, want %s", got.Email, a.Email)
	}

	signIns.forgot = nil
	w, _ = press(t, r, fresh(t, db, a), "/profile/patreon/unlink")
	wantRedirect(t, w, "/profile?err=profile.patreon.unlinked")
	got := patreonSignIn()
	if got.UserID != b.UserID || got.PatreonUserID == nil || *got.PatreonUserID != "777" || got.PatreonLinkedAt != nil {
		t.Fatalf("after the unlink Patreon sign-in opens %s (patreon=%v linked_at=%v), want %s with 777 attached", got.Email, got.PatreonUserID, got.PatreonLinkedAt, b.Email)
	}
	if ua := fresh(t, db, a); ua.PatreonUserID != nil || ua.PatreonLinkedAt != nil {
		t.Fatalf("a still linked: patreon=%v linked_at=%v", ua.PatreonUserID, ua.PatreonLinkedAt)
	}
	// The tier is read again by email alone.
	if tiers.got == nil || tiers.got.Email != a.Email || tiers.got.PatreonUserID != nil {
		t.Fatalf("claims asked with %+v after the unlink, want a's email and no Patreon id", tiers.got)
	}
	if !sameIDs(signIns.forgot, "777") {
		t.Fatalf("the unlink forgot sign-ins %q, want 777's", signIns.forgot)
	}
}

// The GET only asks; a POST without the page's CSRF token is refused.
func TestUnlinkPageAsksAndRefusesForeignPosts(t *testing.T) {
	db := pgtest.Start(t)
	r := newRegisteredRouter(t, db, &fakeTiers{tier: "free"}, &fakeSignIns{})
	ctx := context.Background()
	a, _, err := models.GetOrCreateUser(ctx, db, "viewer@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := models.LinkPatreon(ctx, db, a.UserID, "777"); err != nil {
		t.Fatal(err)
	}
	a = fresh(t, db, a)

	w, ck := get(t, r, a, "/profile/patreon/unlink", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "[unlink viewer@example.com csrf=") {
		t.Fatalf("GET = %d %q, want the page naming the account", w.Code, w.Body.String())
	}
	for name, form := range map[string]url.Values{
		"no token":    {},
		"wrong token": {"_csrf": {"forged"}},
	} {
		if w, _ := do(t, r, a, "/profile/patreon/unlink", form, ck); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: got %d, want 400", name, w.Code)
		}
	}
	if ua := fresh(t, db, a); ua.PatreonUserID == nil || ua.PatreonLinkedAt == nil {
		t.Fatalf("unlinked without a confirmed POST: patreon=%v linked_at=%v", ua.PatreonUserID, ua.PatreonLinkedAt)
	}
}

// An id a Patreon sign-in attached is not a link: the next sign-in would
// attach it again, so the POST changes nothing and says nothing.
func TestUnlinkLeavesASignInAccountAlone(t *testing.T) {
	db := pgtest.Start(t)
	tiers, signIns := &fakeTiers{tier: "free"}, &fakeSignIns{}
	r := newRegisteredRouter(t, db, tiers, signIns)
	id := "777"
	b, _, err := models.GetOrCreateUser(context.Background(), db, "patron@example.com", &id)
	if err != nil {
		t.Fatal(err)
	}

	w, _ := press(t, r, b, "/profile/patreon/unlink")
	wantRedirect(t, w, "/profile")
	if ub := fresh(t, db, b); ub.PatreonUserID == nil || *ub.PatreonUserID != "777" {
		t.Fatalf("sign-in account lost its id: %v", ub.PatreonUserID)
	}
	if tiers.got != nil || len(signIns.forgot) != 0 {
		t.Fatalf("claims asked (%+v) or sign-ins forgotten (%q) for nothing", tiers.got, signIns.forgot)
	}
}

// No result key says "could not unlink": a database failure is the error
// page, not a redirect that reads as done.
func TestUnlinkDatabaseFailureIsAnError(t *testing.T) {
	db := pgtest.Start(t)
	r := newRegisteredRouter(t, db, &fakeTiers{tier: "free"}, &fakeSignIns{})
	a, _, err := models.GetOrCreateUser(context.Background(), db, "viewer@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	if w, _ := press(t, r, a, "/profile/patreon/unlink"); w.Code != http.StatusInternalServerError {
		t.Fatalf("got %d to %q, want 500", w.Code, w.Header().Get("Location"))
	}
}

// The unlink is saved even when the tier cannot be read after it: the user
// is told it is done, and the failure is a warning (the claims middleware
// resyncs on the next page), not the error page.
func TestUnlinkTierSyncFailureStillReportsUnlinked(t *testing.T) {
	db := pgtest.Start(t)
	r := newRegisteredRouter(t, db, &fakeTiers{err: errors.New("claims down")}, &fakeSignIns{})
	ctx := context.Background()
	a, _, err := models.GetOrCreateUser(ctx, db, "viewer@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := models.LinkPatreon(ctx, db, a.UserID, "777"); err != nil {
		t.Fatal(err)
	}

	hook := logtest.NewGlobal()
	w, _ := press(t, r, fresh(t, db, a), "/profile/patreon/unlink")
	wantRedirect(t, w, "/profile?err=profile.patreon.unlinked")
	if ua := fresh(t, db, a); ua.PatreonUserID != nil || ua.PatreonLinkedAt != nil {
		t.Fatalf("a still linked: patreon=%v linked_at=%v", ua.PatreonUserID, ua.PatreonLinkedAt)
	}
	var found bool
	for _, e := range hook.AllEntries() {
		if e.Level == logrus.WarnLevel && e.Message == "patreon unlink: unlinked, tier not synced" && strings.Contains(fmt.Sprint(e.Data[logrus.ErrorKey]), "claims down") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no warning carrying the claims error: %+v", hook.AllEntries())
	}
}
