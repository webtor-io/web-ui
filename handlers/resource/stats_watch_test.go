package resource

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/statusview"
	"github.com/webtor-io/web-ui/services/vault"
)

// newTestStatsWatch watches rid: every connect succeeds with a fresh stream
// the test never writes to (frames go in through frame), counted in dials;
// jitter pinned to the middle of its range (factor 1).
func newTestStatsWatch(rid string) (*statsWatch, *fakeClock, *atomic.Int32) {
	clk := &fakeClock{}
	dials := &atomic.Int32{}
	w := newStatsWatch(rid, func(context.Context) statsConn {
		dials.Add(1)
		return statsConn{ch: make(chan api.EventData), msg: "connected"}
	}, clk.after)
	w.jitter = func() float64 { return 0.5 }
	return w, clk, dials
}

// recvStats waits for the watch's async connect to report.
func recvStats(t *testing.T, w *statsWatch) statsConn {
	t.Helper()
	select {
	case r := <-w.results:
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("connect did not report")
		return statsConn{}
	}
}

// statsEvent is a live frame of a 100 MiB torrent with done MiB stored.
func statsEvent(done, seeders, peers int) api.EventData {
	return api.EventData{Total: 100 << 20, Completed: done << 20, Seeders: seeders, Peers: peers}
}

// A stream that closes mid-download is reopened after the session
// stream's backoff -- jittered, so a seeder rollout's streams do not all
// come back at once.
func TestStatsWatch_ReconnectUsesTheJitteredBackoff(t *testing.T) {
	ctx := context.Background()
	w, clk, _ := newTestStatsWatch("res")
	w.dial(ctx)
	t0 := time.Now()
	w.result(ctx, recvStats(t, w), t0)
	w.frame(statsEvent(40, 3, 5), t0)
	w.frame(statsEvent(44, 3, 5), t0.Add(time.Second))
	w.closed(ctx, t0.Add(2*time.Second))
	if len(clk.delays) != 1 || clk.delays[0] != retryDelay(1, 0.5) {
		t.Fatalf("delays %v, want [%v]", clk.delays, retryDelay(1, 0.5))
	}
	w.jitter = func() float64 { return 0 }
	clk.fire()
	w.result(ctx, recvStats(t, w), t0.Add(4*time.Second))
	w.frame(statsEvent(48, 3, 5), t0.Add(5*time.Second))
	w.closed(ctx, t0.Add(6*time.Second))
	if len(clk.delays) != 2 || clk.delays[1] != retryDelay(2, 0) {
		t.Fatalf("delays %v, want the second at %v", clk.delays, retryDelay(2, 0))
	}
}

// A reconnect due after the status stream ended dials nothing: the tab is
// gone (this used to log a "context canceled" Warn for every one).
func TestStatsWatch_NoDialAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	w, clk, dials := newTestStatsWatch("res")
	w.dial(ctx)
	t0 := time.Now()
	w.result(ctx, recvStats(t, w), t0)
	w.frame(statsEvent(40, 3, 5), t0)
	w.frame(statsEvent(44, 3, 5), t0.Add(time.Second))
	w.closed(ctx, t0.Add(2*time.Second))
	if clk.pending() != 1 {
		t.Fatalf("pending %d, want the reconnect", clk.pending())
	}
	cancel()
	clk.fire()
	time.Sleep(50 * time.Millisecond)
	if n := dials.Load(); n != 1 {
		t.Errorf("%d connects, want only the first", n)
	}
}

// The seeder ends every stats stream at 30 minutes (torrent-web-seeder
// Stat.StatStream). Each of those closes used to cost a reconnect from a
// budget of five that never came back, and was only reopened with progress
// in the last minute: the sixth close of a download -- or the first of a
// paused one -- left the status idle for as long as the tab stayed open.
// A stream that lived is reopened whatever the progress, and its close
// gives the budget back.
func TestStatsWatch_PlannedClosesKeepTheStatus(t *testing.T) {
	for _, c := range []struct {
		name string
		// moving: progress right before every close; otherwise the
		// reader stopped at 43% long ago.
		moving bool
		want   string
	}{
		{"downloading", true, "caching"},
		{"paused", false, "caching"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			w, clk, dials := newTestStatsWatch("res")
			w.dial(ctx)
			now := time.Now()
			w.result(ctx, recvStats(t, w), now)
			done := 40
			w.frame(statsEvent(done, 3, 5), now)
			done += 3
			w.frame(statsEvent(done, 3, 5), now.Add(time.Second))
			for i := 1; i <= 6; i++ {
				opened := now
				if c.moving {
					done++
					w.frame(statsEvent(done, 3, 5), opened.Add(30*time.Minute-time.Second))
				}
				now = opened.Add(30 * time.Minute)
				w.closed(ctx, now)
				if st := w.status(nil, nil, now); st.State != c.want {
					t.Fatalf("close %d: %s, want %s", i, st.State, c.want)
				}
				if clk.pending() != 1 {
					t.Fatalf("close %d: no reconnect scheduled (%d connects so far)", i, dials.Load())
				}
				clk.fire()
				now = now.Add(2 * time.Second)
				w.result(ctx, recvStats(t, w), now)
				// A new stream opens with the full frame.
				w.frame(statsEvent(done, 3, 5), now)
				if st := w.status(nil, nil, now.Add(time.Second)); st.State != c.want {
					t.Fatalf("reopened %d: %s, want %s", i, st.State, c.want)
				}
			}
			if n := dials.Load(); n != 7 {
				t.Errorf("%d connects, want 7", n)
			}
		})
	}
}

