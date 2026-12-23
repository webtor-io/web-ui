package auth

import (
	"context"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/cookiejar"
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
	uuid "github.com/satori/go.uuid"
	sterrors "github.com/supertokens/supertokens-golang/recipe/session/errors"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	svcauth "github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/i18n"
	tpl "github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
)

// logoutServer serves /logout with the real view and the real session and
// CSRF middleware. X-Test-Who stands in for the auth middleware: "user" is a
// SuperTokens session, "expired" one whose access token has expired. The
// /test routes sign the admin in and read the mark back.
func logoutServer(t *testing.T, superTokens bool) *httptest.Server {
	t.Helper()
	view, err := os.ReadFile("../../templates/views/auth/logout.html")
	if err != nil {
		t.Fatal(err)
	}
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = locales.Close() })
	svc := i18n.New(locales.FS())
	dir := t.TempDir()
	for name, body := range map[string]string{
		"templates/layouts/main.html":      `{{ template "main" . }}`,
		"templates/partials/job_log.html":  `{{ define "job/log" }}[job-log]{{ end }}`,
		"templates/views/auth/logout.html": string(view),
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
	r.Use(i18n.GinMiddleware(svc))
	app := cli.NewApp()
	app.Flags = session.RegisterFlags([]cli.Flag{
		cli.StringFlag{Name: common.SessionSecretFlag},
		cli.StringFlag{Name: common.DomainFlag},
	})
	app.Action = func(c *cli.Context) error { return session.RegisterHandler(c, r, nil) }
	if err := app.Run([]string{"x", "--" + common.SessionSecretFlag, "0123456789abcdef0123456789abcdef",
		"--" + common.DomainFlag, "http://localhost"}); err != nil {
		t.Fatal(err)
	}
	r.Use(func(c *gin.Context) {
		ctx := c.Request.Context()
		switch c.GetHeader("X-Test-Who") {
		case "user":
			ctx = context.WithValue(ctx, svcauth.UserContext{}, &models.User{UserID: uuid.NewV4()})
		case "expired":
			ctx = context.WithValue(ctx, svcauth.ErrorContext{}, sterrors.TryRefreshTokenError{Msg: "try refresh token"})
		}
		c.Request = c.Request.WithContext(ctx)
	})
	r.GET("/test/admin", func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set(svcauth.AdminSessionKey, true)
		_ = s.Save()
	})
	r.GET("/test/state", func(c *gin.Context) {
		c.String(http.StatusOK, fmt.Sprint(sessions.Default(c).Get(svcauth.AdminSessionKey)))
	})

	re := multitemplate.NewRenderer()
	r.HTMLRender = re
	tm := tpl.NewManager[*web.Context](re).
		WithHelper(i18n.NewHelper(svc)).
		WithFuncs(tpl.FuncMap{
			"langPath":       func(_, p string) string { return p },
			"asset":          func(p string) template.HTML { return template.HTML("[asset " + p + "]") },
			"useSuperTokens": func() bool { return superTokens },
		})
	RegisterHandler(r, tm, svcauth.NewForAdminPasswordTest(superTokens, nil), nil, nil)
	if err := tm.Init(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv
}

var logoutCSRF = regexp.MustCompile(`<form method="post" action="/logout" data-async-target="main">\s*<input type="hidden" name="_csrf" value="([^"]+)" />`)

type logoutClient struct {
	t   *testing.T
	srv *httptest.Server
	c   *http.Client
}

func newLogoutClient(t *testing.T, srv *httptest.Server) *logoutClient {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &logoutClient{t: t, srv: srv, c: &http.Client{Jar: jar}}
}

