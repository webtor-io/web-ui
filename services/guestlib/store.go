// Package guestlib keeps a guest's library and watch positions in Redis, keyed
// by the session id, until the guest signs in or the keys expire.
package guestlib

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	pkgerrors "github.com/pkg/errors"
	"github.com/redis/go-redis/v9"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/services/common"
)

const Flag = "guest-library" // GUEST_LIBRARY

const (
	TTL          = 30 * 24 * time.Hour
	MaxItems     = 50
	MaxPositions = 200
	MaxPath      = 1024
)

// opTimeout bounds one call to Redis: a guest's library is not worth holding a
// page for as long as the shared client is ready to wait.
const opTimeout = 2 * time.Second

var ErrInvalid = errors.New("guest library: not a resource id or a path")

var resourceIDRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f, cli.BoolFlag{
		Name:   Flag,
		Usage:  "let guests save torrents to a library before signing in",
		EnvVar: "GUEST_LIBRARY",
	})
}

type Item struct {
	ResourceID string
	AddedAt    time.Time
}

// Position has the fields of models.WatchHistory.
type Position struct {
	ResourceID, Path   string
	Position, Duration float32
	Watched            bool
	UpdatedAt          time.Time
}

// Store is nil-safe: without it every method answers zeros and no error, and so
// does an empty session id. Only Add and PutPosition ask Writes; reading,
// removing and taking what was saved earlier work whatever the flag says.
type Store struct {
	rdb    redis.UniversalClient
	writes bool
	now    func() time.Time
}

// New returns nil only without the Redis session store (there is no session id
// to key by then). Writes need the flag and a configured database on top: a
// guest's save also stores the torrent in Postgres. It is about configuration,
// so Redis is not pinged here.
func New(c *cli.Context, rdb redis.UniversalClient, hasPG bool) *Store {
	on, sessions := c.Bool(Flag), common.SessionRedisConfigured(c)
	var missing []string
	if !on {
		missing = append(missing, "GUEST_LIBRARY")
	}
	if !sessions {
		missing = append(missing, "redis session store (REDIS_MASTER_SERVICE_HOST)")
	}
	if !hasPG {
		missing = append(missing, "no database")
	}
	l := log.WithField("missing", strings.Join(missing, ", "))
	if !sessions {
		l.Info("guest library is off")
		return nil
	}
	s := open(rdb, on && hasPG)
	if s.writes {
		log.Info("guest library: on")
	} else {
		l.WithField("reads", "on").Info("guest library is off")
	}
	return s
}

// NewForTest is the store New builds with the Redis session store configured,
// for tests of the packages that take a *Store: writes false is the flag turned
// off.
func NewForTest(rdb redis.UniversalClient, writes bool) *Store {
	return open(rdb, writes)
}

func open(rdb redis.UniversalClient, writes bool) *Store {
	// A context deadline does not interrupt a socket read unless the client was
	// built with ContextTimeoutEnabled, and the shared one is not: take a view of
	// it (same pool) with short socket timeouts.
	if c, ok := rdb.(*redis.Client); ok {
		rdb = c.WithTimeout(opTimeout)
	}
	return &Store{rdb: rdb, writes: writes, now: time.Now}
}

// Writes is the write gate; nil-safe.
func (s *Store) Writes() bool {
	return s != nil && s.writes
}

func (s *Store) off(sid string) bool {
	return s == nil || sid == ""
}

// bound covers what the socket timeouts do not: waiting for a pooled
// connection, dialing and retries.
func bound(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, opTimeout)
}

func libKey(sid string) string { return "guestlib:lib:" + sid }

func posKey(sid string) string { return "guestlib:pos:" + sid }

func posField(resourceID, path string) string { return resourceID + "\x00" + path }

func expire(ctx context.Context, p redis.Pipeliner, sid string) {
	p.Expire(ctx, libKey(sid), TTL)
	p.Expire(ctx, posKey(sid), TTL)
}

// Add saves a torrent and returns how many are saved. Saving it again keeps the
// first time; past MaxItems the oldest goes.
func (s *Store) Add(ctx context.Context, sid, resourceID string) (int, error) {
	if s.off(sid) || !s.writes {
		return 0, nil
	}
	if !resourceIDRe.MatchString(resourceID) {
		return 0, ErrInvalid
	}
	ctx, cancel := bound(ctx)
	defer cancel()
	var count *redis.IntCmd
	_, err := s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.ZAddNX(ctx, libKey(sid), redis.Z{Score: float64(s.now().UnixMilli()), Member: resourceID})
		p.ZRemRangeByRank(ctx, libKey(sid), 0, -(MaxItems + 1))
		count = p.ZCard(ctx, libKey(sid))
		expire(ctx, p, sid)
		return nil
	})
	if err != nil {
		return 0, pkgerrors.Wrap(err, "failed to add to guest library")
	}
	return int(count.Val()), nil
}

func (s *Store) Remove(ctx context.Context, sid, resourceID string) error {
	if s.off(sid) {
		return nil
	}
	ctx, cancel := bound(ctx)
	defer cancel()
	return pkgerrors.Wrap(s.rdb.ZRem(ctx, libKey(sid), resourceID).Err(), "failed to remove from guest library")
}

