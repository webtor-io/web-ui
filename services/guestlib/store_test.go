package guestlib

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-pg/pg/v10"
	"github.com/redis/go-redis/v9"
	uuid "github.com/satori/go.uuid"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/services/common"
)

const a, b = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

// newStore: a Store on a fresh miniredis and a clock the test moves.
func newStore(t *testing.T) (*Store, *miniredis.Miniredis, *time.Time) {
	mr := miniredis.RunT(t)
	s := NewForTest(redis.NewClient(&redis.Options{Addr: mr.Addr()}), true)
	now := time.Unix(1_800_000_000, 0)
	s.now = func() time.Time { return now }
	return s, mr, &now
}

// gateContext: the flag and the session store's flags, defined here (handlers/session imports this package).
func gateContext(t *testing.T, args ...string) *cli.Context {
	set := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range RegisterFlags([]cli.Flag{
		cli.StringFlag{Name: common.SessionRedisHostFlag},
		cli.IntFlag{Name: common.SessionRedisPortFlag},
	}) {
		f.Apply(set)
	}
	if err := set.Parse(args); err != nil {
		t.Fatal(err)
	}
	return cli.NewContext(nil, set, nil)
}

// The store exists wherever the Redis session store does: what a guest saved stays readable
// whatever happens to the flag. Writes need the flag and PG on top.
func TestNewGate(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	store := []string{"--session-redis-host", "r", "--session-redis-port", "6379"}
	flag := append([]string{"--guest-library"}, store...)
	for _, c := range []struct {
		args          []string
		pg            bool
		reads, writes bool
		missing       string
	}{
		{nil, true, false, false, "GUEST_LIBRARY, redis session store (REDIS_MASTER_SERVICE_HOST)"},
		{[]string{"--guest-library"}, false, false, false, "redis session store (REDIS_MASTER_SERVICE_HOST), no database"},
		{store, true, true, false, "GUEST_LIBRARY"},
		{flag, false, true, false, "no database"},
		{flag, true, true, true, ""},
	} {
		hook := logtest.NewGlobal()
		s := New(gateContext(t, c.args...), rdb, c.pg)
		if (s != nil) != c.reads || s.Writes() != c.writes || NewHelper(s).GuestLibraryOn() != c.writes {
			t.Errorf("%v pg=%v: store %v, writes %v; want %v, %v", c.args, c.pg, s != nil, s.Writes(), c.reads, c.writes)
		}
		e := hook.LastEntry()
		switch {
		case c.writes && e.Message != "guest library: on":
			t.Errorf("%v: %q", c.args, e.Message)
		case !c.writes && (e.Message != "guest library is off" || e.Data["missing"] != c.missing):
			t.Errorf("%v pg=%v: %q %v", c.args, c.pg, e.Message, e.Data)
		case !c.writes && c.reads && e.Data["reads"] != "on":
			t.Errorf("%v pg=%v: the line does not say the saved library still opens: %v", c.args, c.pg, e.Data)
		case !c.reads && e.Data["reads"] != nil:
			t.Errorf("%v: reads without a store: %v", c.args, e.Data)
		}
	}
}

// The flag gates writes only. What a guest saved while it was on still opens, lists,
// gives its positions and merges after it is turned off: turning the flag off must
// not make anybody's saved torrents disappear.
func TestWritesOffKeepsReads(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	ctx := context.Background()
	on := NewForTest(rdb, true)
	if _, err := on.Add(ctx, "sid", a); err != nil {
		t.Fatal(err)
	}
	if err := on.PutPosition(ctx, "sid", Position{ResourceID: a, Path: "/f.mkv", Position: 10, Duration: 100}); err != nil {
		t.Fatal(err)
	}
	s := New(gateContext(t, "--session-redis-host", "r", "--session-redis-port", "6379"), rdb, true) // the flag off
	if n, err := s.Add(ctx, "sid", b); n != 0 || err != nil {
		t.Errorf("Add with the flag off: %d, %v", n, err)
	}
	if err := s.PutPosition(ctx, "sid", Position{ResourceID: b, Path: "/g.mkv", Position: 1, Duration: 2}); err != nil {
		t.Errorf("PutPosition with the flag off: %v", err)
	}
	if ok, _ := s.Has(ctx, "sid", b); ok {
		t.Error("wrote b with the flag off")
	}
	if ok, err := s.Has(ctx, "sid", a); !ok || err != nil {
		t.Errorf("the saved a: %v, %v", ok, err)
	}
	if l, err := s.List(ctx, "sid"); err != nil || len(l) != 1 || l[0].ResourceID != a {
		t.Errorf("list: %+v, %v", l, err)
	}
	if p, _ := s.GetPosition(ctx, "sid", a, "/f.mkv"); p == nil || p.Position != 10 {
		t.Errorf("the saved position: %+v", p)
	}
	if p, _ := s.GetPosition(ctx, "sid", b, "/g.mkv"); p != nil {
		t.Errorf("a position written with the flag off: %+v", p)
	}
	if n, err := s.Count(ctx, "sid"); n != 1 || err != nil {
		t.Errorf("count: %d, %v", n, err)
	}
	if err := s.Remove(ctx, "sid", a); err != nil {
		t.Errorf("remove: %v", err)
	}
	if ok, _ := s.Has(ctx, "sid", a); ok {
		t.Error("a was not removed")
	}
}

