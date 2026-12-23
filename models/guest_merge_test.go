package models

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/go-pg/pg/v10"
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
	n, first, err := MergeGuest(ctx, db, user,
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
	if n != 2 || first { // a, which the account had, and b; c is no resource here
		t.Errorf("moved %d, first %v", n, first)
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
	if n, _, err := MergeGuest(ctx, db, user, []*Library{{ResourceID: b, CreatedAt: t0}}, nil); n != 1 || err != nil {
		t.Errorf("library alone: %d, %v", n, err)
	}
	if n, _, err := MergeGuest(ctx, db, user, nil, []*WatchHistory{{ResourceID: b, Path: "/c.mkv", Position: 5, Duration: 100, UpdatedAt: t0}}); n != 0 || err != nil {
		t.Errorf("positions alone: %d, %v", n, err)
	}
	if got, _ := GetWatchPosition(ctx, db, user, b, "/c.mkv"); got == nil || got.Position != 5 {
		t.Errorf("positions alone: %+v", got)
	}
	if n, _, err := MergeGuest(ctx, db, user, nil, nil); n != 0 || err != nil {
		t.Errorf("nothing: %d, %v", n, err)
	}

	// Positions that fail take the library with them, so nothing was moved.
	if _, err := db.Exec(`ALTER TABLE watch_history RENAME TO gone`); err != nil {
		t.Fatal(err)
	}
	if n, _, err := MergeGuest(ctx, db, user, []*Library{{ResourceID: b, CreatedAt: t0}}, []*WatchHistory{{ResourceID: b, Path: "/d.mkv", Position: 5, Duration: 100, UpdatedAt: t0}}); n != 0 || err == nil {
		t.Errorf("positions failed: %d, %v", n, err)
	}
}

func TestAddResourceWritesNoLibraryRow(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	id, link := strings.Repeat("a", 40), "a71016d624820123456789abcdef0123456789ab"
	for range 2 { // again: the row that exists stays
		name, err := AddTorrentResource(ctx, db, id, &metainfo.Info{Name: "n", Length: 10}, 123)
		if err != nil || name != "n" {
			t.Fatalf("%q, %v", name, err)
		}
	}
	if err := AddLinkResource(ctx, db, link, "b.mp4", 7, LinkKindClip, "v.example"); err != nil {
		t.Fatal(err)
	}
	if r, err := GetResourceByID(ctx, db, id); err != nil || r == nil || r.Name != "n" || r.FileCount != 1 || r.SizeBytes != 10 || r.TorrentSizeBytes != 123 {
		t.Errorf("torrent: %+v, %v", r, err)
	}
	if r, err := GetResourceByID(ctx, db, link); err != nil || r == nil || r.Name != "b.mp4" || r.SizeBytes != 7 || !r.IsClip() || r.LinkHost != "v.example" {
		t.Errorf("link: %+v, %v", r, err)
	}
	if n, err := db.Model((*Library)(nil)).Count(); n != 0 || err != nil {
		t.Errorf("%d library rows, %v", n, err)
	}
}

func TestGetGuestLibraryRows(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	a, b, c := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{a, b} {
		exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, ?, 3, 9)`, id, "name-"+id[:1])
	}
	// b has a picture and is classified adult; nothing is known about a.
	exec(`INSERT INTO media_info (resource_id, status) VALUES (?, ?)`, b, MediaInfoStatusDone)
	exec(`INSERT INTO thumbnail (resource_id, path, source_kind, hash, format, size) VALUES (?, 'p', 2, 'h', 'jpg', 1)`, b)
	exec(`INSERT INTO resource_metadata (resource_id, is_adult) VALUES (?, true)`, b)
	// A column the model does not know yet (a migration that lands before the
	// code reading it) leaves the list working.
	exec(`ALTER TABLE torrent_resource ADD COLUMN zz_later uuid`)

	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	rows, err := GetGuestLibraryRows(ctx, db, []*Library{{ResourceID: b, CreatedAt: t1}, {ResourceID: c, CreatedAt: t0}, {ResourceID: a, CreatedAt: t0}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 { // c dropped
		t.Fatalf("%d rows", len(rows))
	}
	for i, w := range []struct {
		id, name string
		at       time.Time
		known    bool
	}{{b, "name-b", t1, true}, {a, "name-a", t0, false}} {
		r := rows[i]
		if r.ResourceID != w.id || r.Name != w.name || !r.CreatedAt.Equal(w.at) || r.IsAdult() != w.known || r.HasPicture != w.known {
			t.Errorf("row %d: %+v", i, r)
		}
		if r.Torrent == nil || r.Torrent.ResourceID != w.id || r.Torrent.Name != w.name || r.Torrent.FileCount != 3 || r.Torrent.SizeBytes != 9 {
			t.Errorf("row %d: torrent %+v", i, r.Torrent)
		}
	}
	// No items ask nothing: a database that would refuse the connection is not reached.
	dead := pg.Connect(&pg.Options{Addr: "127.0.0.1:1"})
	defer func() { _ = dead.Close() }()
	if rows, err := GetGuestLibraryRows(ctx, dead, nil); rows != nil || err != nil {
		t.Errorf("no items: %+v, %v", rows, err)
	}
}
