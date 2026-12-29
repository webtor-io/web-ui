package models

import (
	"context"
	"errors"
	"testing"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
)

// The daily refresh writes a resource's rows anew. The Stremio addon lists a
// library title without metadata by the id of its row and asks for it by that
// id later, so the row of the same file, or of the only series, keeps it. A link
// found for the row that was there is not written to the one in its place.
func TestReplaceKeepsTheIDs(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	u := createTestUser(t, db, "a@example.com")
	const id = "r1"
	for _, q := range []string{`INSERT INTO media_info (resource_id, status) VALUES (?1, 3)`, `INSERT INTO library (user_id, resource_id) VALUES (?0, ?1)`} {
		if _, err := db.Exec(q, u, id); err != nil {
			t.Fatal(err)
		}
	}
	movies := func(paths ...string) map[string]*Movie {
		t.Helper()
		var ms []*Movie
		for _, p := range paths {
			ms = append(ms, &Movie{VideoContent: &VideoContent{ResourceID: id, Title: p}, Path: &p})
		}
		if err := ReplaceMoviesForResource(ctx, db, id, ms); err != nil {
			t.Fatal(err)
		}
		stored, err := GetMoviesByResourceID(ctx, db, id)
		if err != nil || len(stored) != len(paths) {
			t.Fatalf("%d movies, %v; want %d", len(stored), err, len(paths))
		}
		by := map[string]*Movie{}
		for _, m := range stored {
			by[*m.Path] = m
		}
		return by
	}
	was := movies("/a.mkv", "/b.mkv")
	now := movies("/c.mkv", "/b.mkv")
	if now["/b.mkv"].MovieID != was["/b.mkv"].MovieID || now["/c.mkv"].MovieID == was["/a.mkv"].MovieID {
		t.Errorf("movies %v, were %v: want the id of /b.mkv kept and one of its own for /c.mkv", now, was)
	}
	if m, err := GetMovieByID(ctx, db, u, was["/b.mkv"].MovieID.String()); err != nil || *m.Path != "/b.mkv" {
		t.Errorf("by the id of before: %+v, %v", m, err)
	}

	series := func(titles ...string) []*Series {
		t.Helper()
		var ss []*Series
		for _, title := range titles {
			s := &Series{SeriesID: uuid.NewV4(), VideoContent: &VideoContent{ResourceID: id, Title: title}}
			s.Episodes = []*Episode{{SeriesID: s.SeriesID, ResourceID: id, Season: new(int16(1)), Episode: new(int16(2))}}
			ss = append(ss, s)
		}
		if err := ReplaceSeriesForResource(ctx, db, id, ss); err != nil {
			t.Fatal(err)
		}
		stored, err := GetSeriesByResourceID(ctx, db, id)
		if err != nil || len(stored) != len(titles) {
			t.Fatalf("%d series, %v; want %d", len(stored), err, len(titles))
		}
		return stored
	}
	show := series("A show")[0]
	again := series("A show")[0]
	if s, err := GetSeriesByID(ctx, db, u, show.SeriesID.String()); err != nil || s.GetEpisode(1, 2) == nil {
		t.Errorf("by the id of before: %+v, %v; want its episode", s, err)
	}
	if _, err := GetSeriesWithEpisodes(ctx, db, show); !errors.Is(err, pg.ErrNoRows) {
		t.Errorf("the row that was there: %v, want none", err)
	}

	md, err := UpsertMovieMetadata(ctx, db, &VideoMetadata{VideoID: "tt1", Title: "A film"})
	if err != nil {
		t.Fatal(err)
	}
	smd, err := UpsertSeriesMetadata(ctx, db, &VideoMetadata{VideoID: "tt2", Title: "A show"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		movie  *Movie
		series *Series
		linked int
	}{{was["/b.mkv"], show, 0}, {now["/b.mkv"], again, 2}} {
		if err := LinkMovieToMetadata(ctx, db, c.movie, md); err != nil {
			t.Fatal(err)
		}
		if err := LinkSeriesToMetadata(ctx, db, c.series, smd); err != nil {
			t.Fatal(err)
		}
		var n int
		if _, err := db.QueryOne(pg.Scan(&n), `SELECT count(movie_metadata_id) + (SELECT count(series_metadata_id) FROM series) FROM movie`); err != nil || n != c.linked {
			t.Errorf("%d rows linked, %v; want %d", n, err, c.linked)
		}
	}

	// Two shows of one torrent: whose id it was cannot be told.
	two := series("A show", "Another show")
	if one := series("A show")[0]; uuid.Equal(one.SeriesID, two[0].SeriesID) || uuid.Equal(one.SeriesID, two[1].SeriesID) {
		t.Error("one of two shows gave its id away")
	}
}
