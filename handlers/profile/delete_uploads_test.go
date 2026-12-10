package profile

import (
	"context"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/uploads"
)

// deleteRestAPI is a rest-api that answers DELETE /internal/uploads/<id>
// with answers[id] and keeps the requests in the order they came.
type deleteRestAPI struct {
	mu   sync.Mutex
	reqs []string
}

func (f *deleteRestAPI) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.reqs...)
}

// restAPIDeleting is a client of such a rest-api, from the api and uploads
// flags with UPLOAD_URL empty: the step does not depend on it. args come
// last and win.
func restAPIDeleting(t *testing.T, answers map[string]int, args ...string) (*api.Api, *deleteRestAPI) {
	t.Helper()
	f := &deleteRestAPI{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.reqs = append(f.reqs, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		status, ok := answers[strings.TrimPrefix(r.URL.Path, "/internal/uploads/")]
		if r.Method != http.MethodDelete || !ok {
			t.Errorf("rest-api got %s %s, want DELETE of a reserved upload", r.Method, r.URL.Path)
			status = http.StatusNotFound
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, fl := range uploads.RegisterFlags(api.RegisterFlags(nil)) {
		fl.Apply(fs)
	}
	if err := fs.Parse(append([]string{"--upload-url=", "--webtor-secret=test", "--rapidapi-host=", "--rapidapi-key=",
		"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port()}, args...)); err != nil {
		t.Fatal(err)
	}
	return api.New(cli.NewContext(cli.NewApp(), fs, nil), srv.Client()), f
}

// entries are the hook's lines with message msg.
func entries(hook *logtest.Hook, msg string) []log.Entry {
	var out []log.Entry
	for _, e := range hook.AllEntries() {
		if e.Message == msg {
			out = append(out, *e)
		}
	}
	return out
}

func TestDeleteAccountUploads(t *testing.T) {
	db := pgtest.Start(t)
	hook := logtest.NewGlobal()
	// A < B < C, inserted in that order: UploadReserveIDs has no ORDER BY,
	// and B stands in the middle by the heap and by the primary key alike.
	const prefix = "9c5db5752b7c0"
	idA, idB, idC := prefix+strings.Repeat("1", 27), prefix+strings.Repeat("2", 27), prefix+strings.Repeat("3", 27)
	const (
		deleted = "account deletion: uploads deleted on the seeder"
		off     = "account deletion: upload calls are off, the account's uploads stay on the seeder until the cleaner"
	)
	cases := []struct {
		name    string
		ids     []string
		answers map[string]int
		args    []string
		check   func(t *testing.T, err error, reqs []string, hash string)
	}{
		{"204 and 410", []string{idA, idB}, map[string]int{idA: http.StatusNoContent, idB: http.StatusGone}, nil,
			func(t *testing.T, err error, reqs []string, hash string) {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				want := map[string]bool{"DELETE /internal/uploads/" + idA: true, "DELETE /internal/uploads/" + idB: true}
				if len(reqs) != 2 || !want[reqs[0]] || !want[reqs[1]] || reqs[0] == reqs[1] {
					t.Fatalf("requests %v, want DELETE of A and of B", reqs)
				}
				es := entries(hook, deleted)
				if len(es) != 1 || es[0].Level != log.InfoLevel || es[0].Data["tombstoned"] != 1 || es[0].Data["gone"] != 1 || es[0].Data["user_hash"] != hash {
					t.Fatalf("lines %+v, want one Info with tombstoned 1, gone 1 and the user hash", es)
				}
			}},
		{"502 stops at that upload", []string{idA, idB, idC},
			map[string]int{idA: http.StatusNoContent, idB: http.StatusBadGateway, idC: http.StatusNoContent}, nil,
			func(t *testing.T, err error, reqs []string, _ string) {
				var ce *api.UploadCallError
				if !errors.As(err, &ce) || ce.Status != http.StatusBadGateway {
					t.Fatalf("err = %v, want rest-api's 502", err)
				}
				if len(reqs) == 0 || reqs[len(reqs)-1] != "DELETE /internal/uploads/"+idB {
					t.Fatalf("requests %v: a request after B, or none to B", reqs)
				}
				if es := entries(hook, deleted); len(es) != 0 {
					t.Fatalf("lines %+v, want no Info", es)
				}
			}},
		{"upload calls off", []string{idA, idB}, map[string]int{}, []string{"--webtor-secret="},
			func(t *testing.T, err error, reqs []string, hash string) {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				if len(reqs) != 0 {
					t.Fatalf("requests %v, want none", reqs)
				}
				es := entries(hook, off)
				if len(es) != 1 || es[0].Level != log.WarnLevel || es[0].Data["uploads"] != 2 || es[0].Data["user_hash"] != hash {
					t.Fatalf("lines %+v, want one Warn with uploads 2 and the user hash", es)
				}
			}},
		{"no uploads", nil, map[string]int{}, nil,
			func(t *testing.T, err error, reqs []string, _ string) {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				if len(reqs) != 0 {
					t.Fatalf("requests %v, want none", reqs)
				}
				for _, e := range hook.AllEntries() {
					if e.Level <= log.InfoLevel {
						t.Fatalf("line %q at %v, want neither Info nor Warn", e.Message, e.Level)
					}
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			userID := newAccount(t, db)
			for _, id := range c.ids {
				if _, err := db.Exec(`INSERT INTO upload_reserve (user_id, resource_id) VALUES (?, ?)`, userID, id); err != nil {
					t.Fatal(err)
				}
			}
			a, f := restAPIDeleting(t, c.answers, c.args...)
			hook.Reset()
			err := deleteAccountUploads(context.Background(), a, db, userID)
			c.check(t, err, f.requests(), auth.LogHash(userID))
		})
	}
}
