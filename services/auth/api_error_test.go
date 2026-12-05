package auth

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/supertokens/supertokens-golang/recipe/session"
	"github.com/supertokens/supertokens-golang/recipe/thirdparty"
	"github.com/supertokens/supertokens-golang/recipe/thirdparty/tpmodels"
	"github.com/supertokens/supertokens-golang/supertokens"
)

const testEmail = "someone@example.com"

// initForTest is an Auth with the production SuperTokens config made the
// process's: supertokens.Init does nothing once an instance exists.
func initForTest(t *testing.T, cl *http.Client) *Auth {
	t.Helper()
	supertokens.ResetForTest()
	s := &Auth{url: "http://localhost:9999", hasSupetokens: true, domain: "http://localhost", cl: cl}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	return s
}

// A sign-in that fails inside the SDK (here its body does not parse) is
// logged once, without what the request carried, and answered exactly as
// the SDK's own default answers it.
func TestOnAPIError_SignInUp(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// The SDK's default handler, taken from an instance initialised without
	// one; then the production config (Auth.Init).
	supertokens.ResetForTest()
	apiBasePath := "/auth"
	if err := supertokens.Init(supertokens.TypeInput{
		Supertokens: &supertokens.ConnectionInfo{ConnectionURI: "http://localhost:9999"},
		AppInfo:     supertokens.AppInfo{AppName: "t", APIDomain: "http://localhost", WebsiteDomain: "http://localhost", APIBasePath: &apiBasePath},
		RecipeList:  []supertokens.Recipe{session.Init(nil)},
	}); err != nil {
		t.Fatal(err)
	}
	inst, _ := supertokens.GetInstanceOrThrowError()
	sdkDefault := inst.OnSuperTokensAPIError
	s := initForTest(t, nil)
	inst, _ = supertokens.GetInstanceOrThrowError()
	r := gin.New()
	s.RegisterHandler(r)
	do := func() *httptest.ResponseRecorder {
		body := `{"thirdPartyId":"google","email":"` + testEmail + `","redirectURIInfo":{"redirectURIQueryParams":{"code":"one-time-code"`
		req := httptest.NewRequest(http.MethodPost, "/auth/signinup", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", "sAccessToken=secret-access-token")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	hook := test.NewGlobal()
	defer hook.Reset()
	got := do()
	entries := hook.AllEntries()
	if len(entries) != 1 {
		t.Fatalf("log entries = %d, want 1: %+v", len(entries), entries)
	}
	e := entries[0]
	if e.Level != log.ErrorLevel || e.Message != "supertokens api error" ||
		e.Data["method"] != "POST" || e.Data["path"] != "/auth/signinup" || e.Data["error"] == "" {
		t.Fatalf("entry = %s %q %+v", e.Level, e.Message, e.Data)
	}
	if line := fmt.Sprint(e.Message, e.Data); strings.Contains(line, testEmail) ||
		strings.Contains(line, "one-time-code") || strings.Contains(line, "secret-access-token") {
		t.Fatalf("entry carries request data: %s", line)
	}

	hook.Reset()
	inst.OnSuperTokensAPIError = sdkDefault
	want := do()
	if len(hook.AllEntries()) != 0 {
		t.Fatalf("the SDK default logged: %+v", hook.AllEntries())
	}
	if got.Code != http.StatusInternalServerError || got.Code != want.Code ||
		got.Body.String() != want.Body.String() || !reflect.DeepEqual(got.Header(), want.Header()) {
		t.Fatalf("response = %d %v %q, SDK default = %d %v %q",
			got.Code, got.Header(), got.Body, want.Code, want.Header(), want.Body)
	}
}

// The error's text can quote an email (an SMTP refusal, a core call's URL)
// or a token: the log hides them, the response keeps the default's text.
func TestOnAPIError_RedactsErrorText(t *testing.T) {
	hook := test.NewGlobal()
	defer hook.Reset()
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.c2lnbmF0dXJl"
	err := errors.New(`550 <` + testEmail + `> rejected; Get "http://core/recipe/user?email=other%40example.org": timeout; ` + jwt)
	w := httptest.NewRecorder()
	onAPIError(err, httptest.NewRequest(http.MethodPost, "/auth/signinup/code", nil), w)

	if len(hook.AllEntries()) != 1 {
		t.Fatalf("log entries = %d, want 1", len(hook.AllEntries()))
	}
	logged, _ := hook.LastEntry().Data["error"].(string)
	for _, secret := range []string{testEmail, "other%40example.org", jwt} {
		if strings.Contains(logged, secret) {
			t.Errorf("logged error carries %q: %s", secret, logged)
		}
	}
	if !strings.Contains(logged, "rejected") || !strings.Contains(logged, "timeout") {
		t.Errorf("logged error lost its text: %s", logged)
	}
	want := httptest.NewRecorder()
	http.Error(want, err.Error(), http.StatusInternalServerError)
	if w.Code != want.Code || w.Body.String() != want.Body.String() || !reflect.DeepEqual(w.Header(), want.Header()) {
		t.Fatalf("response = %d %q, want %d %q", w.Code, w.Body, want.Code, want.Body)
	}
}

// The SDK's middleware sees every path, and answers one it cannot parse
// through onAPIError too: a credential in the path stays out of the log.
func TestOnAPIError_RedactsPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	initForTest(t, nil).RegisterHandler(r)
	hook := test.NewGlobal()
	defer hook.Reset()
	const token = "0f8fad5b-d9cb-469f-a165-70867728950e"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/token/"+token+"/%25zz", nil))
	if w.Code != http.StatusInternalServerError || len(hook.AllEntries()) != 1 {
		t.Fatalf("status = %d, log entries = %+v", w.Code, hook.AllEntries())
	}
	if e := hook.LastEntry(); strings.Contains(fmt.Sprint(e.Data), token) {
		t.Fatalf("entry carries the token: %+v", e.Data)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A failed Patreon identity call is logged where it happens, with the status
// and body its error lacks, and not a second time by onAPIError.
func TestOnAPIError_PatreonFailureOnce(t *testing.T) {
	initForTest(t, &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"errors":[]}`))}, nil
	})})
	tp, err := thirdparty.GetRecipeInstanceOrThrowError()
	if err != nil {
		t.Fatal(err)
	}
	var patreon *tpmodels.TypeProvider
	for _, p := range tp.Providers {
		if p.Config.ThirdPartyId == "patreon" {
			patreon = p.Override(&tpmodels.TypeProvider{})
		}
	}
	if patreon == nil {
		t.Fatal("no patreon provider")
	}

	hook := test.NewGlobal()
	defer hook.Reset()
	_, err = patreon.GetUserInfo(map[string]interface{}{"access_token": "x"}, nil)
	w := httptest.NewRecorder()
	onAPIError(err, httptest.NewRequest(http.MethodPost, "/auth/signinup", nil), w)
	if n := len(hook.AllEntries()); n != 1 || hook.LastEntry().Message != "patreon identity: non-2xx response" {
		t.Fatalf("log entries = %+v, want only the Patreon one", hook.AllEntries())
	}
	if w.Code != http.StatusInternalServerError || w.Body.String() != "patreon identity: status 401\n" {
		t.Fatalf("response = %d %q", w.Code, w.Body)
	}
}