func TestNilStoreAnswersZeros(t *testing.T) {
	var s *Store
	ctx := context.Background()
	if n, err := s.Add(ctx, "sid", a); n != 0 || err != nil {
		t.Errorf("Add: %d, %v", n, err)
	}
	if ok, err := s.Has(ctx, "sid", a); ok || err != nil {
		t.Errorf("Has: %v, %v", ok, err)
	}
	if n, err := s.Count(ctx, "sid"); n != 0 || err != nil {
		t.Errorf("Count: %d, %v", n, err)
	}
	if l, err := s.List(ctx, "sid"); l != nil || err != nil {
		t.Errorf("List: %+v, %v", l, err)
	}
	if p, err := s.GetPosition(ctx, "sid", a, "/f"); p != nil || err != nil {
		t.Errorf("GetPosition: %+v, %v", p, err)
	}
	if n, _, err := s.Merge(ctx, &pg.DB{}, "sid", uuid.NewV4()); n != 0 || err != nil {
		t.Errorf("Merge: %d, %v", n, err)
	}
	if err := s.PutPosition(ctx, "sid", Position{ResourceID: a, Path: "/f", Duration: 1}); err != nil {
		t.Errorf("PutPosition: %v", err)
	}
	if err := s.Remove(ctx, "sid", a); err != nil {
		t.Errorf("Remove: %v", err)
	}
	// An open store with an empty sid: zeros, no key written.
	o, mr, _ := newStore(t)
	if n, err := o.Add(ctx, "", a); n != 0 || err != nil || len(mr.Keys()) != 0 {
		t.Errorf("empty sid: %d, %v, keys %v", n, err, mr.Keys())
	}
	if err := o.PutPosition(ctx, "", Position{ResourceID: a, Path: "/f", Duration: 1}); err != nil || len(mr.Keys()) != 0 {
		t.Errorf("empty sid position: %v, keys %v", err, mr.Keys())
	}
}

func TestStoreAddListHasRemove(t *testing.T) {
	s, _, now := newStore(t)
	ctx := context.Background()
	first := *now
	if n, err := s.Add(ctx, "sid", a); n != 1 || err != nil {
		t.Fatalf("add a: %d, %v", n, err)
	}
	*now = now.Add(time.Minute)
	if n, _ := s.Add(ctx, "sid", b); n != 2 {
		t.Fatalf("add b: %d", n)
	}
	*now = now.Add(time.Minute)
	if n, _ := s.Add(ctx, "sid", a); n != 2 { // again: neither the count nor a's time moves
		t.Fatalf("add a again: %d", n)
	}
	l, err := s.List(ctx, "sid")
	if err != nil || len(l) != 2 || l[0].ResourceID != b || l[1].ResourceID != a || !l[1].AddedAt.Equal(first) {
		t.Fatalf("list: %+v, %v", l, err)
	}
	if ok, _ := s.Has(ctx, "other", a); ok {
		t.Error("another session sees a")
	}
	if err := s.Remove(ctx, "sid", a); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.Has(ctx, "sid", a); ok {
		t.Error("removed a is still there")
	}
}

