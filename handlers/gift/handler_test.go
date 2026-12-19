package gift

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-contrib/multitemplate"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
)

const giftCode = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

// webhook stands in for /pass/*: it counts hits per path, keeps the last
// request body per path and answers from answers[path] — a JSON body with
// 200, or the status alone when status is set.
type webhook struct {
	srv     *httptest.Server
	mu      sync.Mutex
	hits    map[string]int
	bodies  map[string]map[string]any
	answers map[string]string
	status  int
}

func newWebhook(t *testing.T, answers map[string]string) *webhook {
	t.Helper()
	w := &webhook{hits: map[string]int{}, bodies: map[string]map[string]any{}, answers: answers}
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.hits[r.URL.Path]++
		w.bodies[r.URL.Path] = body
		if w.status != 0 {
			rw.WriteHeader(w.status)
			return
		}
		_, _ = rw.Write([]byte(w.answers[r.URL.Path]))
	}))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *webhook) hit(path string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hits[path]
}

func (w *webhook) total() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, h := range w.hits {
		n += h
	}
	return n
}

func (w *webhook) body(path string) map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.bodies[path]
}

// fakes stands in for claims, Vault and SuperTokens, writing every call into
// one list so a test can read their order.
type fakes struct {
	calls     []string
	seenAt    time.Time
	seenErr   error
	refreshed *claims.Data
}

func (f *fakes) AccountFirstSeen(*auth.User) (time.Time, error) {
	f.calls = append(f.calls, "seen")
	return f.seenAt, f.seenErr
}

func (f *fakes) Refresh(*claims.Request) (*claims.Data, error) {
	f.calls = append(f.calls, "refresh")
	return f.refreshed, nil
}

func (f *fakes) UpdateUserVP(context.Context, *auth.User) (*vaultModels.UserVP, error) {
	f.calls = append(f.calls, "vp")
	return nil, nil
}

// openGate is an open gate whose pass client calls the webhook at baseURL,
// over cat (nil: a catalog that is not loaded).
func openGate(baseURL string, cat *payments.Catalog) *Gifts {
	g := giving(cat, cat != nil)
	g.pass = payments.NewPassWith(baseURL)
	return g
}

// newEngine is the part of serve.go /gift runs behind: the real session and
// CSRF middleware, and a stand-in view that prints what the real one is given
// (the real view is rendered in view_render_test.go).
func newEngine(t *testing.T, g *Gifts, f *fakes) *gin.Engine {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"templates/layouts/main.html":   `{{ template "main" . }}`,
		"templates/views/gift/get.html": `{{ define "main" }}[view={{.Data.View}} reason={{.Data.Reason}} state={{.Data.LinkState}} tier={{.Data.Tier}} unit={{.Data.Unit}} n={{.Data.N}} mine={{.Data.Mine}} url={{.Data.LinkURL}} benefits={{len .Data.Benefits}} claims={{with .Claims}}{{.Context.Tier.Name}}{{end}} email={{.Data.EmailHTML}} ends={{.Data.EndsHTML}} csrf={{.CSRF}}]{{ end }}`,
		"templates/partials/.keep":      ``,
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
	// The log goes to hooks only; a test that reads it adds its own.
	out := log.StandardLogger().Out
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(out) })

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
	tm := template.NewManager[*web.Context](re)
	h := &Handler{g: g, claims: f, vault: f, seen: f, limit: linkLimiter(nil), tb: tm.MustRegisterViews("gift/*").WithLayout("main")}
	h.routes(r)
	return r
}

// do runs one request as u (nil: anonymous), carrying the session cookie
// from an earlier response, and returns the response and the session cookie
// to send next. A non-nil form makes it a POST.
func do(t *testing.T, r http.Handler, u *models.User, path string, form url.Values, cookie string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if form != nil {
		req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	if u != nil {
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContext{}, u))
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	for _, c := range w.Result().Cookies() {
		if c.Name == "session" {
			cookie = c.Name + "=" + c.Value
		}
	}
	return w, cookie
}

var csrfInPage = regexp.MustCompile(`csrf=(\S+)\]`)

