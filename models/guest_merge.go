package models

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
)

// MergeGuest moves a guest library into the user's account in one transaction
// and returns how many of lib have a torrent_resource row, whether or not the
// account had them already; the rest are skipped. Repeating it changes nothing.
// first: these are the account's first torrents.
//
// lib carries ResourceID and CreatedAt: a row the account has stays as it is,
// its name and its time. pos carries ResourceID, Path, Position, Duration,
// Watched and UpdatedAt: the later of the two positions wins. A trigger stamps
// updated_at on UPDATE, so for a second merge, from another browser, "later" is
// judged against the time of the first one. Accepted.
//
// It never marks a movie or an episode watched (movie_status, episode_status):
// only a signed-in player crossing the threshold does (UpsertWatchPosition).
//
// One statement per table, not per row: the first request after a sign-in waits
// for this. Rows go in ordered by key, so two browsers merging into one account
// do not deadlock.
func MergeGuest(ctx context.Context, db *pg.DB, userID uuid.UUID, lib []*Library, pos []*WatchHistory) (n int, first bool, err error) {
	err = db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		if len(lib) > 0 {
			ids, added := make([]string, len(lib)), make([]time.Time, len(lib))
			for i, l := range lib {
				ids[i], added[i] = l.ResourceID, l.CreatedAt
			}
			if _, err := tx.QueryOneContext(ctx, pg.Scan(&n, &first), `WITH guest AS (
					SELECT tr.resource_id, tr.name, g.created_at
					FROM unnest(?::text[], ?::timestamptz[]) AS g(resource_id, created_at)
					JOIN torrent_resource tr ON tr.resource_id = g.resource_id
				), added AS (
					INSERT INTO library (user_id, resource_id, name, created_at)
					SELECT ?::uuid, resource_id, name, created_at FROM guest ORDER BY resource_id
					ON CONFLICT DO NOTHING
				)
				-- The library as it was: a statement does not see its own INSERT.
				SELECT count(*), count(*) > 0 AND NOT EXISTS (SELECT 1 FROM library WHERE user_id = ?::uuid)
				FROM guest`, pg.Array(ids), pg.Array(added), userID, userID); err != nil {
				return errors.Wrap(err, "failed to merge guest library")
			}
		}
		if len(pos) == 0 {
			return nil
		}
		ids, paths := make([]string, len(pos)), make([]string, len(pos))
		positions, durations := make([]float32, len(pos)), make([]float32, len(pos))
		watched, updated := make([]bool, len(pos)), make([]time.Time, len(pos))
		for i, p := range pos {
			ids[i], paths[i] = p.ResourceID, p.Path
			positions[i], durations[i] = p.Position, p.Duration
			watched[i], updated[i] = p.Watched, p.UpdatedAt
		}
		// DISTINCT ON: two paths may arrive as one, and DO UPDATE refuses to touch
		// a row twice. go-pg drops a NUL from a string it writes and turns
		// every byte that is not UTF-8 into U+FFFD.
		_, err := tx.ExecContext(ctx, `INSERT INTO watch_history (user_id, resource_id, path, position, duration, watched, created_at, updated_at)
			SELECT DISTINCT ON (resource_id, path) ?::uuid, resource_id, path, position, duration, watched, updated_at, updated_at
			FROM unnest(?::text[], ?::text[], ?::real[], ?::real[], ?::boolean[], ?::timestamptz[])
				AS g(resource_id, path, position, duration, watched, updated_at)
			ORDER BY resource_id, path, updated_at DESC
			ON CONFLICT (user_id, resource_id, path) DO UPDATE
			SET position = EXCLUDED.position, duration = EXCLUDED.duration, watched = EXCLUDED.watched
			WHERE watch_history.updated_at < EXCLUDED.updated_at`,
			userID, pg.Array(ids), pg.Array(paths), pg.Array(positions), pg.Array(durations), pg.Array(watched), pg.Array(updated))
		return errors.Wrap(err, "failed to merge guest positions")
	})
	if err != nil {
		return 0, false, err
	}
	return n, first, nil
}
