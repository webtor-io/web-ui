package nextstep

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/handlers/session"
)

// A new browser's first page already has its bucket: the session id exists
// before the first save (csrf salt -> RediStore.Save sets it), provided the
// middleware runs after the session one. The second page, with the cookie the
// first set, keeps the bucket. With no split (share 0, k == nil) the bucket is
// still there: the series before the A/A week and after a rollback.
func TestFirstRequestHasItsBucket(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	for pct, want := range map[string]string{"100": ArmControl, "0": ArmTreatment} {
		args := []string{"--secret", "0123456789abcdef0123456789abcdef", "--domain", "https://webtor.io",
			"--session-redis-host", mr.Host(), "--session-redis-port", mr.Port(),
			"--next-step-control-pct", pct, "--umami-use", "--umami-website-id", "w", "--umami-host-url", "https://u.example"}
		withContext(t, nil, args, func(c *cli.Context) {
			r := gin.New()
			if err := session.RegisterHandler(c, r, nil); err != nil {
				t.Fatal(err)
			}
			k, err := NewControl(c)
			if err != nil {
				t.Fatal(err)
			}
			if (pct == "0") != (k == nil) {
				t.Fatalf("pct %s: k = %v", pct, k)
			}
			r.Use(k.Middleware())
			r.GET("/", func(c *gin.Context) {
				a := FromContext(c.Request.Context())
				c.Header("X-Bucket", strconv.Itoa(a.Bucket))
				c.Header("X-Arm", a.Arm)
				c.Header("X-Sid", session.ID(c))
			})
			do := func(cookies []*http.Cookie) *httptest.ResponseRecorder {
				req := httptest.NewRequest("GET", "/", nil)
				for _, ck := range cookies {
					req.AddCookie(ck)
				}
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				return w
			}
			w1 := do(nil)
			b1, _ := strconv.Atoi(w1.Header().Get("X-Bucket"))
			sid := w1.Header().Get("X-Sid")
			if b1 < 0 || sid == "" || b1 != Bucket(sid) {
				t.Errorf("pct %s: first request bucket %d, sid %q", pct, b1, sid)
			}
			if got := w1.Header().Get("X-Arm"); got != want {
				t.Errorf("pct %s: arm %s, want %s", pct, got, want)
			}
			if len(w1.Result().Cookies()) == 0 {
				t.Fatalf("pct %s: no cookie set", pct)
			}
			w2 := do(w1.Result().Cookies())
			if got := w2.Header().Get("X-Bucket"); got != strconv.Itoa(b1) {
				t.Errorf("pct %s: second request bucket %s, want %d", pct, got, b1)
			}
		})
	}
}

func TestNothingAssignedIsTreatment(t *testing.T) {
	if a := FromContext(context.Background()); a != (Assignment{-1, ArmTreatment}) {
		t.Errorf("an unassigned request: %+v", a)
	}
	if a := FromContext(WithAssignment(context.Background(), Assignment{0, ArmControl})); a != (Assignment{0, ArmControl}) {
		t.Errorf("an assignment does not come back: %+v", a)
	}
	// Passing c instead of c.Request.Context() compiles; it reads the same.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	gc := &gin.Context{Request: req.WithContext(WithAssignment(req.Context(), Assignment{0, ArmControl}))}
	if a := FromContext(gc); a != (Assignment{0, ArmControl}) {
		t.Errorf("a *gin.Context: %+v", a)
	}
	if a := FromContext(&gin.Context{}); a != (Assignment{-1, ArmTreatment}) {
		t.Errorf("a *gin.Context without a request: %+v", a)
	}
}