// pageToken opens path as u and returns the CSRF token the page was rendered
// with and the session cookie it belongs to.
func pageToken(t *testing.T, r http.Handler, u *models.User, path string) (token, cookie string) {
	t.Helper()
	page, ck := do(t, r, u, path, nil, "")
	m := csrfInPage.FindStringSubmatch(page.Body.String())
	if m == nil {
		t.Fatalf("page without a CSRF token: %d %q", page.Code, page.Body.String())
	}
	return m[1], ck
}

// press opens /gift/<code> as u and presses the page's button: a POST with
// the CSRF token the page was rendered with.
func press(t *testing.T, r http.Handler, u *models.User) *httptest.ResponseRecorder {
	t.Helper()
	token, ck := pageToken(t, r, u, "/gift/"+giftCode)
	w, _ := do(t, r, u, "/gift/"+giftCode, url.Values{"_csrf": {token}}, ck)
	return w
}

func viewer() *models.User {
	return &models.User{UserID: uuid.NewV4(), Email: "Viewer@Example.com ", CreatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
}

// wantNothingSecretLogged: the link code and the email never reach the log.
func wantNothingSecretLogged(t *testing.T, hook *logtest.Hook, u *models.User) {
	t.Helper()
	if len(hook.AllEntries()) == 0 {
		t.Error("nothing was logged")
	}
	for _, e := range hook.AllEntries() {
		line := e.Message + fmt.Sprint(e.Data)
		if strings.Contains(line, giftCode) || strings.Contains(line, strings.TrimSpace(u.Email)) {
			t.Errorf("the log carries the code or the email: %q", line)
		}
	}
}

func wantPage(t *testing.T, w *httptest.ResponseRecorder, want ...string) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("got %d to %q, want 200", w.Code, w.Header().Get("Location"))
	}
	for _, s := range want {
		if !strings.Contains(w.Body.String(), s) {
			t.Errorf("page %q lacks %q", w.Body.String(), s)
		}
	}
}

const (
	activePeek = `{"ok":true,"state":"active","tier_id":3,"tier_name":"gold","days":7,"expires_at":"2027-01-25T10:00:00Z","mine":false,"pass_expires_at":null}`
	okRedeem   = `{"ok":true,"pass_expires_at":"2027-01-10T15:04:05Z","tier_id":2,"tier_name":"silver","days":14}`
)

func TestGiftBadCodeIsNotFoundWithoutAsking(t *testing.T) {
	wh := newWebhook(t, map[string]string{"/pass/peek": activePeek})
	r := newEngine(t, openGate(wh.srv.URL, nil), &fakes{})
	for _, c := range []string{"abc", "AAAAAAAAAAAAAAAAAAAAAAAAA1", giftCode + "A"} {
		w, _ := do(t, r, viewer(), "/gift/"+c, nil, "")
		wantPage(t, w, "view=refused reason=not_found")
	}
	if n := wh.total(); n != 0 {
		t.Errorf("the webhook was asked %d times about codes not shaped like one", n)
	}
}

func TestGiftIsPrivateAndNoindex(t *testing.T) {
	wh := newWebhook(t, map[string]string{"/pass/peek": activePeek, "/pass/redeem": okRedeem})
	r := newEngine(t, openGate(wh.srv.URL, nil), &fakes{seenAt: time.Now()})
	get, _ := do(t, r, nil, "/gift/"+giftCode, nil, "")
	post := press(t, r, viewer())
	anonPost := press(t, r, nil)
	for name, w := range map[string]*httptest.ResponseRecorder{"GET": get, "POST": post, "anonymous POST": anonPost} {
		if cc, rt := w.Header().Get("Cache-Control"), w.Header().Get("X-Robots-Tag"); cc != "private, no-store" || rt != "noindex" {
			t.Errorf("%s: Cache-Control %q, X-Robots-Tag %q", name, cc, rt)
		}
	}
}

