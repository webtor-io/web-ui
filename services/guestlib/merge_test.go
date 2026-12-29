package guestlib

import (
	"context"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-pg/pg/v10"
	"github.com/redis/go-redis/v9"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
)

const (
	a, b           = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	libSid, posSid = "guestlib:lib:sid", "guestlib:pos:sid"
)

// savedAt is when everything here was saved.
var savedAt = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

// save and savePosition leave in "sid" what the releases that wrote these keys
// did, literally: nothing else in the code says the format any more.
func save(t *testing.T, mr *miniredis.Miniredis, id string) {
	t.Helper()
	if _, err := mr.ZAdd(libSid, float64(savedAt.UnixMilli()), id); err != nil {
		t.Fatal(err)
	}
	mr.SetTTL(libSid, 30*24*time.Hour)
}

func savePosition(mr *miniredis.Miniredis, id, path string, position int, at time.Time) {
	mr.HSet(posSid, id+"\x00"+path, fmt.Sprintf(`{"Position":%d,"Duration":100,"Watched":true,"UpdatedAt":%q}`, position, at.Format(time.RFC3339Nano)))
	mr.SetTTL(posSid, 30*24*time.Hour)
}

func newStore(t *testing.T) (*Store, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	s := New(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	if err := s.rdb.Ping(context.Background()).Err(); err != nil { // a new connection says hello first: tests count round trips
		t.Fatal(err)
	}
	return s, mr
}

// mergeEnv: a store with a and one position of a in "sid", a user and a's torrent_resource row.
func mergeEnv(t *testing.T) (s *Store, mr *miniredis.Miniredis, db *pg.DB, user uuid.UUID) {
	t.Helper()
	db = pgtest.Start(t)
	if _, err := db.QueryOne(pg.Scan(&user), `INSERT INTO "user" (email) VALUES ('guest@example.com') RETURNING user_id`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'n', 1, 1)`, a); err != nil {
		t.Fatal(err)
	}
	s, mr = newStore(t)
	save(t, mr, a)
	savePosition(mr, a, "/f.mkv", 40, savedAt)
	return s, mr, db, user
}

// inAccount fails the test unless the account holds a once and its position 40,
// as they were saved.
func inAccount(t *testing.T, db *pg.DB, user uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	var ls []models.Library
	if err := db.Model(&ls).Where("user_id = ? AND resource_id = ?", user, a).Select(); err != nil || len(ls) != 1 || !ls[0].CreatedAt.Equal(savedAt) {
		t.Errorf("a in the account: %+v, %v", ls, err)
	}
	if wh, err := models.GetWatchPosition(ctx, db, user, a, "/f.mkv"); err != nil || wh == nil || wh.Position != 40 || wh.Duration != 100 || !wh.Watched || !wh.UpdatedAt.Equal(savedAt) {
		t.Errorf("position %+v, %v", wh, err)
	}
}

func TestMergeMovesAndDeletesOnce(t *testing.T) {
	s, mr, db, user := mergeEnv(t)
	ctx := context.Background()
	// Unreadable, the value or the field: gone with the rest, or every request
	// would read it again.
	mr.HSet(posSid, a+"\x00/broken", "{")
	mr.HSet(posSid, "nofield", `{"Position":1,"Duration":2}`)
	n, err := s.Merge(ctx, db, "sid", user)
	if n != 1 || err != nil {
		t.Fatalf("merge: %d, %v", n, err)
	}
	inAccount(t, db, user)
	if n, err := db.Model((*models.WatchHistory)(nil)).Count(); n != 1 || err != nil {
		t.Errorf("%d positions in the account, %v", n, err)
	}
	if mr.Exists(libSid) || mr.Exists(posSid) {
		t.Error("the guest keys stayed")
	}
	if n, err := s.Merge(ctx, db, "sid", user); n != 0 || err != nil {
		t.Errorf("second merge: %d, %v", n, err)
	}
}

func TestMergeKeepsKeysWhenTheWriteFails(t *testing.T) {
	s, mr, db, user := mergeEnv(t)
	ctx := context.Background()
	mr.FastForward(time.Hour)
	before := mr.Dump()
	// No such user: library_user_fk fails the transaction.
	if n, err := s.Merge(ctx, db, "sid", uuid.NewV4()); n != 0 || err == nil {
		t.Fatalf("merge into nobody: %d, %v", n, err)
	}
	if after := mr.Dump(); after != before {
		t.Errorf("Redis changed:\n%s\nwas:\n%s", after, before)
	}
	// Not extended either: the last keys are gone 30 days after the last save.
	if l, p := mr.TTL(libSid), mr.TTL(posSid); l != 30*24*time.Hour-time.Hour || p != l {
		t.Errorf("TTL %v, %v", l, p)
	}
	if n, err := s.Merge(ctx, db, "sid", user); n != 1 || err != nil {
		t.Errorf("merge after the failure: %d, %v", n, err)
	}
	inAccount(t, db, user)
}

// The account has the rows and the keys are still there: a pod died between the
// two, or the reply to the deletion was lost.
func TestMergeRepeatsHarmlessly(t *testing.T) {
	s, mr, db, user := mergeEnv(t)
	ctx := context.Background()
	if _, err := models.MergeGuest(ctx, db, user,
		[]*models.Library{{ResourceID: a, CreatedAt: savedAt}},
		[]*models.WatchHistory{{ResourceID: a, Path: "/f.mkv", Position: 40, Duration: 100, Watched: true, UpdatedAt: savedAt}}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Merge(ctx, db, "sid", user); n != 1 || err != nil {
		t.Errorf("merge: %d, %v", n, err)
	}
	inAccount(t, db, user)
	if mr.Exists(libSid) || mr.Exists(posSid) {
		t.Error("the guest keys stayed")
	}
}

// A byte that is not UTF-8 moves as U+FFFD, so two files may come back with
// one path. An error over them would repeat on every request, and the library
// would never move.
func TestMergeTakesTwoPathsThatBecomeOne(t *testing.T) {
	s, mr, db, user := mergeEnv(t)
	ctx := context.Background()
	for i, path := range []string{"/x\x80y", "/x\x81y"} {
		savePosition(mr, a, path, 10+i, savedAt.Add(time.Duration(i)*time.Minute))
	}
	if n, err := s.Merge(ctx, db, "sid", user); n != 1 || err != nil {
		t.Fatalf("merge: %d, %v", n, err)
	}
	inAccount(t, db, user)
	if wh, err := models.GetWatchPosition(ctx, db, user, a, "/x\uFFFDy"); err != nil || wh == nil || wh.Position != 11 {
		t.Errorf("want the later position, 11: %+v, %v", wh, err)
	}
	if mr.Exists(libSid) || mr.Exists(posSid) {
		t.Error("the guest keys stayed")
	}
}

// sends calls itself before everything a client sends: a command or a pipeline.
type sends func()

func (f sends) DialHook(next redis.DialHook) redis.DialHook { return next }
func (f sends) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		f()
		return next(ctx, cmd)
	}
}
func (f sends) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		f()
		return next(ctx, cmds)
	}
}

// A pod of the previous release saves between the read and the deletion: it
// stays for the next request.
func TestMergeKeepsWhatWasSavedMeanwhile(t *testing.T) {
	s, mr, db, user := mergeEnv(t)
	ctx := context.Background()
	sent := 0
	s.rdb.(*redis.Client).AddHook(sends(func() {
		if sent++; sent != 2 { // 1 the read, 2 the deletion
			return
		}
		save(t, mr, b)
		savePosition(mr, b, "/g.mkv", 7, savedAt)
	}))
	if n, err := s.Merge(ctx, db, "sid", user); n != 1 || err != nil {
		t.Errorf("merge: %d, %v", n, err)
	}
	if sent != 2 {
		t.Fatalf("%d round trips, want 2", sent)
	}
	inAccount(t, db, user)
	if l, err := mr.ZMembers(libSid); err != nil || !slices.Equal(l, []string{b}) {
		t.Errorf("library %q, %v", l, err)
	}
	if p, err := mr.HKeys(posSid); err != nil || !slices.Equal(p, []string{b + "\x00/g.mkv"}) {
		t.Errorf("positions %q, %v", p, err)
	}
}

// Without a database, or a session id (sessions kept in the cookie), nothing is
// asked: Redis may not be there at all.
func TestMergeWithNothingToMergeAsksNothing(t *testing.T) {
	s, mr := newStore(t)
	save(t, mr, a)
	db := pg.Connect(&pg.Options{Addr: "127.0.0.1:1"}) // refuses: any query is an error
	defer func() { _ = db.Close() }()
	before := mr.CommandCount()
	for name, merge := range map[string]func() (int, error){
		"no database":   func() (int, error) { return s.Merge(context.Background(), nil, "sid", uuid.NewV4()) },
		"no session id": func() (int, error) { return s.Merge(context.Background(), db, "", uuid.NewV4()) },
	} {
		if n, err := merge(); n != 0 || err != nil {
			t.Errorf("%s: %d, %v", name, n, err)
		}
	}
	if n := mr.CommandCount() - before; n != 0 || !mr.Exists(libSid) {
		t.Errorf("%d commands, the key is there: %v", n, mr.Exists(libSid))
	}
}

// Every signed-in request asks: with nothing saved it is one round trip to
// Redis and none to Postgres.
func TestMergeNothingIsOneRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	sent := 0
	s.rdb.(*redis.Client).AddHook(sends(func() { sent++ }))
	db := pg.Connect(&pg.Options{Addr: "127.0.0.1:1"}) // refuses: any query is an error
	defer func() { _ = db.Close() }()
	if n, err := s.Merge(context.Background(), db, "sid", uuid.NewV4()); n != 0 || err != nil {
		t.Errorf("merge: %d, %v", n, err)
	}
	if sent != 1 {
		t.Errorf("%d round trips", sent)
	}
}

// The path is read back from the hash field. The account gets it as it was
// sent, but for what a text column cannot hold: every byte that is not UTF-8
// is one U+FFFD.
func TestMergeKeepsThePath(t *testing.T) {
	s, mr, db, user := mergeEnv(t)
	ctx := context.Background()
	const path, moved = "/a \"q\" 'w'/серия-ü\xff\xfe.mkv", "/a \"q\" 'w'/серия-ü\uFFFD\uFFFD.mkv"
	savePosition(mr, a, path, 12, savedAt)
	if n, err := s.Merge(ctx, db, "sid", user); n != 1 || err != nil {
		t.Fatalf("merge: %d, %v", n, err)
	}
	if wh, err := models.GetWatchPosition(ctx, db, user, a, moved); err != nil || wh == nil || wh.Position != 12 {
		t.Errorf("position %+v, %v", wh, err)
	}
}

// A Redis that accepts and never answers must not hold a request for the shared
// client's 30 s timeouts and 10 retries.
func TestMergeGivesUpOnHungRedis(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
		}
	}()
	rdb := redis.NewClient(&redis.Options{Addr: l.Addr().String(), ReadTimeout: 30 * time.Second, MaxRetries: 10})
	defer func() { _ = rdb.Close() }()
	db := pg.Connect(&pg.Options{Addr: "127.0.0.1:1"})
	defer func() { _ = db.Close() }()
	start := time.Now()
	_, err = New(rdb).Merge(context.Background(), db, "sid", uuid.NewV4())
	if d := time.Since(start); err == nil || d > 3*opTimeout {
		t.Errorf("after %v: %v", d, err)
	}
}
