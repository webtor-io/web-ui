package event

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/nats-io/nats.go"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/notification"
	"github.com/webtor-io/web-ui/services/thumbnail"
	"github.com/webtor-io/web-ui/services/thumbnail/thumbtest"
	"github.com/webtor-io/web-ui/services/uploads"
)

const (
	upload0 = "9c5db5752b7c0123456789abcdef0123456789ab" // a user's upload
	upload1 = "9c5db5752b7c1123456789abcdef0123456789ab" // home-hosted, not a user's upload
	torrent = "0123456789abcdef0123456789abcdef01234567"
)

// restCall is one request the fake rest-api got under /internal/uploads/.
type restCall struct{ method, path string }

// fakeRestAPI stands in for rest-api's /internal/uploads/, with the seeder
// behind it: it answers status there and 404, uncounted, to anything else.
type fakeRestAPI struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls []restCall
}

func startRestAPI(t *testing.T, status int) *fakeRestAPI {
	t.Helper()
	f := &fakeRestAPI{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/internal/uploads/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.mu.Lock()
		f.calls = append(f.calls, restCall{r.Method, r.URL.Path})
		f.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRestAPI) requests() []restCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// flags is a context of the api, uploads and event flags. They read the
// environment on Apply: every one that matters is given.
func flags(t *testing.T, args ...string) *cli.Context {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, fl := range RegisterFlags(uploads.RegisterFlags(api.RegisterFlags(nil))) {
		fl.Apply(fs)
	}
	if err := fs.Parse(append([]string{"--webtor-secret=test", "--rapidapi-host=", "--rapidapi-key="}, args...)); err != nil {
		t.Fatal(err)
	}
	return cli.NewContext(cli.NewApp(), fs, nil)
}

// restAPITo is the api whose rest-api is f; args come last and win.
func restAPITo(t *testing.T, f *fakeRestAPI, args ...string) *api.Api {
	t.Helper()
	u, _ := url.Parse(f.srv.URL)
	c := flags(t, append([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--webtor-key=k"}, args...)...)
	return api.New(c, f.srv.Client())
}

// pictures writes a thumbnail row of id for the content hash h, the blob of
// that content and one render of it.
func pictures(t *testing.T, db *pg.DB, store *thumbtest.Store, id, h string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO thumbnail (resource_id, path, offset_sec, source_kind, hash, format, size) VALUES (?, '/a.mkv', 300, ?, ?, 'jpg', 1)`,
		id, models.ThumbnailSourceFFmpegFrame, h); err != nil {
		t.Fatal(err)
	}
	store.Put("thumbs", h+".jpg", []byte("x"))
	store.Put("renders", thumbnail.RenderPrefix(h)+"240.jpg", []byte("x"))
}

// expectObjects reports the blob and the render of content h where they are
// not there as wanted.
func expectObjects(t *testing.T, store *thumbtest.Store, h string, there bool) {
	t.Helper()
	for _, o := range []struct{ bucket, key string }{
		{"thumbs", h + ".jpg"},
		{"renders", thumbnail.RenderPrefix(h) + "240.jpg"},
	} {
		if got := slices.Contains(store.Keys(o.bucket), o.key); got != there {
			t.Errorf("%s/%s there %v, want %v", o.bucket, o.key, got, there)
		}
	}
}

func rows(t *testing.T, db *pg.DB, table, id string) int {
	t.Helper()
	var n int
	if _, err := db.QueryOne(pg.Scan(&n), `SELECT count(*) FROM `+table+` WHERE resource_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	return n
}

// expectRows reports every table where id's rows are not there as wanted.
func expectRows(t *testing.T, db *pg.DB, id string, there bool, tables ...string) {
	t.Helper()
	for _, table := range tables {
		if n := rows(t, db, table, id); (n > 0) != there {
			t.Errorf("%s of %s: %d rows, want rows %v", table, id, n, there)
		}
	}
}

// fakeAcker records how a message was answered.
type fakeAcker struct{ calls []string }

func (f *fakeAcker) Ack(...nats.AckOpt) error {
	f.calls = append(f.calls, "Ack")
	return nil
}

func (f *fakeAcker) Nak(...nats.AckOpt) error {
	f.calls = append(f.calls, "Nak")
	return nil
}

func (f *fakeAcker) NakWithDelay(d time.Duration, _ ...nats.AckOpt) error {
	f.calls = append(f.calls, "NakWithDelay "+d.String())
	return nil
}

// A ban of an upload deletes its files on the seeder and erases its pictures
// before the rows go; until both are done the ban is retried, not before
// half a minute. A ban of anything else only clears the rows, as before.
func TestResourceBannedUpload(t *testing.T) {
	t.Run("retry", func(t *testing.T) {
		for _, c := range []struct {
			err   error
			delay time.Duration
			want  string
		}{
			{errors.New("thp 500"), resourceBannedRetry, "NakWithDelay 30s"},
			{nil, resourceBannedRetry, "Ack"},
			{errors.New("x"), 0, "Nak"},
		} {
			f := &fakeAcker{}
			if err := settle(f, c.err, c.delay); err != nil {
				t.Errorf("settle: %v", err)
			}
			if !slices.Equal(f.calls, []string{c.want}) {
				t.Errorf("error %v, delay %v: calls %v, want [%s]", c.err, c.delay, f.calls, c.want)
			}
		}
	})

	db := pgtest.Start(t)
	pgCS := pgtest.CS(t, db)
	s3, store := thumbtest.Start(t)

	for i, c := range []struct {
		name   string
		id     string
		status int
		setup  func(t *testing.T, h *Handler, f *fakeRestAPI)
		fails  bool
		calls  int
		purged bool // torrent_resource and the thumbnail row are gone
		erased bool // the blob and the render are gone
	}{
		{"upload, deleted", upload0, http.StatusNoContent, nil, false, 1, true, true},
		{"upload, rest-api below M1", upload0, http.StatusNotFound, nil, true, 1, false, false},
		{"upload, evicted", upload0, http.StatusGone, nil, false, 1, true, true},
		{"upload, seeder fails", upload0, http.StatusBadGateway, nil, true, 1, false, false},
		{"upload, rest-api unreachable", upload0, http.StatusNoContent, func(_ *testing.T, _ *Handler, f *fakeRestAPI) { f.srv.Close() }, true, 0, false, false},
		{"upload, storage fails", upload0, http.StatusNoContent, func(t *testing.T, _ *Handler, _ *fakeRestAPI) {
			store.Fail(http.MethodDelete)
			t.Cleanup(func() { store.Fail("") })
		}, true, 1, false, false},
		{"home-hosted, not an upload", upload1, http.StatusNoContent, nil, false, 0, true, false},
		{"torrent", torrent, http.StatusNoContent, nil, false, 0, true, false},
		{"upload calls off", upload0, http.StatusNoContent, func(t *testing.T, h *Handler, f *fakeRestAPI) {
			h.api = restAPITo(t, f, "--webtor-secret=")
		}, true, 0, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, q := range []string{`DELETE FROM torrent_resource WHERE resource_id = ?`, `DELETE FROM thumbnail WHERE resource_id = ?`} {
				if _, err := db.Exec(q, c.id); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'n', 0, 0)`, c.id); err != nil {
				t.Fatal(err)
			}
			hash := fmt.Sprintf("%040x", i+1) // the case's own content
			pictures(t, db, store, c.id, hash)
			f := startRestAPI(t, c.status)
			a := restAPITo(t, f)
			h := &Handler{pg: pgCS, api: a, thumb: thumbtest.Service(t, s3, pgCS, a)}
			if c.setup != nil {
				c.setup(t, h, f)
			}

			err := h.resourceBanned([]byte(`{"infohash":"` + c.id + `"}`))
			if (err != nil) != c.fails {
				t.Errorf("err = %v, want an error %v", err, c.fails)
			}
			calls := f.requests()
			if len(calls) != c.calls {
				t.Errorf("%d rest-api requests, want %d", len(calls), c.calls)
			}
			for _, call := range calls {
				if call.method != http.MethodDelete || call.path != "/internal/uploads/"+upload0 {
					t.Errorf("%s %s, want DELETE /internal/uploads/%s", call.method, call.path, upload0)
				}
			}
			expectRows(t, db, c.id, !c.purged, "torrent_resource", "thumbnail")
			expectObjects(t, store, hash, !c.erased)
		})
	}
}

// A ban of an upload needs rest-api, not the browser's address: with
// UPLOAD_URL empty — browser uploads off — the handler serve builds still
// deletes the upload through rest-api before the rows go (plan §4.1).
func TestResourceBannedWithoutUploadURL(t *testing.T) {
	db := pgtest.Start(t)
	pgCS := pgtest.CS(t, db)
	s3, _ := thumbtest.Start(t)
	f := startRestAPI(t, http.StatusNoContent)
	u, _ := url.Parse(f.srv.URL)
	c := flags(t, "--upload-url=", "--use-event-handler=true", "--webtor-key=k",
		"--webtor-rest-api-host="+u.Hostname(), "--webtor-rest-api-port="+u.Port())
	if uploads.Enabled(c) {
		t.Fatal("browser uploads are on")
	}
	a := api.New(c, f.srv.Client())
	h := New(c, nil, pgCS, nil, nil, nil, notification.Billing{}, nil, nil, a, thumbtest.Service(t, s3, pgCS, a))
	if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'n', 0, 0)`, upload0); err != nil {
		t.Fatal(err)
	}
	if err := h.resourceBanned([]byte(`{"infohash":"` + upload0 + `"}`)); err != nil {
		t.Fatalf("resourceBanned: %v", err)
	}
	if calls := f.requests(); len(calls) != 1 || calls[0].method != http.MethodDelete || calls[0].path != "/internal/uploads/"+upload0 {
		t.Errorf("rest-api got %v, want one DELETE /internal/uploads/%s", calls, upload0)
	}
	expectRows(t, db, upload0, false, "torrent_resource")
}