func TestGiftQuotesTheLinkNotTheCatalog(t *testing.T) {
	rate, vp := int64(50), int64(50)
	ts := tiers()
	ts[2].DownloadRate, ts[2].VaultPoints = &rate, &vp
	cat := &payments.Catalog{Tiers: ts, FriendsPass: &payments.FriendsPass{TierID: 2, TierName: "silver", Days: 14}}
	wh := newWebhook(t, map[string]string{"/pass/peek": activePeek})

	w, _ := do(t, newEngine(t, openGate(wh.srv.URL, cat), &fakes{}), nil, "/gift/"+giftCode, nil, "")
	wantPage(t, w, "tier=Gold unit=weeks n=1")
	if strings.Contains(w.Body.String(), "benefits=0") {
		t.Errorf("a loaded catalog gives the gold tier's benefits: %q", w.Body.String())
	}

	w, _ = do(t, newEngine(t, openGate(wh.srv.URL, nil), &fakes{}), nil, "/gift/"+giftCode, nil, "")
	wantPage(t, w, "tier=Gold unit=weeks n=1", "benefits=0")
}

func TestGiftGetNeverRedeems(t *testing.T) {
	wh := newWebhook(t, map[string]string{"/pass/peek": activePeek, "/pass/redeem": okRedeem})
	r := newEngine(t, openGate(wh.srv.URL, nil), &fakes{})

	w, _ := do(t, r, nil, "/gift/"+giftCode, nil, "")
	wantPage(t, w, "view=anon", "state=active")
	if b := wh.body("/pass/peek"); b["user_id"] != "" || b["code"] != giftCode {
		t.Errorf("anonymous peek body %v", b)
	}

	u := viewer()
	w, _ = do(t, r, u, "/gift/"+giftCode, nil, "")
	wantPage(t, w, "view=confirm", "state=active")
	if b := wh.body("/pass/peek"); b["user_id"] != u.UserID.String() {
		t.Errorf("signed-in peek body %v, want user_id %s", b, u.UserID)
	}
	if n := wh.hit("/pass/redeem"); n != 0 {
		t.Errorf("GET redeemed %d times", n)
	}
}

// The confirmation dates the pass's end as if redeemed now: the link's days
// from today, a date alone. The anonymous page has no account to date it on.
func TestGiftConfirmDatesThePassEnd(t *testing.T) {
	wh := newWebhook(t, map[string]string{"/pass/peek": activePeek})
	r := newEngine(t, openGate(wh.srv.URL, nil), &fakes{})
	day := func() string { return time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02") }
	from := day()
	w, _ := do(t, r, viewer(), "/gift/"+giftCode, nil, "")
	to := day()
	body := w.Body.String()
	if !strings.Contains(body, `datetime="`+from) && !strings.Contains(body, `datetime="`+to) || !strings.Contains(body, `data-localize-date="date"`) {
		t.Errorf("confirm %q, want the date %s (7 days on)", body, from)
	}
	w, _ = do(t, r, nil, "/gift/"+giftCode, nil, "")
	wantPage(t, w, "view=anon", "ends= csrf=")
}

// The confirmation names the visitor's address as text: markup in it is
// escaped by the handler, whatever the template does with it.
func TestGiftConfirmEscapesTheEmail(t *testing.T) {
	wh := newWebhook(t, map[string]string{"/pass/peek": activePeek})
	u := viewer()
	u.Email = `"<b>x</b>"@example.com`
	w, _ := do(t, newEngine(t, openGate(wh.srv.URL, nil), &fakes{}), u, "/gift/"+giftCode, nil, "")
	wantPage(t, w, "view=confirm", "&lt;b&gt;x&lt;/b&gt;")
	if strings.Contains(w.Body.String(), "<b>") {
		t.Errorf("the address went into the page as markup: %q", w.Body.String())
	}
}

func TestGiftSignInComesBackToTheLink(t *testing.T) {
	wh := newWebhook(t, map[string]string{"/pass/peek": activePeek, "/pass/redeem": okRedeem})
	r := newEngine(t, openGate(wh.srv.URL, nil), &fakes{})

	w, _ := do(t, r, nil, "/gift/"+giftCode+"?sign-in=1", nil, "")
	want := "/login?from=gift&return-url=%2Fgift%2F" + giftCode + "%3Fsign-in%3D1"
	if w.Code != http.StatusFound || w.Header().Get("Location") != want {
		t.Errorf("sign-in: got %d to %q, want 302 to %q", w.Code, w.Header().Get("Location"), want)
	}

	w = press(t, r, nil)
	loc := w.Header().Get("Location")
	if w.Code != http.StatusFound || !strings.Contains(loc, "from=gift") || !strings.Contains(loc, "return-url=%2Fgift%2F"+giftCode) {
		t.Errorf("anonymous POST: got %d to %q", w.Code, loc)
	}
	if n := wh.hit("/pass/redeem"); n != 0 {
		t.Errorf("anonymous POST redeemed %d times", n)
	}
}

func TestGiftRedeemRefreshesThenVault(t *testing.T) {
	wh := newWebhook(t, map[string]string{"/pass/peek": activePeek, "/pass/redeem": okRedeem})
	f := &fakes{seenAt: time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC), refreshed: data("silver", 2, nil)}
	r := newEngine(t, openGate(wh.srv.URL, nil), f)
	u := viewer()
	pid := "p-1"
	u.PatreonUserID = &pid
	hook := logtest.NewGlobal()
	defer hook.Reset()

	// The success page's layout reads the refreshed claims, not the ones the
	// request came in with (none here).
	wantPage(t, press(t, r, u), "view=success", "tier=Silver", "state=redeemed", "claims=silver ")
	wantNothingSecretLogged(t, hook, u)
	// The first "seen" is the page's peek.
	if !slices.Equal(f.calls, []string{"seen", "seen", "refresh", "vp"}) {
		t.Errorf("calls %q, want seen (peek), seen, refresh, vp", f.calls)
	}
	b := wh.body("/pass/redeem")
	for k, v := range map[string]string{
		"code":                  giftCode,
		"user_id":               u.UserID.String(),
		"email":                 u.Email, // verbatim: the string claims-provider is asked with
		"patreon_user_id":       pid,
		"account_first_seen_at": f.seenAt.Format(time.RFC3339),
	} {
		if b[k] != v {
			t.Errorf("redeem body %s = %v, want %q", k, b[k], v)
		}
	}

	// An administrator keeps the middleware's claims, as on the next request.
	asAdmin := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), auth.IsAdminContext{}, true)))
	})
	wantPage(t, press(t, asAdmin, viewer()), "view=success", "claims= ")
}

