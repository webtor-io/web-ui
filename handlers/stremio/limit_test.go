package stremio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/redis/go-redis/v9"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	at "github.com/webtor-io/web-ui/services/access_token"
	"github.com/webtor-io/web-ui/services/auth"
	ci "github.com/webtor-io/web-ui/services/cache_index"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	lr "github.com/webtor-io/web-ui/services/link_resolver"
	"github.com/webtor-io/web-ui/services/stremio"
)

// The routes as RegisterHandler mounts them: an account gets streamBurst stream
// lists in a row and then a 429 that says when to come back; its library and
// the other accounts are not touched.
func TestStreamListsAreLimitedPerAccount(t *testing.T) {
	db := pgtest.Start(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	gin.SetMode(gin.TestMode)
	r := gin.New()
	users := map[string]*models.User{}
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), auth.UserContext{}, users[c.Query("token")])
		c.Request = c.Request.WithContext(context.WithValue(ctx, claims.Context{}, claimstest.Free()))
	})
	c, pgc := configured(t), pgtest.CS(t, db)
	if err := RegisterHandler(c, r, at.New(pgc), stremio.NewBuilder(c, pgc, http.DefaultClient, nil, nil, nil, nil), pgc,
		lr.New(http.DefaultClient, pgc, nil, ci.New(c, pgc)), nil, openRewards(t, db), nil, rdb); err != nil {
		t.Fatal(err)
	}
	account := func(email string) (token string) {
		t.Helper()
		u := &models.User{Email: email}
		if _, err := db.QueryOne(pg.Scan(&u.UserID), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, email); err != nil {
			t.Fatal(err)
		}
		tok, err := models.MakeAccessToken(context.Background(), db, u.UserID, "stremio", []string{"stremio:read"})
		if err != nil {
			t.Fatal(err)
		}
		token = tok.Token.String()
		users[token] = u
		return token
	}
	get := func(path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path+"?token="+token, nil)
		req.Header.Set("Origin", "https://web.stremio.example")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	const list = "/stremio/stream/series/tt1:1:1.json"
	script, viewer := account("script@example.com"), account("viewer@example.com")
	for i := range streamBurst {
		if w := get(list, script); w.Code != http.StatusOK {
			t.Fatalf("list %d of the burst: %d, want 200", i+1, w.Code)
		}
	}
	w := get(list, script)
	// Less than the full wait on a slow machine: a part of a token is back.
	retry, _ := strconv.Atoi(w.Header().Get("Retry-After"))
	if w.Code != http.StatusTooManyRequests || retry < 1 || retry > 20 {
		t.Errorf("past the burst: %d, Retry-After %q; want 429 and up to 20", w.Code, w.Header().Get("Retry-After"))
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("the refusal has no CORS header: Stremio Web cannot read its status")
	}
	if w := get("/stremio/catalog/movie/library.json", script); w.Code != http.StatusOK {
		t.Errorf("the library of the same account: %d, want 200", w.Code)
	}
	if w := get(list, viewer); w.Code != http.StatusOK {
		t.Errorf("another account: %d, want 200", w.Code)
	}
}