// What stays as it was: a stream that dies young on a torrent nobody moved
// is not reopened, nor is one of a complete torrent (the seeder closes it
// at 100%).
func TestStatsWatch_ShortStreamWithoutProgressIsNotReopened(t *testing.T) {
	ctx := context.Background()
	w, clk, _ := newTestStatsWatch("res")
	w.dial(ctx)
	t0 := time.Now()
	w.result(ctx, recvStats(t, w), t0)
	w.frame(statsEvent(40, 3, 5), t0)
	w.closed(ctx, t0.Add(10*time.Second))
	if clk.pending() != 0 || w.last != nil {
		t.Errorf("young stream, no progress: pending %d, last %v", clk.pending(), w.last)
	}
	w, clk, _ = newTestStatsWatch("res")
	w.dial(ctx)
	w.result(ctx, recvStats(t, w), t0)
	w.frame(statsEvent(100, 3, 5), t0)
	w.closed(ctx, t0.Add(30*time.Minute))
	if clk.pending() != 0 || w.status(nil, nil, t0.Add(30*time.Minute)).State != "cached" {
		t.Errorf("complete torrent: pending %d", clk.pending())
	}
}

// A seeder pod restarts mid-download: the stream closes and is reopened on
// the new pod, whose swarm is empty for tens of seconds while it reaches
// trackers and the DHT. "No seeders" waits noSeedersAfter of this stream's
// live frames, as on a fresh page -- it fired six seconds after the
// reconnect, the window counted from the first stream's first frame, and
// took the plan's card with it (noseed is one of the states it goes on).
func TestStatsWatch_ReconnectStartsTheNoSeedersWindowOver(t *testing.T) {
	ctx := context.Background()
	w, clk, _ := newTestStatsWatch("res")
	w.dial(ctx)
	t0 := time.Now()
	w.result(ctx, recvStats(t, w), t0)
	for i := 0; i <= 31; i++ {
		w.frame(statsEvent(40+i, 3, 5), t0.Add(time.Duration(i)*time.Second))
	}
	w.closed(ctx, t0.Add(32*time.Second))
	clk.fire()
	back := t0.Add(34 * time.Second)
	w.result(ctx, recvStats(t, w), back)
	w.frame(statsEvent(71, 0, 0), back)
	for _, after := range []time.Duration{6 * time.Second, 29 * time.Second} {
		if st := w.status(nil, nil, back.Add(after)); st.NoSeeders || !st.Paused {
			t.Errorf("%v after the reconnect: no_seeders %v paused %v, want paused", after, st.NoSeeders, st.Paused)
		}
	}
	if st := w.status(nil, nil, back.Add(noSeedersAfter+time.Second)); !st.NoSeeders {
		t.Errorf("an empty swarm for %v of the new stream: want no seeders", noSeedersAfter+time.Second)
	}
}

// linkFrame is link-seeder's frame of a 100 MiB file, done MiB in the cache.
func linkFrame(done int, state string, rate int64) api.EventData {
	no := false
	return api.EventData{Total: 100 << 20, Completed: done << 20, Status: 1, Live: &no,
		Source: &api.SourceStat{Host: "files.example.org", State: state, Rate: rate, CheckedAt: 1796474400}}
}

func openLinkWatch(t *testing.T) (*statsWatch, *fakeClock, time.Time) {
	w, clk, _ := newTestStatsWatch(linkPageID)
	w.dial(context.Background())
	t0 := time.Now()
	w.result(context.Background(), recvStats(t, w), t0)
	return w, clk, t0
}

// A link has no swarm: 40 s of frames with nobody in them -- even read as
// live -- are neither "no seeders" nor "paused".
func TestStatsWatch_LinkHasNoSwarmVerdicts(t *testing.T) {
	w, _, t0 := openLinkWatch(t)
	for i := 0; i <= 40; i++ {
		ev := linkFrame(43, "ok", 0)
		ev.Live = nil
		w.frame(ev, t0.Add(time.Duration(i)*time.Second))
	}
	st := w.status(nil, nil, t0.Add(41*time.Second))
	if st.State != "caching" || st.NoSeeders || st.Paused || st.Checking || !st.link || st.sourceState != "ok" || st.host != "files.example.org" {
		t.Errorf("%+v", st)
	}
}

