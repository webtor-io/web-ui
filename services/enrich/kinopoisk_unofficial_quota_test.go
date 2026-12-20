package enrich

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-pg/pg/v10"
	"github.com/urfave/cli"
	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	ku "github.com/webtor-io/web-ui/services/kinopoisk_unofficial"
)

// KPU answers a spent daily quota with 402, sometimes 429 (2026-12-20). Both
// are a miss, not an error, and leave no kinopoisk_unofficial.query row, so the
// title is searched again after the reset; any other status is still an error.
// As an error the quota put the resource in Error, which waits for
// --force-error: 5,485 resources by that day.
func TestKinopoiskUnofficialQuotaIsAMiss(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef01234567"
	var search, film atomic.Int32
	// rest-api and KPU on one fake server: both clients take a host and port.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/resource/"+id+"/list":
			b, _ := json.Marshal(ra.ListResponse{Count: 1, Items: []ra.ListItem{{Type: ra.ListTypeFile,
				Name: "Movie.A.2015.1080p.mkv", PathStr: "/Movie.A.2015.1080p.mkv",
				MediaFormat: ra.Video, Size: 2 << 30}}})
			_, _ = w.Write(b)
		case r.URL.Path == "/api/v2.1/films/search-by-keyword":
			w.WriteHeader(int(search.Load()))
			_, _ = w.Write([]byte(`{"films":[{"filmId":1}]}`))
		case strings.HasPrefix(r.URL.Path, "/api/v2.2/films/"):
			w.WriteHeader(int(film.Load()))
			_, _ = w.Write([]byte(`{"kinopoiskId":1,"nameEn":"Movie A","year":2015}`))
		default:
			t.Errorf("unexpected %v", r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range ku.RegisterFlags(api.RegisterFlags(nil)) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--webtor-secret=test", "--rapidapi-host=",
		"--kinopoisk-unofficial-api-host=" + u.Hostname(), "--kinopoisk-unofficial-api-port=" + u.Port(),
		"--kinopoisk-unofficial-api-secure=false", "--kinopoisk-unofficial-api-key=test"}); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	db := pgtest.Start(t)
	pgc := pgtest.CS(t, db)
	kpu := NewKinopoiskUnofficial(pgc, ku.New(c, srv.Client()))
	ctx := context.Background()
	year := int16(2015)
	vc := &models.VideoContent{Title: "Movie A", Year: &year}
	queryRows := func() int {
		t.Helper()
		var n int
		if _, err := db.QueryOne(pg.Scan(&n), "SELECT count(*) FROM kinopoisk_unofficial.query"); err != nil {
			t.Fatal(err)
		}
		return n
	}

	for _, tc := range []struct {
		name         string
		search, film int32
		miss         bool
	}{
		{"search 402", 402, 200, true},
		{"search 429", 429, 200, true},
		{"film 402", 200, 402, true},
		{"film 429", 200, 429, true},
		{"search 500", 500, 200, false},
		{"film 500", 200, 500, false},
	} {
		search.Store(tc.search)
		film.Store(tc.film)
		check := func(call string, md *models.VideoMetadata, err error) {
			t.Helper()
			if tc.miss && (md != nil || err != nil) {
				t.Errorf("%s, %s: %+v, %v; want a miss", tc.name, call, md, err)
			}
			if !tc.miss && err == nil {
				t.Errorf("%s, %s: no error", tc.name, call)
			}
		}
		md, err := kpu.Map(ctx, vc, models.ContentTypeMovie, false)
		check("Map", md, err)
		if tc.search == 200 { // MapByID asks only for the film
			md, err = kpu.MapByID(ctx, "kp1", models.ContentTypeMovie, false)
			check("MapByID", md, err)
		}
		if n := queryRows(); n != 0 {
			t.Fatalf("%s: %d kinopoisk_unofficial.query rows; a cached miss hides the title until --force", tc.name, n)
		}
	}

	// A resource whose only mapper is out of quota ends Done, not Error.
	search.Store(http.StatusPaymentRequired)
	e := &Enricher{pg: pgc, api: api.New(c, srv.Client()), mappers: []MetadataMapper{kpu}}
	if err := e.Enrich(ctx, id, false, ""); err != nil {
		t.Fatal(err)
	}
	var mi models.MediaInfo
	if err := db.Model(&mi).Where("resource_id = ?", id).Select(); err != nil {
		t.Fatal(err)
	}
	if got := models.MediaInfoStatus(mi.Status); got != models.MediaInfoStatusDone {
		msg := ""
		if mi.Error != nil {
			msg = *mi.Error
		}
		t.Errorf("Enrich with KPU out of quota: status %v (%s), want Done", got, msg)
	}

	// After the reset the same title is asked again and cached: the checks
	// above count rows that a successful search does write.
	search.Store(http.StatusOK)
	film.Store(http.StatusOK)
	if md, err := kpu.Map(ctx, vc, models.ContentTypeMovie, false); md == nil || err != nil {
		t.Fatalf("after the reset: %+v, %v", md, err)
	}
	if n := queryRows(); n != 1 {
		t.Errorf("after the reset: %d kinopoisk_unofficial.query rows, want 1", n)
	}
}
