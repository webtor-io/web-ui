package s3

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	s3 "github.com/webtor-io/web-ui/services/s3"
)

// The live client harness of design library-collections-2026-12-12 §5.3:
// the real aws-cli and rclone against the S3 handler as handlers/s3 builds it
// (protocol), over the real tree on a disposable database, rest-api stubbed
// (collections_test.go), over TLS as in production. Off by default:
// S3_LIVE=1, and aws and rclone on PATH. Each scenario's requests (method,
// path, sub-resources, copy source, aws-chunked decoded/wire length, status)
// go to live-<scenario>.log in S3_LIVE_DIR (a temporary directory without
// it), the client's own output after them. The clients' config and
// credentials live there too, never in the user's home.
func TestS3Live(t *testing.T) {
	if os.Getenv("S3_LIVE") != "1" {
		t.Skip("set S3_LIVE=1 to drive the real aws-cli and rclone")
	}
	awsBin, err := exec.LookPath("aws")
	if err != nil {
		t.Skip("aws is not on PATH")
	}
	rcloneBin, err := exec.LookPath("rclone")
	if err != nil {
		t.Skip("rclone is not on PATH")
	}
	dir := os.Getenv("S3_LIVE_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	secret := s3.DeriveSecretKey(testSecret, accessKey)

	lib := newLibrary(t)
	st := newStub(t)
	var mu sync.Mutex
	var reqs []string
	srv := lib.serve(t, st, func(r *http.Request, status int) {
		var keys []string
		for k := range r.URL.Query() {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		line := fmt.Sprintf("%s %s", r.Method, r.URL.Path)
		if len(keys) > 0 {
			line += "?" + strings.Join(keys, "&")
			if p := r.URL.Query().Get("prefix"); p != "" {
				line += " prefix=" + p
			}
		}
		if c := r.Header.Get("X-Amz-Copy-Source"); c != "" {
			line += " <- " + c
		}
		if d := r.Header.Get("X-Amz-Decoded-Content-Length"); d != "" {
			line += fmt.Sprintf(" aws-chunked=%s/%d", d, r.ContentLength)
		}
		mu.Lock()
		reqs = append(reqs, fmt.Sprintf("%s %d", line, status))
		mu.Unlock()
	})

	// aws-cli: its own config and credentials files, HOME and nothing else.
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Both clients trust the server's certificate, and only it.
	ca := write("ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))
	awsEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"AWS_EC2_METADATA_DISABLED=true",
		"AWS_CA_BUNDLE=" + ca,
		"AWS_PAGER=",
		"AWS_CONFIG_FILE=" + write("aws-config", "[default]\nregion = us-east-1\ns3 =\n  multipart_threshold = 1TB\n  addressing_style = path\n"+
			"[profile nothreshold]\nregion = us-east-1\ns3 =\n  addressing_style = path\n"),
		"AWS_SHARED_CREDENTIALS_FILE=" + write("aws-credentials", fmt.Sprintf("[default]\naws_access_key_id = %s\naws_secret_access_key = %s\n"+
			"[nothreshold]\naws_access_key_id = %[1]s\naws_secret_access_key = %[2]s\n", accessKey, secret)),
	}
	// rclone: an on-the-fly remote, the keys from its environment, an
	// empty config file.
	rcloneConf := write("rclone.conf", "")
	rcloneEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"RCLONE_S3_ACCESS_KEY_ID=" + accessKey,
		"RCLONE_S3_SECRET_ACCESS_KEY=" + secret,
	}
	remote := func(cutoff string) string {
		r := fmt.Sprintf(":s3,provider=Other,endpoint='%s',region=us-east-1,force_path_style=true", srv.URL)
		if cutoff != "" {
			r += ",copy_cutoff=" + cutoff
		}
		return r + ":"
	}
	r1T := remote("1T")

	// run runs one scenario and returns its requests and the client's output.
	run := func(name string, wantOK bool, env []string, bin string, args ...string) ([]string, string) {
		t.Helper()
		mu.Lock()
		reqs = nil
		mu.Unlock()
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		mu.Lock()
		got := append([]string(nil), reqs...)
		mu.Unlock()
		shown := strings.ReplaceAll(filepath.Base(bin)+" "+strings.Join(args, " "), srv.URL, "https://127.0.0.1:PORT")
		log := "$ " + shown + "\n\n" + strings.Join(got, "\n") + "\n\n" + string(out)
		if err := os.WriteFile(filepath.Join(dir, "live-"+name+".log"), []byte(log), 0o644); err != nil {
			t.Fatal(err)
		}
		if (err == nil) != wantOK {
			t.Errorf("%s: %v (want ok %v)\n%s", name, err, wantOK, log)
		}
		return got, string(out)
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
	// contentGets is the GETs of a key outside torrents: the content's bytes.
	contentGets := func(reqs []string) int {
		n := 0
		for _, r := range reqs {
			path, _, _ := strings.Cut(strings.TrimPrefix(r, "GET "), " ")
			if strings.HasPrefix(r, "GET ") && strings.Count(strings.Trim(path, "/"), "/") > 0 && !strings.Contains(path, "?") {
				n++
			}
		}
		return n
	}
	rows := lib.rows(t)
	aws := func(name string, wantOK bool, args ...string) ([]string, string) {
		t.Helper()
		return run(name, wantOK, awsEnv, awsBin, append([]string{"--endpoint-url", srv.URL}, args...)...)
	}
	rclone := func(name string, wantOK bool, args ...string) ([]string, string) {
		t.Helper()
		return run(name, wantOK, rcloneEnv, rcloneBin, append([]string{"--config", rcloneConf, "--ca-cert", ca, "-v", "--retries", "1", "--low-level-retries", "1"}, args...)...)
	}

	t.Run("aws", func(t *testing.T) {
		const kids = "Дети и мульты"
		if _, out := aws("aws-ls-buckets", true, "s3", "ls"); !strings.Contains(out, "collections") {
			t.Errorf("aws s3 ls: %q", out)
		}
		aws("aws-put-marker", true, "s3api", "put-object", "--bucket", "collections", "--key", kids+"/")
		if got := lib.collections(t); got != kids {
			t.Errorf("after the marker: %q", got)
		}
		if _, out := aws("aws-ls-collections", true, "s3", "ls", "s3://collections/"); !strings.Contains(out, "PRE "+kids+"/") {
			t.Errorf("aws s3 ls collections: %q", out)
		}
		served := st.served
		got, _ := aws("aws-cp", true, "s3", "cp", "--recursive", "--no-progress", "s3://all/"+film+"/", "s3://collections/"+kids+"/"+film+"/")
		if m := lib.members(t, kids); m != film {
			t.Errorf("aws s3 cp: %q", m)
		}
		if n := count(got, "PUT "); n != 3 || contentGets(got) != 0 || st.served != served {
			t.Errorf("aws s3 cp: %d PUT (want 3 CopyObject), %d GET of content, %d bytes served", n, contentGets(got), st.served-served)
		}
		got, _ = aws("aws-cp-repeat", true, "s3", "cp", "--recursive", "--no-progress", "s3://all/"+film+"/", "s3://collections/"+kids+"/"+film+"/")
		if m := lib.members(t, kids); m != film || contentGets(got) != 0 {
			t.Errorf("aws s3 cp again: %q, %d GET of content", m, contentGets(got))
		}
		if _, out := aws("aws-ls-recursive", true, "s3", "ls", "--recursive", "s3://collections/"); strings.Count(out, "\n") != 3 {
			t.Errorf("aws s3 ls --recursive: %q", out)
		}
		aws("aws-cp-new-collection", true, "s3", "cp", "--recursive", "--no-progress", "s3://all/"+solo+"/", "s3://collections/New one/"+solo+"/")
		if m := lib.members(t, "New one"); m != solo {
			t.Errorf("aws s3 cp into a new collection: %q", m)
		}
		// What the docs say about the thresholds, recorded: a file of 6 GiB.
		_, out := aws("aws-cp-big-default-threshold", false, "--profile", "nothreshold", "s3", "cp", "--recursive", "--no-progress", "s3://all/Big/", "s3://collections/Big one/Big/")
		if !strings.Contains(out, "multipart_threshold") {
			t.Errorf("multipart without the hint: %q", out)
		}
		got, _ = aws("aws-cp-big-1TB", true, "s3", "cp", "--recursive", "--no-progress", "s3://all/Big/", "s3://collections/Big one/Big/")
		t.Logf("aws-cli copies 6 GiB in one CopyObject with multipart_threshold = 1TB: %v", got)
		// mv from all: the copy adds, the delete of the source is refused.
		aws("aws-mv-from-all", false, "s3", "mv", "--recursive", "s3://all/"+solo+"/", "s3://collections/Moved/"+solo+"/")
		if m := lib.members(t, "Moved"); m != solo || lib.rows(t) != rows {
			t.Errorf("aws s3 mv from all: %q, %d rows", m, lib.rows(t))
		}

		aws("aws-rm-item", true, "s3", "rm", "--recursive", "s3://collections/"+kids+"/"+film+"/")
		if m := lib.members(t, kids); m != "" || lib.rows(t) != rows {
			t.Errorf("aws s3 rm --recursive: %q, %d rows", m, lib.rows(t))
		}
		aws("aws-rm-nonempty-collection", false, "s3", "rm", "s3://collections/New one/")
		aws("aws-rm-collection", true, "s3", "rm", "s3://collections/"+kids+"/")
		if got := lib.collections(t); strings.Contains(got, kids) {
			t.Errorf("aws s3 rm of the marker: %q", got)
		}
	})

	t.Run("rclone", func(t *testing.T) {
		const b, c = "Мультики B", "Новая C"
		if _, out := rclone("rclone-lsf-root", true, "lsf", r1T); out == "" || !strings.Contains(out, "collections/") {
			t.Errorf("rclone lsf: %q", out)
		}
		// mkdir: nothing without directory markers ("running mkdir on a
		// remote which can't have empty directories does nothing").
		rclone("rclone-mkdir", true, "mkdir", r1T+"collections/"+b)
		if got := lib.collections(t); strings.Contains(got, b) {
			t.Errorf("rclone mkdir without directory markers made %q (update docs/s3.md)", b)
		}
		rclone("rclone-mkdir-markers", true, "mkdir", "--s3-directory-markers", r1T+"collections/"+b)
		if got := lib.collections(t); !strings.Contains(got, b) {
			t.Errorf("rclone mkdir with directory markers: %q", got)
		}

		served := st.served
		got, _ := rclone("rclone-copy", true, "copy", r1T+"all/"+film, r1T+"collections/"+b+"/"+film)
		if m := lib.members(t, b); m != film {
			t.Errorf("rclone copy: %q", m)
		}
		if contentGets(got) != 0 || st.served != served {
			t.Errorf("rclone copy: %d GET of content, %d bytes served", contentGets(got), st.served-served)
		}
		got, _ = rclone("rclone-copy-repeat", true, "copy", r1T+"all/"+film, r1T+"collections/"+b+"/"+film)
		if n := count(got, "PUT "); n != 0 {
			t.Errorf("rclone copy again: %d PUT", n)
		}
		if _, out := rclone("rclone-lsf", true, "lsf", "-R", r1T+"collections"); !strings.Contains(out, b+"/"+film+"/movie.mkv") {
			t.Errorf("rclone lsf -R: %q", out)
		}
		rclone("rclone-copy-new-collection", true, "copy", r1T+"all/"+solo, r1T+"collections/"+c+"/"+solo)
		if m := lib.members(t, c); m != solo {
			t.Errorf("rclone copy into a new collection: %q", m)
		}
		_, out := rclone("rclone-copy-big-default-cutoff", false, "copy", remote("")+"all/Big", remote("")+"collections/"+c+"/Big")
		if !strings.Contains(out, "copy_cutoff") {
			t.Errorf("multipart copy without the hint: %q", out)
		}
		got, _ = rclone("rclone-copy-big-1T", true, "copy", r1T+"all/Big", r1T+"collections/"+c+"/Big")
		t.Logf("rclone copies 6 GiB in one CopyObject with copy_cutoff = 1T: %v", got)

		// purge asks for the bucket's versioning first; a 501 there was an
		// ERROR line in every purge.
		_, out = rclone("rclone-purge-item", true, "purge", r1T+"collections/"+b+"/"+film)
		if m := lib.members(t, b); m != "" || lib.rows(t) != rows || strings.Contains(out, "ERROR") {
			t.Errorf("rclone purge of an item: %q, %d rows\n%s", m, lib.rows(t), out)
		}
		// What rclone cannot do, pinned so that an rclone that does it is
		// noticed (docs/s3.md). mkdir of an item with directory markers:
		// the marker adds nothing (variant R), and rclone finds none there.
		rclone("rclone-mkdir-markers-item", false, "mkdir", "--s3-directory-markers", r1T+"collections/"+b+"/"+film)
		if m := lib.members(t, b); m != "" {
			t.Errorf("rclone mkdir of an item: %q (update docs/s3.md)", m)
		}
		// purge of a collection empties it and leaves it: rclone deletes a
		// marker only below the remote's root. rmdir does nothing, empty
		// or not.
		rclone("rclone-purge-collection", true, "purge", r1T+"collections/"+c)
		if m, got := lib.members(t, c), lib.collections(t); m != "" || !strings.Contains(got, c) {
			t.Errorf("rclone purge of a collection: %q left, collections %q (update docs/s3.md)", m, got)
		}
		for _, col := range []string{c, "New one"} {
			members := lib.members(t, col)
			got, _ = rclone("rclone-rmdir-markers-"+strings.ReplaceAll(col, " ", "-"), true, "rmdir", "--s3-directory-markers", r1T+"collections/"+col)
			if n := count(got, "DELETE "); n != 0 || !strings.Contains(lib.collections(t), col) || lib.members(t, col) != members {
				t.Errorf("rclone rmdir of %s: %d DELETE, collections %q (update docs/s3.md)", col, n, lib.collections(t))
			}
		}
		// rmdirs below the bucket deletes the empty collections it is given,
		// every one without --include.
		rclone("rclone-rmdirs-include", true, "rmdirs", "--s3-directory-markers", "--leave-root", "--include", "/"+c+"/**", r1T+"collections")
		if got := lib.collections(t); strings.Contains(got, c) || !strings.Contains(got, b) {
			t.Errorf("rclone rmdirs --include: collections %q, want %s gone and %s kept", got, c, b)
		}
		rclone("rclone-rmdirs-markers", true, "rmdirs", "--s3-directory-markers", "--leave-root", r1T+"collections")
		if got := lib.collections(t); strings.Contains(got, b) || !strings.Contains(got, "New one") {
			t.Errorf("rclone rmdirs: collections %q, want the empty ones gone", got)
		}
		// copy with directory markers on: rclone PUTs the marker of the
		// item's folder, which adds nothing (variant R), then HEADs it to
		// confirm, gets a 404 and fails: "creating directory marker failed".
		got, _ = rclone("rclone-copy-markers", false, "copy", "--s3-directory-markers", r1T+"all/"+film, r1T+"collections/D/"+film)
		if m := lib.members(t, "D"); m != "" || count(got, "PUT /collections/D/"+film+"/?x-id 200") == 0 {
			t.Errorf("rclone copy with directory markers: D %q (update docs/s3.md)", m)
		}
	})
	if got := lib.rows(t); got != rows {
		t.Errorf("library rows %d, were %d", got, rows)
	}
}
