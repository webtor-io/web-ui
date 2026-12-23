package guestlib

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-pg/pg/v10"
	"github.com/redis/go-redis/v9"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
)

const libSid, posSid = "guestlib:lib:sid", "guestlib:pos:sid"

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
	s, mr, _ = newStore(t)
	ctx := context.Background()
	if _, err := s.Add(ctx, "sid", a); err != nil {
		t.Fatal(err)
	}
	if err := s.PutPosition(ctx, "sid", Position{ResourceID: a, Path: "/f.mkv", Position: 40, Duration: 100}); err != nil {
		t.Fatal(err)
	}
	return s, mr, db, user
}

// inAccount fails the test unless the account holds a once and its position 40.
func inAccount(t *testing.T, db *pg.DB, user uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	if n, err := db.Model((*models.Library)(nil)).Where("user_id = ? AND resource_id = ?", user, a).Count(); n != 1 || err != nil {
		t.Errorf("a is in the account %d times, %v", n, err)
	}
	if wh, err := models.GetWatchPosition(ctx, db, user, a, "/f.mkv"); err != nil || wh == nil || wh.Position != 40 {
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
	n, _, err := s.Merge(ctx, db, "sid", user)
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
	if n, _, err := s.Merge(ctx, db, "sid", user); n != 0 || err != nil {
		t.Errorf("second merge: %d, %v", n, err)
	}
}

func TestMergeKeepsKeysWhenTheWriteFails(t *testing.T) {
	s, mr, db, user := mergeEnv(t)
	ctx := context.Background()
	mr.FastForward(time.Hour)
	before, err := s.rdb.ZRangeWithScores(ctx, libSid, 0, -1).Result()
	if err != nil {
		t.Fatal(err)
	}
	// No such user: library_user_fk fails the transaction.
	if n, _, err := s.Merge(ctx, db, "sid", uuid.NewV4()); n != 0 || err == nil {
		t.Fatalf("merge into nobody: %d, %v", n, err)
	}
	after, err := s.rdb.ZRangeWithScores(ctx, libSid, 0, -1).Result()
	if err != nil || len(after) != 1 || after[0] != before[0] {
		t.Errorf("library %+v, was %+v, %v", after, before, err)
	}
	if p, _ := s.GetPosition(ctx, "sid", a, "/f.mkv"); p == nil || p.Position != 40 {
		t.Errorf("position lost: %+v", p)
	}
	if l, p := mr.TTL(libSid), mr.TTL(posSid); l != TTL-time.Hour || p != TTL-time.Hour {
		t.Errorf("TTL %v, %v", l, p)
	}
	if n, _, err := s.Merge(ctx, db, "sid", user); n != 1 || err != nil {
		t.Errorf("merge after the failure: %d, %v", n, err)
	}
	inAccount(t, db, user)
}

// The flag gates writes only: what was saved while it was on still moves.
func TestMergeWithTheFlagOff(t *testing.T) {
	s, mr, db, user := mergeEnv(t)
	if n, _, err := NewForTest(s.rdb, false).Merge(context.Background(), db, "sid", user); n != 1 || err != nil {
		t.Errorf("merge: %d, %v", n, err)
	}
	inAccount(t, db, user)
	if mr.Exists(libSid) || mr.Exists(posSid) {
		t.Error("the guest keys stayed")
	}
}

// The account has the rows and the keys are still there: a pod died between the
// two, or the reply to the deletion was lost.
func TestMergeRepeatsHarmlessly(t *testing.T) {
	s, mr, db, user := mergeEnv(t)
	ctx := context.Background()
	l, err := s.List(ctx, "sid")
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.GetPosition(ctx, "sid", a, "/f.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := models.MergeGuest(ctx, db, user,
		[]*models.Library{{ResourceID: a, CreatedAt: l[0].AddedAt}},
		[]*models.WatchHistory{{ResourceID: a, Path: p.Path, Position: p.Position, Duration: p.Duration, UpdatedAt: p.UpdatedAt}}); err != nil {
		t.Fatal(err)
	}
	if n, _, err := s.Merge(ctx, db, "sid", user); n != 1 || err != nil {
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
	at := s.now()
	for i, path := range []string{"/x\x80y", "/x\x81y"} {
		s.now = func() time.Time { return at.Add(time.Duration(i) * time.Minute) }
		if err := s.PutPosition(ctx, "sid", Position{ResourceID: a, Path: path, Position: float32(10 + i), Duration: 100}); err != nil {
			t.Fatal(err)
		}
	}
	if n, _, err := s.Merge(ctx, db, "sid", user); n != 1 || err != nil {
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

// Another tab saves between the read and the deletion: it stays for the next
// request. And the tab that finds a deleted by a racing request reports nothing.
func TestMergeKeepsWhatWasSavedMeanwhile(t *testing.T) {
	s, mr, db, user := mergeEnv(t)
	ctx := context.Background()
	other := NewForTest(redis.NewClient(&redis.Options{Addr: mr.Addr()}), true)
	sent := 0
	s.rdb.(*redis.Client).AddHook(sends(func() {
		if sent++; sent != 2 { // 1 the read, 2 the deletion
			return
		}
		if _, err := other.Add(ctx, "sid", b); err != nil {
			t.Error(err)
		}
		if err := other.PutPosition(ctx, "sid", Position{ResourceID: b, Path: "/g.mkv", Position: 7, Duration: 100}); err != nil {
			t.Error(err)
		}
		if err := other.Remove(ctx, "sid", a); err != nil {
			t.Error(err)
		}
	}))
	if n, _, err := s.Merge(ctx, db, "sid", user); n != 0 || err != nil {
		t.Errorf("merge: %d, %v", n, err)
	}
	if sent != 2 {
		t.Fatalf("%d round trips, want 2", sent)
	}
	inAccount(t, db, user)
	if l, err := s.List(ctx, "sid"); err != nil || len(l) != 1 || l[0].ResourceID != b {
		t.Errorf("library %+v, %v", l, err)
	}
	if p, _ := s.GetPosition(ctx, "sid", b, "/g.mkv"); p == nil || p.Position != 7 {
		t.Errorf("position %+v", p)
	}
	if p, _ := s.GetPosition(ctx, "sid", a, "/f.mkv"); p != nil {
		t.Errorf("the merged position stayed: %+v", p)
	}
}

func TestMergeWithoutDatabaseKeepsTheKeys(t *testing.T) {
	s, _, _ := newStore(t)
	ctx := context.Background()
	if _, err := s.Add(ctx, "sid", a); err != nil {
		t.Fatal(err)
	}
	if n, _, err := s.Merge(ctx, nil, "sid", uuid.NewV4()); n != 0 || err != nil {
		t.Errorf("merge: %d, %v", n, err)
	}
	if n, _ := s.Count(ctx, "sid"); n != 1 {
		t.Errorf("count %d", n)
	}
}

// Every signed-in request asks: with nothing saved it is one round trip to
// Redis and none to Postgres.
func TestMergeNothingIsOneRoundTrip(t *testing.T) {
	s, _, _ := newStore(t)
	if _, err := s.Count(context.Background(), "sid"); err != nil { // a new connection says hello first
		t.Fatal(err)
	}
	sent := 0
	s.rdb.(*redis.Client).AddHook(sends(func() { sent++ }))
	db := pg.Connect(&pg.Options{Addr: "127.0.0.1:1"}) // refuses: any query is an error
	defer func() { _ = db.Close() }()
	if n, _, err := s.Merge(context.Background(), db, "sid", uuid.NewV4()); n != 0 || err != nil {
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
	s, _, db, user := mergeEnv(t)
	ctx := context.Background()
	const path, moved = "/a \"q\" 'w'/серия-ü\xff\xfe.mkv", "/a \"q\" 'w'/серия-ü\uFFFD\uFFFD.mkv"
	if err := s.PutPosition(ctx, "sid", Position{ResourceID: a, Path: path, Position: 12, Duration: 100}); err != nil {
		t.Fatal(err)
	}
	if n, _, err := s.Merge(ctx, db, "sid", user); n != 1 || err != nil {
		t.Fatalf("merge: %d, %v", n, err)
	}
	if wh, err := models.GetWatchPosition(ctx, db, user, a, moved); err != nil || wh == nil || wh.Position != 12 {
		t.Errorf("position %+v, %v", wh, err)
	}
}
