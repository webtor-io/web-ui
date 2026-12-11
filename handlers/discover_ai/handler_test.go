package discover_ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"

	rec "github.com/webtor-io/web-ui/services/recommendations"
)

// chipsSvc counts GenerateChips: on a cache miss that is the paid LLM call.
type chipsSvc struct {
	rec.Service
	generated int
}

func (s *chipsSvc) GenerateChips(context.Context, rec.ChipsRequest) (*rec.ChipsResponse, error) {
	s.generated++
	return &rec.ChipsResponse{}, nil
}

func (s *chipsSvc) Remaining(context.Context, uuid.UUID, rec.Tier) (int, error) { return 1, nil }
func (s *chipsSvc) DailyQuota(rec.Tier) int                                     { return 1 }

// GET /chips can start a paid LLM call, so like its stream siblings it
// answers only a request carrying the page's CSRF token: a link or a redirect
// from another site has none.
func TestGetChipsNeedsCSRF(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &chipsSvc{}
	h := &Handler{svc: svc}
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test-secret"))))
	r.Use(func(c *gin.Context) {
		c.Set("csrfSecret", "s")
		c.Set("csrfToken", "tok")
	})
	r.GET("/discover/ai/chips", h.getChips)

	for _, q := range []string{"", "&_csrf=", "&_csrf=other"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/discover/ai/chips?day=Monday&hour=20&locale=en"+q, nil))
		if w.Code != http.StatusForbidden || svc.generated != 0 {
			t.Fatalf("query %q: status %d, %d generations; want 403 and none", q, w.Code, svc.generated)
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/discover/ai/chips?day=Monday&hour=20&locale=en&_csrf=tok", nil))
	if w.Code != http.StatusOK || svc.generated != 1 {
		t.Fatalf("with the token: status %d, %d generations; want 200 and one", w.Code, svc.generated)
	}
}
