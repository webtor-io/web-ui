package pgtest

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
)

func count(t *testing.T, db *pg.DB, query string) int {
	t.Helper()
	var n int
	if _, err := db.QueryOne(pg.Scan(&n), query); err != nil {
		t.Fatal(err)
	}
	return n
}

const publicTables = "SELECT count(*) FROM pg_tables WHERE schemaname = 'public'"

// One server, a database per test: each Start is migrated and its own (what
// one test writes, another does not see), Empty has no tables, and a test's
// database is dropped when the test ends.
func TestDatabasesAreTheTestsOwn(t *testing.T) {
	a, b := Start(t), Start(t)
	if a.Options().Addr != b.Options().Addr || a.Options().Database == b.Options().Database {
		t.Fatalf("a %s/%s, b %s/%s: want one server, two databases",
			a.Options().Addr, a.Options().Database, b.Options().Addr, b.Options().Database)
	}
	if n := count(t, a, publicTables); n < 10 {
		t.Errorf("a Start has %d tables: not migrated", n)
	}
	if _, err := a.Exec("CREATE TABLE only_in_a (x int)"); err != nil {
		t.Fatal(err)
	}
	if n := count(t, b, "SELECT count(*) FROM pg_tables WHERE tablename = 'only_in_a'"); n != 0 {
		t.Error("b sees a table made in a")
	}
	if n := count(t, Empty(t), publicTables); n != 0 {
		t.Errorf("Empty has %d tables", n)
	}

	var name string
	t.Run("own", func(t *testing.T) { name = Start(t).Options().Database })
	if n := count(t, srv.admin, "SELECT count(*) FROM pg_database WHERE datname = '"+name+"'"); n != 0 {
		t.Errorf("%s outlived its test", name)
	}
}

// The container goes with the binary, also when the binary is killed and no
// t.Cleanup runs (a -timeout panic): a child run of this binary starts the
// server and says the container's name; then every process of its tree gets
// a TERM, as when a tool stops a background go test, and the child a KILL.
func TestContainerGoesWithTheBinary(t *testing.T) {
	if os.Getenv("PGTEST_CHILD") != "" {
		Start(t)
		os.Stdout.WriteString("container " + srv.name + "\n")
		time.Sleep(time.Hour)
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not available")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestContainerGoesWithTheBinary$", "-test.v")
	cmd.Env = append(os.Environ(), "PGTEST_CHILD=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	name := ""
	for s := bufio.NewScanner(out); s.Scan(); {
		if n, ok := strings.CutPrefix(s.Text(), "container "); ok {
			name = n
			break
		}
	}
	if name == "" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("the child named no container")
	}
	// The query below finds the container while it is there: an empty
	// answer after the kill then means it is gone, not that it never matched.
	if !listed(t, name) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("docker ps does not list %s while its binary runs", name)
	}
	_ = exec.Command("pkill", "-TERM", "-P", strconv.Itoa(cmd.Process.Pid)).Run()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	for deadline := time.Now().Add(20 * time.Second); listed(t, name); time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			_ = exec.Command("docker", "rm", "-f", "-v", name).Run()
			t.Fatalf("%s is still there 20 s after its binary was killed", name)
		}
	}
}

func listed(t *testing.T, name string) bool {
	t.Helper()
	ps, err := exec.Command("docker", "ps", "-a", "-q", "--filter", "name=^"+name+"$").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ps)) != ""
}
