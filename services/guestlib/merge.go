// Package guestlib moves into the account what a visitor saved in this browser
// before signing in: torrents and watch positions, in Redis under the session id.
//
// Nothing writes these keys any more. The last of them expire 30 days after the
// release that stopped writing, and then this package goes, with
// web.GuestLibraryMiddleware and models.MergeGuest.
package guestlib

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/go-pg/pg/v10"
	pkgerrors "github.com/pkg/errors"
	"github.com/redis/go-redis/v9"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/models"
)

// opTimeout bounds one call to Redis: what a guest saved is not worth holding a
// page for as long as the shared client is ready to wait.
const opTimeout = 2 * time.Second

// libKey is a sorted set of resource ids, scored by the time saved in Unix
// milliseconds.
func libKey(sid string) string { return "guestlib:lib:" + sid }

// posKey is a hash: the resource id, a NUL and the path to the position, whose
// JSON has the names of the models.WatchHistory fields.
func posKey(sid string) string { return "guestlib:pos:" + sid }

type Store struct{ rdb redis.UniversalClient }

func New(rdb redis.UniversalClient) *Store {
	// A context deadline does not interrupt a socket read unless the client was
	// built with ContextTimeoutEnabled, and the shared one is not: take a view of
	// it (same pool) with short socket timeouts. Hooks added to the shared client
	// after this do not reach the view.
	if c, ok := rdb.(*redis.Client); ok {
		rdb = c.WithTimeout(opTimeout)
	}
	return &Store{rdb: rdb}
}

// Merge moves sid's torrents and positions into userID's account
// (models.MergeGuest); n is the torrents moved. Nothing saved, no session id
// (sessions are not in Redis) or no database configured (db nil): 0 and no write.
//
// It reads, writes to the account and only then deletes, so nothing on the way
// (a closed tab, a dead pod, a lost reply) loses the library: the keys stay, and
// the next request repeats the merge, which changes nothing in the account.
func (s *Store) Merge(ctx context.Context, db *pg.DB, sid string, userID uuid.UUID) (n int, err error) {
	if sid == "" || db == nil {
		return 0, nil
	}
	members, fields, err := s.saved(ctx, sid)
	if err != nil {
		return 0, err
	}
	if len(members) == 0 && len(fields) == 0 {
		return 0, nil
	}
	var lib []*models.Library
	for _, z := range members {
		id, _ := z.Member.(string)
		lib = append(lib, &models.Library{ResourceID: id, CreatedAt: time.UnixMilli(int64(z.Score))})
	}
	var pos []*models.WatchHistory
	for field, v := range fields {
		id, path, ok := strings.Cut(field, "\x00")
		p := &models.WatchHistory{}
		// Deleted with the rest, or every request would read it again.
		if err := json.Unmarshal([]byte(v), p); !ok || err != nil {
			log.WithError(err).Warn("failed to decode guest position")
			continue
		}
		p.ResourceID, p.Path = id, path
		pos = append(pos, p)
	}
	if n, err = models.MergeGuest(ctx, db, userID, lib, pos); err != nil {
		return 0, err
	}
	if err := s.forget(ctx, sid, members, fields); err != nil {
		return 0, err
	}
	return n, nil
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

// forget deletes the torrents and the files saved read, and no others: during a
// rollout a pod of the previous release may still save one.
func (s *Store) forget(ctx context.Context, sid string, members []redis.Z, fields map[string]string) error {
	ctx, cancel := bound(ctx)
	defer cancel()
	_, err := s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		// ZREM and HDEL of nothing are errors.
		if len(members) > 0 {
			ids := make([]any, len(members))
			for i, z := range members {
				ids[i] = z.Member
			}
			p.ZRem(ctx, libKey(sid), ids...)
		}
		if len(fields) > 0 {
			p.HDel(ctx, posKey(sid), slices.Collect(maps.Keys(fields))...)
		}
		return nil
	})
	return pkgerrors.Wrap(err, "failed to delete a merged guest library")
}

// bound covers what the socket timeouts do not: waiting for a pooled
// connection, dialing and retries.
func bound(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, opTimeout)
}
