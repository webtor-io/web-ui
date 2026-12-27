package watch_history

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
)

// The cross on a Continue watching card: the resource leaves the ribbon whole,
// a series with its watched episodes too, or the ribbon would offer the next
// one. Other resources and other viewers keep theirs.
func TestRemoveFromContinueWatching(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	series, movie := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, id := range []string{series, movie} {
		exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'n', 3, 1)`, id)
	}
	exec(`INSERT INTO media_info (resource_id, status) VALUES (?, 1)`, series)
	exec(`INSERT INTO series (resource_id, title) VALUES (?, 's')`, series)
	for i, path := range []string{"/e1.mkv", "/e2.mkv", "/e3.mkv"} {
		exec(`INSERT INTO episode (series_id, resource_id, season, episode, path) SELECT series_id, resource_id, 1, ?, ? FROM series`, i+1, path)
	}
	account := func(email string) *models.User {
		t.Helper()
		u := &models.User{Email: email}
		if _, err := db.QueryOne(pg.Scan(&u.UserID), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, email); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO watch_history (user_id, resource_id, path, position, duration, watched) VALUES
			(?0, ?1, '/e1.mkv', 95, 100, true), (?0, ?1, '/e2.mkv', 40, 100, false), (?0, ?2, '/m.mkv', 40, 100, false)`, u.UserID, series, movie)
		return u
	}
	viewer, other := account("viewer@example.com"), account("other@example.com")
	ribbon := func(id uuid.UUID) string {
		t.Helper()
		list, err := models.GetRecentlyWatched(ctx, db, id, 10)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, wh := range list {
			ids = append(ids, wh.ResourceID[:1]+wh.Path)
		}
		return strings.Join(ids, " ")
	}
	remove := func(u *models.User, resourceID, from string) *httptest.ResponseRecorder {
		gin.SetMode(gin.TestMode)
		r := gin.New()
		RegisterHandler(r, pgtest.CS(t, db), nil)
		req := httptest.NewRequest(http.MethodPost, "/watch/remove", strings.NewReader(url.Values{"resource_id": {resourceID}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if from != "" {
			req.Header.Set("X-Return-Url", from)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), auth.UserContext{}, u)))
		return w
	}

	before := ribbon(viewer.UserID)
	if !strings.Contains(before, "a/e2.mkv") || !strings.Contains(before, "b/m.mkv") {
		t.Fatalf("the ribbon to begin with: %q", before)
	}
	for _, tc := range []struct {
		name string
		id   string
		from string
		want string // in Location
		path string
	}{
		{"no resource", "", "/ru/", "err=", "/ru/"},
		{"the series", series, "/ru/", "message=toast.removedFromContinueWatching", "/ru/"},
		{"again, without JS", series, "", "status=success", "/"},
	} {
		w := remove(viewer, tc.id, tc.from)
		to, err := url.Parse(w.Header().Get("Location"))
		if err != nil || w.Code != http.StatusFound || to.Path != tc.path || !strings.Contains(to.RawQuery, tc.want) {
			t.Errorf("%s: %d to %q, want %q with %q", tc.name, w.Code, w.Header().Get("Location"), tc.path, tc.want)
		}
	}
	if got := ribbon(viewer.UserID); got != "b/m.mkv" {
		t.Errorf("the viewer's ribbon after: %q, want the movie alone", got)
	}
	if got := ribbon(other.UserID); got != before {
		t.Errorf("the other viewer's ribbon: %q, want %q", got, before)
	}
	if w := remove(&models.User{}, movie, "/"); w.Code == http.StatusFound && strings.Contains(w.Header().Get("Location"), "status=success") {
		t.Errorf("no account: %d %q, want a refusal", w.Code, w.Header().Get("Location"))
	}
}
