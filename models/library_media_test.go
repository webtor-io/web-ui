package models

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"
)

// Media is an exact partition: every library row lands in exactly one of
// Movies, Series, Clips and Other, with priority clip > movie > series, also
// while enrichment leaves a clip a stale movie row, series row or both, or a
// torrent both a movie and a series: all eight combinations of clip, movie
// and series rows are here. The lists the API and WebDAV movies/ and series/ read agree with
// the tabs, and the counts agree with the lists (Movies and Series count
// cards: a pack of two is two).
func TestLibraryMediaPartition(t *testing.T) {
	ctx := context.Background()
	db := startTestPostgres(t)
	owner := createTestUser(t, db, "media-owner@example.com")
	other := createTestUser(t, db, "media-other@example.com")
	const (
		plain      = "1000000000000000000000000000000000000001" // no media_info
		pack       = "1000000000000000000000000000000000000002" // two movies
		show       = "1000000000000000000000000000000000000003"
		both       = "1000000000000000000000000000000000000004" // movie and series rows
		processing = "1000000000000000000000000000000000000005"
		staleClip  = "a71016d624820000000000000000000000000006" // a clip with an old movie row
		clip       = "a71016d624820000000000000000000000000007"
		kindless   = "a71016d624820000000000000000000000000008" // a link from before migration 80
		upload     = "9c5db5752b7c0000000000000000000000000009" // an upload that is a movie
		clipShow   = "a71016d62482000000000000000000000000000a" // a clip with an old series row
		clipBoth   = "a71016d62482000000000000000000000000000b" // a clip with old movie and series rows
	)
	want := map[string]string{
		plain: "other", pack: "movies", show: "series", both: "movies", processing: "other",
		staleClip: "clips", clip: "clips", kindless: "other", upload: "movies",
		clipShow: "clips", clipBoth: "clips",
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	for id := range want {
		putLibraryRow(t, db, owner, id, id, now, nil)
	}
	// Someone else's row of the same resource counts for no one else.
	exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, 'x')`, other, pack)
	for _, id := range []string{pack, show, both, staleClip, upload, clipShow, clipBoth} {
		exec(`INSERT INTO media_info (resource_id, status) VALUES (?, ?)`, id, MediaInfoStatusDone)
	}
	exec(`INSERT INTO media_info (resource_id, status) VALUES (?, ?)`, processing, MediaInfoStatusProcessing)
	for _, id := range []string{pack, pack, both, staleClip, upload, clipBoth} {
		exec(`INSERT INTO movie (resource_id, title) VALUES (?, 'm')`, id)
	}
	for _, id := range []string{show, both, clipShow, clipBoth} {
		exec(`INSERT INTO series (resource_id, title) VALUES (?, 's')`, id)
	}
	exec(`UPDATE torrent_resource SET link_kind = ?, link_host = 'v.example' WHERE resource_id IN (?, ?, ?, ?)`, LinkKindClip, staleClip, clip, clipShow, clipBoth)
	exec(`INSERT INTO resource_metadata (resource_id, is_adult) VALUES (?, true)`, staleClip)

	movies, err := GetLibraryMovieListFiltered(ctx, db, owner, SortTypeRecentlyAdded, LibraryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	series, err := GetLibrarySeriesListFiltered(ctx, db, owner, SortTypeRecentlyAdded, LibraryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	clips, err := GetLibraryTorrentsList(ctx, db, owner, SortTypeName, LibraryClips)
	if err != nil {
		t.Fatal(err)
	}
	others, err := GetLibraryTorrentsList(ctx, db, owner, SortTypeName, LibraryOther)
	if err != nil {
		t.Fatal(err)
	}
	tabs := map[string][]string{}
	for _, m := range movies {
		tabs["movies"] = append(tabs["movies"], m.ResourceID)
	}
	for _, s := range series {
		tabs["series"] = append(tabs["series"], s.ResourceID)
	}
	for _, l := range clips {
		tabs["clips"] = append(tabs["clips"], l.ResourceID)
		// The row's frame goes through /raw/ for a user who opted in.
		if l.IsAdult() != (l.ResourceID == staleClip) {
			t.Errorf("%s: IsAdult %v", l.ResourceID, l.IsAdult())
		}
	}
	for _, l := range others {
		tabs["other"] = append(tabs["other"], l.ResourceID)
	}
	for id, tab := range want {
		var in []string
		for _, name := range []string{"movies", "series", "clips", "other"} {
			if slices.Contains(tabs[name], id) {
				in = append(in, name)
			}
		}
		if !reflect.DeepEqual(in, []string{tab}) {
			t.Errorf("%s is in %v, want only %s", id, in, tab)
		}
	}

	// The API's item.media names the one tab a row is in; a row in no
	// collection has an empty list of them, not none; someone else's row is
	// not labelled for the owner.
	labels, err := GetLibraryLabels(ctx, db, owner, append(slices.Collect(maps.Keys(want)), "2000000000000000000000000000000000000000"))
	if err != nil {
		t.Fatal(err)
	}
	media := map[string]string{"movies": MediaMovie, "series": MediaSeries, "clips": MediaClip, "other": MediaOther}
	for id, tab := range want {
		if lb := labels[id]; lb == nil || lb.Media != media[tab] || lb.Collections == nil {
			t.Errorf("%s labelled %+v, want media %s and no collections", id, lb, media[tab])
		}
	}
	if len(labels) != len(want) {
		t.Errorf("%d rows labelled, want %d", len(labels), len(want))
	}
	if lb, err := GetLibraryLabels(ctx, db, other, []string{plain}); err != nil || len(lb) != 0 {
		t.Errorf("another user's labels of the owner's row: %v, %v", lb, err)
	}

	// The API's type=movies|series and WebDAV movies/, series/ list rows, not
	// cards, under the same guards.
	rows := func(ls []*Library, err error) []string {
		t.Helper()
		ids := libraryIDs(t, ls, err)
		slices.Sort(ids)
		return slices.Compact(ids)
	}
	tabRows := func(tab string) []string {
		ids := slices.Clone(tabs[tab])
		slices.Sort(ids)
		return slices.Compact(ids)
	}
	if got := rows(GetLibraryMovieTorrentList(ctx, db, owner, SortTypeName, "")); !reflect.DeepEqual(got, tabRows("movies")) {
		t.Errorf("movie rows %v, want the Movies tab's %v", got, tabRows("movies"))
	}
	if got := rows(GetLibrarySeriesTorrentList(ctx, db, owner, SortTypeName, "")); !reflect.DeepEqual(got, tabRows("series")) {
		t.Errorf("series rows %v, want the Series tab's %v", got, tabRows("series"))
	}

	cnt, err := GetLibraryCounts(ctx, db, owner)
	if err != nil {
		t.Fatal(err)
	}
	wantCnt := LibraryCounts{All: 11, Torrents: 5, Uploads: 1, Links: 5,
		Movies: len(movies), Series: len(series), Clips: len(clips), Other: len(others)}
	if *cnt != wantCnt {
		t.Errorf("counts %+v, want %+v", *cnt, wantCnt)
	}
	if len(movies) != 4 {
		t.Errorf("%d movie cards, want 4: the pack's two, the movie and series row's, the upload's", len(movies))
	}
}
