package enrich

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/go-pg/pg/v10"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/stremio"
)

// Library titles without metadata: Stremio keeps their ids, and so does the try
// of a title. The daily refresh finds nothing again and must not rename them.
func TestRefreshKeepsStremioIDs(t *testing.T) {
	const movieID, packID, seriesID = "00000000000000000000000000000000000007a1", "00000000000000000000000000000000000007a2", "00000000000000000000000000000000000007a3"
	files := map[string][]string{movieID: {judgedMovie}, packID: packFiles, seriesID: seriesFiles()}
	enrich, e := enrichFixtureLookup(t, files, nil, &fakeMapper{name: tmdbName})
	db, u := e.pg.Get(), &auth.User{}
	if _, err := db.QueryOne(pg.Scan(&u.ID), `INSERT INTO "user" (email) VALUES ('a@example.com') RETURNING user_id`); err != nil {
		t.Fatal(err)
	}
	lib := stremio.NewLibrary("https://example.com", db, u, nil, nil)
	ids := func(ct string) (ids []string) {
		t.Helper()
		c, err := lib.GetCatalog(context.Background(), ct)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range c.Metas {
			ids = append(ids, m.ID)
		}
		slices.Sort(ids)
		return
	}
	for id := range files {
		enrich(id, "")
		if _, err := db.Exec(`INSERT INTO library (user_id, resource_id) VALUES (?, ?)`, u.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	movies, series := ids("movie"), ids("series")
	if len(movies) != 1+len(packFiles) || len(series) != 1 {
		t.Fatalf("listed %q and %q", movies, series)
	}
	for id := range files {
		again(t, e, id, false)
	}
	if m, s := ids("movie"), ids("series"); !reflect.DeepEqual(m, movies) || !reflect.DeepEqual(s, series) {
		t.Errorf("after the refresh %q and %q, were %q and %q", m, s, movies, series)
	}
}
