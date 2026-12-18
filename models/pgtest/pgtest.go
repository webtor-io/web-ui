// Package pgtest starts a disposable Postgres for tests whose risk lives in
// the SQL actually sent to a real server (a window-function boundary, NULL
// against '{}', what go-pg writes for a nil value), which a stub cannot
// catch.
//
// One server per test binary, a database per test. The first Start brings
// up a postgres:17-alpine container and runs this repo's migrations once,
// into a template database; every Start clones it. Measured 2026-12-18: a
// container and 79 migrations took 4.5-5.6 s, a clone and its drop 27 ms
// (FILE_COPY; the default WAL_LOG took 98 ms), and in models the 38 Starts
// were 222 s of the package's 233 s. The data directory stays near 81 MB.
//
// The container goes when the binary does: a watcher outside the process
// removes it. A test killed by -timeout never reaches its t.Cleanup, and
// that is how 37 containers stayed up for days (2026-12). Not covered: a
// binary killed while its first docker run is still in flight.
package pgtest

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/go-pg/migrations/v8"
	"github.com/go-pg/pg/v10"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"
)

const (
	user     = "pgtest"
	password = "pgtest"
	migrated = "pgtest_template"
)

// srv is this binary's server, up on the first use.
var srv struct {
	once  sync.Once
	err   error
	name  string // the container's
	addr  string
	admin *pg.DB // the postgres database: CREATE and DROP DATABASE

	mu sync.Mutex
	n  int
}

// Start returns a database of the test's own, with this repo's real
// migrations run (db.Options().Addr is where the server listens). It is
// dropped via t.Cleanup. Skips if docker is not on PATH.
func Start(t *testing.T) *pg.DB {
	t.Helper()
	return database(t, migrated)
}

// Empty returns a database of the test's own with no migrations, for a test
// that runs them itself.
func Empty(t *testing.T) *pg.DB {
	t.Helper()
	return database(t, "template0")
}

func database(t *testing.T, template string) *pg.DB {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not available, skipping Postgres-backed test")
	}
	srv.once.Do(func() { srv.err = up() })
	if srv.err != nil {
		t.Fatal(srv.err)
	}
	// One clone at a time: a clone wants no other session on its template.
	srv.mu.Lock()
	srv.n++
	name := fmt.Sprintf("t%d", srv.n)
	_, err := srv.admin.Exec(fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s STRATEGY FILE_COPY", name, template))
	srv.mu.Unlock()
	if err != nil {
		t.Fatalf("create database %s: %v", name, err)
	}
	db := pg.Connect(&pg.Options{Addr: srv.addr, User: user, Password: password, Database: name})
	// LIFO: the test's own handles on it (CS, services) close before this.
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = srv.admin.Exec(fmt.Sprintf("DROP DATABASE %s WITH (FORCE)", name))
	})
	return db
}

