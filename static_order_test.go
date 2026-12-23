package main

import (
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/urfave/cli"

	sta "github.com/webtor-io/web-ui/handlers/static"
)

// gin applies Use() only to the routes registered after it, so which
// middleware a static file goes through is decided by nothing but the order
// of the calls in serve(). Pin that order: behind the host rewrites (on the
// S3 and API hosts the path belongs to them), ahead of every middleware that
// needs a dependency. On 2026-10-05 the files sat behind the claims middleware
// and /assets and the manifest answered 503 for the five minutes
// claims-provider could not reach Postgres.
func TestStaticIsRegisteredBeforeDependentMiddleware(t *testing.T) {
	pos := callPositions(t, "serve.go", "serve")
	static := pos["sta.RegisterHandler"]
	if static == 0 {
		t.Fatal("serve no longer calls sta.RegisterHandler")
	}
	for _, rewrite := range []string{"s3svc.RegisterHostMiddleware", "libapi.RegisterHostMiddleware"} {
		if p := pos[rewrite]; p == 0 || p > static {
			t.Errorf("%s must be registered before the static files", rewrite)
		}
	}
	for _, dep := range []string{
		"sess.RegisterHandler", // session, CSRF: Redis
		"a.RegisterHandler",    // SuperTokens, user row: Postgres
		"uc.RegisterHandler",   // claims-provider: Postgres
		"sapi.RegisterHandler", // reads the claims above
	} {
		if p := pos[dep]; p == 0 || p < static {
			t.Errorf("%s is registered before the static files; they would go through it", dep)
		}
	}
}

// What that order buys, on the real static routes: behind them a middleware
// that fails every request, as claims did on 2026-10-05, and the page route
// that owns every other top-level path. The files answer, the page does not.
func TestStaticAnswersWhileADependencyFails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	assets := t.TempDir()
	for _, f := range []string{"app.css", "night/manifest.webmanifest"} {
		p := filepath.Join(assets, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range sta.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"-" + sta.AssetsPathFlag, assets}); err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	if err := sta.RegisterHandler(cli.NewContext(nil, fs, nil), r); err != nil {
		t.Fatal(err)
	}
	r.Use(func(c *gin.Context) { c.AbortWithStatus(http.StatusServiceUnavailable) })
	r.GET("/:resource_id", func(c *gin.Context) { c.Status(http.StatusOK) })

	for path, want := range map[string]int{
		"/assets/app.css":       http.StatusOK,
		"/manifest.webmanifest": http.StatusOK,
		"/robots.txt":           http.StatusOK, // pub/
		"/pub/llms.txt":         http.StatusOK,
		"/0123456789abcdef0123456789abcdef01234567": http.StatusServiceUnavailable,
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != want {
			t.Errorf("%s: %d, want %d", path, w.Code, want)
		}
	}
}

// callPositions maps "pkg.Func" (or "recv.Method") to the offset of its first
// call inside the named function of file.
func callPositions(t *testing.T, file, fn string) map[string]token.Pos {
	t.Helper()
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	pos := map[string]token.Pos{}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != fn {
			continue
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); ok {
				k := x.Name + "." + sel.Sel.Name
				if _, seen := pos[k]; !seen {
					pos[k] = call.Pos()
				}
			}
			return true
		})
	}
	return pos
}

// The bucket is read from the session's id: mounted before the session
// middleware, every new browser's first page has none. Right after it, ahead
// of everything that renders a page.
func TestNextStepControlComesRightAfterTheSession(t *testing.T) {
	pos := callPositions(t, "serve.go", "serve")
	mw := pos["nsc.Middleware"]
	if mw == 0 || mw < pos["sess.RegisterHandler"] || mw > pos["a.RegisterHandler"] {
		t.Errorf("nsc.Middleware at %v; want after sess.RegisterHandler (%v), before a.RegisterHandler (%v)",
			mw, pos["sess.RegisterHandler"], pos["a.RegisterHandler"])
	}
}

// A guest is offered "Save" only where the guest library takes writes, not
// merely where its store exists.
func TestOnboardingGetsTheGuestWriteGate(t *testing.T) {
	pos := callPositions(t, "serve.go", "serve")
	gate := pos["guest.Writes"]
	if gate == 0 || gate < pos["onboarding.New"] || gate > pos["w.OnboardingMiddleware"] {
		t.Errorf("guest.Writes at %v; want it among the arguments of onboarding.New (%v)", gate, pos["onboarding.New"])
	}
}
