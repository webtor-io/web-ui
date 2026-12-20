package enrich

import (
	"context"
	"reflect"
	"strings"
	"testing"

	tm "github.com/webtor-io/web-ui/models/tmdb"
)

// tmdb.info was written once, at the first match: a series cached while its
// season aired kept asking to subscribe long after the finale. RefreshAiring
// fetches again what the cache calls airing and may be wrong about: past its
// next episode first, then rows older than a week; never a fresh row waiting
// for an episode still to come, a finished series or a film.
func TestRefreshAiringRefetchesStaleSeries(t *testing.T) {
	ended := map[string]any{"name": "S", "status": "Ended", "in_production": false,
		"last_episode_to_air": map[string]any{"season_number": 1.0}}
	fake := &fakeTMDB{details: func(path string) map[string]any {
		if strings.HasPrefix(path, "/3/tv/") {
			return ended
		}
		return nil
	}}
	s, db := tmdbOnPostgres(t, fake)
	ctx := context.Background()
	airing := func(next string) map[string]any {
		md := map[string]any{"name": "S", "status": "Returning Series", "in_production": true,
			"last_episode_to_air": map[string]any{"season_number": 1.0}}
		if next != "" {
			md["next_episode_to_air"] = map[string]any{"air_date": next, "season_number": 1.0}
		}
		return md
	}
	seedInfo(t, db, 1, tm.TmdbTypeSeries, map[string]any{"name": "S", "status": "Returning Series", "imdb_id": "tt1",
		"next_episode_to_air": map[string]any{"air_date": "2000-01-01", "season_number": 1.0}})
	seedInfo(t, db, 2, tm.TmdbTypeSeries, airing("2999-01-01"))
	seedInfo(t, db, 3, tm.TmdbTypeSeries, airing(""))
	seedInfo(t, db, 4, tm.TmdbTypeSeries, map[string]any{"name": "S", "status": "Planned", "in_production": true})
	seedInfo(t, db, 5, tm.TmdbTypeSeries, ended)
	seedInfo(t, db, 6, tm.TmdbTypeMovie, map[string]any{"title": "M", "status": "Returning Series", "in_production": true})
	// The table's trigger stamps every UPDATE with now(): off while aging rows.
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`ALTER TABLE tmdb.info DISABLE TRIGGER trg_updated_at_tmdb_info`)
	for id, age := range map[int]string{3: "30 days", 4: "20 days", 5: "30 days", 6: "30 days"} {
		exec(`UPDATE tmdb.info SET updated_at = now() - ?::interval WHERE tmdb_id = ?`, age, id)
	}
	exec(`ALTER TABLE tmdb.info ENABLE TRIGGER trg_updated_at_tmdb_info`)
	if a, err := s.IsSeasonAiring(ctx, "tt1", 1); err != nil || !a {
		t.Fatal("seeded series 1 should read as airing")
	}
	run := func(limit int, want ...string) {
		t.Helper()
		before := len(fake.calls())
		if _, err := s.RefreshAiring(ctx, limit); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range fake.calls()[before:] {
			if path := c[:strings.Index(c, "?")]; !strings.HasSuffix(path, "/external_ids") {
				got = append(got, path)
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("limit %d fetched %v, want %v", limit, got, want)
		}
	}
	run(2, "/3/tv/1", "/3/tv/3")
	// Fetched rows that ended are no longer asked about.
	run(10, "/3/tv/4")
	run(10)
	if a, err := s.IsSeasonAiring(ctx, "tt1", 1); err != nil || a {
		t.Fatal("series 1 still reads as airing after the refresh")
	}
}