// A link's copy (url-import Э3): Vault's state over the source's frames, the
// source's host and word kept for the details.
func TestStatsWatch_LinkCopy(t *testing.T) {
	w, _, t0 := openLinkWatch(t)
	w.frame(linkFrame(43, "gone", 0), t0)
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	st := w.status(&vaultModels.Resource{Funded: true, Vaulted: true, VaultedAt: &at}, nil, t0.Add(time.Second))
	if st.State != "vaulted" || !st.link || st.host != "files.example.org" || st.sourceState != "gone" || st.viewTorrent(false).VaultedOn != "2026-12-20" {
		t.Errorf("copied: %+v", st)
	}
	if st := w.status(&vaultModels.Resource{Funded: true}, &vault.Resource{Status: vault.StatusFailed}, t0.Add(time.Second)); st.State != "vault_failed" || !st.link {
		t.Errorf("failed: %+v", st)
	}
	if st := w.status(nil, nil, t0.Add(time.Second)); st.State != "caching" || st.sourceState != "gone" {
		t.Errorf("no copy: %+v", st)
	}
}

// The arrow source → cache is link-seeder's read rate, not Completed's
// growth (4 MiB chunks, reads nobody keeps); a closed stream has none.
func TestStatsWatch_LinkRateIsTheSourceRate(t *testing.T) {
	w, _, t0 := openLinkWatch(t)
	w.frame(linkFrame(40, "ok", 3355443), t0)
	w.frame(linkFrame(44, "ok", 3355443), t0.Add(time.Second))
	w.tick(t0.Add(2 * time.Second))
	if st := w.status(nil, nil, t0.Add(2*time.Second)); st.Rate != 3355443 {
		t.Errorf("rate %v, want the source's 3355443", st.Rate)
	}
	w.closed(context.Background(), t0.Add(3*time.Second))
	if st := w.status(nil, nil, t0.Add(3*time.Second)); st.Rate != 0 || st.State != "caching" {
		t.Errorf("closed: %s at %v, want the last state and no rate", st.State, st.Rate)
	}
}

// link-seeder never ends the stream at 100%: only the stream notices a
// whole file's source "changed" or "gone". Every close is reopened.
func TestStatsWatch_LinkReopensWhateverTheProgress(t *testing.T) {
	for _, c := range []struct {
		name  string
		done  int
		lived time.Duration
		want  string
	}{
		{"whole, closed young", 100, 10 * time.Second, "cached"},
		{"whole, at the 30-minute cap", 100, 30 * time.Minute, "cached"},
		{"partial, nothing moved", 43, 10 * time.Second, "caching"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, clk, t0 := openLinkWatch(t)
			w.frame(linkFrame(c.done, "ok", 0), t0)
			if w.frame(api.EventData{Status: api.StatTerminated}, t0.Add(c.lived-time.Second)) {
				t.Error("the pod's shutdown frame read as stats")
			}
			w.closed(context.Background(), t0.Add(c.lived))
			if clk.pending() != 1 {
				t.Fatalf("pending %d, want the reopen", clk.pending())
			}
			if st := w.status(nil, nil, t0.Add(c.lived)); st.State != c.want {
				t.Errorf("state %s, want %s", st.State, c.want)
			}
		})
	}
}

// Read but nothing kept (cache off, no-store, over budget, the first chunk):
// the source moves, the cache is at 0%.
func TestStatsWatch_LinkReadWithNothingKept(t *testing.T) {
	w, _, t0 := openLinkWatch(t)
	w.frame(linkFrame(0, "ok", 2000000), t0)
	if st := w.status(nil, nil, t0); st.State != "caching" || st.Progress != 0 || st.Rate != 2000000 {
		t.Errorf("reading: %s %v%% at %v", st.State, st.Progress, st.Rate)
	}
	w.frame(linkFrame(0, "ok", 0), t0.Add(time.Second))
	if st := w.status(nil, nil, t0.Add(time.Second)); st.State != "idle" {
		t.Errorf("still: %s, want idle", st.State)
	}
}