func TestStoreExtendsTTLOnWriteAndList(t *testing.T) {
	s, mr, _ := newStore(t)
	ctx := context.Background()
	lib, pos := "guestlib:lib:sid", "guestlib:pos:sid"
	if _, err := s.Add(ctx, "sid", a); err != nil {
		t.Fatal(err)
	}
	if mr.TTL(lib) != TTL {
		t.Fatalf("after Add: %v", mr.TTL(lib))
	}
	mr.FastForward(29 * 24 * time.Hour)
	if err := s.PutPosition(ctx, "sid", Position{ResourceID: a, Path: "/f.mkv", Position: 10, Duration: 100}); err != nil {
		t.Fatal(err)
	}
	if mr.TTL(lib) != TTL || mr.TTL(pos) != TTL {
		t.Fatalf("after PutPosition: %v %v", mr.TTL(lib), mr.TTL(pos))
	}
	mr.FastForward(29 * 24 * time.Hour)
	if _, err := s.List(ctx, "sid"); err != nil {
		t.Fatal(err)
	}
	if mr.TTL(lib) != TTL || mr.TTL(pos) != TTL {
		t.Fatalf("after List: %v %v", mr.TTL(lib), mr.TTL(pos))
	}
	mr.FastForward(29 * 24 * time.Hour)
	_, _ = s.Has(ctx, "sid", a)
	_, _ = s.Count(ctx, "sid")
	if mr.TTL(lib) != 24*time.Hour {
		t.Fatalf("Has/Count extended it: %v", mr.TTL(lib))
	}
	mr.FastForward(25 * time.Hour)
	if n, _ := s.Count(ctx, "sid"); n != 0 {
		t.Fatal("the library outlived its TTL")
	}
}

