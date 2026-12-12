package patreonlink

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-contrib/multitemplate"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
)

const failedTarget = "/profile?err=profile.patreon.failed"

// newEngine is the part of serve.go the flow runs behind: the real session
// and CSRF middleware, and a template manager over a stand-in confirmation
// view that prints what the real one is given (the real view is rendered in
// confirm_render_test.go). plant and peek reach the session the handler
// uses, so a test can set up a state or read back the one /link stored.
func newEngine(t *testing.T) (*gin.Engine, *template.Manager[*web.Context]) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"templates/layouts/main.html":              `{{ template "main" . }}`,
		"templates/views/patreonlink/confirm.html": `{{ define "main" }}[confirm {{ .User.Email }} csrf={{ .CSRF }}]{{ end }}`,
		"templates/views/patreonlink/unlink.html":  `{{ define "main" }}[unlink {{ .User.Email }} csrf={{ .CSRF }}]{{ end }}`,
		"templates/partials/.keep":                 ``,
	} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	app := cli.NewApp()
	app.Flags = session.RegisterFlags([]cli.Flag{
		cli.StringFlag{Name: common.SessionSecretFlag},
		cli.StringFlag{Name: common.DomainFlag},
	})
	app.Action = func(c *cli.Context) error { return session.RegisterHandler(c, r, nil) }
	if err := app.Run([]string{"x", "--" + common.SessionSecretFlag, "0123456789abcdef0123456789abcdef",
		"--" + common.DomainFlag, "https://webtor.example"}); err != nil {
		t.Fatal(err)
	}
	re := multitemplate.NewRenderer()
	r.HTMLRender = re
	r.GET("/plant", func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set(stateKey, c.Query("state"))
		s.Set(stateUserKey, c.Query("user"))
		_ = s.Save()
	})
	r.GET("/peek", func(c *gin.Context) {
		c.String(http.StatusOK, fmt.Sprint(sessions.Default(c).Get(stateKey)))
	})
	return r, template.NewManager[*web.Context](re)
}

func newTestRouter(t *testing.T, l *linker) *gin.Engine {
	r, tm := newEngine(t)
	newHandler(tm, l).routes(r)
	return r
}

// do runs one request as user u, carrying the session cookie from an
// earlier response, and returns the response and the session cookie to send
// next (the new one if the response set it). A non-nil form makes it a POST.
func do(t *testing.T, r *gin.Engine, u *models.User, path string, form url.Values, sessionCookie string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if form != nil {
		req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if sessionCookie != "" {
		req.Header.Set("Cookie", sessionCookie)
	}
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContext{}, u))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	for _, c := range w.Result().Cookies() {
		if c.Name == "session" {
			sessionCookie = c.Name + "=" + c.Value
		}
	}
	return w, sessionCookie
}

func get(t *testing.T, r *gin.Engine, u *models.User, path, sessionCookie string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	return do(t, r, u, path, nil, sessionCookie)
}

var csrfInPage = regexp.MustCompile(`csrf=(\S+)\]`)

// start opens the link's confirmation page and presses its button.
func start(t *testing.T, r *gin.Engine, u *models.User) (*httptest.ResponseRecorder, string) {
	t.Helper()
	return press(t, r, u, "/profile/patreon/link")
}

// press opens the confirmation page at path and presses its button, as a
// browser does: the POST carries the CSRF token the page was rendered with.
// It returns the POST's response and the session cookie.
func press(t *testing.T, r *gin.Engine, u *models.User, path string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	page, ck := get(t, r, u, path, "")
	m := csrfInPage.FindStringSubmatch(page.Body.String())
	if page.Code != http.StatusOK || m == nil {
		t.Fatalf("confirmation page: %d %q", page.Code, page.Body.String())
	}
	return do(t, r, u, path, url.Values{"_csrf": {m[1]}}, ck)
}

// stateOf is the state a response sending the browser to Patreon carries.
func stateOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	loc := w.Header().Get("Location")
	if w.Code != http.StatusFound || !strings.HasPrefix(loc, patreonAuthorizeURL+"?") {
		t.Fatalf("got %d to %q, want a redirect to Patreon", w.Code, loc)
	}
	parsed, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Query().Get("state")
}

