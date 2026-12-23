package web

import (
	"bytes"
	"context"
	"html/template"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/metrics/metricstest"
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
		name, url string
		assigned  *nextstep.Assignment
		want      string
	}{
		{"assigned", "/", &nextstep.Assignment{Bucket: 3, Arm: nextstep.ArmControl}, nextstep.ArmControl},
		// The query's arm is for the preview only.
		{"nothing assigned", "/?arm=control", nil, nextstep.ArmTreatment},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx := context.WithValue(context.Background(), auth.UserContext{}, mu)
		if tc.assigned != nil {
			ctx = nextstep.WithAssignment(ctx, *tc.assigned)
		}
		c.Request = httptest.NewRequest("GET", tc.url, nil).WithContext(ctx)
		SetUserSettings(c, &models.UserSettings{UserID: mu.UserID})
		if cl := loadOnboarding(svc, c); cl == nil || cl.Arm != tc.want {
			t.Errorf("%s: got %+v, want arm %q", tc.name, cl, tc.want)
		}
	}
}

// queryCounter counts what the checklist costs the database. It hooks the pool
// the service reads through; what a test reads through its own pool is not
// counted.
type queryCounter struct{ progress, doneWrites int }

func (q *queryCounter) BeforeQuery(ctx context.Context, e *pg.QueryEvent) (context.Context, error) {
	b, err := e.FormattedQuery()
	s := string(b)
	if strings.Contains(s, "has_library") {
		q.progress++
	}
	if strings.HasPrefix(s, "UPDATE") && strings.Contains(s, "onboarding_done_at") {
		q.doneWrites++
	}
	return ctx, err
}

func (q *queryCounter) AfterQuery(context.Context, *pg.QueryEvent) error { return nil }

func (q *queryCounter) want(t *testing.T, when string, progress, doneWrites int) {
	t.Helper()
	if q.progress != progress || q.doneWrites != doneWrites {
		t.Errorf("%s: %d progress queries and %d done writes so far, want %d and %d",
			when, q.progress, q.doneWrites, progress, doneWrites)
	}
}

func countedOnboarding(t *testing.T, db *pg.DB) (*onboarding.Service, *queryCounter) {
	t.Helper()
	p, q := pgtest.CS(t, db), &queryCounter{}
	p.Get().AddQueryHook(q)
	return onboarding.New(p, false, nil, false), q
}

// resolve is one request: the user row and the settings row are read again, as
// the auth and settings middlewares do. settings=false is a failed read of the
// settings, which leaves nothing on the request.
func resolve(t *testing.T, svc *onboarding.Service, db *pg.DB, id uuid.UUID, arm string, settings bool) *models.OnboardingChecklist {
	t.Helper()
	ctx := context.Background()
	mu, err := models.GetUserByID(ctx, db, id)
	if err != nil {
		t.Fatal(err)
	}
	if mu == nil {
		mu = &models.User{UserID: id}
	}
	us, err := models.GetUserSettings(ctx, db, id)
	if err != nil {
		t.Fatal(err)
	}
	if us == nil {
		us = &models.UserSettings{UserID: id}
	}
	if !settings {
		us = nil
	}
	return resolveRows(svc, mu, us, arm)
}

func resolveRows(svc *onboarding.Service, mu *models.User, us *models.UserSettings, arm string) *models.OnboardingChecklist {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx := context.WithValue(context.Background(), auth.UserContext{}, mu)
	ctx = nextstep.WithAssignment(ctx, nextstep.Assignment{Arm: arm})
	c.Request = httptest.NewRequest("GET", "/", nil).WithContext(ctx)
	if us != nil {
		SetUserSettings(c, us)
	}
	return loadOnboarding(svc, c)
}

func newAccount(t *testing.T, db *pg.DB, email string) uuid.UUID {
	t.Helper()
	mu, _, err := models.GetOrCreateUser(context.Background(), db, email, nil)
	if err != nil {
		t.Fatal(err)
	}
	return mu.UserID
}