func (s *Store) Has(ctx context.Context, sid, resourceID string) (bool, error) {
	if s.off(sid) {
		return false, nil
	}
	ctx, cancel := bound(ctx)
	defer cancel()
	err := s.rdb.ZScore(ctx, libKey(sid), resourceID).Err()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, pkgerrors.Wrap(err, "failed to check guest library")
	}
	return true, nil
}

func (s *Store) Count(ctx context.Context, sid string) (int, error) {
	if s.off(sid) {
		return 0, nil
	}
	ctx, cancel := bound(ctx)
	defer cancel()
	n, err := s.rdb.ZCard(ctx, libKey(sid)).Result()
	if err != nil {
		return 0, pkgerrors.Wrap(err, "failed to count guest library")
	}
	return int(n), nil
}

// List returns the saved torrents, newest first, and extends their life.
func (s *Store) List(ctx context.Context, sid string) ([]Item, error) {
	if s.off(sid) {
		return nil, nil
	}
	ctx, cancel := bound(ctx)
	defer cancel()
	var zs *redis.ZSliceCmd
	_, err := s.rdb.Pipelined(ctx, func(p redis.Pipeliner) error {
		zs = p.ZRevRangeWithScores(ctx, libKey(sid), 0, -1)
		expire(ctx, p, sid)
		return nil
	})
	if err != nil {
		return nil, pkgerrors.Wrap(err, "failed to list guest library")
	}
	return items(zs.Val()), nil
}

func items(zs []redis.Z) (res []Item) {
	for _, z := range zs {
		id, _ := z.Member.(string)
		res = append(res, Item{ResourceID: id, AddedAt: time.UnixMilli(int64(z.Score))})
	}
	return res
}

// PutPosition saves where a file was left; UpdatedAt is set here. Past
// MaxPositions the least recently updated goes.
func (s *Store) PutPosition(ctx context.Context, sid string, p Position) error {
	if s.off(sid) || !s.writes {
		return nil
	}
	if !resourceIDRe.MatchString(p.ResourceID) || p.Path == "" || len(p.Path) > MaxPath || !(p.Duration > 0) {
		return ErrInvalid
	}
	p.UpdatedAt = s.now()
	data, err := json.Marshal(p)
	if err != nil {
		return pkgerrors.Wrap(err, "failed to encode guest position")
	}
	ctx, cancel := bound(ctx)
	defer cancel()
	var size *redis.IntCmd
	_, err = s.rdb.TxPipelined(ctx, func(pl redis.Pipeliner) error {
		pl.HSet(ctx, posKey(sid), posField(p.ResourceID, p.Path), data)
		expire(ctx, pl, sid)
		size = pl.HLen(ctx, posKey(sid))
		return nil
	})
	if err != nil {
		return pkgerrors.Wrap(err, "failed to save guest position")
	}
	if size.Val() <= MaxPositions {
		return nil
	}
	// ponytail: O(MaxPositions) scan per overflowing write; a ZSET index if the cap grows
	all, err := s.rdb.HGetAll(ctx, posKey(sid)).Result()
	if err != nil {
		return pkgerrors.Wrap(err, "failed to read guest positions")
	}
	var oldest string
	var at time.Time
	for field, v := range all {
		var q Position
		_ = json.Unmarshal([]byte(v), &q) // an unreadable one has no time and goes first
		if oldest == "" || q.UpdatedAt.Before(at) {
			oldest, at = field, q.UpdatedAt
		}
	}
	return pkgerrors.Wrap(s.rdb.HDel(ctx, posKey(sid), oldest).Err(), "failed to evict a guest position")
}

// GetPosition returns nil and no error when nothing was saved for the file.
func (s *Store) GetPosition(ctx context.Context, sid, resourceID, path string) (*Position, error) {
	if s.off(sid) {
		return nil, nil
	}
	ctx, cancel := bound(ctx)
	defer cancel()
	data, err := s.rdb.HGet(ctx, posKey(sid), posField(resourceID, path)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, pkgerrors.Wrap(err, "failed to get guest position")
	}
	var p Position
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, pkgerrors.Wrap(err, "failed to decode guest position")
	}
	return &p, nil
}

// Take reads everything and deletes it in one transaction, so that of two
// requests right after a sign-in only one gets it.
func (s *Store) Take(ctx context.Context, sid string) ([]Item, []Position, error) {
	if s.off(sid) {
		return nil, nil, nil
	}
	ctx, cancel := bound(ctx)
	defer cancel()
	var zs *redis.ZSliceCmd
	var all *redis.MapStringStringCmd
	_, err := s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		zs = p.ZRevRangeWithScores(ctx, libKey(sid), 0, -1)
		all = p.HGetAll(ctx, posKey(sid))
		p.Del(ctx, libKey(sid), posKey(sid))
		return nil
	})
	if err != nil {
		return nil, nil, pkgerrors.Wrap(err, "failed to take guest library")
	}
	var positions []Position
	for _, v := range all.Val() {
		var q Position
		// The keys are gone by now: skip an unreadable entry, keep the rest.
		if err := json.Unmarshal([]byte(v), &q); err != nil {
			log.WithError(err).Warn("failed to decode guest position")
			continue
		}
		positions = append(positions, q)
	}
	return items(zs.Val()), positions, nil
}
