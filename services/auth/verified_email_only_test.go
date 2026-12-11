package auth

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/supertokens/supertokens-golang/supertokens"
)

// Through the production config and handler, with a stand-in Google: an
// address Google has not verified signs nobody in, a verified one goes on to
// the core.
func TestGoogleSignInRefusesUnverifiedEmail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	verified := false
	var idp *httptest.Server
	idp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_, _ = fmt.Fprintf(w, `{"token_endpoint":%q,"userinfo_endpoint":%q}`, idp.URL+"/token", idp.URL+"/userinfo")
		case "/token":
			_, _ = w.Write([]byte(`{"access_token":"access"}`))
		case "/userinfo":
			_, _ = fmt.Fprintf(w, `{"sub":"g-1","email":%q,"email_verified":%t}`, testEmail, verified)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer idp.Close()
	// The core hands out Google's endpoints the way a tenant config can; the
	// static provider's override must survive that merge.
	signInUps := 0
	core := standInCore(t, fmt.Sprintf(`[{"thirdPartyId":"google","oidcDiscoveryEndpoint":%q}]`, idp.URL+"/.well-known/openid-configuration"),
		func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/recipe/signinup") {
				signInUps++
			}
			w.WriteHeader(http.StatusInternalServerError)
		})
	supertokens.ResetForTest()
	s := &Auth{url: core.URL, hasSupetokens: true, domain: "http://localhost", googleClientID: "id", googleClientSecret: "secret"}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	s.RegisterHandler(r)
	post := func() string {
		body := `{"thirdPartyId":"google","redirectURIInfo":{"redirectURIOnProviderDashboard":"http://localhost/auth/callback/google","redirectURIQueryParams":{"code":"one-time-code"}}}`
		req := httptest.NewRequest(http.MethodPost, "/auth/signinup", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Body.String()
	}

	hook := test.NewGlobal()
	defer hook.Reset()
	if got := post(); !strings.Contains(got, "NO_EMAIL_GIVEN_BY_PROVIDER") || signInUps != 0 {
		t.Fatalf("unverified: want NO_EMAIL_GIVEN_BY_PROVIDER and no sign-in, got %s, core sign-ins %d", got, signInUps)
	}
	warned := false
	for _, e := range hook.AllEntries() {
		if line := fmt.Sprint(e.Message, e.Data); strings.Contains(line, testEmail) {
			t.Fatalf("log entry carries the address: %s", line)
		}
		warned = warned || (e.Level == log.WarnLevel && e.Data["third_party_id"] == "google")
	}
	if !warned {
		t.Fatalf("no warning logged: %+v", hook.AllEntries())
	}

	verified = true
	post()
	if signInUps != 1 {
		t.Fatalf("verified: core sign-ins %d, want 1", signInUps)
	}
}