func someUser() *models.User {
	return &models.User{UserID: uuid.NewV4(), Email: "viewer@example.com"}
}

func wantRedirect(t *testing.T, w *httptest.ResponseRecorder, target string) {
	t.Helper()
	if w.Code != http.StatusFound || w.Header().Get("Location") != target {
		t.Fatalf("got %d to %q, want 302 to %q", w.Code, w.Header().Get("Location"), target)
	}
}

// A GET -- the /donate hint, the letters, the way back from /login, or a
// navigation another site starts -- only asks. It names the account the
// Patreon membership would land on and starts nothing.
func TestLinkPageAsksAndStartsNothing(t *testing.T) {
	r := newTestRouter(t, newTestLinker(nil, nil))
	u := someUser()

	w, ck := get(t, r, u, "/profile/patreon/link", "")
	if w.Code != http.StatusOK || w.Header().Get("Location") != "" {
		t.Fatalf("got %d to %q, want 200 and no redirect", w.Code, w.Header().Get("Location"))
	}
	if !strings.Contains(w.Body.String(), "[confirm viewer@example.com csrf=") || csrfInPage.FindString(w.Body.String()) == "" {
		t.Fatalf("page = %q, want the account's email and a CSRF token", w.Body.String())
	}
	if peek, _ := get(t, r, u, "/peek", ck); peek.Body.String() != "<nil>" {
		t.Fatalf("session state = %q after a GET, want none", peek.Body.String())
	}
}

func TestLinkPostWithoutCSRFIsRejected(t *testing.T) {
	r := newTestRouter(t, newTestLinker(nil, nil))
	u := someUser()

	_, ck := get(t, r, u, "/profile/patreon/link", "")
	for name, form := range map[string]url.Values{
		"no token":    {},
		"wrong token": {"_csrf": {"forged"}},
	} {
		w, _ := do(t, r, u, "/profile/patreon/link", form, ck)
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Fatalf("%s: got %d to %q, want 400", name, w.Code, w.Header().Get("Location"))
		}
		if peek, _ := get(t, r, u, "/peek", ck); peek.Body.String() != "<nil>" {
			t.Fatalf("%s: session state = %q, want none", name, peek.Body.String())
		}
	}
}

func TestLinkPostStoresStateAndRedirectsToPatreon(t *testing.T) {
	r := newTestRouter(t, newTestLinker(nil, nil))
	u := someUser()

	w, ck := start(t, r, u)
	state := stateOf(t, w)
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(state) {
		t.Fatalf("state = %q, want 32 random bytes in hex", state)
	}
	if peek, _ := get(t, r, u, "/peek", ck); peek.Body.String() != state {
		t.Fatalf("session state = %q, Location state = %q", peek.Body.String(), state)
	}
}

// A callback this browser did not start -- the link opened in another
// browser, an old URL from the history -- must not reach Patreon. Without a
// state on either side the two empty strings would compare equal.
func TestCallbackWithoutSessionStateFails(t *testing.T) {
	p := &patreon{}
	startPatreon(t, p)
	r := newTestRouter(t, newTestLinker(nil, &fakeTiers{tier: "silver"}))

	for _, path := range []string{
		"/profile/patreon/callback?code=c1&state=x",
		"/profile/patreon/callback?code=c1",
	} {
		w, _ := get(t, r, someUser(), path, "")
		wantRedirect(t, w, failedTarget)
	}
	if p.tokenCalls != 0 {
		t.Fatalf("token requests = %d, want 0", p.tokenCalls)
	}
}

func TestCallbackWithForeignStateFails(t *testing.T) {
	p := &patreon{}
	startPatreon(t, p)
	r := newTestRouter(t, newTestLinker(nil, &fakeTiers{tier: "silver"}))
	u := someUser()

	_, ck := get(t, r, u, "/plant?state=a&user="+u.UserID.String(), "")
	w, _ := get(t, r, u, "/profile/patreon/callback?code=c1&state=b", ck)
	wantRedirect(t, w, failedTarget)
	if p.tokenCalls != 0 {
		t.Fatalf("token requests = %d, want 0", p.tokenCalls)
	}
}

