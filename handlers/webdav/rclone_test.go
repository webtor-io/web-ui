package webdav

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"
	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/web"
	webdav "github.com/webtor-io/web-ui/services/webdav"
	"golang.org/x/text/unicode/norm"
)

// The live client harness of design §5.2: the real rclone binary against
// WebDAV's real tree (fileSystem: PrefixDirectory over libfs.New) on a
// disposable database, with rest-api stubbed by a server that lists and
// serves each torrent's files. Off by default: WEBDAV_RCLONE=1 and rclone on
// PATH. Each scenario's requests (method, path, Destination, status) go to
// rclone-<vendor>-<scenario>.log in WEBDAV_RCLONE_LOG_DIR (a temporary
// directory without it), rclone's own -v output after them.

const (
	liveFilm   = "Фильм первый"
	liveSeries = "Мой сериал"
	liveSolo   = "Solo clip"
	// liveDup is two rows' name: in a collection with both, the second is
	// "Двойник [bbbbbbb2]" (§4.3).
	liveDup  = "Двойник"
	liveDupA = "44444444444444444444444444444444aaaaaaa1"
	liveDupB = "55555555555555555555555555555555bbbbbbb2"
)

var liveFiles = map[string][]ra.ListItem{
	"1111111111111111111111111111111111111111": {
		{PathStr: "/" + liveFilm + "/movie.mkv", Size: 1000},
		{PathStr: "/" + liveFilm + "/Subs/en.srt", Size: 50},
		{PathStr: "/" + liveFilm + "/Ещё/русский.srt", Size: 1000}, // the size the stub serves
	},
	"2222222222222222222222222222222222222222": {
		{PathStr: "/" + liveSeries + "/s01e01.mkv", Size: 700},
		{PathStr: "/" + liveSeries + "/s01e02.mkv", Size: 800},
	},
	"3333333333333333333333333333333333333333": {
		{PathStr: "/solo.mkv", Size: 300},
	},
	liveDupA: {{PathStr: "/dup-a.mkv", Size: 10}},
	liveDupB: {{PathStr: "/dup-b.mkv", Size: 20}},
}

var liveNames = map[string]string{
	"1111111111111111111111111111111111111111": liveFilm,
	"2222222222222222222222222222222222222222": liveSeries,
	"3333333333333333333333333333333333333333": liveSolo,
	liveDupA: liveDup,
	liveDupB: liveDup,
}

