package models

import (
	"context"
	"testing"

	"github.com/webtor-io/web-ui/models/pgtest"
)

// cleanup-matches judges a single-word row against the original title too
// (enrich.IsRejectableMatch). tmdb.info holds it, the metadata tables do
// not: the listing reads it by either video id form and the row's type, for
// a title of one word only, a decomposed one included.
func TestListMetadataMatchesOriginalTitle(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO tmdb.info (tmdb_id, type, imdb_id, title, metadata) VALUES
			(9000801, 1, 'tt9000801', 'The Coast Light', '{"original_title": "Kystlys"}'),
			(9000802, 1, NULL, 'Saltwater Days', '{"original_title": "Saltvand"}'),
			(9000802, 2, NULL, 'The Harbour Clerk', '{"original_name": "Havlys"}')`,
		`INSERT INTO media_info (resource_id, status) VALUES ('0e9000801', 0)`,
		`INSERT INTO movie_metadata (video_id, title) VALUES ('tt9000801', 'The Coast Light'), ('tmdb9000802', 'Saltwater Days')`,
		`INSERT INTO series_metadata (video_id, title) VALUES ('tmdb9000802', 'The Harbour Clerk')`,
		`INSERT INTO movie (resource_id, title, movie_metadata_id)
			SELECT '0e9000801', v.title, mm.movie_metadata_id FROM movie_metadata mm
			JOIN (VALUES ('Kystlys', 'tt9000801'), ('Coast Light', 'tt9000801'), (E'Saltva\u0308nd', 'tmdb9000802')) AS v(title, video_id)
			USING (video_id)`,
		`INSERT INTO series (resource_id, title, series_metadata_id)
			SELECT '0e9000801', 'Havlys', series_metadata_id FROM series_metadata`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	mm, err := ListMovieMetadataMatches(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	sm, err := ListSeriesMetadataMatches(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range append(mm, sm...) {
		got[r.QueryTitle] = r.OriginalTitle
	}
	want := map[string]string{
		"Kystlys":        "Kystlys",  // by IMDb id
		"Saltva\u0308nd": "Saltvand", // by tmdb<id>, one word once composed
		"Coast Light":    "",         // two words: never judged on it
		"Havlys":         "Havlys",   // the series row of the same tmdb id
	}
	if len(got) != len(want) {
		t.Errorf("listed %q, want %q", got, want)
	}
	for title, o := range want {
		if got[title] != o {
			t.Errorf("%q: original title %q, want %q", title, got[title], o)
		}
	}
}
