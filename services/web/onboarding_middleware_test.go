package web

import (
	"bytes"
	"context"
	"html/template"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/onboarding"
)

// The whole point of the resolver indirection: the middleware is global, so a
// poster image or Stremio poll must not pay for a checklist nobody renders.
func TestOnboardingResolvesOnlyWhenAsked(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/lib/poster/abc/240.jpg", nil)

	calls := 0
	want := &models.OnboardingChecklist{Done: 1, Total: 3}
	SetOnboardingResolver(c, func() *models.OnboardingChecklist {
		calls++
		return want
	})
	if calls != 0 {
		t.Fatalf("registering the resolver must not query, got %d calls", calls)
	}

	if got := (&Context{ginCtx: c}).Onboarding(); got != want {
		t.Fatalf("expected the resolved checklist, got %+v", got)
	}
	if calls != 1 {
		t.Fatalf("expected exactly one resolve, got %d", calls)
	}

	// Memoised on the gin context, so the navbar counter and the home card
	// share one query even though handlers build several Contexts per request.
	if got := (&Context{ginCtx: c}).Onboarding(); got != want {
		t.Fatal("a second Context must see the memoised value")
	}
	if calls != 1 {
		t.Fatalf("expected the result to be memoised, got %d calls", calls)
	}
}

// Routes mounted before the middleware, and any Context built without gin, must
// read as "nothing to show" rather than panic.
func TestOnboardingWithoutResolver(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	if got := (&Context{ginCtx: c}).Onboarding(); got != nil {
		t.Errorf("expected nil without a resolver, got %+v", got)
	}
	if got := (&Context{}).Onboarding(); got != nil {
		t.Errorf("expected nil without a gin context, got %+v", got)
	}
}

// Templates address Onboarding exactly as they did when it was a field. Pinned
// against the real Context: nav.html renders `{{ if .Onboarding }}` and
// `{{ .Onboarding.Done }}`, and a method Go templates refused to call would
// silently render an empty navbar on every page.
func TestOnboardingReadsLikeAFieldInTemplates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/", nil)
	SetOnboardingResolver(c, func() *models.OnboardingChecklist {
		return &models.OnboardingChecklist{Done: 2, Total: 3}
	})

	tmpl := template.Must(template.New("t").Parse(`{{ if .Onboarding }}{{ .Onboarding.Done }}/{{ .Onboarding.Total }}{{ else }}none{{ end }}`))
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, &Context{ginCtx: c}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if buf.String() != "2/3" {
		t.Fatalf("want 2/3, got %q", buf.String())
	}

	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest("GET", "/", nil)
	SetOnboardingResolver(c2, func() *models.OnboardingChecklist { return nil })
	buf.Reset()
	if err := tmpl.Execute(&buf, &Context{ginCtx: c2}); err != nil {
		t.Fatalf("execute nil: %v", err)
	}
	if buf.String() != "none" {
		t.Fatalf("want none, got %q", buf.String())
	}
}

func TestPreviewChecklistTakesTheArm(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := onboarding.New(nil, true, nil, false)
	control := &nextstep.Assignment{Bucket: 3, Arm: nextstep.ArmControl}
	for _, tc := range []struct {
		name, url string
		assigned  *nextstep.Assignment
		want      string
	}{
		{"of the request", "/?onboarding=free", control, nextstep.ArmControl},
		{"from the query", "/?onboarding=free&arm=control", nil, nextstep.ArmControl},
		{"nothing assigned", "/?onboarding=free", nil, nextstep.ArmTreatment},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", tc.url, nil)
		if tc.assigned != nil {
			c.Request = c.Request.WithContext(nextstep.WithAssignment(c.Request.Context(), *tc.assigned))
		}
		if cl := loadOnboarding(svc, c); cl == nil || cl.Arm != tc.want {
			t.Errorf("%s: got %+v, want arm %q", tc.name, cl, tc.want)
		}
	}
}

// The real branch: the preview test above never reaches svc.Get.
func TestChecklistTakesTheArmOfTheRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := pgtest.Start(t)
	svc := onboarding.New(pgtest.CS(t, db), false, nil, false)
	mu, _, err := models.GetOrCreateUser(context.Background(), db, "arm@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		assigned *nextstep.Assignment
		want     string
	}{
		{"assigned", &nextstep.Assignment{Bucket: 3, Arm: nextstep.ArmControl}, nextstep.ArmControl},
		{"nothing assigned", nil, nextstep.ArmTreatment},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx := context.WithValue(context.Background(), auth.UserContext{}, mu)
		if tc.assigned != nil {
			ctx = nextstep.WithAssignment(ctx, *tc.assigned)
		}
		c.Request = httptest.NewRequest("GET", "/", nil).WithContext(ctx)
		SetUserSettings(c, &models.UserSettings{UserID: mu.UserID})
		if cl := loadOnboarding(svc, c); cl == nil || cl.Arm != tc.want {
			t.Errorf("%s: got %+v, want arm %q", tc.name, cl, tc.want)
		}
	}
}
