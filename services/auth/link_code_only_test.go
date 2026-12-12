package auth

import (
	"encoding/json"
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

// standInCore is a SuperTokens core that knows the default tenant, with the
// given third-party provider configs and no pending codes, and hands every
// other call to rest.
func standInCore(t *testing.T, providers string, rest http.HandlerFunc) *httptest.Server {
	t.Helper()
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/apiversion":
			_, _ = w.Write([]byte(`{"versions":["3.1"]}`))
		case strings.HasSuffix(r.URL.Path, "/recipe/multitenancy/tenant"):
			_, _ = fmt.Fprintf(w, `{"status":"OK","tenantId":"public","thirdParty":{"enabled":true,"providers":%s},"passwordless":{"enabled":true},"emailPassword":{"enabled":false},"coreConfig":{}}`, providers)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/recipe/signinup/codes"):
			// the SDK (0.26+) looks up where the code went before consuming it
			_, _ = w.Write([]byte(`{"status":"OK","devices":[]}`))
		default:
			rest(w, r)
		}
	}))
	t.Cleanup(core.Close)
	return core
}

// Through the production config and handler: a typed code never reaches the
// core, while the link -- what the login page and the tech-account login
// send -- still does.
func TestConsumeCodeEndpointTakesOnlyTheLink(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var consumed []map[string]any
	core := standInCore(t, `[]`, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/recipe/signinup/code/consume") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		consumed = append(consumed, body)
		_, _ = w.Write([]byte(`{"status":"RESTART_FLOW_ERROR"}`))
	})
	supertokens.ResetForTest()
	s := &Auth{url: core.URL, hasSupetokens: true, domain: "http://localhost"}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	s.RegisterHandler(r)
	post := func(body string) string {
		req := httptest.NewRequest(http.MethodPost, "/auth/signinup/code/consume", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("rid", "passwordless")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Body.String()
	}

	hook := test.NewGlobal()
	defer hook.Reset()
	got := post(`{"preAuthSessionId":"pre-9c1e","deviceId":"device-7f3a","userInputCode":"482915"}`)
	if !strings.Contains(got, "GENERAL_ERROR") || len(consumed) != 0 {
		t.Fatalf("typed code: want GENERAL_ERROR and no core call, got %s, core calls %d", got, len(consumed))
	}
	warned := false
	for _, e := range hook.AllEntries() {
		line := fmt.Sprint(e.Message, e.Data)
		for _, secret := range []string{"pre-9c1e", "device-7f3a", "482915"} {
			if strings.Contains(line, secret) {
				t.Fatalf("log entry carries %q: %s", secret, line)
			}
		}
		warned = warned || (e.Level == log.WarnLevel && strings.Contains(e.Message, "refused"))
	}
	if !warned {
		t.Fatalf("no warning logged: %+v", hook.AllEntries())
	}

	got = post(`{"preAuthSessionId":"pre-9c1e","linkCode":"link-5d2b"}`)
	if !strings.Contains(got, "RESTART_FLOW_ERROR") || len(consumed) != 1 || consumed[0]["linkCode"] != "link-5d2b" {
		t.Fatalf("link: want the core's answer, got %s, core saw %+v", got, consumed)
	}
}