func TestCallbackDeniedReturnsQuietly(t *testing.T) {
	p := &patreon{}
	startPatreon(t, p)
	r := newTestRouter(t, newTestLinker(nil, &fakeTiers{tier: "silver"}))
	u := someUser()

	_, ck := get(t, r, u, "/plant?state=a&user="+u.UserID.String(), "")
	w, _ := get(t, r, u, "/profile/patreon/callback?error=access_denied&state=a", ck)
	wantRedirect(t, w, "/profile")
	if p.tokenCalls != 0 {
		t.Fatalf("token requests = %d, want 0", p.tokenCalls)
	}
}

// gateContext is a cli context with every flag RegisterHandler's gate reads,
// set from args. Nothing it configures is dialled: the claims client and
// Postgres both connect lazily.
func gateContext(t *testing.T, args ...string) *cli.Context {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range claims.RegisterClientFlags(cs.RegisterPGFlags(nil)) {
		f.Apply(fs)
	}
	fs.String(auth.PatreonClientIDFlag, "", "")
	fs.String(auth.PatreonClientSecretFlag, "", "")
	fs.String(common.DomainFlag, "https://webtor.example", "")
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return cli.NewContext(cli.NewApp(), fs, nil)
}

// Without a tier provider, claims answer a made-up "free", and the banner
// would tell the user their Patreon has no membership when nobody asked
// Patreon. Without Postgres there is nowhere to save the link.
func TestRegisterHandlerMountsOnlyWithEveryDependency(t *testing.T) {
	client := []string{"--" + auth.PatreonClientIDFlag + "=cid", "--" + auth.PatreonClientSecretFlag + "=csecret"}
	provider := []string{"--claims-provider-host=claims.invalid"}
	postgres := []string{"--postgres-host=127.0.0.1"}
	join := func(parts ...[]string) []string {
		var out []string
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	for _, tt := range []struct {
		name    string
		args    []string
		want    int
		missing string // the startup line's "missing" field, "" for no line
	}{
		{"all configured", join(client, provider, postgres), http.StatusOK, ""},
		{"no Patreon client", join(provider, postgres), http.StatusNotFound, "Patreon OAuth client"},
		{"no tier provider", join(client, postgres), http.StatusNotFound, "claims provider"},
		{"no Postgres", join(client, provider), http.StatusNotFound, "Postgres"},
		{"nothing", nil, http.StatusNotFound, "Patreon OAuth client, claims provider, Postgres"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := gateContext(t, tt.args...)
			pg := cs.NewPG(c)
			t.Cleanup(pg.Close)
			r, tm := newEngine(t)
			hook := logtest.NewGlobal()
			RegisterHandler(c, r, tm, pg, claims.New(c, claims.NewClient(c), pg), nil, nil, http.DefaultClient)
			if w, _ := get(t, r, someUser(), "/profile/patreon/link", ""); w.Code != tt.want {
				t.Fatalf("GET /profile/patreon/link = %d, want %d", w.Code, tt.want)
			}
			// The button, the /donate hint and the welcome hint vanish
			// without a word otherwise; the line names what is missing.
			var lines []string
			for _, e := range hook.AllEntries() {
				if strings.HasPrefix(e.Message, "patreon link is off") {
					if e.Level != logrus.InfoLevel {
						t.Errorf("logged at %s, want info", e.Level)
					}
					lines = append(lines, fmt.Sprint(e.Data["missing"]))
				}
			}
			if tt.missing == "" && len(lines) != 0 || tt.missing != "" && (len(lines) != 1 || lines[0] != tt.missing) {
				t.Fatalf("startup lines naming the missing parts = %q, want %q", lines, tt.missing)
			}
		})
	}
}

