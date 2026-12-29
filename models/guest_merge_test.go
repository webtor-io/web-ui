package models

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestMergeGuestKeepsAccountRowsAndLaterPositionWins(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	user := createTestUser(t, db, "merge@example.com")
	a, b, c := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	for _, id := range []string{a, b} {
		if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes, torrent_size_bytes) VALUES (?, ?, 1, 1, 0)`, id, "name-"+id[:1]); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name, created_at) VALUES (?, ?, 'mine', ?)`, user, a, t0.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		path string
		pos  float32
		at   time.Time
	}{{"/old.mkv", 50, t0}, {"/new.mkv", 70, t0.Add(2 * time.Hour)}} {
		if _, err := db.Exec(`INSERT INTO watch_history (user_id, resource_id, path, position, duration, updated_at) VALUES (?, ?, ?, ?, 100, ?)`, user, a, r.path, r.pos, r.at); err != nil {
			t.Fatal(err)
		}
	}
	// Everything an array literal has to escape, and letters that are not ASCII.
	const odd = `/Папка, {1}/it's "ё" \ 100%?.mkv`
	east := time.FixedZone("east", 3*60*60)
	n, err := MergeGuest(ctx, db, user,
		[]*Library{{ResourceID: a, CreatedAt: t0}, {ResourceID: b, CreatedAt: t0.Add(time.Hour).In(east)}, {ResourceID: c, CreatedAt: t0}},
		[]*WatchHistory{
			{ResourceID: a, Path: "/old.mkv", Position: 95, Duration: 100, Watched: true, UpdatedAt: t0.Add(time.Hour)}, // later: wins
			{ResourceID: a, Path: "/new.mkv", Position: 10, Duration: 100, UpdatedAt: t0.Add(time.Hour)},                // older: loses
			{ResourceID: b, Path: odd, Position: 30.1, Duration: 100.7, UpdatedAt: t0.In(east)},                         // new row
			// go-pg drops a NUL, so these two are one row to Postgres: the later stays.
			{ResourceID: b, Path: "/b.mkv\x00", Position: 2, Duration: 100, UpdatedAt: t0.Add(time.Hour)},
			{ResourceID: b, Path: "/b.mkv", Position: 1, Duration: 100, UpdatedAt: t0},
		})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 { // a, which the account had, and b; c is no resource here
		t.Errorf("moved %d", n)
	}
	var rows []Library
	if err := db.Model(&rows).Where("user_id = ?", user).Order("resource_id").Select(); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Name != "mine" || !rows[0].CreatedAt.Equal(t0.Add(-24*time.Hour)) ||
		rows[1].ResourceID != b || rows[1].Name != "name-b" || !rows[1].CreatedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("library: %+v", rows)
	}
	for _, w := range []struct {
		id, path string
		pos, dur float32
		watched  bool
	}{{a, "/old.mkv", 95, 100, true}, {a, "/new.mkv", 70, 100, false}, {b, odd, 30.1, 100.7, false}, {b, "/b.mkv", 2, 100, false}} {
		got, err := GetWatchPosition(ctx, db, user, w.id, w.path)
		if err != nil || got == nil || got.Position != w.pos || got.Duration != w.dur || got.Watched != w.watched {
			t.Errorf("%s: %+v, %v", w.path, got, err)
		}
	}
	// A guest row inserted keeps the guest's time (the trigger fires on UPDATE only).
	if got, _ := GetWatchPosition(ctx, db, user, b, odd); got == nil || !got.UpdatedAt.Equal(t0) || !got.CreatedAt.Equal(t0) {
		t.Errorf("a new row's times: %+v", got)
	}

	// Either half alone, and nothing at all.
	if n, err := MergeGuest(ctx, db, user, []*Library{{ResourceID: b, CreatedAt: t0}}, nil); n != 1 || err != nil {
		t.Errorf("library alone: %d, %v", n, err)
	}
	if n, err := MergeGuest(ctx, db, user, nil, []*WatchHistory{{ResourceID: b, Path: "/c.mkv", Position: 5, Duration: 100, UpdatedAt: t0}}); n != 0 || err != nil {
		t.Errorf("positions alone: %d, %v", n, err)
	}
	if got, _ := GetWatchPosition(ctx, db, user, b, "/c.mkv"); got == nil || got.Position != 5 {
		t.Errorf("positions alone: %+v", got)
	}
	if n, err := MergeGuest(ctx, db, user, nil, nil); n != 0 || err != nil {
		t.Errorf("nothing: %d, %v", n, err)
	}

	// Positions that fail take the library with them, so nothing was moved.
	if _, err := db.Exec(`ALTER TABLE watch_history RENAME TO gone`); err != nil {
		t.Fatal(err)
	}
	if n, err := MergeGuest(ctx, db, user, []*Library{{ResourceID: b, CreatedAt: t0}}, []*WatchHistory{{ResourceID: b, Path: "/d.mkv", Position: 5, Duration: 100, UpdatedAt: t0}}); n != 0 || err == nil {
		t.Errorf("positions failed: %d, %v", n, err)
	}
}
