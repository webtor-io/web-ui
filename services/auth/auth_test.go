package auth

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/supertokens/supertokens-golang/supertokens"
)

// The SuperTokens dashboard is not served: neither its page nor the user
// management API behind it.
func TestDashboardIsNotServed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	core := standInCore(t, `[]`, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"OK"}`))
	})
	supertokens.ResetForTest()
	s := &Auth{url: core.URL, hasSupetokens: true, domain: "http://localhost"}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	s.RegisterHandler(r)
	for _, path := range []string{"/auth/dashboard", "/auth/dashboard/api/users?limit=10"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("GET %s: want 404, got %d %.200s", path, w.Code, w.Body.String())
		}
	}
}

// A configured core API key goes out as the api-key header on core calls; an
// empty one sends no header at all, so a core without API_KEYS keeps working.
func TestCoreCallsCarryTheAPIKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// ResetForTest leaves the SDK's key from an earlier Init in place.
	t.Cleanup(func() { supertokens.QuerierAPIKey = nil })
	for _, key := range []string{"core-key-3b7e", ""} {
		var got []string
		calls := 0
		core := standInCore(t, `[]`, func(w http.ResponseWriter, r *http.Request) {
			calls++
			got = r.Header.Values("api-key")
			_, _ = w.Write([]byte(`{"status":"RESTART_FLOW_ERROR"}`))
		})
		supertokens.ResetForTest()
		supertokens.QuerierAPIKey = nil
		s := &Auth{url: core.URL, apiKey: key, hasSupetokens: true, domain: "http://localhost"}
		if err := s.Init(); err != nil {
			t.Fatal(err)
		}
		r := gin.New()
		s.RegisterHandler(r)
		req := httptest.NewRequest(http.MethodPost, "/auth/signinup/code/consume", strings.NewReader(`{"preAuthSessionId":"pre-9c1e","linkCode":"link-5d2b"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("rid", "passwordless")
		r.ServeHTTP(httptest.NewRecorder(), req)
		if calls != 1 {
			t.Fatalf("key %q: want one consume call on the core, got %d", key, calls)
		}
		want := []string{key}
		if key == "" {
			want = nil
		}
		if !slices.Equal(got, want) {
			t.Errorf("key %q: core saw api-key %q, want %q", key, got, want)
		}
	}
}
