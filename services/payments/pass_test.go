package payments

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/urfave/cli"
)

// testCode has the shape of a real link code (26 × [A-Z2-7]).
const testCode = "ABCDEFGHIJKLMNOPQRSTUVWX23"

type seenRequest struct{ method, path, body string }

// fakeWebhook answers every request with status and body and records the
// last request it got.
func fakeWebhook(t *testing.T, status int, body string) (*PassClient, *seenRequest) {
	t.Helper()
	seen := &seenRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen.method, seen.path, seen.body = r.Method, r.URL.Path, string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return NewPassWith(srv.URL), seen
}

// Gifts need the webhook host and nothing else: a deployment that sells no
// plans (USE_PAYMENTS off) can still give and redeem passes.
func TestNewPassNeedsOnlyTheHost(t *testing.T) {
	// The runner's env for every flag of RegisterFlags cleared: the URL and
	// the nil payments client below are the flags' defaults. Unset, not
	// empty: an empty WEBHOOK_SERVICE_PORT does not parse as an int.
	for _, e := range []string{"WEBHOOK_SERVICE_HOST", "WEBHOOK_SERVICE_PORT", "WEBHOOK_SECURE", "USE_PAYMENTS"} {
		t.Setenv(e, "") // restores the runner's value after the test
		os.Unsetenv(e)
	}
	run := func(args ...string) (pass *PassClient, pay *Client) {
		t.Helper()
		app := cli.NewApp()
		app.Flags = RegisterFlags(nil)
		app.Action = func(c *cli.Context) error {
			pass, pay = NewPass(c), New(c)
			return nil
		}
		if err := app.Run(append([]string{"x"}, args...)); err != nil {
			t.Fatal(err)
		}
		return pass, pay
	}
	if pass, _ := run(); pass != nil {
		t.Error("without the webhook host there must be no pass client")
	}
	pass, pay := run("--webhook-service-host", "h")
	if pass == nil {
		t.Fatal("the host alone must give a pass client")
	}
	if pass.c.url != "http://h:80" {
		t.Errorf("url %q", pass.c.url)
	}
	if pay != nil {
		t.Error("the payments client still needs --use-payments")
	}
}

// A refusal by the rules is HTTP 200 {"ok":false}: a result the page words,
// never an error that would read as "temporarily unavailable".
func TestPassRefusalIsAResult(t *testing.T) {
	ctx := context.Background()

	p, seen := fakeWebhook(t, http.StatusOK, `{"ok":false,"reason":"not_found"}`)
	peek, err := p.Peek(ctx, PassPeekRequest{Code: testCode})
	if err != nil || peek.OK || peek.Reason != "not_found" {
		t.Errorf("peek: %+v, %v", peek, err)
	}
	if seen.method != http.MethodPost || seen.path != "/pass/peek" || seen.body != `{"code":"`+testCode+`","user_id":""}` {
		t.Errorf("peek request %+v", *seen)
	}

	p, _ = fakeWebhook(t, http.StatusOK, `{"ok":false,"reason":"used"}`)
	red, err := p.Redeem(ctx, PassRedeem{Code: testCode, UserID: "u1", Email: "a@example.com", AccountFirstSeenAt: time.Now()})
	if err != nil || red.OK || red.Reason != "used" {
		t.Errorf("redeem: %+v, %v", red, err)
	}

	p, _ = fakeWebhook(t, http.StatusOK, `{"ok":false,"reason":"limit"}`)
	link, err := p.CreateLink(ctx, "2f1c6a2e-0000-4000-8000-000000000001", PassUser{UserID: "u1", Email: "a@example.com"})
	if err != nil || link.OK || link.Reason != "limit" || link.Link != nil {
		t.Errorf("link: %+v, %v", link, err)
	}
}

// An old or missing webhook answers 404, a webhook with passes off 503:
// both are errors even when the body looks like a refusal, and the error
// text never carries the link code.
func TestPassNon200IsAnError(t *testing.T) {
	ctx := context.Background()
	user := PassUser{UserID: "u1", Email: "a@example.com"}
	for _, status := range []int{http.StatusNotFound, http.StatusServiceUnavailable} {
		p, _ := fakeWebhook(t, status, `{"ok":false,"reason":"not_found"}`)
		for name, call := range map[string]func() error{
			"giver": func() error { _, err := p.Giver(ctx, user); return err },
			"link": func() error {
				_, err := p.CreateLink(ctx, "2f1c6a2e-0000-4000-8000-000000000001", user)
				return err
			},
			"peek": func() error { _, err := p.Peek(ctx, PassPeekRequest{Code: testCode, UserID: "u1"}); return err },
			"redeem": func() error {
				_, err := p.Redeem(ctx, PassRedeem{Code: testCode, UserID: "u1", Email: "a@example.com", AccountFirstSeenAt: time.Now()})
				return err
			},
		} {
			err := call()
			if err == nil {
				t.Errorf("%s on %d: want an error", name, status)
				continue
			}
			if strings.Contains(err.Error(), testCode) {
				t.Errorf("%s on %d: the error carries the code: %v", name, status, err)
			}
		}
	}
}

