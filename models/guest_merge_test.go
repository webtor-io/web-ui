package models

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	uuid "github.com/satori/go.uuid"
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

// A guest library reads like an account's that holds the same torrents: every
// list, sort, filter, count and genre of the page, over one fixture.
func TestGuestLibraryReadsLikeAnAccounts(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	const link, clip = "a71016d624820000000000000000000000000001", "a71016d624820000000000000000000000000002"
	film, show, plain, purged := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40)
	owner, other := createTestUser(t, db, "owner@example.com"), createTestUser(t, db, "other@example.com")
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var guest []*Library
	for i, id := range []string{film, show, plain, link, clip} {
		at := t0.Add(time.Duration(i*7%5) * time.Hour)
		exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, ?, 3, 9)`, id, "name-"+id[len(id)-1:])
		exec(`INSERT INTO library (user_id, resource_id, name, created_at) SELECT ?, resource_id, name, ? FROM torrent_resource WHERE resource_id = ?`, owner, at, id)
		guest = append(guest, &Library{ResourceID: id, CreatedAt: at})
	}
	guest = append(guest, &Library{ResourceID: purged, CreatedAt: t0}) // no resource row: in no list and no count
	exec(`UPDATE torrent_resource SET link_kind = ? WHERE resource_id = ?`, LinkKindClip, clip)
	for _, id := range []string{film, show} {
		exec(`INSERT INTO media_info (resource_id, status) VALUES (?, ?)`, id, MediaInfoStatusDone)
	}
	exec(`INSERT INTO movie_metadata (video_id, title, year, genres, poster_url) VALUES ('tt1', 'F', 2001, '{drama,war}', 'p')`)
	exec(`INSERT INTO movie (resource_id, title, movie_metadata_id) SELECT ?, 'F', movie_metadata_id FROM movie_metadata`, film)
	exec(`INSERT INTO series_metadata (video_id, title, year, genres) VALUES ('tt2', 'S', 2002, '{comedy}')`)
	exec(`INSERT INTO series (resource_id, title, series_metadata_id) SELECT ?, 'S', series_metadata_id FROM series_metadata`, show)
	exec(`INSERT INTO resource_metadata (resource_id, is_adult) VALUES (?, true)`, show)
	exec(`INSERT INTO movie_status (user_id, video_id, watched, source) VALUES (?, 'tt1', true, 1)`, other)
	// A column the model does not know yet (a migration that lands before the
	// code reading it) leaves the lists working.
	exec(`ALTER TABLE torrent_resource ADD COLUMN zz_later uuid`)
	exec(`ALTER TABLE library ADD COLUMN zz_later uuid`)

	same := func(name string, n int, account, guest any, errs ...error) {
		t.Helper()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if got := reflect.ValueOf(guest).Len(); got != n {
			t.Errorf("%s: %d of the guest's, want %d", name, got, n)
		}
		if a, g := fmt.Sprintf("%+v", account), fmt.Sprintf("%+v", guest); a != g {
			t.Errorf("%s:\naccount %s\nguest   %s", name, a, g)
		}
	}
	type row struct {
		id, name, torrent string
		at                time.Time
		adult, picture    bool
	}
	rows := func(ls []*Library) (out []row) {
		for _, l := range ls {
			out = append(out, row{l.ResourceID, l.Name, l.Torrent.Name, l.CreatedAt.UTC(), l.IsAdult(), l.HasPicture})
		}
		return
	}
	for kind, n := range map[LibraryKind]int{LibraryAll: 5, LibraryTorrents: 3, LibraryUploads: 0, LibraryLinks: 2, LibraryClips: 1, LibraryOther: 2} {
		for _, sort := range []SortType{SortTypeRecentlyAdded, SortTypeName} {
			a, errA := GetLibraryRows(ctx, db, owner, sort, kind)
			g, errG := GetLibraryRows(ctx, db, uuid.Nil, sort, kind, guest...)
			same(fmt.Sprintf("rows of kind %d by %v", kind, sort), n, rows(a), rows(g), errA, errG)
		}
	}
	type card struct{ id, title string }
	for f, n := range map[LibraryFilter]int{{}: 1, {Genre: "drama"}: 1, {Genre: "comedy"}: 0, {Watched: "unwatched"}: 1} {
		cards := func(ls []*Movie) (out []card) {
			for _, m := range ls {
				out = append(out, card{m.ResourceID, m.MovieMetadata.Title})
			}
			return
		}
		a, errA := GetLibraryMovieListFiltered(ctx, db, owner, SortTypeYear, f)
		g, errG := GetLibraryMovieListFiltered(ctx, db, uuid.Nil, SortTypeYear, f, guest...)
		same(fmt.Sprintf("movies %+v", f), n, cards(a), cards(g), errA, errG)
	}
	seriesCards := func(ls []*Series) (out []card) {
		for _, m := range ls {
			out = append(out, card{m.ResourceID, m.SeriesMetadata.Title})
		}
		return
	}
	as, errA := GetLibrarySeriesListFiltered(ctx, db, owner, SortTypeName, LibraryFilter{Genre: "comedy"})
	gs, errG := GetLibrarySeriesListFiltered(ctx, db, uuid.Nil, SortTypeName, LibraryFilter{Genre: "comedy"}, guest...)
	same("series", 1, seriesCards(as), seriesCards(gs), errA, errG)

	for ct, n := range map[ContentType]int{ContentTypeMovie: 2, ContentTypeSeries: 1} {
		a, errA := GetLibraryGenres(ctx, db, owner, ct)
		g, errG := GetLibraryGenres(ctx, db, uuid.Nil, ct, guest...)
		slices.Sort(a)
		slices.Sort(g)
		same("genres of "+string(ct), n, a, g, errA, errG)
	}
	a, errA := GetLibraryCounts(ctx, db, owner)
	g, errG := GetLibraryCounts(ctx, db, uuid.Nil, guest...)
	if errA != nil || errG != nil || *a != *g || g.All != 5 || g.Movies != 1 || g.Series != 1 || g.Clips != 1 {
		t.Errorf("counts: account %+v, %v; guest %+v, %v", a, errA, g, errG)
	}
	// With no items it is the table, where uuid.Nil has no rows.
	if ls, err := GetLibraryRows(ctx, db, uuid.Nil, SortTypeName, LibraryAll); len(ls) != 0 || err != nil {
		t.Errorf("nothing saved: %d rows, %v", len(ls), err)
	}
}
