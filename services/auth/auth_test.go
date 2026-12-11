package auth

import (
	"net/http"
	"net/http/httptest"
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
