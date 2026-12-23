package vault

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/onboarding"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

// A pledge refused for points in CreatePledge's transaction says
// vault.noPoints on the site, as one refused before an upload's seal does,
// never error.generic.
func TestPledgeShortOfVPSaysNoPoints(t *testing.T) {
	db := pgtest.Start(t)
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"id":"`+removeT+`","name":"n","size":1073741824,"files_count":1,"private":false}`)
	}))
	t.Cleanup(rest.Close)
	ru, _ := url.Parse(rest.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range vault.RegisterApiFlags(vault.RegisterFlags(api.RegisterFlags(nil))) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + ru.Hostname(), "--webtor-rest-api-port=" + ru.Port(),
		"--vault-service-host=" + ru.Hostname(), "--vault-service-port=" + ru.Port(),
		"--rapidapi-host=", "--rapidapi-key="}); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	h := &Handler{vault: vault.New(c, vault.NewApi(c, http.DefaultClient), nil, http.DefaultClient, pgtest.CS(t, db), api.New(c, http.DefaultClient))}

	var id uuid.UUID
	if _, err := db.QueryOne(pg.Scan(&id), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO vault.user_vp (user_id, total) VALUES (?, 0.5)`, id); err != nil {
		t.Fatal(err)
	}

	err := h.createPledge(context.Background(), removeT, &auth.User{ID: id}, &api.Claims{})
	if err == nil {
		t.Fatal("pledged with 0.5 VP for 1")
	}
	if key := web.ClassifyError(err); key != "vault.noPoints" {
		t.Errorf("createPledge = %v (%q), want vault.noPoints", err, key)
	}

	// With enough of them the pledge goes through, and the page hears that it
	// finished the checklist's Vault step.
	if _, err := db.Exec(`UPDATE vault.user_vp SET total = 5 WHERE user_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), auth.UserContext{}, &models.User{UserID: id})
		c.Request = c.Request.WithContext(context.WithValue(ctx, api.ClaimsContext{}, &api.Claims{}))
		web.SetUserSettings(c, &models.UserSettings{UserID: id})
	}, web.OnboardingMiddleware(onboarding.New(pgtest.CS(t, db), true, nil, false)))
	r.POST("/vault/pledge/add", h.addPledge)
	req := httptest.NewRequest(http.MethodPost, "/vault/pledge/add", strings.NewReader("resource_id="+removeT))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Return-Url", "/"+removeT)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	loc, _ := url.Parse(w.Header().Get("Location"))
	if q := loc.Query(); q.Get("status") != "success" || q.Get("step_done") != "1" {
		t.Errorf("pledged: %d %q, want success and step_done", w.Code, loc)
	}
}
