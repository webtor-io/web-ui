package stremio

import (
	"context"
	"strings"
	"testing"

	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
)

// A linked pack without episode numbers keeps its own wt- id: under the show's
// id Stremio asks for episodes by number, and none of its files has one.
func TestLibraryCatalogUnnumberedSeries(t *testing.T) {
	db := pgtest.Start(t)
	u := uuid.NewV4()
	if _, err := db.Exec(`INSERT INTO "user" (user_id, email) VALUES (?, 'a@example.com')`, u); err != nil {
		t.Fatal(err)
	}
	for rid, episode := range map[string]any{"numbered": 1, "unnumbered": nil} {
		if _, err := db.Exec(`
			INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?0, ?0, 1, 1);
			INSERT INTO library (user_id, resource_id, name) VALUES (?1, ?0, ?0);
			INSERT INTO media_info (resource_id, status, media_type) VALUES (?0, 1, 4);
			WITH m AS (INSERT INTO series_metadata (video_id, title) VALUES ('tt-' || ?0, 'Saltmarrow Tide') RETURNING series_metadata_id),
				s AS (INSERT INTO series (resource_id, title, series_metadata_id) SELECT ?0, 'saltmarrow', series_metadata_id FROM m RETURNING series_id)
			INSERT INTO episode (series_id, resource_id, season, episode, path) SELECT series_id, ?0, 4, ?2, '/a.mkv' FROM s`, rid, u, episode); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := NewLibrary("https://example.com", db, &auth.User{ID: u}, nil, nil).GetCatalog(context.Background(), "series")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, m := range resp.Metas {
		ids[m.Name] = m.ID
	}
	if len(ids) != 2 || ids["Saltmarrow Tide"] != "tt-numbered" || !strings.HasPrefix(ids["saltmarrow"], idPrefix) {
		t.Errorf("catalog %v", ids)
	}

	// Two packs of one show: its page is the numbered one's.
	if _, err := db.Exec(`UPDATE series SET series_metadata_id = (SELECT series_metadata_id FROM series_metadata WHERE video_id = 'tt-numbered')`); err != nil {
		t.Fatal(err)
	}
	if got, err := models.GetSeriesByVideoID(context.Background(), db, u, "tt-numbered"); err != nil || len(got) != 1 || got[0].ResourceID != "numbered" {
		t.Errorf("packs of the show: %v, %v", got, err)
	}
}