func TestStoreCaps(t *testing.T) {
	s, mr, now := newStore(t)
	ctx := context.Background()
	id := func(i int) string { return fmt.Sprintf("%040x", i) }
	for i := 0; i <= MaxItems; i++ {
		*now = now.Add(time.Second)
		if _, err := s.Add(ctx, "sid", id(i)); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := s.Count(ctx, "sid"); n != MaxItems {
		t.Errorf("count %d", n)
	}
	if ok, _ := s.Has(ctx, "sid", id(0)); ok {
		t.Error("the oldest torrent stayed")
	}
	if ok, _ := s.Has(ctx, "sid", id(1)); !ok {
		t.Error("the second oldest went")
	}
	path := func(i int) string { return fmt.Sprintf("/%d.mkv", i) }
	for i := 0; i <= MaxPositions; i++ {
		*now = now.Add(time.Second)
		_ = s.PutPosition(ctx, "sid", Position{ResourceID: a, Path: path(i), Position: 1, Duration: 2})
	}
	fields, err := mr.HKeys("guestlib:pos:sid")
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != MaxPositions {
		t.Errorf("positions %d", len(fields))
	}
	if p, _ := s.GetPosition(ctx, "sid", a, path(0)); p != nil {
		t.Error("the oldest position stayed")
	}
	// An update at the cap adds nothing, so it evicts nothing.
	_ = s.PutPosition(ctx, "sid", Position{ResourceID: a, Path: path(1), Position: 1, Duration: 2})
	if p, _ := s.GetPosition(ctx, "sid", a, path(2)); p == nil {
		t.Error("an update evicted a position")
	}
}

func TestStorePositions(t *testing.T) {
	s, _, now := newStore(t)
	ctx := context.Background()
	want := Position{ResourceID: a, Path: "/f.mkv", Position: 10, Duration: 100, Watched: true}
	if err := s.PutPosition(ctx, "sid", want); err != nil {
		t.Fatal(err)
	}
	want.UpdatedAt = *now
	p, err := s.GetPosition(ctx, "sid", a, "/f.mkv")
	if err != nil || p == nil || !p.UpdatedAt.Equal(*now) {
		t.Fatalf("get: %+v, %v", p, err)
	}
	p.UpdatedAt = want.UpdatedAt
	if *p != want {
		t.Fatalf("get: %+v, want %+v", *p, want)
	}
	if p, err := s.GetPosition(ctx, "sid", a, "/other.mkv"); p != nil || err != nil {
		t.Errorf("a missing one: %+v, %v", p, err)
	}
	*now = now.Add(time.Minute)
	want.Position, want.Watched = 20, false
	if err := s.PutPosition(ctx, "sid", want); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.GetPosition(ctx, "sid", a, "/f.mkv"); p == nil || p.Position != 20 || p.Watched || !p.UpdatedAt.Equal(*now) {
		t.Errorf("overwritten: %+v", p)
	}
}

// Parallel writes can overshoot the cap by more than one, and the next write
// brings the hash back to it.
func TestPutPositionEvictsEverythingOverTheCap(t *testing.T) {
	s, mr, now := newStore(t)
	ctx := context.Background()
	path := func(i int) string { return fmt.Sprintf("/%d.mkv", i) }
	const over = 5
	for i := range MaxPositions + over {
		data, err := json.Marshal(Position{ResourceID: a, Path: path(i), Position: 1, Duration: 2, UpdatedAt: now.Add(time.Duration(i) * time.Second)})
		if err != nil {
			t.Fatal(err)
		}
		mr.HSet("guestlib:pos:sid", posField(a, path(i)), string(data))
	}
	*now = now.Add(time.Hour)
	if err := s.PutPosition(ctx, "sid", Position{ResourceID: b, Path: "/new.mkv", Position: 1, Duration: 2}); err != nil {
		t.Fatal(err)
	}
	if fields, err := mr.HKeys("guestlib:pos:sid"); err != nil || len(fields) != MaxPositions {
		t.Errorf("%d positions, %v", len(fields), err)
	}
	// One more came in, so over+1 went: 0 to over.
	if p, _ := s.GetPosition(ctx, "sid", a, path(over)); p != nil {
		t.Error("an old one stayed")
	}
	if p, _ := s.GetPosition(ctx, "sid", a, path(over+1)); p == nil {
		t.Error("one too many went")
	}
	if p, _ := s.GetPosition(ctx, "sid", b, "/new.mkv"); p == nil {
		t.Error("the new one went")
	}
}

func TestStoreRefusesBadInput(t *testing.T) {
	s, mr, _ := newStore(t)
	ctx := context.Background()
	for _, id := range []string{"", "abc", strings.ToUpper(a), a + "0", "g" + a[1:]} {
		if _, err := s.Add(ctx, "sid", id); !errors.Is(err, ErrInvalid) {
			t.Errorf("Add(%q): %v", id, err)
		}
	}
	for _, p := range []Position{
		{ResourceID: "abc", Path: "/f", Duration: 1},
		{ResourceID: a, Path: "", Duration: 1},
		{ResourceID: a, Path: "/" + strings.Repeat("x", MaxPath), Duration: 1},
		{ResourceID: a, Path: "/f"},
	} {
		if err := s.PutPosition(ctx, "sid", p); !errors.Is(err, ErrInvalid) {
			t.Errorf("PutPosition(%.20q): %v", p.Path, err)
		}
	}
	if len(mr.Keys()) != 0 {
		t.Errorf("written: %v", mr.Keys())
	}
}

// A Redis that accepts and never answers must not hold a request for the shared
// client's 30 s timeouts and 10 retries.
func TestStoreGivesUpOnHungRedis(t *testing.T) {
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
	start := time.Now()
	_, err = NewForTest(rdb, true).Has(context.Background(), "sid", a)
	if d := time.Since(start); err == nil || d > 3*opTimeout {
		t.Errorf("after %v: %v", d, err)
	}
}

// An id reaches Has from a client's body on some routes: what is not an id is
// not saved, and Redis is not asked about it (a closed one would answer an error).
func TestHasAsksOnlyAboutAnID(t *testing.T) {
	mr := miniredis.RunT(t)
	s := NewForTest(redis.NewClient(&redis.Options{Addr: mr.Addr()}), true)
	mr.Close()
	for _, id := range []string{"", "abc", strings.Repeat("A", 40), strings.Repeat("a", 41)} {
		if ok, err := s.Has(context.Background(), "sid", id); ok || err != nil {
			t.Errorf("Has(%q) = %v, %v, want false and no call", id, ok, err)
		}
	}
}

// An id to remove comes from the client's form: in any case of its letters, and
// what is not an id never reaches Redis.
func TestRemoveTakesOnlyAnID(t *testing.T) {
	mr := miniredis.RunT(t)
	s := NewForTest(redis.NewClient(&redis.Options{Addr: mr.Addr()}), true)
	ctx := context.Background()
	id := strings.Repeat("ab", 20)
	if _, err := s.Add(ctx, "sid", id); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(ctx, "sid", strings.ToUpper(id)); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Has(ctx, "sid", id); ok || err != nil {
		t.Errorf("removed by its upper-case form: Has = %v, %v", ok, err)
	}
	mr.Close()
	for _, bad := range []string{"", "abc", strings.Repeat("g", 40), strings.Repeat("a", 41)} {
		if err := s.Remove(ctx, "sid", bad); err != nil {
			t.Errorf("Remove(%q) = %v, want nil and no call", bad, err)
		}
	}
}

// The id and the path are in the hash field alone: kept in the value too, they
// would be stored twice, escaping making a path up to six times longer.
func TestPositionValueHoldsNoIDOrPath(t *testing.T) {
	s, mr, _ := newStore(t)
	ctx := context.Background()
	const path = "/season/episode.mkv"
	if err := s.PutPosition(ctx, "sid", Position{ResourceID: a, Path: path, Position: 1, Duration: 2}); err != nil {
		t.Fatal(err)
	}
	if v := mr.HGet("guestlib:pos:sid", posField(a, path)); v == "" || strings.Contains(v, "episode") || strings.Contains(v, a) {
		t.Errorf("value %q", v)
	}
	if p, err := s.GetPosition(ctx, "sid", a, path); err != nil || p == nil || p.ResourceID != a || p.Path != path {
		t.Errorf("get: %+v, %v", p, err)
	}
}
