package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	uuid "github.com/satori/go.uuid"
	"github.com/supertokens/supertokens-golang/supertokens"
)

// Linking and unlinking move a Patreon id between accounts. The SuperTokens
// user that signs in with that Patreon account must resolve afresh on its
// next request, not land on the remembered account for userIDsExpire.
func TestForgetPatreonSignInDropsThatSignInOnly(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/apiversion":
			_, _ = w.Write([]byte(`{"versions":["3.1"]}`))
		case strings.HasSuffix(r.URL.Path, "/recipe/user"):
			q := r.URL.Query()
			if q.Get("thirdPartyId") == "patreon" && q.Get("thirdPartyUserId") == "777" {
				_, _ = w.Write([]byte(`{"status":"OK","user":{"id":"st-patreon-777","email":"p@example.com","timeJoined":1,"thirdParty":{"id":"patreon","userId":"777"},"tenantIds":["public"]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"UNKNOWN_USER_ID_ERROR"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer core.Close()
	supertokens.ResetForTest()
	t.Cleanup(supertokens.ResetForTest)
	s := &Auth{url: core.URL, hasSupetokens: true, domain: "http://localhost", cl: http.DefaultClient, patreonClientID: "id", patreonClientSecret: "secret", userIDs: newIDs()}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"st-patreon-777", "st-google"} {
		if _, err := s.userIDs.Get(key, func() (uuid.UUID, error) { return uuid.NewV4(), nil }); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.ForgetPatreonSignIn("777"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.userIDs.Status("st-patreon-777"); ok {
		t.Fatal("the Patreon sign-in is still remembered")
	}
	// A Patreon account nobody signed in with drops nothing.
	if err := s.ForgetPatreonSignIn("999"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.userIDs.Status("st-google"); !ok {
		t.Fatal("another sign-in was dropped")
	}
}

// Without SuperTokens there is no Patreon sign-in, and no recipe to ask: an
// error here would be a warning on every link.
func TestForgetPatreonSignInWithoutSuperTokens(t *testing.T) {
	supertokens.ResetForTest()
	if err := (&Auth{}).ForgetPatreonSignIn("777"); err != nil {
		t.Fatal(err)
	}
}
