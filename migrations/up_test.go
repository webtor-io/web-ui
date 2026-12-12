package migrations

import (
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
		if m.Version == 80 && !(m.UpTx && m.DownTx) {
			t.Errorf("migration 80 up tx %v, down tx %v: want both in the version bump's transaction (.tx.up.sql, .tx.down.sql)", m.UpTx, m.DownTx)
		}
	}
	if _, _, err := col.Run(db, "init"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := col.Run(db, "up", "79"); err != nil {
		t.Fatal(err)
	}

	reader, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Exec("SELECT 1 FROM torrent_resource LIMIT 1"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := col.Run(db, "up", "80")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "lock timeout") {
			t.Errorf("up to 80 under a reader: %v, want a lock timeout", err)
		}
	case <-time.After(15 * time.Second):
		_ = reader.Rollback()
		<-done
		t.Fatal("up to 80 waited for the reader past its lock_timeout")
	}
	_ = reader.Rollback()
	if v, err := col.Version(db); err != nil || v != 79 {
		t.Errorf("version after the timeout: %d, %v; want 79", v, err)
	}
	if _, _, err := col.Run(db, "up", "80"); err != nil {
		t.Errorf("up to 80 without the reader: %v", err)
	}
}
