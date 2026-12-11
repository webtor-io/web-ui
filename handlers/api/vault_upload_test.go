package api

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/models/pgtest"
	restapi "github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/vault"
)

const (
	pledgeU     = "9c5db5752b7c0123456789abcdef0123456789ab" // an upload
	pledgeL     = "a71016d624820123456789abcdef0123456789ab" // a link
	pledgeLHTTP = "a71016d62482fedcba9876543210fedcba987654" // a link read over http
	pledgeLClip = "a71016d62482a5939f139a2e6119b74b34ee2998" // a clip without a strong validator
	pledgeT     = "08ada5a7a6183aae1e09d831df6748d566095a10" // a torrent
)

// pledgeEnv is the JSON API's Vault on a disposable Postgres, against fakes
// of rest-api, with the seeder behind its /internal/uploads, and the Vault
// service.
// u is an account with unlimited points and a live write token on pledgeU.
type pledgeEnv struct {
	h  *Handler
	db *pg.DB
	u  *auth.User

	mu    sync.Mutex
	seals int // PUT /internal/uploads/pledgeU rest-api got
}

// newPledgeEnv: rest-api answers pledgeU with upload, pledgeT as a public
// 1 GiB torrent, pledgeL and pledgeLHTTP as 2 GiB links read over https and
// http, pledgeLClip as a clip without a strong validator. args go after the
// rest of the command line.
func newPledgeEnv(t *testing.T, upload string, args ...string) *pledgeEnv {
	t.Helper()
	e := &pledgeEnv{db: pgtest.Start(t)}
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/uploads/"+pledgeU {
			if r.Method != http.MethodPut {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			e.mu.Lock()
			e.seals++
			e.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		switch id := strings.TrimPrefix(r.URL.Path, "/resource/"); id {
		case pledgeU:
			_, _ = io.WriteString(w, upload)
		case pledgeT:
			_, _ = fmt.Fprintf(w, `{"id":%q,"name":"n","size":1073741824,"files_count":1,"private":false}`, id)
		case pledgeL, pledgeLHTTP:
			_, _ = fmt.Fprintf(w, `{"id":%q,"name":"b.mp4","size":2147483648,"files_count":1,"link":{"kind":"direct","host":"files.example.org","secure":%t,"strong":true}}`, id, id == pledgeL)
		case pledgeLClip:
			_, _ = fmt.Fprintf(w, `{"id":%q,"name":"c.mp4","size":1048576,"files_count":1,"link":{"kind":"clip","host":"posts.example.org","secure":true,"strong":false}}`, id)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	vaultAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPut:
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	for _, s := range []*httptest.Server{rest, vaultAPI} {
		t.Cleanup(s.Close)
	}
	ru, _ := url.Parse(rest.URL)
	vu, _ := url.Parse(vaultAPI.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range append(vault.RegisterFlags(vault.RegisterApiFlags(uploads.RegisterFlags(restapi.RegisterFlags(nil)))),
		cli.BoolFlag{Name: common.LinkVaultFlag}) {
		f.Apply(fs)
	}
	// Every flag that decides where a request goes is given: they read the
	// environment on Apply.
	if err := fs.Parse(append([]string{"--webtor-rest-api-host=" + ru.Hostname(), "--webtor-rest-api-port=" + ru.Port(),
		"--upload-url=https://up.example.invalid", "--use-internal-torrent-http-proxy=false",
		"--webtor-secret=test", "--webtor-key=k", "--rapidapi-host=", "--rapidapi-key=",
		"--vault-service-host=" + vu.Hostname(), "--vault-service-port=" + vu.Port()}, args...)); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	a := restapi.New(c, http.DefaultClient)
	pgCS := pgtest.CS(t, e.db)
	v := vault.New(c, vault.NewApi(c, http.DefaultClient), nil, http.DefaultClient, pgCS, a)
	if v == nil {
		t.Fatal("Vault is off")
	}
	e.h = &Handler{api: a, vault: v}

	var id uuid.UUID
	if _, err := e.db.QueryOne(pg.Scan(&id), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
		t.Fatal(err)
	}
	e.u = &auth.User{ID: id}
	e.exec(t, `INSERT INTO vault.user_vp (user_id, total) VALUES (?, NULL)`, id)
	e.exec(t, `INSERT INTO upload_reserve (user_id, resource_id, reserved_bytes, write_until) VALUES (?, ?, 1073741824, now() + interval '10 minutes')`, id, pledgeU)
	return e
}

func (e *pledgeEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (e *pledgeEnv) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if _, err := e.db.QueryOne(pg.Scan(&n), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (e *pledgeEnv) sealed() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.seals
}

var pledgeClaims = &restapi.Claims{Uid: "76543210fedcba9876543210fedcba9876543210"}

const uploadReady = `{"id":"` + pledgeU + `","name":"n","size":1073741824,"files_count":1,"private":true,"reserved":1073741824}`

// The JSON API pledges an upload the way the site does: sealed first, the
// write token alive or not.
func TestPledgeUploadSealsAPI(t *testing.T) {
	e := newPledgeEnv(t, uploadReady)

	if p, err := e.h.createPledge(context.Background(), pledgeU, e.u, pledgeClaims); err != nil || p == nil {
		t.Fatalf("createPledge = %v, %v; want the pledge", p, err)
	}
	if n := e.sealed(); n != 1 {
		t.Errorf("the seeder got %d PUTs, want 1", n)
	}
	if n := e.count(t, `SELECT count(*) FROM vault.resource WHERE resource_id = ? AND required_vp = 1`, pledgeU); n != 1 {
		t.Errorf("%d vault.resource rows at 1 VP, want 1", n)
	}
}

// Without LINK_VAULT a link's pledge is refused by the server, through the JSON
// API as on the site, and nothing is written; an ID in upper case (the site
// does not lower it) is refused the same.
func TestPledgeLinkRefusedAPI(t *testing.T) {
	e := newPledgeEnv(t, uploadReady)
	_, err := e.h.createPledge(context.Background(), pledgeL, e.u, pledgeClaims)
	if err == nil || err.Status != http.StatusUnprocessableEntity || err.Code != libapi.CodeLinkVault {
		t.Fatalf("createPledge = %v, want 422 link_vault", err)
	}
	if _, gerr := e.h.vault.GetOrCreateResource(context.Background(), e.u, pledgeClaims, strings.ToUpper(pledgeL)); !errors.Is(gerr, vault.ErrLinkNoVault) {
		t.Errorf("upper case: %v, want ErrLinkNoVault", gerr)
	}
	if n := e.count(t, `SELECT count(*) FROM vault.resource WHERE lower(resource_id) = ?`, pledgeL); n != 0 {
		t.Errorf("%d vault.resource rows, want none", n)
	}
}

// Under LINK_VAULT a link read over https is pledged as a torrent is -- VP by
// its size, its name, no seal -- a clip without a strong validator too (owner,
// 2026-12-11: Vault copies it without resuming), and one read over http
// answers 422 link_insecure with nothing written (url-import Э3).
func TestPledgeLinkAPI(t *testing.T) {
	e := newPledgeEnv(t, uploadReady, "--"+common.LinkVaultFlag)
	if p, err := e.h.createPledge(context.Background(), pledgeL, e.u, pledgeClaims); err != nil || p == nil {
		t.Fatalf("createPledge = %v, %v; want the pledge", p, err)
	}
	if n := e.count(t, `SELECT count(*) FROM vault.resource WHERE resource_id = ? AND required_vp = 2 AND name = 'b.mp4'`, pledgeL); n != 1 {
		t.Errorf("%d rows at 2 VP named b.mp4, want 1", n)
	}
	if n := e.sealed(); n != 0 {
		t.Errorf("the seeder got %d PUTs for a link", n)
	}
	_, err := e.h.createPledge(context.Background(), pledgeLHTTP, e.u, pledgeClaims)
	if err == nil || err.Status != http.StatusUnprocessableEntity || err.Code != libapi.CodeLinkInsecure {
		t.Fatalf("createPledge(http) = %v, want 422 link_insecure", err)
	}
	if n := e.count(t, `SELECT count(*) FROM vault.resource WHERE resource_id = ?`, pledgeLHTTP); n != 0 {
		t.Errorf("%d rows for a link read over http", n)
	}
	// A clip without a strong validator through the JSON API: pledged, VP by its 1 MiB.
	if p, err := e.h.createPledge(context.Background(), pledgeLClip, e.u, pledgeClaims); err != nil || p == nil {
		t.Fatalf("createPledge(clip) = %v, %v; want the pledge", p, err)
	}
	if n := e.count(t, `SELECT count(*) FROM vault.resource WHERE resource_id = ? AND required_vp = 1.0/1024 AND name = 'c.mp4'`, pledgeLClip); n != 1 {
		t.Errorf("%d rows at 1/1024 VP named c.mp4 for a clip without a strong validator, want 1", n)
	}
}

// An upload's pledge is not removed through the API, its ID in any case:
// the upload is deleted instead. Both pledges are past their freeze, so only
// the guard can refuse. A torrent's goes as before.
func TestRemoveUploadPledgeAPI(t *testing.T) {
	e := newPledgeEnv(t, uploadReady)
	for _, id := range []string{pledgeU, pledgeT} {
		e.exec(t, `INSERT INTO vault.resource (resource_id, required_vp, funded_vp, funded, name) VALUES (?, 1, 1, true, 'n')`, id)
		e.exec(t, `INSERT INTO vault.pledge (resource_id, user_id, amount, funded, frozen_at) VALUES (?, ?, 1, true, now() - interval '2 days')`, id, e.u.ID)
	}
	pledges := func(id string) int {
		return e.count(t, `SELECT count(*) FROM vault.pledge WHERE resource_id = ? AND user_id = ?`, id, e.u.ID)
	}

	for _, id := range []string{pledgeU, strings.ToUpper(pledgeU)} {
		err := e.h.removePledge(context.Background(), id, e.u)
		if err == nil || err.Status != http.StatusConflict || err.Code != libapi.CodeConflict || !strings.Contains(err.Message, "delete the upload") {
			t.Errorf("%s: removePledge = %v, want 409 conflict saying to delete the upload", id, err)
		}
		if pledges(pledgeU) != 1 {
			t.Fatalf("%s: the upload's pledge is gone", id)
		}
	}

	if err := e.h.removePledge(context.Background(), pledgeT, e.u); err != nil {
		t.Errorf("a torrent: removePledge = %v", err)
	}
	if pledges(pledgeT) != 0 {
		t.Error("a torrent: the pledge is still there")
	}
}

// An upload with no finished file answers 409 through the API too, before
// anything is sealed.
func TestPledgeUploadEmptyAPI(t *testing.T) {
	e := newPledgeEnv(t, `{"id":"`+pledgeU+`","name":"n","size":0,"files_count":0,"private":true,"reserved":5368709120}`)

	_, err := e.h.createPledge(context.Background(), pledgeU, e.u, pledgeClaims)
	if err == nil || err.Status != http.StatusConflict || err.Code != libapi.CodeConflict || !strings.Contains(err.Message, "no finished files") {
		t.Fatalf("createPledge = %v, want 409 conflict: no finished files", err)
	}
	if n := e.sealed(); n != 0 {
		t.Errorf("the seeder got %d PUTs, want none", n)
	}
	if n := e.count(t, `SELECT count(*) FROM vault.resource WHERE resource_id = ?`, pledgeU) +
		e.count(t, `SELECT count(*) FROM vault.pledge WHERE resource_id = ?`, pledgeU); n != 0 {
		t.Errorf("%d vault.resource and pledge rows, want none", n)
	}
}

// Too few points answer 403 forbidden through the API, both before an
// upload's seal (nothing sealed, no row) and in a torrent's pledge
// transaction (its row made as before).
func TestPledgeShortOfVPAPI(t *testing.T) {
	e := newPledgeEnv(t, uploadReady)
	e.exec(t, `UPDATE vault.user_vp SET total = 0.5 WHERE user_id = ?`, e.u.ID)

	for _, id := range []string{pledgeU, pledgeT} {
		_, err := e.h.createPledge(context.Background(), id, e.u, pledgeClaims)
		if err == nil || err.Status != http.StatusForbidden || err.Code != libapi.CodeForbidden {
			t.Errorf("%s: createPledge = %v, want 403 forbidden", id, err)
		}
	}
	if n := e.sealed(); n != 0 {
		t.Errorf("the seeder got %d PUTs, want none", n)
	}
	for id, want := range map[string]int{pledgeU: 0, pledgeT: 1} {
		if n := e.count(t, `SELECT count(*) FROM vault.resource WHERE resource_id = ?`, id); n != want {
			t.Errorf("%s: %d vault.resource rows, want %d", id, n, want)
		}
	}
}
