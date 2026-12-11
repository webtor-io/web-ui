package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/supertokens/supertokens-golang/recipe/thirdparty/tpmodels"
	"github.com/supertokens/supertokens-golang/supertokens"
)

// A sign-in that hands over provider tokens instead of an authorization code
// must be refused before the provider is asked who the token belongs to: a
// token minted for another site's OAuth client would otherwise sign its
// owner's account in here.
func TestSignInUpRefusesTokensWithoutCode(t *testing.T) {
	called := 0
	orig := func(p *tpmodels.TypeProvider, in tpmodels.TypeSignInUpInput, tenantID string, opt tpmodels.APIOptions, uc supertokens.UserContext) (tpmodels.SignInUpPOSTResponse, error) {
		called++
		return tpmodels.SignInUpPOSTResponse{GeneralError: &supertokens.GeneralErrorResponse{Message: "original"}}, nil
	}
	apis := codeFlowOnly(tpmodels.APIInterface{SignInUpPOST: &orig})
	provider := &tpmodels.TypeProvider{ID: "google"}

	tokens := tpmodels.TypeOAuthTokens{"id_token": "x"}
	res, err := (*apis.SignInUpPOST)(provider, tpmodels.TypeSignInUpInput{OAuthTokens: &tokens}, "public", tpmodels.APIOptions{}, nil)
	if err != nil {
		t.Fatalf("tokens: unexpected error %v", err)
	}
	if res.GeneralError == nil || res.GeneralError.Message == "original" {
		t.Fatalf("tokens: want a general error and no sign-in, got %+v", res)
	}
	if called != 0 {
		t.Fatalf("tokens: the original sign-in ran %d times", called)
	}

	code := tpmodels.TypeRedirectURIInfo{RedirectURIOnProviderDashboard: "https://example.com/auth/callback/google"}
	res, err = (*apis.SignInUpPOST)(provider, tpmodels.TypeSignInUpInput{RedirectURIInfo: &code}, "public", tpmodels.APIOptions{}, nil)
	if err != nil || res.GeneralError == nil || res.GeneralError.Message != "original" || called != 1 {
		t.Fatalf("code: want the original sign-in once, got res=%+v err=%v calls=%d", res, err, called)
	}
}

type countingTransport struct{ calls int }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls++
	return nil, errors.New("no network in tests")
}

// Through the production config and handler: a token posted to the sign-in
// endpoint never reaches the provider (the Patreon identity call goes
// through s.cl).
func TestSignInUpEndpointRefusesTokensWithoutCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// A stand-in core that knows the default tenant and answers nothing
	// else: a sign-in that got past the guard would ask it to create a user.
	coreCalls := 0
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/apiversion":
			_, _ = w.Write([]byte(`{"versions":["3.1"]}`))
		case strings.HasSuffix(r.URL.Path, "/recipe/multitenancy/tenant"):
			_, _ = w.Write([]byte(`{"status":"OK","tenantId":"public","thirdParty":{"enabled":true,"providers":[]},"passwordless":{"enabled":true},"emailPassword":{"enabled":false},"coreConfig":{}}`))
		default:
			coreCalls++
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer core.Close()
	tr := &countingTransport{}
	supertokens.ResetForTest()
	s := &Auth{url: core.URL, hasSupetokens: true, domain: "http://localhost", cl: &http.Client{Transport: tr}, patreonClientID: "id", patreonClientSecret: "secret"}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	s.RegisterHandler(r)
	for _, path := range []string{"/auth/signinup", "/auth/public/signinup"} {
		body := `{"thirdPartyId":"patreon","oAuthTokens":{"access_token":"foreign-token"}}`
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if !strings.Contains(w.Body.String(), "GENERAL_ERROR") {
			t.Fatalf("%s: want GENERAL_ERROR, got %d %s", path, w.Code, w.Body.String())
		}
	}
	if tr.calls != 0 || coreCalls != 0 {
		t.Fatalf("a posted token went on: provider calls %d, core calls %d", tr.calls, coreCalls)
	}
}