// restStub is rest-api's list (tree output: the direct children of path)
// and export, and the bytes the export's URL serves, counted.
func restStub(t *testing.T, served *int64, mu *sync.Mutex) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) == 2 && parts[0] == "dl" {
			mu.Lock()
			*served += 1000
			mu.Unlock()
			_, _ = w.Write(make([]byte, 1000))
			return
		}
		if len(parts) < 3 || parts[0] != "resource" {
			http.NotFound(w, r)
			return
		}
		files := liveFiles[parts[1]]
		switch parts[2] {
		case "list":
			base := strings.Trim(r.URL.Query().Get("path"), "/")
			var items []ra.ListItem
			seen := map[string]bool{}
			for _, f := range files {
				rel := strings.TrimPrefix(f.PathStr, "/")
				if base != "" {
					if !strings.HasPrefix(rel, base+"/") {
						continue
					}
					rel = strings.TrimPrefix(rel, base+"/")
				}
				dir := ""
				if base != "" {
					dir = "/" + base
				}
				if i := strings.Index(rel, "/"); i >= 0 {
					p := dir + "/" + rel[:i]
					if !seen[p] {
						seen[p] = true
						items = append(items, ra.ListItem{ID: p, PathStr: p, Type: ra.ListTypeDirectory})
					}
					continue
				}
				items = append(items, ra.ListItem{ID: f.PathStr, PathStr: f.PathStr, Type: ra.ListTypeFile, Size: f.Size, MimeType: "video/x-matroska"})
			}
			_ = json.NewEncoder(w).Encode(ra.ListResponse{Items: items, Count: len(items)})
		case "export":
			_ = json.NewEncoder(w).Encode(ra.ExportResponse{ExportItems: map[string]ra.ExportItem{"download": {URL: srv.URL + "/dl/" + parts[1]}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func stubAPI(t *testing.T, srv *httptest.Server) *api.Api {
	u, _ := url.Parse(srv.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--webtor-secret=test", "--rapidapi-host="}); err != nil {
		t.Fatal(err)
	}
	return api.New(cli.NewContext(cli.NewApp(), fs, nil), srv.Client())
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	w.code = code
	w.ResponseWriter.WriteHeader(code)
}

func TestRcloneLive(t *testing.T) {
	if os.Getenv("WEBDAV_RCLONE") != "1" {
		t.Skip("set WEBDAV_RCLONE=1 to drive the real rclone")
	}
	rclone, err := exec.LookPath("rclone")
	if err != nil {
		t.Skip("rclone is not on PATH")
	}
	logDir := os.Getenv("WEBDAV_RCLONE_LOG_DIR")
	if logDir == "" {
		logDir = t.TempDir()
	}
	conf := filepath.Join(t.TempDir(), "rclone.conf") // not the user's
	if err := os.WriteFile(conf, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	db := pgtest.Start(t)
	var mu sync.Mutex
	var served int64
	fs := fileSystem(pgtest.CS(t, db), stubAPI(t, restStub(t, &served, &mu)), nil)
	h := &webdav.Handler{FileSystem: fs}

	users := map[string]uuid.UUID{} // alias code → user
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/s/"), "/", 2)[0]
		mu.Lock()
		uid, ok := users[code]
		mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		sw := &statusWriter{ResponseWriter: w, code: 200}
		ctx := context.WithValue(r.Context(), web.Context{}, &web.Context{User: &auth.User{ID: uid}, ApiClaims: &api.Claims{}})
		h.ServeHTTP(sw, r.WithContext(ctx))
		line := fmt.Sprintf("%s %s", r.Method, strings.TrimPrefix(r.URL.Path, "/s/"+code+"/webdav"))
		if d := r.Header.Get("Destination"); d != "" {
			du, _ := url.Parse(d)
			line += " -> " + strings.TrimPrefix(du.Path, "/s/"+code+"/webdav")
		}
		if o := r.Header.Get("Overwrite"); o != "" {
			line += " Overwrite:" + o
		}
		mu.Lock()
		reqs = append(reqs, fmt.Sprintf("%s %d", line, sw.code))
		mu.Unlock()
	}))
	t.Cleanup(srv.Close)

	for _, vendor := range []string{"other", "owncloud"} {
		t.Run(vendor, func(t *testing.T) {
			code := "code" + vendor
			var uid uuid.UUID
			if _, err := db.QueryOne(pg.Scan(&uid), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
				t.Fatal(err)
			}
			created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			for id, name := range liveNames {
				if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes, created_at) VALUES (?, ?, 1, 1, ?) ON CONFLICT DO NOTHING`, id, name, created); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, ?)`, uid, id, name); err != nil {
					t.Fatal(err)
				}
			}
			mu.Lock()
			users[code] = uid
			mu.Unlock()
			remote := fmt.Sprintf(":webdav,url='%s/s/%s/webdav',vendor=%s:", srv.URL, code, vendor)

			// run runs one scenario: rclone args (remote: prefixed by R:),
			// its log, its requests.
			run := func(name string, wantOK bool, args ...string) []string {
				t.Helper()
				mu.Lock()
				reqs = nil
				mu.Unlock()
				for i, a := range args {
					if strings.HasPrefix(a, "R:") {
						args[i] = remote + strings.TrimPrefix(a, "R:")
					}
				}
				cmd := exec.Command(rclone, append([]string{"--config", conf, "-v", "--retries", "1", "--low-level-retries", "1"}, args...)...)
				out, err := cmd.CombinedOutput()
				mu.Lock()
				got := append([]string(nil), reqs...)
				mu.Unlock()
				log := "$ rclone " + strings.Join(cmd.Args[1:], " ") + "\n\n" + strings.Join(got, "\n") + "\n\n" + string(out)
				if err := os.WriteFile(filepath.Join(logDir, "rclone-"+vendor+"-"+name+".log"), []byte(log), 0o644); err != nil {
					t.Fatal(err)
				}
				if (err == nil) != wantOK {
					t.Errorf("%s: rclone %v (want ok %v)\n%s", name, err, wantOK, log)
				}
				return append(got, string(out))
			}
			members := func(col string) []string {
				t.Helper()
				var names []string
				if _, err := db.Query(&names, `SELECT t.name FROM collection_item ci JOIN collection c USING (collection_id) JOIN torrent_resource t ON t.resource_id = ci.resource_id WHERE c.user_id = ? AND c.name = ? ORDER BY 1`, uid, col); err != nil {
					t.Fatal(err)
				}
				return names
			}
			count := func(reqs []string, prefix string) int {
				n := 0
				for _, r := range reqs {
					if strings.HasPrefix(r, prefix) {
						n++
					}
				}
				return n
			}
			const kids = "Дети и мульты"

			run("lsf-empty", true, "lsf", "R:collections")
			run("mkdir", true, "mkdir", "R:collections/"+kids)
			if got := members(kids); len(got) != 0 {
				t.Errorf("mkdir: %v", got)
			}

			mu.Lock()
			served = 0
			mu.Unlock()
			got := run("copy", true, "copy", "R:all/"+liveFilm, "R:collections/"+kids+"/"+liveFilm)
			if m := members(kids); strings.Join(m, ",") != liveFilm {
				t.Errorf("copy: %v", m)
			}
			if n := count(got, "GET ") + count(got, "PUT "); n != 0 || served != 0 {
				t.Errorf("copy: %d GET/PUT, %d bytes served; want none", n, served)
			}
			if count(got, "COPY ") == 0 {
				t.Error("copy: no COPY")
			}

			got = run("copy-repeat", true, "copy", "R:all/"+liveFilm, "R:collections/"+kids+"/"+liveFilm)
			for _, m := range []string{"COPY ", "MOVE ", "PUT ", "GET ", "DELETE ", "PROPPATCH "} {
				if n := count(got, m); n != 0 {
					t.Errorf("copy-repeat: %d %s", n, m)
				}
			}

			// The item's folder, in NFD as macOS sends a path: listed and
			// copied out under the path as sent. rclone drops a child whose
			// href is not under the folder it asked for, and then copies
			// nothing and exits 0.
			nfdDir := "R:" + norm.NFD.String("collections/"+kids+"/"+liveFilm+"/Ещё")
			got = run("lsf-nfd", true, "lsf", nfdDir)
			if out := norm.NFC.String(got[len(got)-1]); out != "русский.srt\n" {
				t.Errorf("lsf-nfd: %q", out)
			}
			local := t.TempDir()
			run("copy-nfd", true, "copy", nfdDir, local)
			if ents, err := os.ReadDir(local); err != nil || len(ents) != 1 || norm.NFC.String(ents[0].Name()) != "русский.srt" {
				t.Errorf("copy-nfd: %v, %v", ents, err)
			}

			run("copyto", true, "copyto", "R:all/"+liveSolo+"/solo.mkv", "R:collections/"+kids+"/"+liveSolo+"/solo.mkv")
			if m := members(kids); strings.Join(m, ",") != liveSolo+","+liveFilm {
				t.Errorf("copyto: %v", m)
			}

			// Into a collection that is not there: MKCOL of the item 409,
			// rclone makes the collection and goes on.
			got = run("copy-new-collection", true, "copy", "R:all/"+liveSolo, "R:collections/C3/"+liveSolo)
			if m := members("C3"); strings.Join(m, ",") != liveSolo {
				t.Errorf("copy into a new collection: %v", m)
			}
			if count(got, "MKCOL /collections/C3/ 201") != 1 {
				t.Errorf("copy into a new collection made none: %v", got)
			}
			run("purge-collection", true, "purge", "R:collections/C3")
			if m := members("C3"); len(m) != 0 {
				t.Errorf("purge of a collection: %v", m)
			}

			got = run("move", true, "move", "R:all/"+liveSeries, "R:collections/B/"+liveSeries)
			if m := members("B"); strings.Join(m, ",") != liveSeries {
				t.Errorf("move: B %v", m)
			}
			if n := count(got, "GET ") + count(got, "PUT "); n != 0 {
				t.Errorf("move: %d GET/PUT", n)
			}
			ls := run("lsf-all-after-move", true, "lsf", "R:all")
			if !strings.Contains(ls[len(ls)-1], liveSeries+"/") {
				t.Errorf("move took %s out of all/: %q", liveSeries, ls[len(ls)-1])
			}

			run("moveto-rename", true, "moveto", "R:collections/"+kids, "R:collections/A2")
			if m := members("A2"); strings.Join(m, ",") != liveSolo+","+liveFilm {
				t.Errorf("moveto: A2 %v", m)
			}

			run("purge-item", true, "purge", "R:collections/A2/"+liveFilm)
			if m := members("A2"); strings.Join(m, ",") != liveSolo {
				t.Errorf("purge: A2 %v", m)
			}
			var rows int
			if _, err := db.QueryOne(pg.Scan(&rows), `SELECT count(*) FROM library WHERE user_id = ?`, uid); err != nil || rows != len(liveNames) {
				t.Errorf("library rows %d, %v; want %d", rows, err, len(liveNames))
			}

			run("rmdir-nonempty", false, "rmdir", "R:collections/A2")
			if m := members("A2"); strings.Join(m, ",") != liveSolo {
				t.Errorf("rmdir: A2 %v", m)
			}

			ls = run("lsf-collections", true, "lsf", "R:collections")
			if out := ls[len(ls)-1]; out != "A2/\nB/\n" {
				t.Errorf("lsf collections: %q", out)
			}
			ls = run("lsf-root", true, "lsf", "R:")
			if out := ls[len(ls)-1]; out != "all/\ncollections/\nmovies/\nseries/\ntorrents/\n" {
				t.Errorf("lsf root: %q", out)
			}
			ls = run("lsf-recursive", true, "lsf", "-R", "R:collections")
			lines := strings.Split(strings.TrimSpace(ls[len(ls)-1]), "\n")
			sort.Strings(lines)
			t.Logf("%s collections/: %v", vendor, lines)

			// The second of two items of one name, into a collection that
			// holds the first: under the suffixed name COPY's 400 asks for,
			// whose MKCOL is a 405 like the bare name's.
			ctx := context.Background()
			site, _, err := models.CreateCollection(ctx, db, uid, "Site")
			if err != nil {
				t.Fatal(err)
			}
			k, _, err := models.CreateCollection(ctx, db, uid, "K")
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range []struct {
				c  uuid.UUID
				id string
			}{{site.ID, liveDupA}, {site.ID, liveDupB}, {k.ID, liveDupA}} {
				if _, err := models.AddCollectionItems(ctx, db, uid, a.c, []string{a.id}); err != nil {
					t.Fatal(err)
				}
				time.Sleep(2 * time.Millisecond) // created_at orders them
			}
			suffixedDup := liveDup + " [bbbbbbb2]"
			got = run("copy-suffixed", true, "copy", "R:collections/Site/"+suffixedDup, "R:collections/K/"+suffixedDup)
			if m := members("K"); len(m) != 2 {
				t.Errorf("copy-suffixed: K %v, want both", m)
			}
			if count(got, "MKCOL /collections/K/"+suffixedDup+"/ 405") != 1 {
				t.Errorf("copy-suffixed: no MKCOL 405 of the suffixed name: %v", got)
			}
			collections := func(name string) int {
				t.Helper()
				var n int
				if _, err := db.QueryOne(pg.Scan(&n), `SELECT count(*) FROM collection WHERE user_id = ? AND name = ?`, uid, name); err != nil {
					t.Fatal(err)
				}
				return n
			}
			// The same into a collection that is not there: a new collection
			// is empty, so the suffixed name cannot be right in it. Refused
			// at the MKCOL, and no empty collection left behind.
			run("copy-suffixed-new-collection", false, "copy", "R:collections/Site/"+suffixedDup, "R:collections/New/"+suffixedDup)
			if n := collections("New"); n != 0 {
				t.Errorf("copy-suffixed-new-collection left %d collections New", n)
			}

			// What rclone cannot do, pinned so that an rclone that does it
			// is noticed (docs/webdav.md, Clients). An item already in the
			// destination: rclone sees the folder, sends no MOVE, deletes
			// the source's files one by one and gets 403s. Nothing changes.
			rowsBefore := func() int {
				var n int
				if _, err := db.QueryOne(pg.Scan(&n), `SELECT count(*) FROM library WHERE user_id = ?`, uid); err != nil {
					t.Fatal(err)
				}
				return n
			}
			got = run("move-again-member", false, "move", "R:all/"+liveSeries, "R:collections/B/"+liveSeries)
			if n := count(got, "MOVE "); n != 0 {
				t.Errorf("move-again-member: %d MOVE (rclone changed: update docs/webdav.md)", n)
			}
			if m := members("B"); strings.Join(m, ",") != liveSeries || rowsBefore() != len(liveNames) {
				t.Errorf("move-again-member: B %v, %d rows", m, rowsBefore())
			}
			run("copy-solo-into-b", true, "copy", "R:all/"+liveSolo, "R:collections/B/"+liveSolo)
			got = run("move-between-member", false, "move", "R:collections/A2/"+liveSolo, "R:collections/B/"+liveSolo)
			if n := count(got, "MOVE "); n != 0 {
				t.Errorf("move-between-member: %d MOVE (rclone changed: update docs/webdav.md)", n)
			}
			if a, b := members("A2"), members("B"); strings.Join(a, ",") != liveSolo || strings.Join(b, ",") != liveSolo+","+liveSeries {
				t.Errorf("move-between-member: A2 %v, B %v", a, b)
			}
			// A rename of the case only: the same, the name stays.
			got = run("moveto-case-only", false, "moveto", "R:collections/A2", "R:collections/a2")
			if n := count(got, "MOVE "); n != 0 {
				t.Errorf("moveto-case-only: %d MOVE (rclone changed: update docs/webdav.md)", n)
			}
			var names []string
			if _, err := db.Query(&names, `SELECT name FROM collection WHERE user_id = ? ORDER BY 1`, uid); err != nil {
				t.Fatal(err)
			}
			if strings.Join(names, ",") != "A2,B,K,Site" {
				t.Errorf("moveto-case-only: collections %v", names)
			}

			// mkdir of a name not in the library into a collection that is
			// not there: refused, and no collection left behind.
			run("mkdir-not-in-library", false, "mkdir", "R:collections/Ghost/Nope")
			if n := collections("Ghost"); n != 0 {
				t.Errorf("mkdir-not-in-library left %d collections Ghost", n)
			}
			// Nor below an item of the library, where it has no such folder.
			run("mkdir-not-a-folder", false, "mkdir", "R:collections/Ghost/"+liveFilm+"/Nope")
			if n := collections("Ghost"); n != 0 {
				t.Errorf("mkdir-not-a-folder left %d collections Ghost", n)
			}
		})
	}
}
