package session

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

// The demo token names the resource its load got for a demo example and the
// example's key; it holds for OwnAddTTL, for that resource, under the
// session secret, and a token of another purpose is not one.
func TestDemoToken(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef01234567"
	now := time.Now()
	tok, err := SignDemo("s", h, "k1", now)
	if err != nil {
		t.Fatal(err)
	}
	if key, err := CheckDemo("s", tok, strings.ToUpper(h), now.Add(9*time.Minute)); err != nil || key != "k1" {
		t.Errorf("valid token: key %q, %v", key, err)
	}
	own, err := SignOwnAdd("s", "k1", h, now)
	if err != nil {
		t.Fatal(err)
	}
	noKey, err := SignToken("s", demoAudience, h, OwnAddTTL, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	forever, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": h, "aud": demoAudience, "example": "k1", "iat": now.Unix(),
	}).SignedString([]byte("s"))
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{"own add": own, "no example": noKey, "no expiry": forever} {
		if _, err := CheckDemo("s", raw, h, now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, err := range map[string]error{
		"another id":     second(CheckDemo("s", tok, "fedcba9876543210fedcba9876543210fedcba98", now)),
		"another secret": second(CheckDemo("s2", tok, h, now)),
		"now+11m":        second(CheckDemo("s", tok, h, now.Add(11*time.Minute))),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func second(_ string, err error) error { return err }

// The page records a valid token's example for its resource in the session,
// and only then; the session keeps the last demoKept such adds.
func TestDemoAddFromToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test secret"))))
	now := time.Now()
	r.GET("/add/:id", func(c *gin.Context) {
		c.String(http.StatusOK, "%v", AddDemoFromToken(c, "s", c.Query(DemoParam), c.Param("id"), now))
	})
	r.GET("/keys/:id", func(c *gin.Context) { c.String(http.StatusOK, strings.Join(DemoKeys(c, c.Param("id")), ",")) })
	cookie := ""
	get := func(path string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		for _, c := range w.Result().Cookies() {
			if c.Name == "session" {
				cookie = c.Name + "=" + c.Value
			}
		}
		return w.Body.String()
	}
	id := func(i int) string { return strings.Repeat("0", 39) + string(rune('a'+i)) }
	sign := func(i int, key string) string {
		tok, err := SignDemo("s", id(i), key, now)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	forged, _ := SignDemo("s2", id(0), "k0", now)
	if got := get("/add/" + id(0) + "?demo=" + forged); got != "false" {
		t.Errorf("forged token: added %s", got)
	}
	if got := get("/add/" + id(1) + "?demo=" + sign(0, "k0")); got != "false" {
		t.Errorf("another resource's token: added %s", got)
	}
	if got := get("/keys/" + id(0)); got != "" {
		t.Errorf("after refused tokens: keys %q", got)
	}
	if got := get("/add/" + id(0) + "?demo=" + sign(0, "k0")); got != "true" {
		t.Fatalf("valid token: added %s", got)
	}
	get("/add/" + id(0) + "?demo=" + sign(0, "k0"))
	if got := get("/keys/" + strings.ToUpper(id(0))); got != "k0" {
		t.Errorf("keys %q, want k0 once", got)
	}
	if got := get("/keys/" + id(1)); got != "" {
		t.Errorf("another resource: keys %q", got)
	}
	for i := 1; i <= demoKept; i++ {
		get("/add/" + id(i) + "?demo=" + sign(i, "k"))
	}
	if got := get("/keys/" + id(0)); got != "" {
		t.Errorf("after %d more adds the first is kept: %q", demoKept, got)
	}
	if got := get("/keys/" + id(demoKept)); got != "k" {
		t.Errorf("the last add: keys %q", got)
	}
}