func TestGiftFailuresReadAsUnavailable(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for _, c := range []struct {
		name   string
		status int
		url    string
	}{
		{"404", http.StatusNotFound, ""},
		{"503", http.StatusServiceUnavailable, ""},
		{"closed", 0, gone.URL},
	} {
		wh := newWebhook(t, map[string]string{"/pass/peek": activePeek, "/pass/redeem": okRedeem})
		base := wh.srv.URL
		if c.url != "" {
			base = c.url
		}
		wh.status = c.status
		r := newEngine(t, openGate(base, nil), &fakes{seenAt: time.Now()})

		w, _ := do(t, r, viewer(), "/gift/"+giftCode, nil, "")
		wantPage(t, w, "view=refused reason=unavailable state=unavailable")
		// press posts with the token of the page above, itself "unavailable".
		wantPage(t, press(t, r, viewer()), "view=refused reason=unavailable state=unavailable")
		if c.url == "" && (wh.hit("/pass/peek") == 0 || wh.hit("/pass/redeem") == 0) {
			t.Errorf("%s: peek %d, redeem %d: both must have been asked", c.name, wh.hit("/pass/peek"), wh.hit("/pass/redeem"))
		}
	}

	wantNothingSecretLogged(t, hook, viewer())

	wh := newWebhook(t, map[string]string{"/pass/peek": activePeek, "/pass/redeem": okRedeem})
	f := &fakes{seenErr: errors.New("core down")}
	wantPage(t, press(t, newEngine(t, openGate(wh.srv.URL, nil), f), viewer()), "view=refused reason=unavailable")
	if n := wh.hit("/pass/redeem"); n != 0 {
		t.Errorf("redeemed %d times after a SuperTokens error", n)
	}
	if !slices.Equal(f.calls, []string{"seen", "seen"}) {
		t.Errorf("calls %q after a SuperTokens error, want the peek's and the redeem's", f.calls)
	}
}

