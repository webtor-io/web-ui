package enrich

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/urfave/cli"
	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
)

type hitMapper struct{}

func (hitMapper) GetName() string { return "hit" }

func (hitMapper) Map(_ context.Context, vc *models.VideoContent, _ models.ContentType, _ bool) (*models.VideoMetadata, error) {
	return &models.VideoMetadata{VideoID: "tt0000001", Title: vc.Title}, nil
}

// rest-api answers a banned or stoplisted hash with a 403: the row is
// Forbidden, not Error, and keeps what the last good run matched. A lifted
// ban sends no event, so a Forbidden row a day old is enriched again; an
// Error row waits for --force-error.
func TestEnrichForbiddenStatus(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef01234567"
	var banned atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/resource/"+id+"/list" {
			t.Errorf("unexpected %v", r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if banned.Load() {
			// The text the old check looked for rides in the body, which the
			// client drops: only the status can tell.
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"forbidden: rpc error: code = PermissionDenied desc = found in stoplist"}`))
			return
		}
		b, _ := json.Marshal(ra.ListResponse{Count: 1, Items: []ra.ListItem{{Type: ra.ListTypeFile,
			Name: "Movie.A.2015.1080p.mkv", PathStr: "/Movie.A.2015.1080p.mkv",
			MediaFormat: ra.Video, Size: 2 << 30}}})
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--webtor-secret=test", "--rapidapi-host="}); err != nil {
		t.Fatal(err)
	}
	db := pgtest.Start(t)
	cs := pgtest.CS(t, db)
	// A fresh client per run: ListResourceContentCached keeps a listing a minute.
	enrich := func(force bool) {
		t.Helper()
		e := &Enricher{pg: cs, api: api.New(cli.NewContext(cli.NewApp(), fs, nil), srv.Client()), mappers: []MetadataMapper{hitMapper{}}}
		if err := e.Enrich(context.Background(), id, force, ""); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	check := func(phase string, want models.MediaInfoStatus) {
		t.Helper()
		var mi models.MediaInfo
		if err := db.Model(&mi).Where("resource_id = ?", id).Select(); err != nil {
			t.Fatal(err)
		}
		if got := models.MediaInfoStatus(mi.Status); got != want {
			t.Errorf("%s: status %v, want %v", phase, got, want)
		} else if got == models.MediaInfoStatusForbidden && mi.Error != nil {
			t.Errorf("%s: error %q on a Forbidden row", phase, *mi.Error)
		}
		if mv, err := models.GetMoviesByResourceID(ctx, db, id); err != nil || len(mv) != 1 {
			t.Errorf("%s: %d movies, %v; want the one matched", phase, len(mv), err)
		}
	}
	age := func() { // the trigger rewrites updated_at on UPDATE; age it past the 24h expire
		t.Helper()
		for _, q := range []string{
			`ALTER TABLE media_info DISABLE TRIGGER trg_set_updated_at`,
			`UPDATE media_info SET updated_at = now() - interval '25 hours' WHERE resource_id = '` + id + `'`,
			`ALTER TABLE media_info ENABLE TRIGGER trg_set_updated_at`,
		} {
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	}

	enrich(false)
	check("first enrich", models.MediaInfoStatusDone)

	banned.Store(true)
	age()
	enrich(false) // the daily refresh while banned
	check("banned", models.MediaInfoStatusForbidden)

	banned.Store(false)
	age()
	enrich(false)
	check("after unban", models.MediaInfoStatusDone)

	// enrich --force skips the claim (nothing written until the final update,
	// from a fresh struct): the same status mapping.
	banned.Store(true)
	enrich(true)
	check("banned, forced", models.MediaInfoStatusForbidden)

	// Error stays manual: an aged Error row is not taken.
	if _, err := db.Exec(`UPDATE media_info SET status = ? WHERE resource_id = ?`, int16(models.MediaInfoStatusError), id); err != nil {
		t.Fatal(err)
	}
	age()
	if got, err := models.TryInsertOrLockMediaInfo(ctx, db, id, 0, false); err != nil || got != nil {
		t.Errorf("an Error row was taken: %+v, %v", got, err)
	}
}