func (l *logoutClient) do(method, path, who string, form url.Values) (int, string) {
	l.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, l.srv.URL+path, body)
	if err != nil {
		l.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if who != "" {
		req.Header.Set("X-Test-Who", who)
	}
	res, err := l.c.Do(req)
	if err != nil {
		l.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		l.t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

func (l *logoutClient) admin() string {
	l.t.Helper()
	_, s := l.do(http.MethodGet, "/test/state", "", nil)
	return s
}

// Self-hosted with a password: a GET -- a link, a redirect, an <img> from any
// site -- leaves the admin signed in and offers the button; only its POST,
// with the page's token, signs out.
func TestLogoutAdminNeedsThePost(t *testing.T) {
	srv := logoutServer(t, false)
	l := newLogoutClient(t, srv)
	l.do(http.MethodGet, "/test/admin", "", nil)

	code, page := l.do(http.MethodGet, "/logout", "", nil)
	m := logoutCSRF.FindStringSubmatch(page)
	if code != http.StatusOK || m == nil || !strings.Contains(page, "Sign out of your account in this browser?") {
		t.Fatalf("GET: status %d, want the confirm form with a token:\n%s", code, page)
	}
	if strings.Contains(page, "[asset auth/") || strings.Contains(page, "[job-log]") {
		t.Errorf("GET: the confirm page runs the sign-out:\n%s", page)
	}
	if got := l.admin(); got != "true" {
		t.Fatalf("after GET /logout the admin mark is %q, want still true", got)
	}

	if code, _ := l.do(http.MethodPost, "/logout", "", url.Values{}); code != http.StatusBadRequest || l.admin() != "true" {
		t.Fatalf("POST without the token: status %d, admin %q; want 400 and still signed in", code, l.admin())
	}

	code, page = l.do(http.MethodPost, "/logout", "", url.Values{"_csrf": {m[1]}})
	if code != http.StatusOK || !strings.Contains(page, "[asset auth/logout_local.js]") || logoutCSRF.MatchString(page) {
		t.Fatalf("POST with the token: status %d, want the sign-out panel:\n%s", code, page)
	}
	if got := l.admin(); got != "<nil>" {
		t.Errorf("after POST /logout the admin mark is %q, want gone", got)
	}

	// Signed out, nothing to confirm: the page as the POST renders it.
	code, page = l.do(http.MethodGet, "/logout", "", nil)
	if code != http.StatusOK || logoutCSRF.MatchString(page) || !strings.Contains(page, "[asset auth/logout_local.js]") {
		t.Errorf("GET signed out: status %d, want the sign-out panel:\n%s", code, page)
	}
}

// With SuperTokens the sign-out is logout.js: a GET from a visitor with a
// session, or one whose access token expired (the script would refresh it
// and sign out), must not load it. One with no session -- account deletion
// ends it and redirects here -- gets it, to clear the client's state.
func TestLogoutSuperTokensPageRunsNothingForASession(t *testing.T) {
	srv := logoutServer(t, true)
	l := newLogoutClient(t, srv)
	for _, who := range []string{"user", "expired"} {
		code, page := l.do(http.MethodGet, "/logout", who, nil)
		if code != http.StatusOK || !logoutCSRF.MatchString(page) || strings.Contains(page, "[asset auth/") {
			t.Errorf("GET as %s: status %d, want the confirm form and no script:\n%s", who, code, page)
		}
	}
	code, page := l.do(http.MethodGet, "/logout", "", nil)
	if code != http.StatusOK || logoutCSRF.MatchString(page) || !strings.Contains(page, "[asset auth/logout.js]") {
		t.Errorf("GET with no session: status %d, want logout.js:\n%s", code, page)
	}
	code, page = l.do(http.MethodGet, "/logout", "user", nil)
	m := logoutCSRF.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no token on the confirm page:\n%s", page)
	}
	if code, page = l.do(http.MethodPost, "/logout", "user", url.Values{"_csrf": {m[1]}}); code != http.StatusOK || !strings.Contains(page, "[asset auth/logout.js]") {
		t.Errorf("POST with the token: status %d, want logout.js:\n%s", code, page)
	}
}