// up starts the container, its watcher and the migrated template.
func up() error {
	srv.name = fmt.Sprintf("web-ui-pgtest-%d", time.Now().UnixNano())
	// The data directory on tmpfs, fsync off: nothing here outlives the
	// binary. A tmpfs at the image's VOLUME also leaves no anonymous volume
	// behind (~50 MB a run, until Docker's disk was full).
	runArgs := []string{
		"run", "--rm", "-d",
		"--name", srv.name,
		"-e", "POSTGRES_USER=" + user,
		"-e", "POSTGRES_PASSWORD=" + password,
		"--tmpfs", "/var/lib/postgresql/data",
		"-p", "127.0.0.1::5432",
		"postgres:17-alpine",
		"-c", "fsync=off", "-c", "synchronous_commit=off", "-c", "full_page_writes=off",
	}
	if out, err := exec.Command("docker", runArgs...).CombinedOutput(); err != nil {
		return fmt.Errorf("docker run postgres: %v\n%s", err, out)
	}
	if err := watch(srv.name); err != nil {
		_ = exec.Command("docker", "rm", "-f", "-v", srv.name).Run()
		return fmt.Errorf("watch the container: %v", err)
	}

	// pg_isready is checked from inside the container (over its own unix
	// socket) rather than by dialing a host port: the official postgres
	// image starts, stops and restarts its server once during first-time
	// initdb, and a host-side TCP probe can catch it mid-restart and
	// report false readiness.
	deadline := time.Now().Add(60 * time.Second)
	for exec.Command("docker", "exec", srv.name, "pg_isready", "-U", user, "-d", "postgres").Run() != nil {
		if time.Now().After(deadline) {
			return fmt.Errorf("postgres container %s did not become ready in time", srv.name)
		}
		time.Sleep(300 * time.Millisecond)
	}

	portOut, err := exec.Command("docker", "port", srv.name, "5432/tcp").Output()
	if err != nil {
		return fmt.Errorf("docker port: %v", err)
	}
	srv.addr = lastLine(string(portOut))
	if srv.addr == "" {
		return fmt.Errorf("could not determine published port for %s", srv.name)
	}

	srv.admin = pg.Connect(&pg.Options{Addr: srv.addr, User: user, Password: password, Database: "postgres"})
	// The TCP port can accept connections slightly before the server is
	// fully ready to serve queries; retry the actual ping too.
	pingDeadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for time.Now().Before(pingDeadline) {
		if lastErr = srv.admin.Ping(context.Background()); lastErr == nil {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if lastErr != nil {
		return fmt.Errorf("postgres did not become queryable: %v", lastErr)
	}

	if _, err := srv.admin.Exec("CREATE DATABASE " + migrated); err != nil {
		return fmt.Errorf("create the template: %v", err)
	}
	db := pg.Connect(&pg.Options{Addr: srv.addr, User: user, Password: password, Database: migrated})
	// Closed before the first clone: a template must have no sessions.
	defer func() { _ = db.Close() }()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		return fmt.Errorf("failed to resolve this file's path")
	}
	migrationsDir := filepath.Join(filepath.Dir(thisFile), "..", "..", "migrations")
	col := migrations.NewCollection()
	if err := col.DiscoverSQLMigrations(migrationsDir); err != nil {
		return fmt.Errorf("discover migrations in %s: %v", migrationsDir, err)
	}
	if _, _, err := col.Run(db, "init"); err != nil {
		return fmt.Errorf("init migrations table: %v", err)
	}
	if _, _, err := col.Run(db, "up"); err != nil {
		return fmt.Errorf("run migrations: %v", err)
	}
	return nil
}

// watch starts the watcher that removes the container once this process
// is gone. It is a shell of its own process group that ignores HUP, INT and
// TERM, so neither a ^C to the test's group nor a TERM to every process of
// the tree (how an agent's tool stops a background go test) takes it down
// first, and it does not hold the test's stdout, which go test waits on.
func watch(name string) error {
	const script = `trap '' HUP INT TERM; while kill -0 "$1" 2>/dev/null; do sleep 1; done; docker rm -f -v "$2" >/dev/null 2>&1`
	cmd := exec.Command("sh", "-c", script, "pgtest-watch", strconv.Itoa(os.Getpid()), name)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd.Start()
}

// CS is a cs.PG on the disposable server db is connected to, for code that
// takes the service's own handle.
func CS(t *testing.T, db *pg.DB) *cs.PG {
	t.Helper()
	o := db.Options()
	host, port, err := net.SplitHostPort(o.Addr)
	if err != nil {
		t.Fatal(err)
	}
	fs := flag.NewFlagSet("pgtest", flag.ContinueOnError)
	for _, f := range cs.RegisterPGFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--postgres-host=" + host, "--postgres-port=" + port,
		"--postgres-user=" + o.User, "--postgres-password=" + o.Password, "--postgres-database=" + o.Database}); err != nil {
		t.Fatal(err)
	}
	p := cs.NewPG(cli.NewContext(cli.NewApp(), fs, nil))
	t.Cleanup(p.Close)
	return p
}

func lastLine(s string) string {
	line := ""
	for _, l := range splitLines(s) {
		if l != "" {
			line = l
		}
	}
	return line
}

func splitLines(s string) []string {
	var lines []string
	start := 0
	for i, r := range s {
		if r == '\n' {
			lines = append(lines, s[start:i])
			start = i + 1
		}
	}
	lines = append(lines, s[start:])
	return lines
}