// doneAccount is a free account with every step it can do done.
func doneAccount(t *testing.T, db *pg.DB, email string) uuid.UUID {
	t.Helper()
	id := newAccount(t, db, email)
	if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, 'r1', 'x')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := models.AddToMovieWatchlist(context.Background(), db, id, "tt0000001", "test"); err != nil {
		t.Fatal(err)
	}
	return id
}

func markedDone(t *testing.T, db *pg.DB, id uuid.UUID) bool {
	t.Helper()
	mu, err := models.GetUserByID(context.Background(), db, id)
	if err != nil {
		t.Fatal(err)
	}
	return mu.OnboardingDoneAt != nil
}

func TestOldAccountSeesTheChecklistOnlyInTreatment(t *testing.T) {
	db := pgtest.Start(t)
	svc, q := countedOnboarding(t, db)
	id := newAccount(t, db, "old@example.com")
	if _, err := db.Exec(`UPDATE "user" SET created_at = now() - interval '30 days' WHERE user_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if cl := resolve(t, svc, db, id, nextstep.ArmControl, true); cl != nil {
		t.Errorf("control: got %+v past the window", cl)
	}
	q.want(t, "control", 0, 0)
	if cl := resolve(t, svc, db, id, nextstep.ArmTreatment, true); cl == nil {
		t.Error("treatment: no checklist")
	}
	q.want(t, "treatment", 1, 0)
}

func TestMarksSkipTheProgressQuery(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Start(t)
	svc, q := countedOnboarding(t, db)
	id := newAccount(t, db, "marks@example.com")
	hide := func(hidden bool) {
		t.Helper()
		if err := models.SetUserSettingsOnboardingHidden(ctx, db, id, hidden); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when, arm string, settings, shown bool, progress int) {
		t.Helper()
		if cl := resolve(t, svc, db, id, arm, settings); (cl != nil) != shown {
			t.Errorf("%s: got %+v, want a checklist: %v", when, cl, shown)
		}
		q.want(t, when, progress, 0)
	}

	hide(true)
	check("hidden, treatment", nextstep.ArmTreatment, true, false, 0)
	check("hidden, control", nextstep.ArmControl, true, true, 1)
	hide(false)
	check("shown again, treatment", nextstep.ArmTreatment, true, true, 2)
	check("settings not read, treatment", nextstep.ArmTreatment, false, false, 2)
	check("settings not read, control", nextstep.ArmControl, false, true, 3)
	if err := models.MarkOnboardingDone(ctx, db, id, ""); err != nil {
		t.Fatal(err)
	}
	check("done, treatment", nextstep.ArmTreatment, true, false, 3)
	check("done, control", nextstep.ArmControl, true, true, 4)
}

func TestDoneIsWrittenOnceAcrossRenders(t *testing.T) {
	db := pgtest.Start(t)
	svc, q := countedOnboarding(t, db)
	id := doneAccount(t, db, "done@example.com")
	render := func(when string, id uuid.UUID, arm string, progress int) {
		t.Helper()
		if cl := resolve(t, svc, db, id, arm, true); cl != nil {
			t.Errorf("%s: got %+v", when, cl)
		}
		q.want(t, when, progress, 1)
	}

	render("first render", id, nextstep.ArmTreatment, 1)
	if !markedDone(t, db, id) {
		t.Error("not marked")
	}
	render("second render", id, nextstep.ArmTreatment, 1)
	// A step undone later does not bring the checklist back.
	if _, err := db.Exec(`DELETE FROM library WHERE user_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	render("after a removal", id, nextstep.ArmTreatment, 1)

	twin := doneAccount(t, db, "twin@example.com")
	render("control, first render", twin, nextstep.ArmControl, 2)
	render("control, second render", twin, nextstep.ArmControl, 3)
	if markedDone(t, db, twin) {
		t.Error("control wrote the mark")
	}
}

// A progress row that is missing or cannot be read says nothing about what is
// left to do.
func TestNoProgressIsNotDone(t *testing.T) {
	db := pgtest.Start(t)
	svc, q := countedOnboarding(t, db)
	if cl := resolve(t, svc, db, uuid.NewV4(), nextstep.ArmTreatment, true); cl != nil {
		t.Errorf("no account: got %+v", cl)
	}
	q.want(t, "no account", 1, 0)

	id := doneAccount(t, db, "failed@example.com")
	if _, err := db.Exec(`ALTER TABLE library RENAME TO library_away`); err != nil {
		t.Fatal(err)
	}
	if cl := resolve(t, svc, db, id, nextstep.ArmTreatment, true); cl != nil {
		t.Errorf("failed read: got %+v", cl)
	}
	q.want(t, "failed read", 2, 0)
	if markedDone(t, db, id) {
		t.Error("a failed read marked the account done")
	}
}

// Each answer is counted under the reason it was given for.
func TestChecklistOutcomes(t *testing.T) {
	// No database: a request that gets as far as the query answers nil.
	svc := onboarding.New(&cs.PG{}, false, nil, false)
	id, at := uuid.NewV4(), time.Now()
	fresh := &models.User{UserID: id, CreatedAt: at}
	old := &models.User{UserID: id, CreatedAt: at.Add(-onboarding.ActivationWindow)}
	oldDone := &models.User{UserID: id, CreatedAt: old.CreatedAt, OnboardingDoneAt: &at}
	shown, hidden := &models.UserSettings{UserID: id}, &models.UserSettings{UserID: id, OnboardingHiddenAt: &at}
	for _, tc := range []struct {
		arm  string
		user *models.User
		us   *models.UserSettings
		want string
	}{
		{nextstep.ArmControl, fresh, hidden, "query"},
		{nextstep.ArmControl, oldDone, hidden, "window"},
		{nextstep.ArmControl, &models.User{UserID: id}, shown, "query"}, // an unknown age is not an old one
		{nextstep.ArmTreatment, old, shown, "query"},
		{nextstep.ArmTreatment, old, hidden, "hidden"},
		{nextstep.ArmTreatment, old, nil, "nosettings"},
		{nextstep.ArmTreatment, oldDone, nil, "done"},
	} {
		count := func() float64 {
			return metricstest.Counter(t, "webui_onboarding_checklist_total", map[string]string{"arm": tc.arm, "outcome": tc.want})
		}
		before := count()
		resolveRows(svc, tc.user, tc.us, tc.arm)
		if got := count() - before; got != 1 {
			t.Errorf("%s, %s: counted %v times, want 1", tc.arm, tc.want, got)
		}
	}
}

func TestStepPending(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cl := &models.OnboardingChecklist{Steps: []models.OnboardingStep{{Key: onboarding.StepLibrary, Done: true}, {Key: onboarding.StepVault, Locked: true}}}
	for _, tc := range []struct {
		name string
		arm  string
		cl   *models.OnboardingChecklist
		key  onboarding.StepKey
		want bool
	}{
		{"open", nextstep.ArmTreatment, cl, onboarding.StepVault, true}, // locked, and still done by whoever has the points
		{"done", nextstep.ArmTreatment, cl, onboarding.StepLibrary, false},
		{"not in the list", nextstep.ArmTreatment, cl, onboarding.StepStremio, false},
		{"no checklist", nextstep.ArmTreatment, nil, onboarding.StepVault, false},
		{"control", nextstep.ArmControl, cl, onboarding.StepVault, false},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/", nil)
		c.Request = c.Request.WithContext(nextstep.WithAssignment(c.Request.Context(), nextstep.Assignment{Arm: tc.arm}))
		SetOnboardingResolver(c, func() *models.OnboardingChecklist { return tc.cl })
		if got := StepPending(c, tc.key); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}
