package ai_enrich

import (
	"context"

	"github.com/go-pg/pg/v10"
)

// Verdict is an answer about one found link: the judge's or the length
// check's (judge.go and duration.go in services/enrich).
type Verdict int16

const (
	VerdictRight Verdict = iota + 1
	VerdictWrong
	VerdictUnsure
)

// LinkKey names a judged link within a resource: the file (a series: its
// first episode; a disc's stream: the disc's folder) and the metadata entry.
type LinkKey struct{ Path, VideoID string }

// ModelDuration is the model of the length check's verdicts.
const ModelDuration = "duration"

// StoredVerdict is a verdict and what gave it: an AI model or ModelDuration.
type StoredVerdict struct {
	Verdict Verdict
	Model   string
}

// GetVerdicts returns the stored verdicts of a resource.
func GetVerdicts(ctx context.Context, db *pg.DB, resourceID string) (map[LinkKey]StoredVerdict, error) {
	var rows []struct {
		Path    string
		VideoID string
		Verdict Verdict
		Model   string
	}
	if _, err := db.QueryContext(ctx, &rows,
		`SELECT path, video_id, verdict, model FROM ai_enrich.verdict WHERE resource_id = ?`, resourceID); err != nil {
		return nil, err
	}
	out := make(map[LinkKey]StoredVerdict, len(rows))
	for _, r := range rows {
		out[LinkKey{r.Path, r.VideoID}] = StoredVerdict{r.Verdict, r.Model}
	}
	return out, nil
}

// PutVerdict stores a verdict, over an earlier one, and reports whether it
// did. A judge's does not replace the length check's, and a resource purged
// in the meantime has no media_info row to hang it on.
func PutVerdict(ctx context.Context, db *pg.DB, resourceID string, k LinkKey, v Verdict, model string) (bool, error) {
	res, err := db.ExecContext(ctx, `INSERT INTO ai_enrich.verdict AS old (resource_id, path, video_id, verdict, model)
SELECT resource_id, ?, ?, ?, ? FROM media_info WHERE resource_id = ?
ON CONFLICT (resource_id, path, video_id) DO UPDATE
SET verdict = EXCLUDED.verdict, model = EXCLUDED.model, created_at = now()
WHERE old.model <> ? OR EXCLUDED.model = ?`, k.Path, k.VideoID, v, model, resourceID, ModelDuration, ModelDuration)
	if err != nil {
		return false, err
	}
	return res.RowsAffected() > 0, nil
}
