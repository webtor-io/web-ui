package vault

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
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
	for _, f := range vault.RegisterFlags(api.RegisterFlags(nil)) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + ru.Hostname(), "--webtor-rest-api-port=" + ru.Port(),
		"--rapidapi-host=", "--rapidapi-key="}); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	h := &Handler{vault: vault.New(c, &vault.Api{}, nil, http.DefaultClient, pgtest.CS(t, db), api.New(c, http.DefaultClient))}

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
}