func TestPassCreateLinkPutsTheID(t *testing.T) {
	p, seen := fakeWebhook(t, http.StatusOK, `{"ok":true,"link":{"link_id":"2f1c6a2e-0000-4000-8000-000000000001","code":"`+testCode+`","state":"active","tier_id":2,"tier_name":"silver","days":14,"created_at":"2026-12-01T10:00:00Z","expires_at":"2026-12-31T10:00:00Z","redeemed_at":null}}`)
	res, err := p.CreateLink(context.Background(), "2f1c6a2e-0000-4000-8000-000000000001", PassUser{UserID: "u1", Email: "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if seen.method != http.MethodPut || seen.path != "/pass/link/2f1c6a2e-0000-4000-8000-000000000001" {
		t.Errorf("request %s %s", seen.method, seen.path)
	}
	if seen.body != `{"user_id":"u1","email":"a@example.com","patreon_user_id":""}` {
		t.Errorf("body %s", seen.body)
	}
	if !res.OK || res.Link == nil || res.Link.Code != testCode || res.Link.State != "active" || res.Link.Days != 14 {
		t.Errorf("%+v", res)
	}
}

func TestPassRedeemSendsFirstSeen(t *testing.T) {
	p, seen := fakeWebhook(t, http.StatusOK, `{"ok":true,"pass_expires_at":"2026-12-29T10:00:00Z","tier_id":2,"tier_name":"silver","days":14}`)
	res, err := p.Redeem(context.Background(), PassRedeem{
		Code:               testCode,
		UserID:             "u1",
		Email:              "a@example.com",
		AccountFirstSeenAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen.method != http.MethodPost || seen.path != "/pass/redeem" {
		t.Errorf("request %s %s", seen.method, seen.path)
	}
	for _, want := range []string{`"account_first_seen_at":"2026-12-01T10:00:00Z"`, `"code":"` + testCode + `"`} {
		if !strings.Contains(seen.body, want) {
			t.Errorf("body %s lacks %s", seen.body, want)
		}
	}
	if !res.OK || !res.PassExpiresAt.Equal(time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)) || res.TierName != "silver" || res.Days != 14 {
		t.Errorf("%+v", res)
	}
}

// A signed-in visitor's peek carries what redeem would check, and its answer
// the refusal redeem would give; an anonymous one is the code alone (above).
func TestPassPeekSendsTheVisitor(t *testing.T) {
	p, seen := fakeWebhook(t, http.StatusOK, `{"ok":true,"state":"active","refusal":"not_new","tier_id":2,"tier_name":"silver","days":14,"expires_at":"2026-12-31T10:00:00Z","mine":false,"pass_expires_at":null}`)
	res, err := p.Peek(context.Background(), PassPeekRequest{
		Code:               testCode,
		UserID:             "u1",
		Email:              "A@example.com ",
		PatreonUserID:      "p1",
		AccountFirstSeenAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"code":"` + testCode + `","user_id":"u1","email":"A@example.com ","patreon_user_id":"p1","account_first_seen_at":"2026-12-01T10:00:00Z"}`; seen.body != want {
		t.Errorf("body %s, want %s", seen.body, want)
	}
	if !res.OK || res.State != "active" || res.Refusal != "not_new" {
		t.Errorf("%+v", res)
	}
}

func TestPassGiverDecodes(t *testing.T) {
	ctx := context.Background()
	p, seen := fakeWebhook(t, http.StatusOK, `{"state":"active","tier_id":2,"limit":4,"used":1,"links":[{"link_id":"l1","state":"expired","tier_id":2,"tier_name":"silver","days":14,"created_at":"2026-11-01T10:00:00Z","expires_at":"2026-12-01T10:00:00Z","redeemed_at":null}]}`)
	g, err := p.Giver(ctx, PassUser{UserID: "u1", Email: "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if seen.method != http.MethodPost || seen.path != "/pass/giver" {
		t.Errorf("request %s %s", seen.method, seen.path)
	}
	if g.State != "active" || g.TierID != 2 || g.Limit != 4 || g.Used != 1 || len(g.Links) != 1 {
		t.Fatalf("%+v", g)
	}
	l := g.Links[0]
	if l.RedeemedAt != nil || l.Code != "" || l.LinkID != "l1" || !l.ExpiresAt.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("%+v", l)
	}

	p, _ = fakeWebhook(t, http.StatusOK, `{"state":"none","tier_id":0,"limit":0,"used":0,"links":[]}`)
	g, err = p.Giver(ctx, PassUser{UserID: "u1", Email: "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if g.Links == nil || len(g.Links) != 0 {
		t.Errorf("links: [] must be an empty slice, got %#v", g.Links)
	}
}

// /pass/ending: the window goes as {from, to} in UTC, the passes come back
// as listed; a non-200 is an error, an empty list is not.
func TestPassEnding(t *testing.T) {
	ctx := context.Background()
	from := time.Date(2027, 1, 5, 12, 0, 0, 0, time.FixedZone("UTC+3", 3*3600))
	to := from.Add(72 * time.Hour)

	p, seen := fakeWebhook(t, http.StatusOK, `{"passes":[{"recipient_user_id":"u","pass_expires_at":"2027-01-08T01:00:00Z","tier_name":"silver"}]}`)
	got, err := p.Ending(ctx, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if seen.method != http.MethodPost || seen.path != "/pass/ending" || seen.body != `{"from":"2027-01-05T09:00:00Z","to":"2027-01-08T09:00:00Z"}` {
		t.Errorf("request %+v", *seen)
	}
	want := PassEnding{RecipientUserID: "u", PassExpiresAt: time.Date(2027, 1, 8, 1, 0, 0, 0, time.UTC), TierName: "silver"}
	if len(got) != 1 || got[0].RecipientUserID != want.RecipientUserID || !got[0].PassExpiresAt.Equal(want.PassExpiresAt) || got[0].TierName != want.TierName {
		t.Errorf("got %+v, want [%+v]", got, want)
	}

	p, _ = fakeWebhook(t, http.StatusServiceUnavailable, ``)
	if _, err := p.Ending(ctx, from, to); err == nil {
		t.Error("503 must be an error")
	}

	p, _ = fakeWebhook(t, http.StatusOK, `{"passes":[]}`)
	if got, err := p.Ending(ctx, from, to); err != nil || len(got) != 0 {
		t.Errorf("empty list: %+v, %v", got, err)
	}
}
