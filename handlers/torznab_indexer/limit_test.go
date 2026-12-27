package torznab_indexer

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/torznab"
)

// An account has probeBurst caps probes, by the refresh button or the form.
// Past them the indexer is not asked; the other accounts are not touched.
func TestCapsProbesAreLimitedPerAccount(t *testing.T) {
	var probed atomic.Int32
	indexer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		probed.Add(1)
		_, _ = w.Write([]byte(`<?xml version="1.0"?><caps><server title="Jackett"/><limits max="100" default="50"/>` +
			`<searching><search available="yes" supportedParams="q"/><movie-search available="yes" supportedParams="q,imdbid"/></searching>` +
			`<categories><category id="2000" name="Movies"/></categories></caps>`))
	}))
	t.Cleanup(indexer.Close)

	db := pgtest.Start(t)
	users := map[string]*models.User{}
	paid := claimstest.Free()
	paid.Context.Tier.Id = 1 // no cap on how many it may save
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), auth.UserContext{}, users[c.GetHeader("X-User")])
		c.Request = c.Request.WithContext(context.WithValue(ctx, claims.Context{}, paid))
	})
	noFlags := cli.NewContext(cli.NewApp(), flag.NewFlagSet("test", flag.ContinueOnError), nil)
	validator := torznab.NewValidator(torznab.NewWithOptions(torznab.Options{AllowPrivateNetwork: true}))
	if err := RegisterHandler(noFlags, validator, r, pgtest.CS(t, db), nil); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"script@example.com", "viewer@example.com"} {
		u := &models.User{Email: email}
		if _, err := db.QueryOne(pg.Scan(&u.UserID), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, email); err != nil {
			t.Fatal(err)
		}
		users[email] = u
	}
	post := func(user, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/torznab/indexer"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-User", user)
		req.Header.Set("X-Return-Url", "/profile")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	add := func(user, feed string) *httptest.ResponseRecorder {
		return post(user, "/add", "api_key=k&url="+url.QueryEscape(indexer.URL+feed))
	}

	const script, viewer = "script@example.com", "viewer@example.com"
	if w := add(script, "/one"); !strings.Contains(w.Header().Get("Location"), "status=success") {
		t.Fatalf("the first indexer: %d Location %q", w.Code, w.Header().Get("Location"))
	}
	saved, err := models.GetAllUserTorznabIndexers(context.Background(), db, users[script].UserID)
	if err != nil || len(saved) != 1 {
		t.Fatalf("%d indexers saved (%v), want 1", len(saved), err)
	}
	refresh := "/" + saved[0].ID.String() + "/refresh-caps"
	for i := range probeBurst - 1 {
		if w := post(script, refresh, ""); w.Code != http.StatusOK {
			t.Fatalf("refresh %d of the burst: %d %s", i+1, w.Code, w.Body)
		}
	}
	asked := probed.Load()
	w := post(script, refresh, "")
	// Less than the full wait on a slow machine: a part of a token is back.
	retry, _ := strconv.Atoi(w.Header().Get("Retry-After"))
	if w.Code != http.StatusTooManyRequests || retry < 1 || retry > 10 || !strings.Contains(w.Body.String(), `"error"`) {
		t.Errorf("a refresh past the burst: %d, Retry-After %q, body %s; want 429, up to 10 and an error", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	if w := add(script, "/two"); !strings.Contains(w.Header().Get("Location"), "err=error.source_rate") {
		t.Errorf("the form past the burst: %d Location %q, want err=error.source_rate", w.Code, w.Header().Get("Location"))
	}
	if n := probed.Load(); n != asked {
		t.Errorf("the indexer was asked %d more times past the burst", n-asked)
	}
	if w := add(viewer, "/one"); !strings.Contains(w.Header().Get("Location"), "status=success") {
		t.Errorf("another account: %d Location %q, want a success", w.Code, w.Header().Get("Location"))
	}
}