func TestGiftRefusalsKeepTheirReason(t *testing.T) {
	groups := map[string]string{
		"not_found":        "notFound",
		"used":             "gone",
		"giver_not_paying": "gone",
		"expired":          "expired",
		"not_new":          "notNew",
		"already_received": "alreadyReceived",
		"has_tier":         "history",
		"patreon_history":  "history",
		"self":             "self",
		"unavailable":      "unavailable",
		"something_new":    "unavailable",
	}
	for reason, group := range groups {
		if got := refusedText(reason); got != group {
			t.Errorf("refusedText(%q) = %q, want %q", reason, got, group)
		}
		if reason == "unavailable" {
			continue
		}
		wh := newWebhook(t, map[string]string{"/pass/peek": activePeek, "/pass/redeem": `{"ok":false,"reason":"` + reason + `"}`})
		f := &fakes{seenAt: time.Now()}
		// gift-page-shown's state: what the refusal says about the link.
		want := "view=refused reason=" + reason + " state=active"
		switch reason {
		case "not_found", "expired":
			want = "view=refused reason=" + reason + " state=" + reason
		case "used":
			want = "view=refused reason=used state=redeemed"
		case "something_new":
			want = "view=refused reason=unavailable state=unavailable"
		}
		g := openGate(wh.srv.URL, nil)
		g.domain = "https://webtor.example"
		w := press(t, newEngine(t, g, f), viewer())
		wantPage(t, w, want+" ")
		// The giver on their own link gets it to copy; nobody else gets it.
		if url := "url=https://webtor.example/gift/" + giftCode + " "; strings.Contains(w.Body.String(), url) != (reason == "self") {
			t.Errorf("%s: page %q, want %q only for self", reason, w.Body.String(), url)
		}
		if !slices.Equal(f.calls, []string{"seen", "seen"}) {
			t.Errorf("%s: calls %q, want the peek's and the redeem's seen, no refresh after a refusal", reason, f.calls)
		}
	}
}

// A signed-in visitor's GET hands peek the account redeem would check, and a
// refusal in the answer is that refusal's page before any button, as a
// redeem's would be, with the link still active.
func TestGiftPeekRefusalIsTheRefusalPage(t *testing.T) {
	seenAt := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	refusing := func(refusal string) string {
		return strings.Replace(activePeek, `"state":"active"`, `"state":"active","refusal":"`+refusal+`"`, 1)
	}
	for _, reason := range []string{"self", "not_new", "already_received", "patreon_history", "has_tier"} {
		wh := newWebhook(t, map[string]string{"/pass/peek": refusing(reason)})
		f := &fakes{seenAt: seenAt}
		u := viewer()
		pid := "p-1"
		u.PatreonUserID = &pid
		g := openGate(wh.srv.URL, nil)
		g.domain = "https://webtor.example"
		w, _ := do(t, newEngine(t, g, f), u, "/gift/"+giftCode, nil, "")
		wantPage(t, w, "view=refused reason="+reason+" state=active ")
		if url := "url=https://webtor.example/gift/" + giftCode + " "; strings.Contains(w.Body.String(), url) != (reason == "self") {
			t.Errorf("%s: page %q, want %q only for self", reason, w.Body.String(), url)
		}
		b := wh.body("/pass/peek")
		for k, v := range map[string]string{
			"code":                  giftCode,
			"user_id":               u.UserID.String(),
			"email":                 u.Email, // verbatim, as for redeem
			"patreon_user_id":       pid,
			"account_first_seen_at": seenAt.Format(time.RFC3339),
		} {
			if b[k] != v {
				t.Errorf("%s: peek body %s = %v, want %q", reason, k, b[k], v)
			}
		}
		if n := wh.hit("/pass/redeem"); n != 0 {
			t.Errorf("%s: GET redeemed %d times", reason, n)
		}
	}

	// Only an active link's refusal counts: a dead link says why it is dead.
	wh := newWebhook(t, map[string]string{"/pass/peek": `{"ok":true,"state":"expired","refusal":"self","tier_id":3,"tier_name":"gold","days":7,"expires_at":"2026-12-01T10:00:00Z"}`})
	w, _ := do(t, newEngine(t, openGate(wh.srv.URL, nil), &fakes{seenAt: seenAt}), viewer(), "/gift/"+giftCode, nil, "")
	wantPage(t, w, "view=refused reason=expired state=expired")

	// Anonymous: the code alone, and the first sighting is not read.
	wh = newWebhook(t, map[string]string{"/pass/peek": activePeek})
	f := &fakes{seenAt: seenAt}
	w, _ = do(t, newEngine(t, openGate(wh.srv.URL, nil), f), nil, "/gift/"+giftCode, nil, "")
	wantPage(t, w, "view=anon")
	if b := wh.body("/pass/peek"); len(b) != 2 || b["code"] != giftCode || b["user_id"] != "" {
		t.Errorf("anonymous peek body %v, want the code and an empty user_id", b)
	}
	if len(f.calls) != 0 {
		t.Errorf("anonymous: calls %q", f.calls)
	}

	// The first sighting unreadable: peek without it (the webhook then
	// answers no refusal), the confirmation, and a Warn.
	hook := logtest.NewGlobal()
	defer hook.Reset()
	wh = newWebhook(t, map[string]string{"/pass/peek": activePeek})
	u := viewer()
	w, _ = do(t, newEngine(t, openGate(wh.srv.URL, nil), &fakes{seenAt: seenAt, seenErr: errors.New("core down")}), u, "/gift/"+giftCode, nil, "")
	wantPage(t, w, "view=confirm", "state=active")
	if b := wh.body("/pass/peek"); b["user_id"] != u.UserID.String() || b["email"] != u.Email {
		t.Errorf("peek body %v, want the account without its first sighting", b)
	} else if _, ok := b["account_first_seen_at"]; ok {
		t.Errorf("peek body %v carries a first sighting it could not read", b)
	}
	if e := hook.LastEntry(); e == nil || e.Level != log.WarnLevel || !strings.Contains(e.Message, "first seen") {
		t.Errorf("want a Warn about the first sighting, got %+v", e)
	}
	wantNothingSecretLogged(t, hook, u)
}