// Goes through register, the wiring RegisterHandler does past its gate, with
// Vault off (a nil *vault.Vault), a fake tier source and a fake sign-in cache.
func newRegisteredRouter(t *testing.T, db *pg.DB, tiers tierSource, signIns signInCache) *gin.Engine {
	t.Helper()
	c := gateContext(t, "--"+auth.PatreonClientIDFlag+"=cid", "--"+auth.PatreonClientSecretFlag+"=csecret")
	r, tm := newEngine(t)
	register(c, r, tm, db, tiers, nil, signIns, http.DefaultClient)
	return r
}

func TestCallbackStateIsSingleUse(t *testing.T) {
	db := pgtest.Start(t)
	p := &patreon{}
	startPatreon(t, p)
	r := newRegisteredRouter(t, db, &fakeTiers{tier: "silver"}, &fakeSignIns{})

	mu, _, err := models.GetOrCreateUser(context.Background(), db, "viewer@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	w, ck := start(t, r, mu)
	callback := "/profile/patreon/callback?code=c1&state=" + stateOf(t, w)

	w, ck = get(t, r, mu, callback, ck)
	wantRedirect(t, w, "/profile?err=profile.patreon.linkedPaid")
	// The browser opening the callback twice: the repeat goes to the profile
	// without an error and without a second exchange.
	w, ck = get(t, r, mu, callback, ck)
	wantRedirect(t, w, "/profile")
	// Only the state this browser used counts as a repeat.
	w, _ = get(t, r, mu, "/profile/patreon/callback?code=c1&state=other", ck)
	wantRedirect(t, w, failedTarget)
	if p.tokenCalls != 1 {
		t.Fatalf("token requests = %d, want 1", p.tokenCalls)
	}
}

// The state belongs to the account that pressed the button. Another account
// signed in to the same browser before the callback (a shared computer, a
// sign-in another site forced) must not receive the link.
func TestCallbackForAnotherUserFails(t *testing.T) {
	db := pgtest.Start(t)
	p := &patreon{}
	startPatreon(t, p)
	r := newRegisteredRouter(t, db, &fakeTiers{tier: "silver"}, &fakeSignIns{})
	ctx := context.Background()
	a, _, err := models.GetOrCreateUser(ctx, db, "a@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := models.GetOrCreateUser(ctx, db, "b@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}

	w, ck := start(t, r, a)
	w, _ = get(t, r, b, "/profile/patreon/callback?code=c1&state="+stateOf(t, w), ck)
	wantRedirect(t, w, failedTarget)
	if p.tokenCalls != 0 {
		t.Fatalf("token requests = %d, want 0", p.tokenCalls)
	}
	for _, u := range []*models.User{a, b} {
		got, err := models.GetUserByID(ctx, db, u.UserID)
		if err != nil || got == nil || got.PatreonUserID != nil || got.PatreonLinkedAt != nil {
			t.Fatalf("%s linked: %+v %v", u.Email, got, err)
		}
	}
}

// The link is saved, so the user sees it is; claims-provider's failure goes
// to the log as a warning, for support to trace a plan that never appears.
func TestCallbackLogsClaimsFailureAndShowsPending(t *testing.T) {
	db := pgtest.Start(t)
	startPatreon(t, &patreon{})
	r := newRegisteredRouter(t, db, &fakeTiers{err: errors.New("claims down")}, &fakeSignIns{})
	mu, _, err := models.GetOrCreateUser(context.Background(), db, "viewer@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}

	w, ck := start(t, r, mu)
	hook := logtest.NewGlobal()
	w, _ = get(t, r, mu, "/profile/patreon/callback?code=c1&state="+stateOf(t, w), ck)
	wantRedirect(t, w, "/profile?err=profile.patreon.linkedPending")
	var found bool
	for _, e := range hook.AllEntries() {
		if e.Level <= logrus.ErrorLevel {
			t.Errorf("logged at %s: %s", e.Level, e.Message)
		}
		if e.Level == logrus.WarnLevel && strings.Contains(fmt.Sprint(e.Data[logrus.ErrorKey]), "claims down") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no warning carrying the claims error: %+v", hook.AllEntries())
	}
}
