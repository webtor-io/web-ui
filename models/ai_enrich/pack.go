package ai_enrich

import (
	"context"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
)

// WorkMovie is the Type of a film; a series is "tv".
const WorkMovie = "movie"

// Work is one film or series of a pack and its files, by path: their numbers
// in the list the AI saw change with the parser's choice of files.
type Work struct {
	Files         []string `json:"files"`
	Type          string   `json:"type"`
	NameInFiles   string   `json:"name_in_files"`
	Title         string   `json:"title"`
	OriginalTitle string   `json:"original_title,omitempty"`
	Year          *int16   `json:"year,omitempty"`
	YearFrom      string   `json:"year_from"` // "name", "knowledge" or "none"
	Seasons       []int    `json:"seasons,omitempty"`
	Sure          bool     `json:"sure"`
}

// GetPack returns the stored works of a pack: nil when none are stored, an
// empty slice when the AI found none.
func GetPack(ctx context.Context, db *pg.DB, resourceID string) ([]Work, error) {
	var works []Work
	_, err := db.QueryOneContext(ctx, pg.Scan(&works), `SELECT works FROM ai_enrich.pack WHERE resource_id = ?`, resourceID)
	if errors.Is(err, pg.ErrNoRows) {
		return nil, nil
	}
	return works, err
}

// PutPack stores the works of a pack, over an earlier answer, and reports
// whether it did: a resource purged in the meantime has no media_info row.
func PutPack(ctx context.Context, db *pg.DB, resourceID string, works []Work, model string) (bool, error) {
	res, err := db.ExecContext(ctx, `INSERT INTO ai_enrich.pack (resource_id, works, model)
SELECT resource_id, ?, ? FROM media_info WHERE resource_id = ?
ON CONFLICT (resource_id) DO UPDATE
SET works = EXCLUDED.works, model = EXCLUDED.model, created_at = now()`, works, model, resourceID)
	if err != nil {
		return false, err
	}
	return res.RowsAffected() > 0, nil
}
