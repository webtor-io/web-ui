package models

import (
	"context"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/go-pg/pg/v10"
)

// A row has a picture exactly where the poster route finds one
// (poster_resolver.Resolve): a matched movie's or series' poster, or a
// thumbnail while media_info knows the resource; in every row list, so in
// every tab. The column is read-only: adding a row and renaming it still
// work.
func TestLibraryHasPicture(t *testing.T) {
	ctx := context.Background()
	db := startTestPostgres(t)
	uid := createTestUser(t, db, "picture@example.com")
	const (
		movie       = "2000000000000000000000000000000000000001"
		series      = "2000000000000000000000000000000000000002"
		frame       = "2000000000000000000000000000000000000003" // a thumbnail
		purged      = "2000000000000000000000000000000000000004" // a thumbnail without media_info
		bare        = "2000000000000000000000000000000000000005" // media_info alone
		unknown     = "2000000000000000000000000000000000000006" // nothing at all
		noPoster    = "2000000000000000000000000000000000000007" // a movie matched, no poster
		noVideoID   = "2000000000000000000000000000000000000008" // a movie's poster without its video_id
		unmatched   = "2000000000000000000000000000000000000009" // a movie row without metadata
		showNoPic   = "200000000000000000000000000000000000000a" // a series matched, no poster
		showNoID    = "200000000000000000000000000000000000000b" // a series' poster without its video_id
		cover       = UploadPrefix + "0000000000000000000000000001"
		clipFrame   = "a71016d624820000000000000000000000000001"
		clipNoFrame = "a71016d624820000000000000000000000000002"
		link        = "a71016d624820000000000000000000000000003"
	)
	want := map[string]bool{
		movie: true, series: true, frame: true, purged: false, bare: false, unknown: false,
		noPoster: false, noVideoID: false, unmatched: false, showNoPic: false, showNoID: false,
		cover: true, clipFrame: true, clipNoFrame: false, link: false,
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for id := range want {
		putLibraryRow(t, db, uid, id, id, time.Now(), nil)
		if id != purged && id != unknown {
			exec(`INSERT INTO media_info (resource_id, status) VALUES (?, ?)`, id, MediaInfoStatusDone)
		}
	}
	exec(`UPDATE torrent_resource SET link_kind = ? WHERE resource_id IN (?, ?)`, LinkKindClip, clipFrame, clipNoFrame)
	exec(`UPDATE torrent_resource SET link_kind = 'direct' WHERE resource_id = ?`, link)
	md := func(table string, videoID, poster any) (id string) {
		t.Helper()
		if _, err := db.QueryOne(pg.Scan(&id), `INSERT INTO `+table+`_metadata (video_id, title, poster_url) VALUES (?, 't', ?) RETURNING `+table+`_metadata_id`, videoID, poster); err != nil {
			t.Fatal(err)
		}
		return
	}
	exec(`INSERT INTO movie (resource_id, title, movie_metadata_id) VALUES (?, 'm', ?)`, movie, md("movie", "tt1", "https://img.example/1.jpg"))
	exec(`INSERT INTO series (resource_id, title, series_metadata_id) VALUES (?, 's', ?)`, series, md("series", "tt2", "https://img.example/2.jpg"))
	exec(`INSERT INTO movie (resource_id, title, movie_metadata_id) VALUES (?, 'm', ?)`, noPoster, md("movie", "tt3", nil))
	exec(`INSERT INTO movie (resource_id, title, movie_metadata_id) VALUES (?, 'm', ?)`, noVideoID, md("movie", nil, "https://img.example/4.jpg"))
	exec(`INSERT INTO series (resource_id, title, series_metadata_id) VALUES (?, 's', ?)`, showNoPic, md("series", "tt5", ""))
	exec(`INSERT INTO series (resource_id, title, series_metadata_id) VALUES (?, 's', ?)`, showNoID, md("series", nil, "https://img.example/6.jpg"))
	exec(`INSERT INTO movie (resource_id, title) VALUES (?, 'm')`, unmatched)
	for _, id := range []string{frame, purged, cover, clipFrame} {
		exec(`INSERT INTO thumbnail (resource_id, path, source_kind, hash, format, size) VALUES (?, 'p', 2, ?, 'jpg', 1)`, id, id)
	}

	for _, kind := range []LibraryKind{LibraryAll, LibraryTorrents, LibraryUploads, LibraryLinks, LibraryClips, LibraryOther} {
		ls, err := GetLibraryRows(ctx, db, uid, SortTypeName, kind)
		if err != nil {
			t.Fatal(err)
		}
		if len(ls) == 0 {
			t.Errorf("kind %d: no rows", kind)
		}
		for _, l := range ls {
			if l.HasPicture != want[l.ResourceID] {
				t.Errorf("kind %d, %s: HasPicture %v, want %v", kind, l.ResourceID, l.HasPicture, want[l.ResourceID])
			}
			// The rest of the row is still read.
			if l.Name != l.ResourceID || l.Torrent == nil || l.Torrent.ResourceID != l.ResourceID {
				t.Errorf("kind %d, %s: row read as %+v", kind, l.ResourceID, l)
			}
		}
	}

	// go-pg never writes the column: a row still goes in and is renamed.
	added, err := AddTorrentToLibrary(ctx, db, uid, "2000000000000000000000000000000000000010", &metainfo.Info{Name: "new", Length: 1}, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	added.HasPicture = true
	added.Name = "renamed"
	if err := UpdateLibraryName(ctx, db, added); err != nil {
		t.Fatal(err)
	}

	// A column the model does not know yet (a migration that lands before
	// the code reading it: stage migrates the prod database first) leaves
	// the lists working.
	exec(`ALTER TABLE library ADD COLUMN zz_later uuid`)
	ls, err := GetLibraryRows(ctx, db, uid, SortTypeName, LibraryAll)
	if err != nil {
		t.Fatalf("with a column the model lacks: %v", err)
	}
	if len(ls) != len(want)+1 {
		t.Errorf("with a column the model lacks: %d rows, want %d", len(ls), len(want)+1)
	}
}
