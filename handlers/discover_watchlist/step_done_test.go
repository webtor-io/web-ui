package discover_watchlist

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/onboarding"
	"github.com/webtor-io/web-ui/services/web"
)

// Only the save that finishes the checklist's watchlist step says step_done.
func TestAddSaysTheStepIsDoneOnce(t *testing.T) {
	db := pgtest.Start(t)
	var id uuid.UUID
	if _, err := db.QueryOne(pg.Scan(&id), `INSERT INTO "user" (email) VALUES ('w@example.com') RETURNING user_id`); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), auth.UserContext{}, &models.User{UserID: id, Email: "w@example.com"}))
		web.SetUserSettings(c, &models.UserSettings{UserID: id})
	}, web.OnboardingMiddleware(onboarding.New(pgtest.CS(t, db), true, nil, false)))
	RegisterHandler(r, pgtest.CS(t, db), nil)
	for i, want := range []successBody{{Added: true, StepDone: true}, {}, {Added: true}} {
		w := httptest.NewRecorder()
		video := []string{"tt1", "tt1", "tt2"}[i]
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/discover/watchlist", strings.NewReader(`{"video_id":"`+video+`","type":"movie"}`)))
		var got successBody
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Added != want.Added || got.StepDone != want.StepDone {
			t.Errorf("save %d (%s): %d %s, want added %v, step_done %v", i, video, w.Code, w.Body, want.Added, want.StepDone)
		}
	}
}
