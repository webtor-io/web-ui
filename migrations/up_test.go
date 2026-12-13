package migrations

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-pg/migrations/v8"
	"github.com/go-pg/pg/v10"
	"github.com/webtor-io/web-ui/models/pgtest"
)

// TestUpOnEmptyDatabase runs what the server runs at startup, the Go
// migrations included, on a database that has none of them yet. A Go
// migration that selects through a live model lists all of the model's
// columns, so a field whose column a later migration adds breaks every fresh
// install. With no rows the migrations never call their clients.
func TestUpOnEmptyDatabase(t *testing.T) {
	server := pgtest.Start(t)
	if _, err := server.Exec("CREATE DATABASE fresh"); err != nil {
		t.Fatal(err)
	}
	o := server.Options()
	db := pg.Connect(&pg.Options{Addr: o.Addr, User: o.User, Password: o.Password, Database: "fresh"})
	t.Cleanup(func() { _ = db.Close() })

	col := migrations.NewCollection()
	PopulateTorrentSizeBytes(col, nil)
	PopulateUserTiers(col, nil)
	if err := col.DiscoverSQLMigrations("."); err != nil {
		t.Fatal(err)
	}
	if _, _, err := col.Run(db, "init"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := col.Run(db, "up"); err != nil {
		t.Fatalf("up on an empty database: %v", err)
	}
}

// Migration 80 alters torrent_resource, which every library page reads. Held
// up by a reader, its ALTER gives up after lock_timeout instead of queueing
// every later reader behind itself, and the version stays where it was. Its
// files are .tx.: the ALTER commits with the version bump or not at all, so a
// failed bump never leaves the column behind for the retry's ALTER to fail on.
// A failed ALTER leaves 79 either way, so that is checked on the registration.
func TestLinkColumnsGiveUpOnALock(t *testing.T) {
	giveUpOnALock(t, 80, "SELECT 1 FROM torrent_resource LIMIT 1")
}

// Migration 81's foreign keys lock library against writers (an add to the
// library holds ROW EXCLUSIVE until it commits). It gives up the same way.
func TestCollectionsGiveUpOnALock(t *testing.T) {
	giveUpOnALock(t, 81, "LOCK TABLE library IN ROW EXCLUSIVE MODE")
}

// giveUpOnALock migrates a fresh database to version-1, holds what blocker
// takes in an open transaction, and wants up to version to fail on
// lock_timeout, leave version-1, and pass once the blocker is gone.
func giveUpOnALock(t *testing.T, version int64, blocker string) {
	server := pgtest.Start(t)
	if _, err := server.Exec("CREATE DATABASE locked"); err != nil {
		t.Fatal(err)
	}
	o := server.Options()
	db := pg.Connect(&pg.Options{Addr: o.Addr, User: o.User, Password: o.Password, Database: "locked"})
	t.Cleanup(func() { _ = db.Close() })

	col := migrations.NewCollection()
	PopulateTorrentSizeBytes(col, nil)
	PopulateUserTiers(col, nil)
	if err := col.DiscoverSQLMigrations("."); err != nil {
		t.Fatal(err)
	}
	for _, m := range col.Migrations() {
		if m.Version == version && !(m.UpTx && m.DownTx) {
			t.Errorf("migration %d up tx %v, down tx %v: want both in the version bump's transaction (.tx.up.sql, .tx.down.sql)", version, m.UpTx, m.DownTx)
		}
	}
	if _, _, err := col.Run(db, "init"); err != nil {
		t.Fatal(err)
	}
	prev := strconv.FormatInt(version-1, 10)
	if _, _, err := col.Run(db, "up", prev); err != nil {
		t.Fatal(err)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(blocker); err != nil {
		t.Fatal(err)
	}
	target := strconv.FormatInt(version, 10)
	done := make(chan error, 1)
	go func() {
		_, _, err := col.Run(db, "up", target)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "lock timeout") {
			t.Errorf("up to %d under %q: %v, want a lock timeout", version, blocker, err)
		}
	case <-time.After(15 * time.Second):
		_ = tx.Rollback()
		<-done
		t.Fatalf("up to %d waited for %q past its lock_timeout", version, blocker)
	}
	_ = tx.Rollback()
	if v, err := col.Version(db); err != nil || v != version-1 {
		t.Errorf("version after the timeout: %d, %v; want %d", v, err, version-1)
	}
	if _, _, err := col.Run(db, "up", target); err != nil {
		t.Errorf("up to %d without the blocker: %v", version, err)
	}
}