func TestGiftReloadAfterRedeemIsMine(t *testing.T) {
	for peek, want := range map[string]string{
		`{"ok":true,"state":"redeemed","mine":true,"tier_id":3,"tier_name":"gold","days":7,"expires_at":"2027-01-25T10:00:00Z","pass_expires_at":"2027-01-10T15:04:05Z"}`: "view=success reason= state=redeemed tier=Gold unit=weeks n=1 mine=true",
		`{"ok":true,"state":"redeemed","mine":false,"tier_id":3,"tier_name":"gold","days":7,"expires_at":"2027-01-25T10:00:00Z"}`:                                         "view=refused reason=used state=redeemed",
		`{"ok":true,"state":"expired","tier_id":3,"tier_name":"gold","days":7,"expires_at":"2026-12-01T10:00:00Z"}`:                                                       "view=refused reason=expired state=expired",
		`{"ok":true,"state":"revoked","tier_id":3,"tier_name":"gold","days":7,"expires_at":"2027-01-25T10:00:00Z"}`:                                                       "view=refused reason=not_found state=revoked",
		`{"ok":false,"reason":"not_found"}`: "view=refused reason=not_found state=not_found",
		// Answers web-ui cannot read are a fault, not a refusal.
		`{"ok":true,"state":"redeemed","mine":true,"tier_id":3,"tier_name":"gold","days":7,"expires_at":"2027-01-25T10:00:00Z","pass_expires_at":null}`: "view=refused reason=unavailable state=unavailable",
		`{"ok":true,"state":"paused","tier_id":3,"tier_name":"gold","days":7,"expires_at":"2027-01-25T10:00:00Z"}`:                                      "view=refused reason=unavailable state=unavailable",
	} {
		wh := newWebhook(t, map[string]string{"/pass/peek": peek})
		w, _ := do(t, newEngine(t, openGate(wh.srv.URL, nil), &fakes{}), viewer(), "/gift/"+giftCode, nil, "")
		wantPage(t, w, want)
		if n := wh.hit("/pass/redeem"); n != 0 {
			t.Errorf("a reload redeemed %d times", n)
		}
	}
}

func TestGiftClosedGateIsUnavailableNot404(t *testing.T) {
	wh := newWebhook(t, map[string]string{"/pass/peek": activePeek})
	w, _ := do(t, newEngine(t, &Gifts{}, &fakes{}), viewer(), "/gift/"+giftCode, nil, "")
	wantPage(t, w, "view=refused reason=unavailable")
	if n := wh.total(); n != 0 {
		t.Errorf("a closed gate asked the webhook %d times", n)
	}
}
