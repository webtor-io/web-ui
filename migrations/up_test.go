package migrations

import (
	"fmt"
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

// Migration 88's foreign key locks "user" against writers, which every
// sign-up and tier change is. It gives up the same way.
func TestRewardGivesUpOnALock(t *testing.T) {
	giveUpOnALock(t, 88, `LOCK TABLE "user" IN ROW EXCLUSIVE MODE`)
}

// Migration 89 alters reward, which every page with a free copy on it reads. It
// gives up on a reader the same way.
func TestRewardTermsGiveUpOnALock(t *testing.T) {
	giveUpOnALock(t, 89, "SELECT 1 FROM reward LIMIT 1")
}

// Migration 90 drops a column of it, and gives up the same way.
func TestRewardPerAccountGivesUpOnALock(t *testing.T) {
	giveUpOnALock(t, 90, "SELECT 1 FROM reward LIMIT 1")
}

// Migration 89 moves the days of the kind onto the rewards started on it, turns
// the kind into its number and lets an account have more than one. Its down puts
// the kind back, by name and switched off,
// and refuses, everything as it was, while somebody has two.
func TestRewardKeepsItsDays(t *testing.T) {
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
	want := func(when, q, want string) {
		t.Helper()
		var got string
		if _, err := db.QueryOne(pg.Scan(&got), `SELECT coalesce(string_agg(r, ' ' ORDER BY r), '') FROM (`+q+`) x(r)`); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if got != want {
			t.Errorf("%s: %q, want %q", when, got, want)
		}
	}
	const (
		kinds  = `SELECT kind || ':' || enabled || ':' || days || ':' || coalesce(max_gb::text, '-') FROM reward_kind`
		first  = `INSERT INTO reward (user_id, kind, resource_id, email_norm, ends_at) SELECT user_id, 'vault', 'r1', email, '2027-01-02T03:04:05Z' FROM "user"`
		second = `INSERT INTO reward (user_id, kind, resource_id, email_norm%s) SELECT user_id, 1, 'r2', email%s FROM "user"`
	)
	run("init")
	run("up", "88")
	exec(`UPDATE reward_kind SET days = 4 WHERE kind = 'vault'`)
	exec(`INSERT INTO "user" (email) VALUES ('a@example.com')`)
	exec(first)

	run("up", "89")
	const rows = `SELECT resource_id || ':' || kind || ':' || days || ':' || coalesce(rate::text, '-') || ':' || coalesce(content_id, '-') || ':' || coalesce(extract(epoch FROM ends_at)::int::text, '-') FROM reward`
	const kept = "r1:1:4:-:-:1798859045"
	want("up", rows, kept)
	want("up", `SELECT 'there' WHERE to_regclass('public.reward_kind') IS NOT NULL`, "")
	for _, q := range []string{
		fmt.Sprintf(second, "", ""), // no days
		fmt.Sprintf(second, ", days", ", 0"),
		fmt.Sprintf(second, ", days, rate", ", 1, 0"),
		`INSERT INTO reward (user_id, kind, resource_id, email_norm, days) SELECT user_id, 0, 'r2', email, 1 FROM "user"`,
	} {
		if _, err := db.Exec(q); err == nil {
			t.Errorf("written: %s", q)
		}
	}
	exec(fmt.Sprintf(second, ", days, rate, content_id", ", 2, 40, 'c'"))

	if _, _, err := col.Run(db, "down"); err == nil {
		t.Fatal("down went through with two rewards of a kind on one account")
	}
	if v, err := col.Version(db); err != nil || v != 89 {
		t.Errorf("version after the refused down: %d, %v; want 89", v, err)
	}
	want("down refused", rows, kept+" r2:1:2:40:c:-")

	exec(`DELETE FROM reward WHERE resource_id = 'r2'`)
	run("down")
	want("down", kinds, "vault:false:4:-")
	want("down", `SELECT resource_id || ':' || kind || ':' || extract(epoch FROM ends_at)::int FROM reward`, "r1:vault:1798859045")
	for _, q := range []string{
		`INSERT INTO reward (user_id, kind, resource_id, email_norm) SELECT user_id, 'vault', 'r2', email FROM "user"`,
		`WITH u AS (INSERT INTO "user" (email) VALUES ('b@example.com') RETURNING user_id)
			INSERT INTO reward (user_id, kind, email_norm) SELECT user_id, 'vault', 'a@example.com' FROM u`,
		`WITH u AS (INSERT INTO "user" (email) VALUES ('c@example.com') RETURNING user_id)
			INSERT INTO reward (user_id, kind, email_norm) SELECT user_id, 'none', 'c@example.com' FROM u`,
	} {
		if _, err := db.Exec(q); err == nil {
			t.Errorf("after down, written: %s", q)
		}
	}
	run("up", "89")
	want("up again", rows, kept)
}

// Migration 90 takes the address off the rewards and leaves the rest of the row;
// the down gives the column back, filled, so that 89 and its own down still work.
func TestRewardPerAccount(t *testing.T) {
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
	row := func(when, q, want string) {
		t.Helper()
		var got string
		if _, err := db.QueryOne(pg.Scan(&got), `SELECT `+q+` FROM reward`); err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", when, got, err, want)
		}
	}
	const kept = `kind || ':' || content_id || ':' || days || ':' || rate`
	run("init")
	run("up", "89")
	if _, err := db.Exec(`WITH u AS (INSERT INTO "user" (email) VALUES ('A.b+1@example.com') RETURNING user_id)
		INSERT INTO reward (user_id, kind, content_id, email_norm, days, rate) SELECT user_id, 3, 'tt1', 'a.b@example.com', 3, 50 FROM u`); err != nil {
		t.Fatal(err)
	}
	run("up", "90")
	row("up", kept, "3:tt1:3:50")
	if _, err := db.Exec(`SELECT email_norm FROM reward`); err == nil {
		t.Error("the address is still there")
	}
	run("down")
	row("down", kept+` || ':' || email_norm`, "3:tt1:3:50:a.b+1@example.com")
	if _, err := db.Exec(`UPDATE reward SET email_norm = NULL`); err == nil {
		t.Error("after down, a reward without an address")
	}
	run("up", "90")
	row("up again", kept, "3:tt1:3:50")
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
