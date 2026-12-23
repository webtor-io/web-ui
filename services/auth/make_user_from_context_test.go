package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
)

// TestMakeUserFromContextDoesNotPanicOnTypedNilUser guards the one
// undefended path in the auth stack: createUser (services/auth/auth.go)
// used to fall through to a bare `return` when a third-party sign-in
// yielded an empty email, which leaves a typed-nil *models.User -- not an
// untyped nil -- in the request context under UserContext{}.
// makeUserFromContext's `su, ok := uc.(*models.User)` type assertion
// succeeds for a typed nil (ok is true even though su is nil), so the
// original code went on to dereference su.UserID etc. and panicked.
//
// This test constructs that fallthrough directly, independent of whether
// createUser can currently produce it, so the assertion holds regardless of
// which providers happen to guard the path today.
func TestMakeUserFromContextDoesNotPanicOnTypedNilUser(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var typedNilUser *models.User // exactly what the bare `return` in createUser used to leave in context

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req = req.WithContext(context.WithValue(req.Context(), UserContext{}, typedNilUser))

	c := &gin.Context{Request: req}

	u := makeUserFromContext(c)

	if u == nil {
		t.Fatal("makeUserFromContext returned nil")
	}
	if u.HasAuth() {
		t.Errorf("HasAuth() = true for a context that only ever held a nil user")
	}
}

// The profile's "linked with the button" status and its Unlink button read
// PatreonLinkedAt from here; a Patreon sign-in's id comes without it.
func TestUserFromContextCarriesPatreonLinkedAt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	at := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	id := "777"
	for name, c := range map[string]struct {
		row  *models.User
		want *time.Time
	}{
		"linked":  {&models.User{UserID: uuid.NewV4(), PatreonUserID: &id, PatreonLinkedAt: &at}, &at},
		"sign-in": {&models.User{UserID: uuid.NewV4(), PatreonUserID: &id}, nil},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContext{}, c.row))
		got := GetUserFromContext(&gin.Context{Request: req}).PatreonLinkedAt
		if (got == nil) != (c.want == nil) || got != nil && !got.Equal(*c.want) {
			t.Errorf("%s: PatreonLinkedAt = %v, want %v", name, got, c.want)
		}
	}
}

func TestUserFromContextCarriesOnboardingDoneAt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	at := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		row  *models.User
		want *time.Time
	}{
		"marked":     {&models.User{UserID: uuid.NewV4(), OnboardingDoneAt: &at}, &at},
		"not marked": {&models.User{UserID: uuid.NewV4()}, nil},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContext{}, c.row))
		got := GetUserFromContext(&gin.Context{Request: req}).OnboardingDoneAt
		if (got == nil) != (c.want == nil) || got != nil && !got.Equal(*c.want) {
			t.Errorf("%s: OnboardingDoneAt = %v, want %v", name, got, c.want)
		}
	}
}
