package onboarding

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	usettings "github.com/webtor-io/web-ui/services/user_settings"
	"github.com/webtor-io/web-ui/services/web"
)

const resourcePath = "/ru/0123456789abcdef0123456789abcdef01234567"

type visibilityEnv struct {
	db       *pg.DB
	settings *usettings.Service
	user     *models.User // on the request; nil is an anonymous one
	arm      string
	r        *gin.Engine
	errKey   string // of the error the request left for web.ErrorHandler to render
}

func newVisibilityEnv(t *testing.T) *visibilityEnv {
	t.Helper()
	db := pgtest.Start(t)
	u, _, err := models.GetOrCreateUser(context.Background(), db, "hide@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	e := &visibilityEnv{db: db, settings: usettings.New(pgtest.CS(t, db)), user: u, arm: nextstep.ArmTreatment}
	gin.SetMode(gin.TestMode)
	e.r = gin.New()
	e.r.Use(i18n.GinMiddleware(i18n.New(os.DirFS("../../locales"))), func(c *gin.Context) {
		ctx := nextstep.WithAssignment(c.Request.Context(), nextstep.Assignment{Bucket: 60, Arm: e.arm})
		if e.user != nil {
			ctx = context.WithValue(ctx, auth.UserContext{}, e.user)
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
		if len(c.Errors) > 0 && !c.Writer.Written() {
			e.errKey = web.ClassifyError(c.Errors.Last().Err)
		}
	})
	RegisterHandler(e.r, e.settings)
	return e
}

// post sends the form in the language lang from the page returnURL; "" is a
// browser without JS.
func (e *visibilityEnv) post(form url.Values, lang, returnURL string) *httptest.ResponseRecorder {
	e.errKey = ""
	req := httptest.NewRequest(http.MethodPost, "/onboarding/visibility", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set(i18n.LangHeader, lang)
	if returnURL != "" {
		req.Header.Set("X-Return-Url", returnURL)
	}
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

// hidden is what the next page reads: through the settings cache.
func (e *visibilityEnv) hidden(t *testing.T) bool {
	t.Helper()
	us, err := e.settings.Get(context.Background(), e.user.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return us.OnboardingHiddenAt != nil
}

func TestHideAndShowFlipTheSetting(t *testing.T) {
	e := newVisibilityEnv(t)
	if e.hidden(t) {
		t.Fatal("hidden before anyone hid it")
	}
	const done = "?from=%2Fonboarding%2Fvisibility&status=success"
	for _, step := range []struct {
		name, show, lang, returnURL, surface string
		hidden                               bool
		location                             string
	}{
		{name: "hide", show: "false", lang: "ru", returnURL: "/ru/", hidden: true, location: "/ru/"},
		{name: "hide again", show: "false", lang: "ru", returnURL: "/ru/", hidden: true, location: "/ru/"},
		{name: "show in the profile", show: "true", lang: "ru", returnURL: "/ru/profile", hidden: false, location: "/ru/profile"},
		{name: "hide without JS", show: "false", lang: "en", hidden: true, location: "/"},
		{name: "show without JS", show: "true", lang: "de", hidden: false, location: "/de/"},
		// The modal opens on any page and is never drawn again from it.
		{name: "hide from the modal", show: "false", lang: "ru", returnURL: resourcePath, surface: "modal", hidden: true, location: "/ru/"},
	} {
		form := url.Values{"show": {step.show}}
		if step.surface != "" {
			form.Set("surface", step.surface)
		}
		w := e.post(form, step.lang, step.returnURL)
		if loc := w.Header().Get("Location"); w.Code != http.StatusFound || loc != step.location+done {
			t.Errorf("%s: %d to %q, want 302 to %q", step.name, w.Code, loc, step.location+done)
		}
		if got := e.hidden(t); got != step.hidden {
			t.Errorf("%s: hidden = %v", step.name, got)
		}
	}
}

func TestVisibilityRefusesWhatIsNotOffered(t *testing.T) {
	e := newVisibilityEnv(t)
	account := e.user
	hide := url.Values{"show": {"false"}}
	for _, tc := range []struct {
		name string
		arm  string
		user *models.User
		form url.Values
		code int
		key  string
	}{
		// Not a bare status: lib/async.js would put an empty body into the page.
		{"control", nextstep.ArmControl, account, hide, http.StatusNotFound, "error.not_found"},
		{"anonymous", nextstep.ArmTreatment, nil, hide, http.StatusUnauthorized, ""},
		{"show=maybe", nextstep.ArmTreatment, account, url.Values{"show": {"maybe"}}, http.StatusBadRequest, ""},
		{"no show", nextstep.ArmTreatment, account, nil, http.StatusBadRequest, ""},
	} {
		e.arm, e.user = tc.arm, tc.user
		w := e.post(tc.form, "en", "/")
		if w.Code != tc.code || e.errKey != tc.key {
			t.Errorf("%s: %d, error page %q; want %d, %q", tc.name, w.Code, e.errKey, tc.code, tc.key)
		}
		if us, err := models.GetUserSettings(context.Background(), e.db, account.UserID); err != nil || us != nil {
			t.Errorf("%s: settings %+v, %v; want none written", tc.name, us, err)
		}
	}
}

// A failed write goes back with the error, not with a success the page would
// believe.
func TestVisibilityReportsAFailedWrite(t *testing.T) {
	e := newVisibilityEnv(t)
	if _, err := e.db.Exec("DROP TABLE user_settings"); err != nil {
		t.Fatal(err)
	}
	w := e.post(url.Values{"show": {"false"}}, "ru", "/ru/")
	if loc := w.Header().Get("Location"); w.Code != http.StatusFound || !strings.Contains(loc, "status=error") {
		t.Errorf("%d to %q, want 302 with status=error", w.Code, loc)
	}
}
