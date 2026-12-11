package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	uuid "github.com/satori/go.uuid"
	"github.com/supertokens/supertokens-golang/recipe/session/sessmodels"
	"github.com/supertokens/supertokens-golang/recipe/thirdparty/tpmodels"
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

// The link flow logs this error as a warning. A transport failure's
// *url.Error text is the core URL, whose query carries the Patreon user id.
func TestForgetPatreonSignInErrorLeavesOutThePatreonID(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/apiversion" {
			_, _ = w.Write([]byte(`{"versions":["3.1"]}`))
			return
		}
		// The connection drops before an answer.
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer core.Close()
	supertokens.ResetForTest()
	t.Cleanup(supertokens.ResetForTest)
	s := &Auth{url: core.URL, hasSupetokens: true, domain: "http://localhost", cl: http.DefaultClient, patreonClientID: "id", patreonClientSecret: "secret", userIDs: newIDs()}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}

	err := s.ForgetPatreonSignIn("777123")
	if err == nil {
		t.Fatal("no error from a core that dropped the connection")
	}
	if strings.Contains(err.Error(), "777123") {
		t.Fatalf("error carries the Patreon user id: %v", err)
	}
}

// A sign-in resolves its web-ui user afresh on the replica it lands on: a
// link or unlink another replica served may have moved its Patreon id. A
// refused sign-in drops nothing.
func TestSignInForgetsWhereItLedBefore(t *testing.T) {
	var res tpmodels.SignInUpPOSTResponse
	orig := func(*tpmodels.TypeProvider, tpmodels.TypeSignInUpInput, string, tpmodels.APIOptions, supertokens.UserContext) (tpmodels.SignInUpPOSTResponse, error) {
		return res, nil
	}
	s := &Auth{userIDs: newIDs()}
	apis := s.forgetOnSignIn(tpmodels.APIInterface{SignInUpPOST: &orig})
	if _, err := s.userIDs.Get("st-patreon-777", func() (uuid.UUID, error) { return uuid.NewV4(), nil }); err != nil {
		t.Fatal(err)
	}
	signIn := func() {
		t.Helper()
		if _, err := (*apis.SignInUpPOST)(&tpmodels.TypeProvider{ID: "patreon"}, tpmodels.TypeSignInUpInput{}, "public", tpmodels.APIOptions{}, nil); err != nil {
			t.Fatal(err)
		}
	}

	res = tpmodels.SignInUpPOSTResponse{GeneralError: &supertokens.GeneralErrorResponse{Message: "no"}}
	signIn()
	if _, ok := s.userIDs.Status("st-patreon-777"); !ok {
		t.Fatal("a refused sign-in dropped the entry")
	}
	res = tpmodels.SignInUpPOSTResponse{OK: &struct {
		CreatedNewUser          bool
		User                    tpmodels.User
		Session                 sessmodels.SessionContainer
		OAuthTokens             tpmodels.TypeOAuthTokens
		RawUserInfoFromProvider tpmodels.TypeRawUserInfoFromProvider
	}{User: tpmodels.User{ID: "st-patreon-777"}}}
	signIn()
	if _, ok := s.userIDs.Status("st-patreon-777"); ok {
		t.Fatal("the sign-in still resolves to the remembered account")
	}
}
