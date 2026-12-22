package ai_enrich

import (
	"context"

	"github.com/go-pg/pg/v10"
)

// Verdict is the judge's answer for one found link (services/enrich/judge.go).
type Verdict int16

const (
	VerdictRight Verdict = iota + 1
	VerdictWrong
	VerdictUnsure
)

// LinkKey names a judged link within a resource: the file (a series: its
// first episode) and the metadata entry.
type LinkKey struct{ Path, VideoID string }

// GetVerdicts returns the stored verdicts of a resource.
func GetVerdicts(ctx context.Context, db *pg.DB, resourceID string) (map[LinkKey]Verdict, error) {
	var rows []struct {
		Path    string
		VideoID string
		Verdict Verdict
	}
	if _, err := db.QueryContext(ctx, &rows,
		`SELECT path, video_id, verdict FROM ai_enrich.verdict WHERE resource_id = ?`, resourceID); err != nil {
		return nil, err
	}
	out := make(map[LinkKey]Verdict, len(rows))
	for _, r := range rows {
		out[LinkKey{r.Path, r.VideoID}] = r.Verdict
	}
	return out, nil
}

// PutVerdict stores a verdict, over an earlier one. A resource purged while
// the judge was asked has no media_info row to hang it on: nothing is stored.
func PutVerdict(ctx context.Context, db *pg.DB, resourceID string, k LinkKey, v Verdict, model string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO ai_enrich.verdict (resource_id, path, video_id, verdict, model)
SELECT resource_id, ?, ?, ?, ? FROM media_info WHERE resource_id = ?
ON CONFLICT (resource_id, path, video_id) DO UPDATE
SET verdict = EXCLUDED.verdict, model = EXCLUDED.model, created_at = now()`, k.Path, k.VideoID, v, model, resourceID)
	return err
}
