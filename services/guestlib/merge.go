package guestlib

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/go-pg/pg/v10"
	pkgerrors "github.com/pkg/errors"
	"github.com/redis/go-redis/v9"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/models"
)

// Merge moves sid's guest library and positions into userID's account
// (models.MergeGuest); n is the guest torrents moved, first says the account had
// none before. Nothing saved, or no
// database configured (db nil): 0 and no write.
//
// It reads, writes to the account and only then deletes, so nothing on the way
// (a closed tab, a dead pod, a lost reply) loses the library: the keys stay, and
// the next request repeats the merge, which changes nothing in the account.
func (s *Store) Merge(ctx context.Context, db *pg.DB, sid string, userID uuid.UUID) (n int, first bool, err error) {
	if s.off(sid) || db == nil {
		return 0, false, nil
	}
	members, fields, err := s.saved(ctx, sid)
	if err != nil {
		return 0, false, err
	}
	if len(members) == 0 && len(fields) == 0 {
		return 0, false, nil
	}
	var lib []*models.Library
	for _, it := range items(members) {
		lib = append(lib, &models.Library{ResourceID: it.ResourceID, CreatedAt: it.AddedAt})
	}
	var pos []*models.WatchHistory
	for field, v := range fields {
		id, path, ok := strings.Cut(field, "\x00")
		var p Position
		// Deleted with the rest, or every request would read it again.
		if err := json.Unmarshal([]byte(v), &p); !ok || err != nil {
			log.WithError(err).Warn("failed to decode guest position")
			continue
		}
		pos = append(pos, &models.WatchHistory{
			ResourceID: id,
			Path:       path,
			Position:   p.Position,
			Duration:   p.Duration,
			Watched:    p.Watched,
			UpdatedAt:  p.UpdatedAt,
		})
	}
	n, first, err = models.MergeGuest(ctx, db, userID, lib, pos)
	if err != nil {
		return 0, false, err
	}
	deleted, err := s.forget(ctx, sid, members, fields)
	if err != nil || !deleted {
		return 0, false, err
	}
	return n, first, nil
}

// saved reads everything in one round trip: every signed-in request asks, and
// nearly all of them get nothing.
func (s *Store) saved(ctx context.Context, sid string) ([]redis.Z, map[string]string, error) {
	ctx, cancel := bound(ctx)
	defer cancel()
	var zs *redis.ZSliceCmd
	var all *redis.MapStringStringCmd
	_, err := s.rdb.Pipelined(ctx, func(p redis.Pipeliner) error {
		zs = p.ZRevRangeWithScores(ctx, libKey(sid), 0, -1)
		all = p.HGetAll(ctx, posKey(sid))
		return nil
	})
	if err != nil {
		return nil, nil, pkgerrors.Wrap(err, "failed to read guest library")
	}
	return zs.Val(), all.Val(), nil
}

// forget deletes the torrents and the files saved read: another one saved since
// stays for the next request, but a newer position of a file that was read goes
// with it. It answers whether a torrent went, which of two requests racing after
// a sign-in only one hears.
func (s *Store) forget(ctx context.Context, sid string, members []redis.Z, fields map[string]string) (bool, error) {
	ctx, cancel := bound(ctx)
	defer cancel()
	removed := new(redis.IntCmd)
	_, err := s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		// ZREM and HDEL of nothing are errors.
		if len(members) > 0 {
			ids := make([]any, len(members))
			for i, z := range members {
				ids[i] = z.Member
			}
			removed = p.ZRem(ctx, libKey(sid), ids...)
		}
		if len(fields) > 0 {
			p.HDel(ctx, posKey(sid), slices.Collect(maps.Keys(fields))...)
		}
		return nil
	})
	if err != nil {
		return false, pkgerrors.Wrap(err, "failed to delete a merged guest library")
	}
	return removed.Val() > 0, nil
}