// The source's word follows every frame and every open: red while it
// refuses, back to ok on the next frame that says so.
func TestStatsWatch_LinkSourceRecovers(t *testing.T) {
	ctx := context.Background()
	w, _, t0 := openLinkWatch(t)
	state := func(at time.Time) string { return w.status(nil, nil, at).sourceState }
	w.frame(linkFrame(43, "off", 0), t0)
	if s := state(t0); s != "off" {
		t.Errorf("off: %q", s)
	}
	w.frame(linkFrame(43, "ok", 0), t0.Add(time.Second))
	if s := state(t0.Add(time.Second)); s != "ok" {
		t.Errorf("back: %q", s)
	}
	// A ban lands: thp's gate answers the reopen with a bare 403.
	w.closed(ctx, t0.Add(2*time.Second))
	w.result(ctx, statsConn{msg: "stats SSE failed: stats returned status 403", class: "blocked"}, t0.Add(4*time.Second))
	if st := w.status(nil, nil, t0.Add(4*time.Second)); st.sourceState != "blocked" || st.State != "caching" {
		t.Errorf("banned: %q %s", st.sourceState, st.State)
	}
	w.result(ctx, statsConn{ch: make(chan api.EventData), msg: "connected"}, t0.Add(10*time.Second))
	w.frame(linkFrame(43, "ok", 0), t0.Add(10*time.Second))
	if s := state(t0.Add(10 * time.Second)); s != "ok" {
		t.Errorf("lifted: %q", s)
	}
	fresh, _, _ := newTestStatsWatch(linkPageID)
	fresh.result(ctx, statsConn{msg: "stats SSE failed: stats returned status 403", class: "blocked"}, t0)
	// Nothing known of the cache: "unknown", not a muted «Ожидает».
	if st := fresh.status(nil, nil, t0); st.sourceState != "blocked" || st.State != "unknown" {
		t.Errorf("banned at open: %q %s", st.sourceState, st.State)
	}
}

// A link's bar follows the bytes, as its words do: «В кэше» and the divider
// once Completed reaches Total (the state "cached"), the bar back on the next
// frame after a chunk is evicted (owner, 2026-12-13). At the source the bytes
// and the pieces agree -- link-seeder's completed is the bytes of the chunks
// its pieces call complete, the last one at its length -- but web-ui's piece
// map only grows: a source whose file got shorter leaves its old tail there,
// a piece the file no longer has. The words, and the bar, go by the bytes.
func TestStatsWatch_LinkBarFollowsTheBytes(t *testing.T) {
	loc := i18n.New(os.DirFS("../../locales")).Localizer("ru")
	w, _, t0 := openLinkWatch(t)
	var whole []testPiece // 25 chunks of 4 MiB: linkFrame's 100 MiB
	for i := 0; i < 25; i++ {
		whole = append(whole, testPiece{Position: i, Complete: true})
	}
	for i, c := range []struct {
		name   string
		mib    int
		pieces []testPiece
		want   string
	}{
		{"whole", 100, whole, "cached divider"},
		{"a chunk evicted", 96, []testPiece{{Position: 3}}, "caching pieces"},
		{"whole again", 100, []testPiece{{Position: 3, Complete: true}}, "cached divider"},
		{"whole by the bytes, the map's old tail not complete", 100, []testPiece{{Position: 25}}, "cached divider"},
	} {
		at := t0.Add(time.Duration(i) * time.Second)
		ev := linkFrame(c.mib, "ok", 0)
		ev.Pieces = append(ev.Pieces, c.pieces...)
		w.frame(ev, at)
		st := w.status(nil, nil, at)
		v := statusview.Build(statusview.Input{Lang: "ru", Loc: loc, Torrent: st.viewTorrent(false)})
		if got := st.State + " " + v.Bar.Mode; got != c.want {
			t.Errorf("%s: %s, want %s (pieces %d of %d)", c.name, got, c.want, st.PiecesDone, st.PiecesTotal)
		}
	}
	// The other way round: every piece of the map complete, the bytes short
	// -- «В кэше 99%», and the bar.
	ev := linkFrame(100, "ok", 0)
	ev.Completed--
	ev.Pieces = append(ev.Pieces, testPiece{Position: 25, Complete: true})
	w.frame(ev, t0.Add(10*time.Second))
	st := w.status(nil, nil, t0.Add(10*time.Second))
	if v := statusview.Build(statusview.Input{Lang: "ru", Loc: loc, Torrent: st.viewTorrent(false)}); st.State != "caching" || st.PiecesDone != st.PiecesTotal || v.Bar.Mode != "pieces" {
		t.Errorf("every piece, the bytes short: %s, pieces %d of %d, bar %s", st.State, st.PiecesDone, st.PiecesTotal, v.Bar.Mode)
	}
}

func TestViewTorrent_CarriesTheLink(t *testing.T) {
	vt := (&TorrentStatus{State: "caching", link: true, host: "files.example.org", sourceState: "busy"}).viewTorrent(false)
	if !vt.Link || vt.Host != "files.example.org" || vt.SourceState != "busy" {
		t.Errorf("%+v", vt)
	}
}
