package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/supertokens/supertokens-golang/supertokens"
)

// withCore starts SuperTokens against a fake core: /apiversion answers, every
// other request goes to h.
func withCore(t *testing.T, h http.HandlerFunc) *Auth {
	t.Helper()
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/apiversion" {
			_, _ = w.Write([]byte(`{"versions":["3.1"]}`))
			return
		}
		h(w, r)
	}))
	t.Cleanup(core.Close)
	supertokens.ResetForTest()
	t.Cleanup(supertokens.ResetForTest)
	s := &Auth{url: core.URL, hasSupetokens: true, domain: "http://localhost", cl: http.DefaultClient, patreonClientID: "id", patreonClientSecret: "secret", userIDs: newIDs()}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	return s
}

// The core always sends "status": passwordless.GetUserByEmail panics on a
// body without it.
const (
	byEmailOK = `{"status":"OK","users":[{"id":"tp1","email":"a@example.com","timeJoined":1764583200000,"thirdParty":{"id":"google","userId":"g"},"tenantIds":["public"]}]}`
	userOK    = `{"status":"OK","user":{"id":"pl1","email":"a@example.com","timeJoined":1764496800000,"tenantIds":["public"]}}`
)

func TestAccountFirstSeenTakesTheEarliest(t *testing.T) {
	s := withCore(t, func(w http.ResponseWriter, r *http.Request) {
		email := r.URL.Query().Get("email")
		switch {
		case strings.HasSuffix(r.URL.Path, "/recipe/users/by-email") && (email == "a@example.com" || email == "b@example.com"):
			_, _ = w.Write([]byte(byEmailOK))
		case strings.HasSuffix(r.URL.Path, "/recipe/user") && email == "a@example.com":
			_, _ = w.Write([]byte(userOK))
		case strings.HasSuffix(r.URL.Path, "/recipe/user") && email == "b@example.com":
			_, _ = w.Write([]byte(`{"status":"UNKNOWN_EMAIL_ERROR"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	created := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	// CreatedAt 2026-12-10, thirdparty 2025-12-01T10:00Z, passwordless 2025-11-30T10:00Z.
	got, err := s.AccountFirstSeen(&User{Email: "a@example.com", CreatedAt: created})
	if err != nil || !got.Equal(time.Date(2025, 11, 30, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("%v, %v", got, err)
	}
	// No passwordless user: the thirdparty one is the earliest.
	got, err = s.AccountFirstSeen(&User{Email: "b@example.com", CreatedAt: created})
	if err != nil || !got.Equal(time.Date(2025, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("%v, %v", got, err)
	}
}

func TestAccountFirstSeenWithoutSuperTokens(t *testing.T) {
	created := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	if got, err := (&Auth{}).AccountFirstSeen(&User{CreatedAt: created}); err != nil || !got.Equal(created) {
		t.Fatalf("%v, %v", got, err)
	}
	// No account row, no time: the webhook would answer a zero time with 400.
	if got, err := (&Auth{}).AccountFirstSeen(&User{}); err == nil {
		t.Fatalf("a zero time passed: %v", got)
	}
}

// An unreachable core is an error, never "no other accounts"; its *url.Error
// text carries the email in the query and must not reach the log. Each case
// fails one lookup and answers the other, so neither error hides behind the
// other's.
func TestAccountFirstSeenFailsWhenTheCoreFails(t *testing.T) {
	status500 := func(w http.ResponseWriter) { w.WriteHeader(http.StatusInternalServerError) }
	abort := func(http.ResponseWriter) { panic(http.ErrAbortHandler) }
	for _, c := range []struct {
		name        string
		failByEmail bool
		fail        func(http.ResponseWriter)
	}{
		{"thirdparty 500", true, status500},
		{"thirdparty transport", true, abort},
		{"passwordless transport", false, abort},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := withCore(t, func(w http.ResponseWriter, r *http.Request) {
				byEmail := strings.HasSuffix(r.URL.Path, "/recipe/users/by-email")
				switch {
				case byEmail == c.failByEmail:
					c.fail(w)
				case byEmail:
					_, _ = w.Write([]byte(byEmailOK))
				default:
					_, _ = w.Write([]byte(userOK))
				}
			})
			_, err := s.AccountFirstSeen(&User{Email: "a@example.com", CreatedAt: time.Now()})
			// "example.com" covers the query-escaped a%40example.com too.
			if err == nil || strings.Contains(err.Error(), "example.com") {
				t.Fatalf("%v", err)
			}
		})
	}
}
