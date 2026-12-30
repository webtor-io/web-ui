package enrich

import (
	"context"
	"testing"

	"github.com/webtor-io/web-ui/models"
	tm "github.com/webtor-io/web-ui/models/tmdb"
)

// TMDB numbers films and series independently. A search cached as a series
// whose number a film then took over (before tmdb.info keyed on the type)
// must not read the film: the series is fetched by its number and stored
// next to it, and the film's own search still reads the film.
func TestMapCachedSearchReadsItsOwnType(t *testing.T) {
	fake := &fakeTMDB{details: func(path string) map[string]any {
		switch path {
		case "/3/tv/7?":
			return map[string]any{"id": 7.0, "name": "Series S", "first_air_date": "2024-08-14"}
		case "/3/tv/7/external_ids?":
			return map[string]any{"imdb_id": "ttS"}
		}
		return nil
	}}
	s, db := tmdbOnPostgres(t, fake)
	ctx := context.Background()
	id := 7
	for title, typ := range map[string]tm.TmdbType{"Series S": tm.TmdbTypeSeries, "Movie M": tm.TmdbTypeMovie} {
		if _, err := tm.InsertQueryIgnoreConflict(ctx, db, title, nil, typ, &id); err != nil {
			t.Fatal(err)
		}
	}
	seedInfo(t, db, 7, tm.TmdbTypeMovie, map[string]any{"title": "Movie M", "release_date": "1971-08-14", "imdb_id": "ttM"})

	series := func() *models.VideoMetadata {
		t.Helper()
		md, err := s.Map(ctx, &models.VideoContent{Title: "Series S"}, models.ContentTypeSeries, false)
		if err != nil {
			t.Fatal(err)
		}
		return md
	}
	if md := series(); md == nil || md.VideoID != "ttS" || md.Title != "Series S" {
		t.Fatalf("the series' cached search read %+v", md)
	}
	calls := len(fake.calls())
	if md := series(); md == nil || md.VideoID != "ttS" {
		t.Fatalf("the second read: %+v", md)
	}
	if n := len(fake.calls()); n != calls {
		t.Errorf("the stored series was fetched again: %d calls, want %d", n, calls)
	}

	md, err := s.Map(ctx, &models.VideoContent{Title: "Movie M"}, models.ContentTypeMovie, false)
	if err != nil || md == nil || md.VideoID != "ttM" || md.Title != "Movie M" {
		t.Fatalf("the film's cached search read %+v, %v", md, err)
	}

	// Asked for as a film, the way a film's row asks after Kinopoisk or OMDB
	// found the entry, the series says what it is.
	for id, want := range map[string]models.ContentType{"ttS": models.ContentTypeSeries, "ttM": models.ContentTypeMovie} {
		if md, err := s.MapByID(ctx, id, models.ContentTypeMovie, false); err != nil || md == nil || md.Kind != want {
			t.Errorf("%s read %+v, %v; want a %s", id, md, err, want)
		}
	}
}
