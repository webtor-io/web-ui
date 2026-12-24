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
	db := pgtest.Empty(t)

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
	db := pgtest.Empty(t)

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

// Migrations 83 and 84 rebuild the primary keys of tmdb.info, which the hash
// page reads, and tmdb.localized. They give up on a reader the same way.
func TestTmdbKeysGiveUpOnALock(t *testing.T) {
	giveUpOnALock(t, 83, "SELECT 1 FROM tmdb.info LIMIT 1")
	giveUpOnALock(t, 84, "SELECT 1 FROM tmdb.localized LIMIT 1")
}

// The foreign keys of migrations 85 and 86 lock media_info against writers,
// which every enrichment is. They give up the same way.
func TestEnrichTablesGiveUpOnALock(t *testing.T) {
	giveUpOnALock(t, 85, "LOCK TABLE media_info IN ROW EXCLUSIVE MODE")
	giveUpOnALock(t, 86, "LOCK TABLE media_info IN ROW EXCLUSIVE MODE")
}

// Migration 87 alters "user", which every signed-in request reads, and
// user_settings. It gives up on a reader of either.
func TestOnboardingMarksGiveUpOnALock(t *testing.T) {
	giveUpOnALock(t, 87, `SELECT 1 FROM "user" LIMIT 1`)
	giveUpOnALock(t, 87, "SELECT 1 FROM user_settings LIMIT 1")
}

// Migration 88 counts funded_vp from the funded pledges and takes the expired
// mark off what they cover, and off nothing else.
func TestRecountFundedVP(t *testing.T) {
	db := pgtest.Empty(t)
	col := migrations.NewCollection()
	PopulateTorrentSizeBytes(col, nil)
	PopulateUserTiers(col, nil)
	if err := col.DiscoverSQLMigrations("."); err != nil {
		t.Fatal(err)
	}
	for _, a := range [][]string{{"init"}, {"up", "87"}} {
		if _, _, err := col.Run(db, a...); err != nil {
			t.Fatalf("%v: %v", a, err)
		}
	}
	if _, err := db.Exec(`
		INSERT INTO "user" (email) SELECT n || '@example.com' FROM generate_series(1, 3) n;
		INSERT INTO vault.resource (resource_id, name, required_vp, funded_vp, funded, expired, expired_at, funded_at) VALUES
			('paid',    '', 5.1, 0,    false, true,  now(), NULL),
			('short',   '', 5.1, 5.1,  true,  false, NULL, '2026-01-01'),
			('right',   '', 5.1, 5.1,  true,  false, NULL, '2026-01-01'),
			('lost',    '', 5.1, 5.1,  false, true,  now(), NULL),
			('part',    '', 5.1, 0,    false, true,  now(), NULL),
			('nobody',  '', 5.1, 0,    false, true,  now(), NULL),
			('ghost',   '', 5.1, 5.1,  true,  false, NULL, '2026-01-01');
		INSERT INTO vault.pledge (resource_id, user_id, amount, funded)
			SELECT r, u.user_id, CASE r WHEN 'part' THEN 1 ELSE 5.1 END, f FROM (VALUES ('paid', 1, true), ('paid', 2, false), ('short', 1, true), ('short', 2, true),
				('short', 3, false), ('right', 1, true), ('lost', 1, false), ('part', 1, true), ('ghost', 1, false)) x(r, n, f)
			JOIN "user" u ON u.email = x.n || '@example.com'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := col.Run(db, "up", "88"); err != nil {
		t.Fatal(err)
	}
	var got string
	if _, err := db.QueryOne(pg.Scan(&got), `
		SELECT string_agg(concat_ws(' ', resource_id, funded_vp, CASE WHEN funded THEN 'funded' END, CASE WHEN expired THEN 'expired' END,
			CASE WHEN expired_at IS NOT NULL THEN 'dated' END, CASE WHEN funded_at = '2026-01-01' THEN 'old' WHEN funded_at IS NOT NULL THEN 'new' END), '; ' ORDER BY resource_id)
		FROM vault.resource`); err != nil {
		t.Fatal(err)
	}
	want := "ghost 5.1 funded old; lost 5.1 expired dated; nobody 0 expired dated; paid 5.1 funded new; part 1 expired dated; right 5.1 funded old; short 10.2 funded old"
	if got != want {
		t.Errorf("after 88:\n%s\nwant\n%s", got, want)
	}
}

// Migration 84 types the stored localized rows from tmdb.info and drops the
// rows of a number some cached search reads as the other type; the downs
// keep the row written last of a number both types hold.
func TestTmdbKeysData(t *testing.T) {
	db := pgtest.Empty(t)
	col := migrations.NewCollection()
	PopulateTorrentSizeBytes(col, nil)
	PopulateUserTiers(col, nil)
	if err := col.DiscoverSQLMigrations("."); err != nil {
		t.Fatal(err)
	}
	run := func(a ...string) {
		t.Helper()
		if _, _, err := col.Run(db, a...); err != nil {
			t.Fatalf("%v: %v", a, err)
		}
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(q string) string {
		t.Helper()
		var s string
		if _, err := db.QueryOne(pg.Scan(&s), `SELECT coalesce(string_agg(r, ' ' ORDER BY r), '') FROM (`+q+`) x(r)`); err != nil {
			t.Fatal(err)
		}
		return s
	}
	run("init")
	run("up", "82")
	// 1 a film, 2 a series, 3 a film some series search was cached for (its
	// series row overwritten by the film).
	exec(`INSERT INTO tmdb.info (tmdb_id, title, type, metadata) VALUES (1, 'f', 1, '{}'), (2, 's', 2, '{}'), (3, 'f', 1, '{}')`)
	exec(`INSERT INTO tmdb.query (title, type, tmdb_id) VALUES ('f', 1, 1), ('s', 2, 2), ('x', 2, 3)`)
	exec(`INSERT INTO tmdb.localized (tmdb_id, lang, title) VALUES (1, 'ru', 'ф'), (2, 'ru', 'с'), (3, 'ru', '?')`)
	run("up", "84")
	if got := rows(`SELECT tmdb_id || ':' || type FROM tmdb.localized`); got != "1:1 2:2" {
		t.Errorf("localized after up: %q, want 1:1 2:2", got)
	}
	exec(`INSERT INTO tmdb.info (tmdb_id, title, type, metadata, updated_at) VALUES (1, 's', 2, '{}', now() + interval '1 hour')`)
	exec(`INSERT INTO tmdb.localized (tmdb_id, type, lang, title, updated_at) VALUES (2, 1, 'ru', 'ф', now() - interval '1 hour')`)
	run("down")
	run("down")
	if got := rows(`SELECT tmdb_id || ':' || type FROM tmdb.info`); got != "1:2 2:2 3:1" {
		t.Errorf("info after down: %q, want 1:2 2:2 3:1", got)
	}
	if got := rows(`SELECT tmdb_id || ':' || title FROM tmdb.localized`); got != "1:ф 2:с" {
		t.Errorf("localized after down: %q, want 1:ф 2:с", got)
	}
	run("up", "84")
}
