package stremio_addon_url

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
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
	"github.com/webtor-io/web-ui/services/stremio"
)

// An account has probeBurst manifest fetches, however it asks for them: one
// long list, the refresh button or the form. Past them nothing is fetched and
// nothing is saved; the other accounts are not touched.
func TestManifestFetchesAreLimitedPerAccount(t *testing.T) {
	var fetched atomic.Int32
	addon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetched.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"a","name":"A","description":"d","version":"1.0.0","resources":["stream"],"types":["movie"]}`))
	}))
	t.Cleanup(addon.Close)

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
	if err := RegisterHandler(noFlags, stremio.NewAddonValidator(noFlags, http.DefaultClient), r, pgtest.CS(t, db), nil); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"script@example.com", "viewer@example.com"} {
		u := &models.User{Email: email}
		if _, err := db.QueryOne(pg.Scan(&u.UserID), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, email); err != nil {
			t.Fatal(err)
		}
		users[email] = u
	}
	post := func(user, path, contentType, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/stremio/addon-url"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("X-User", user)
		req.Header.Set("X-Return-Url", "/profile")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	manifest := func(n int) string { return fmt.Sprintf("%s/%d/manifest.json", addon.URL, n) }
	add := func(user string, n int) *httptest.ResponseRecorder {
		return post(user, "/add", "application/x-www-form-urlencoded", "url="+url.QueryEscape(manifest(n)))
	}

	const script, viewer, extra = "script@example.com", "viewer@example.com", 5
	var urls []string
	for n := range probeBurst + extra {
		urls = append(urls, manifest(n))
	}
	list, err := json.Marshal(batchAddRequest{URLs: urls})
	if err != nil {
		t.Fatal(err)
	}
	var got batchAddResponse
	w := post(script, "/batch-add", "application/json", string(list))
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Added != probeBurst || got.Skipped != extra {
		t.Fatalf("the list: %d %s (%v), want %d added and %d skipped", w.Code, w.Body, err, probeBurst, extra)
	}
	saved, err := models.GetAllUserStremioAddonUrls(context.Background(), db, users[script].UserID)
	if err != nil || len(saved) != probeBurst {
		t.Fatalf("%d addons saved (%v), want %d", len(saved), err, probeBurst)
	}

	w = post(script, "/"+saved[0].ID.String()+"/refresh-snapshot", "application/json", "")
	// Less than the full wait on a slow machine: a part of a token is back.
	retry, _ := strconv.Atoi(w.Header().Get("Retry-After"))
	if w.Code != http.StatusTooManyRequests || retry < 1 || retry > 10 || !strings.Contains(w.Body.String(), `"error"`) {
		t.Errorf("a refresh past the burst: %d, Retry-After %q, body %s; want 429, up to 10 and an error", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	if w := add(script, probeBurst); !strings.Contains(w.Header().Get("Location"), "err=error.source_rate") {
		t.Errorf("the form past the burst: %d Location %q, want err=error.source_rate", w.Code, w.Header().Get("Location"))
	}
	if n := fetched.Load(); n != probeBurst {
		t.Errorf("%d manifests fetched, want %d", n, probeBurst)
	}
	if w := add(viewer, 0); !strings.Contains(w.Header().Get("Location"), "status=success") {
		t.Errorf("another account: %d Location %q, want a success", w.Code, w.Header().Get("Location"))
	}
}
