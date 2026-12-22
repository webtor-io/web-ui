package scripts

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gin-contrib/multitemplate"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/enrich"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/job"
	tpl "github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/thumbnail/thumbtest"
	"github.com/webtor-io/web-ui/services/web"
)

// A stream's start hands the probed length and the played file to the length
// check (enrich.CheckDuration): a film of 100 minutes keeps the link of a file
// that long and loses a shorter one's. A failed probe checks nothing, and a
// start without an enricher goes on. The start does not wait for the check,
// the resource's own picture does: the check may take the poster away.
func TestStreamChecksDuration(t *testing.T) {
	const id, file, entry = "00000000000000000000000000000000000002a1", "/Quiet Ferry 2001.mp4", "tt9000921"
	var probe string                 // ffprobe's duration; "" fails the probe
	listed := make(chan struct{}, 1) // the thumbnail service asked for the files
	srv := httptest.NewServer(nil)
	defer srv.Close()
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/resource/"+id:
			_, _ = fmt.Fprintf(w, `{"id":%q,"name":"Quiet Ferry 2001"}`, id)
		case r.URL.Path == "/resource/"+id+"/export/i1":
			_, _ = fmt.Fprintf(w, `{"source":{"id":"i1","name":"f.mp4","path":%q,"type":"file","size":734003200,"media_format":"video"},
				"exports":{"download":{"url":"%[2]s/f.mp4?token=t"},"stream":{"url":"%[2]s/f.mp4~vod/index.m3u8","meta":{"cache":true},"tag":{}}}}`, file, srv.URL)
		case r.URL.Path == "/resource/"+id+"/list":
			listed <- struct{}{}
			_, _ = w.Write([]byte(`{"items":[],"items_count":0}`))
		case r.URL.Path == "/f.mp4~cp" && probe != "":
			_, _ = fmt.Fprintf(w, `{"format":{"duration":%q}}`, probe)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	u, _ := url.Parse(srv.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--use-internal-torrent-http-proxy=false", "--webtor-secret=test", "--webtor-key=k", "--rapidapi-host=", "--rapidapi-key="}); err != nil {
		t.Fatal(err)
	}

	db := pgtest.Start(t)
	if _, err := db.Exec(`INSERT INTO media_info (resource_id, status) VALUES (?, 1)`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO tmdb.info (tmdb_id, type, imdb_id, title, metadata) VALUES (921, 1, ?, 'x', '{"runtime": 100}')`, entry); err != nil {
		t.Fatal(err)
	}
	mdID, err := models.UpsertMovieMetadata(context.Background(), db, &models.VideoMetadata{VideoID: entry, Title: "Quiet Ferry", PosterURL: "https://image.example/p.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO movie (resource_id, title, path, movie_metadata_id) VALUES (?, 'Quiet Ferry', ?, ?)`, id, file, mdID); err != nil {
		t.Fatal(err)
	}
	en := enrich.NewEnricher(pgtest.CS(t, db), nil, nil, nil, nil)

	loc := i18n.New(os.DirFS("../../locales"))
	dir := t.TempDir()
	p := filepath.Join(dir, "templates/views/action/stream_video.html")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{{ define "main" }}player{{ end }}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	s := &ActionScript{
		api:  api.New(cli.NewContext(cli.NewApp(), fs, nil), http.DefaultClient),
		tb:   tpl.NewManager[*web.Context](multitemplate.NewRenderer()).MustRegisterViews("action/*"),
		c:    &web.Context{Lang: "en", ApiClaims: &api.Claims{}},
		i18n: loc,
	}
	for _, tc := range []struct {
		name, probe string
		enricher    *enrich.Enricher
		linked      bool
	}{
		{"no enricher", "1800.000000", nil, true},
		{"a failed probe", "", en, true},
		{"the film's length", "5700.500000", en, true},
		{"another length", "1800.000000", en, false},
	} {
		probe, s.enricher = tc.probe, tc.enricher
		release := func() {}
		if !tc.linked {
			// Hold the check, past the start.
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(`LOCK TABLE tmdb.info IN ACCESS EXCLUSIVE MODE`); err != nil {
				t.Fatal(err)
			}
			release = sync.OnceFunc(func() { _ = tx.Rollback() })
			defer time.AfterFunc(5*time.Second, release).Stop()
			s3, _ := thumbtest.Start(t)
			s.thumbnail = thumbtest.Service(t, s3, pgtest.CS(t, db), s.api)
		}
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		j := job.New(ctx, "t", "test", nil, &job.NilStorage{}, false, nil)
		if err := s.streamVideo(ctx, j, s.c, id, "i1", &models.StreamSettings{}, &models.VideoStreamUserData{}, nil); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		cancel()
		if d := time.Since(start); d > 4*time.Second {
			t.Errorf("%s: started after %v", tc.name, d)
		}
		time.Sleep(100 * time.Millisecond) // a picture that does not wait looks at the poster here
		release()
		en.Wait()
		ref, err := models.ResolveVideoFromResourcePath(context.Background(), db, id, file)
		if err != nil || (ref != nil) != tc.linked {
			t.Errorf("%s: linked to %+v, %v; want linked %v", tc.name, ref, err, tc.linked)
		}
	}
	select {
	case <-listed:
	case <-time.After(5 * time.Second):
		t.Error("no picture of its own for a film that lost its poster")
	}
}
