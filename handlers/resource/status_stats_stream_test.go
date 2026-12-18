package resource

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/statusview"
	vault "github.com/webtor-io/web-ui/services/vault"
)

// The seeder's stats stream through the real status handler and statusLoop:
// a frame of the seeder as it is sent, and the status message the page
// gets for it. The helpers (pieceMap, resolveStatus, statusview) have their
// own tests; this is the wiring between them, which no other test crosses --
// dropping the availability from the loop's TorrentStatsData left every
// other test green while the page lost the hatch and all three
// missing-piece states.

// statsFrameJSON is one statupdate frame: a torrent of n pieces of 1 MiB
// with the first done complete, and the swarm and availability fields as
// given (extra is spliced in as it is: "" for none).
func statsFrameJSON(n, done, peers, seeders int, extra string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `{"total":%d,"completed":%d,"peers":%d,"seeders":%d,"live":true,"pieces":[`, n<<20, done<<20, peers, seeders)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"position":%d,"complete":%v,"priority":0}`, i, i < done)
	}
	b.WriteString("]")
	if extra != "" {
		b.WriteString("," + extra)
	}
	b.WriteString("}")
	return b.String()
}

// A swarm with 12 peers and no seeder, pieces 100-139 of 512 on nobody's
// side: the hatch and missing_idle, kept across a frame that says the runs
// did not change, and gone once a frame says there are none.
func TestStatusStream_AvailabilityEndToEnd(t *testing.T) {
	const avail = `"availability":0.73,"availability_known":true,"wanted_missing":5,"reader_missing":0`
	node := newFakeNode(t, nil, func(n *fakeNode) {
		n.stats = []statFrame{
			{0, statsFrameJSON(512, 40, 12, 0, avail+`,"missing":[{"start":100,"end":140}],"missing_unchanged":false`)},
			// The runs did not change: the frame leaves them out.
			{time.Second, `{"total":536870912,"completed":41943040,"peers":12,"seeders":0,"live":true,` + avail + `,"missing":null,"missing_unchanged":true}`},
			// Now there are none, and nothing wanted is missing.
			{settleAfter + 2*time.Second, `{"total":536870912,"completed":41943040,"peers":12,"seeders":0,"live":true,` +
				`"availability":1,"availability_known":true,"wanted_missing":0,"reader_missing":0,"missing":null,"missing_unchanged":false}`},
		}
	})
	h := &Handler{api: testAPI(t, node.srv), offers: liveOffers()}
	srv := statusServer(t, h, "free", "5M")
	// Parallel only past the setup: statusServer's i18n.New writes the
	// package's globals.
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	msgs, _, _ := sseStream(ctx, t, srv.URL+"/"+ssHash+"/status?_csrf=tok&session=1")

	// While the stream settles nothing is blamed on the missing pieces:
	// the first seconds of a swarm that downloads look the same.
	m := until(t, msgs, 5*time.Second, "the first caching status", func(m map[string]any) bool { return m["state"] == "caching" })
	if k := get(m, "view", "key"); k == statusview.KeyMissingIdle {
		t.Errorf("settling, yet missing_idle: %v", m["view"])
	}
	// Settled, past the frame that left the runs out: missing_idle, the
	// hatch where pieces 100-139 are (512 pieces fold into 256 cells, two
	// a cell: cells 50-69), and Vault offered.
	m = until(t, msgs, settleAfter+2*time.Second, "missing_idle", func(m map[string]any) bool {
		return get(m, "view", "key") == statusview.KeyMissingIdle
	})
	if get(m, "view", "mode") != statusview.ModeBadge || get(m, "view", "vault") != true {
		t.Errorf("missing_idle: %v", m["view"])
	}
	holes, _ := m["missing"].(string)
	if holes == "" {
		t.Fatalf("no hatch on missing_idle: %v", m)
	}
	cells := decodeBits(t, holes)
	for c := 0; c < 256; c++ {
		if want := c >= 50 && c < 70; cells[c] != want {
			t.Fatalf("cell %d hatched %v: %v", c, cells[c], cells)
		}
	}
	if hint, _ := get(m, "view", "hint").(string); !strings.Contains(hint, "73%") {
		t.Errorf("hint %q", hint)
	}
	// "none": the hatch goes, and with nothing wanted missing so does the
	// story -- the swarm is idle, and paused.
	m = until(t, msgs, 5*time.Second, "the hatch gone", func(m map[string]any) bool { return m["missing"] == nil })
	if k := get(m, "view", "key"); k == statusview.KeyMissingIdle || get(m, "view", "vault") == true {
		t.Errorf("no holes left, yet %v", m["view"])
	}
}

// decodeBits reads a status bitset (base64, bit i of byte i/8).
func decodeBits(t *testing.T, b64 string) []bool {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]bool, len(b)*8)
	for i := range out {
		out[i] = b[i/8]&(1<<uint(i%8)) != 0
	}
	return out
}

// The swarm sends a piece a second for five seconds, then stops. The chain
// shows it moving -- a speed, the sweep -- until HoldFor after the last
// piece, drawn as it last moved all along (never a pause or a dash), and
// the badge follows about ten seconds after the last piece, not after the
// smoothed rate's tail has died out on top of that (14-22 s before). The
// swarm has pieces nobody connected has: the first seconds, before the
// first piece, are not "needed pieces missing" either.
func TestStatusStream_BadgeTenSecondsAfterTheLastPiece(t *testing.T) {
	const avail = `"availability":0.9,"availability_known":true,"wanted_missing":0,"reader_missing":0`
	frames := []statFrame{{0, statsFrameJSON(64, 8, 12, 0, avail+`,"missing":[{"start":60,"end":64}],"missing_unchanged":false`)}}
	const pieces = 5
	for i := 1; i <= pieces; i++ {
		frames = append(frames, statFrame{time.Duration(i) * time.Second, fmt.Sprintf(
			`{"total":%d,"completed":%d,"peers":12,"seeders":0,"live":true,"pieces":[{"position":%d,"complete":true,"priority":0}],%s,"missing_unchanged":true}`,
			64<<20, (8+4*i)<<20, 8+i, avail)})
	}
	node := newFakeNode(t, nil, func(n *fakeNode) { n.stats = frames })
	h := &Handler{api: testAPI(t, node.srv), offers: liveOffers()}
	srv := statusServer(t, h, "free", "5M")
	// Parallel only past the setup: statusServer's i18n.New writes the
	// package's globals.
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	msgs, _, _ := sseStream(ctx, t, srv.URL+"/"+ssHash+"/status?_csrf=tok&session=1")
	lastPiece := time.Duration(pieces) * time.Second
	chained := false
	for {
		var m map[string]any
		select {
		case m = <-msgs:
		case <-ctx.Done():
			t.Fatal("no badge after the swarm stopped")
		}
		if m == nil || m["view"] == nil {
			continue
		}
		at := time.Since(start)
		key, mode := get(m, "view", "key"), get(m, "view", "mode")
		speed, _ := get(m, "view", "segs", 0, "speed").(string)
		if mode == statusview.ModeChain {
			chained = true
			if strings.Contains(speed, "—") || strings.Contains(speed, "пауза") || strings.Contains(speed, "paused") || get(m, "view", "segs", 0, "on") != true {
				t.Errorf("+%v: the chain's swarm is not drawn as it last moved: %v", at.Round(time.Millisecond), get(m, "view", "segs", 0))
			}
			continue
		}
		if !chained {
			if key == statusview.KeyMissingIdle {
				t.Errorf("+%v: missing_idle before the swarm's first piece", at.Round(time.Millisecond))
			}
			continue
		}
		// The badge. The frames leave the fake a little after their
		// time; the loop sees the last piece then, and gives the swarm up
		// HoldFor later, at its next tick.
		after := at - lastPiece
		t.Logf("badge %v after the last piece: %v", after.Round(time.Millisecond), key)
		if after < statusview.HoldFor-500*time.Millisecond || after > statusview.HoldFor+2500*time.Millisecond {
			t.Errorf("the badge %v after the last piece, want about %v", after.Round(time.Millisecond), statusview.HoldFor)
		}
		if key != statusview.KeyMissingIdle {
			t.Errorf("the badge after the hold: %v, want missing_idle", key)
		}
		return
	}
}

// The seeder closes the stats stream once the torrent is complete. The loop
// does not reopen it (shouldReconnect: nothing left to download), and it
// used to forget the stats with it -- the complete torrent read "idle", the
// chain's "Webtor ожидает" and the badge's "Ожидает" instead of "В кэше"
// (5461f58a…, 2026-09-25 12:33:24Z). Complete is complete: the status
// stays cached after the stream is gone.
func TestStatusStream_CompleteTorrentStaysCachedWhenTheStreamCloses(t *testing.T) {
	const n = 64
	last := make([]string, 0, 4)
	for p := 60; p < n; p++ {
		last = append(last, fmt.Sprintf(`{"position":%d,"complete":true,"priority":0}`, p))
	}
	node := newFakeNode(t, nil, func(f *fakeNode) {
		f.stats = []statFrame{
			{0, statsFrameJSON(n, 60, 3, 3, "")},
			{time.Second, fmt.Sprintf(`{"total":%d,"completed":%d,"peers":3,"seeders":3,"live":true,"pieces":[%s]}`, n<<20, n<<20, strings.Join(last, ","))},
		}
		f.statsEnd = true
	})
	h := &Handler{api: testAPI(t, node.srv), offers: liveOffers()}
	srv := statusServer(t, h, "free", "5M")
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	msgs, _, _ := sseStream(ctx, t, srv.URL+"/"+ssHash+"/status?_csrf=tok&session=1")
	until(t, msgs, 5*time.Second, "caching", func(m map[string]any) bool { return m["state"] == "caching" })
	m := until(t, msgs, 5*time.Second, "cached", func(m map[string]any) bool { return m["state"] == "cached" })
	if get(m, "view", "key") != statusview.KeyCached || get(m, "view", "badge", "icon") != "check" {
		t.Errorf("complete: %v", m["view"])
	}
	// The stream is gone now (or is about to be): whatever the loop says
	// from here on is still the complete torrent.
	deadline := time.After(4 * time.Second)
	for {
		select {
		case m = <-msgs:
			if m == nil {
				t.Fatal("the status stream ended")
			}
			if m["state"] != "cached" || get(m, "view", "key") != statusview.KeyCached {
				t.Fatalf("after the seeder closed the stream (%v ago): %v %v", time.Since(node.statsEnded()).Round(time.Millisecond), m["state"], get(m, "view", "key"))
			}
		case <-deadline:
			if node.statsEnded().IsZero() {
				t.Fatal("the seeder's stream never ended")
			}
			return
		}
	}
}

// seederTerminatedFrame is the frame a seeder pod sends on every stats
// stream it holds when it gets SIGTERM (torrent-web-seeder StatStream:
// StatReply{Status: TERMINATED}, JSON as its web handler writes it): every
// counter zero.
const seederTerminatedFrame = `{"total":0,"completed":0,"peers":0,"status":3,"pieces":null,"seeders":0,"leechers":0,"live":false,"availability":0,"availability_known":false,"missing":null,"missing_unchanged":false,"wanted_missing":0,"reader_missing":0}`

// A deploy rotates the seeder pods mid-download. A pod on its way out sends
// its TERMINATED frame and ends the stream. Taken for stats, that frame was
// a torrent with nothing stored: the page read "idle" ("Ожидает"), and
// the close that followed was never reconnected (shouldReconnect wants
// something stored) -- the page never learnt the torrent finished on the
// new pod. The frame is not stats: the download's status stays on screen
// through the gap, the stream is reopened, and the torrent the new pod
// finishes reads cached.
func TestStatusStream_SeederRolloutMidDownloadReconnects(t *testing.T) {
	const n = 64
	piece := func(done int) string {
		return fmt.Sprintf(`{"total":%d,"completed":%d,"peers":5,"seeders":2,"live":true,"pieces":[{"position":%d,"complete":true,"priority":0}]}`, n<<20, done<<20, done-1)
	}
	node := newFakeNode(t, nil, func(f *fakeNode) {
		f.stats = []statFrame{
			{0, statsFrameJSON(n, 40, 5, 2, "")},
			{time.Second, piece(48)},
			{2 * time.Second, piece(52)},
			{2500 * time.Millisecond, seederTerminatedFrame},
		}
		// The new pod has the whole torrent: it says so, and closes the
		// stream as a complete torrent's.
		f.statsNext = []statFrame{{0, statsFrameJSON(n, n, 5, 2, "")}}
		f.statsEnd = true
	})
	h := &Handler{api: testAPI(t, node.srv), offers: liveOffers()}
	srv := statusServer(t, h, "free", "5M")
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	msgs, _, _ := sseStream(ctx, t, srv.URL+"/"+ssHash+"/status?_csrf=tok&session=1")
	until(t, msgs, 5*time.Second, "caching", func(m map[string]any) bool { return m["state"] == "caching" })
	deadline := time.After(12 * time.Second)
	for {
		select {
		case m := <-msgs:
			if m == nil {
				t.Fatal("the status stream ended")
			}
			at := time.Since(start).Round(time.Millisecond)
			switch m["state"] {
			case "caching":
				continue
			case "cached":
				if get(m, "view", "key") != statusview.KeyCached {
					t.Errorf("+%v cached: %v", at, m["view"])
				}
				if o := node.statOpens.Load(); o < 2 {
					t.Errorf("cached with %d stats stream(s): not from the new pod", o)
				}
				return
			default:
				t.Fatalf("+%v mid-download, the seeder rolled out: %v %v", at, m["state"], get(m, "view", "key"))
			}
		case <-deadline:
			t.Fatalf("never cached: %d stats stream(s) opened", node.statOpens.Load())
		}
	}
}

// The page renders "checking" before its status stream opens. The stream's
// first message used to go out the moment the stats stream connected,
// before its first frame: "idle", and "caching" a moment later -- a
// partly cached torrent blinked "Checking → Waiting → Caching". Nothing goes
// out before the first frame (or a final answer about the stream), up to
// firstStatusWait.
func TestStatusStream_FirstMessageWaitsForTheFirstFrame(t *testing.T) {
	node := newFakeNode(t, nil, func(n *fakeNode) {
		n.stats = []statFrame{{1500 * time.Millisecond, statsFrameJSON(64, 40, 5, 2, "")}}
	})
	h := &Handler{api: testAPI(t, node.srv), offers: liveOffers()}
	srv := statusServer(t, h, "free", "5M")
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	msgs, _, _ := sseStream(ctx, t, srv.URL+"/"+ssHash+"/status?_csrf=tok&session=1")
	m := until(t, msgs, 5*time.Second, "the first message", func(map[string]any) bool { return true })
	if m["state"] != "caching" {
		t.Errorf("first message: %v %v, want caching", m["state"], get(m, "view", "key"))
	}
}

// A stream that says nothing for firstStatusWait does not hold the page:
// the status goes out as it is then.
func TestStatusStream_FirstMessageWaitIsCapped(t *testing.T) {
	node := newFakeNode(t, nil, func(n *fakeNode) {
		n.stats = []statFrame{{firstStatusWait + 5*time.Second, statsFrameJSON(64, 40, 5, 2, "")}}
	})
	h := &Handler{api: testAPI(t, node.srv), offers: liveOffers()}
	srv := statusServer(t, h, "free", "5M")
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	msgs, _, _ := sseStream(ctx, t, srv.URL+"/"+ssHash+"/status?_csrf=tok&session=1")
	until(t, msgs, firstStatusWait+2*time.Second, "the first message", func(map[string]any) bool { return true })
	if at := time.Since(start); at < firstStatusWait-500*time.Millisecond {
		t.Errorf("first message after %v, before the wait was over", at.Round(time.Millisecond))
	}
}

// wireKeys is everything a status message may carry: what the page
// (transferStatus.js, status.js) and the Vault dashboard (vault/progress.js)
// read.
var wireKeys = map[string]bool{"state": true, "progress": true, "pieces": true, "active": true, "missing": true, "pieces_label": true, "view": true, "badge": true, "final": true}

// A download moving at a piece a second, then still: every message says
// something the page or the dashboard draws. With the smoothed rate, its
// label and the swarm's counters on the wire, half the messages of a moving
// download differed only in those, and the dedup let them through.
func TestStatusStream_EveryMessageSaysSomethingNew(t *testing.T) {
	const n = 512
	frames := []statFrame{{0, statsFrameJSON(n, 40, 12, 4, "")}}
	for i := 1; i <= 6; i++ {
		frames = append(frames, statFrame{time.Duration(i) * time.Second, fmt.Sprintf(
			`{"total":%d,"completed":%d,"peers":12,"seeders":4,"live":true,"pieces":[{"position":%d,"complete":true,"priority":0}]}`,
			n<<20, (40+4*i)<<20, 40+i)})
	}
	for _, q := range []string{"&session=1", ""} {
		t.Run("query"+q, func(t *testing.T) {
			node := newFakeNode(t, nil, func(f *fakeNode) { f.stats = frames })
			h := &Handler{api: testAPI(t, node.srv), offers: liveOffers()}
			srv := statusServer(t, h, "free", "5M")
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			msgs, _, _ := sseStream(ctx, t, srv.URL+"/"+ssHash+"/status?_csrf=tok"+q)
			var prev map[string]any
			count := 0
			for m := range msgs {
				count++
				for k := range m {
					if !wireKeys[k] {
						t.Errorf("message %d carries %q, which nothing reads", count, k)
					}
				}
				if reflect.DeepEqual(prev, m) {
					t.Errorf("message %d says nothing new", count)
				}
				prev = m
			}
			if count < 3 {
				t.Errorf("%d messages", count)
			}
		})
	}
}

func linkFrameJSON(pct int, state string, rate int) string {
	return fmt.Sprintf(`{"total":104857600,"completed":%d,"peers":0,"seeders":0,"leechers":0,"status":1,"live":false,`+
		`"source":{"host":"files.example.org","state":%q,"rate":%d,"checked_at":1796474400}}`, 104857600*pct/100, state, rate)
}

func linkStream(t *testing.T, node *fakeNode, v statusVault, mw ...gin.HandlerFunc) <-chan map[string]any {
	h := &Handler{api: testAPI(t, node.srv), offers: liveOffers(), statusVault: v}
	srv := statusServer(t, h, "free", "5M", mw...)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	msgs, _, _ := sseStream(ctx, t, srv.URL+"/"+linkPageID+"/status?_csrf=tok&session=1")
	return msgs
}

// A link-seeder from before the status stream answers ?stats 404 -- a
// torrent seeder's "cached". For a link it is "status unknown", with no
// word about a torrent (every link page read "cached" until 2026-12).
func TestStatusStream_LinkSeederWithoutTheStreamReadsUnknown(t *testing.T) {
	msgs := linkStream(t, newFakeNode(t, nil, func(n *fakeNode) { n.rid, n.statsStatus = linkPageID, http.StatusNotFound }), nil)
	m := until(t, msgs, 5*time.Second, "the first status", func(m map[string]any) bool { return m["view"] != nil })
	if m["state"] != "unknown" || get(m, "view", "key") != statusview.KeyUnknown || get(m, "view", "hint") != nil {
		t.Errorf("%v %v %v", m["state"], get(m, "view", "key"), get(m, "view", "hint"))
	}
}

// rest-api's export of a link without torrent_client_stat -- a torrent's
// "cached" -- says nothing about a link's source or cache: "status unknown".
func TestStatusStream_LinkExportWithoutTheStatReadsUnknown(t *testing.T) {
	msgs := linkStream(t, newFakeNode(t, nil, func(n *fakeNode) { n.rid = linkPageID }), nil)
	m := until(t, msgs, 5*time.Second, "the first status", func(m map[string]any) bool { return m["view"] != nil })
	if m["state"] != "unknown" || get(m, "view", "key") != statusview.KeyUnknown {
		t.Errorf("%v %v", m["state"], get(m, "view", "key"))
	}
}

// thp's gate on a banned ID is a bare 403: for a link, "file blocked".
func TestStatusStream_LinkBannedReadsBlocked(t *testing.T) {
	msgs := linkStream(t, newFakeNode(t, nil, func(n *fakeNode) { n.rid, n.statsStatus = linkPageID, http.StatusForbidden }), nil)
	m := until(t, msgs, 5*time.Second, "the first status", func(m map[string]any) bool { return m["view"] != nil })
	if get(m, "view", "key") != statusview.KeySourceUnavailable || get(m, "view", "badge", "label") != "Source unavailable · file blocked" {
		t.Errorf("%v %v", get(m, "view", "key"), get(m, "view", "badge", "label"))
	}
}

// A link's frames draw the source -- the chain while link-seeder reads it,
// red once it refuses.
func TestStatusStream_LinkFramesDrawTheSource(t *testing.T) {
	node := newFakeNode(t, nil, func(n *fakeNode) {
		n.rid = linkPageID
		n.stats = []statFrame{{0, linkFrameJSON(43, "ok", 3355443)}, {2 * time.Second, linkFrameJSON(43, "unreachable", 0)}}
	})
	msgs := linkStream(t, node, nil)
	m := until(t, msgs, 5*time.Second, "the source moving", func(m map[string]any) bool { return get(m, "view", "key") == statusview.KeySourceCaching })
	if get(m, "view", "mode") != statusview.ModeChain || get(m, "view", "nodes", 0, "kind") != "origin" {
		t.Errorf("source_caching: %v", m["view"])
	}
	// 3355443 B/s is 25.6 Mbit/s: "26 Mbps", as a torrent's swarm.
	if s, _ := get(m, "view", "segs", 0, "speed").(string); !strings.Contains(s, "26") {
		t.Errorf("speed %q", s)
	}
	m = until(t, msgs, 5*time.Second, "the refusal", func(m map[string]any) bool { return get(m, "view", "key") == statusview.KeySourceUnavailable })
	if get(m, "view", "badge", "label") != "Source unavailable · site not responding" {
		t.Errorf("badge %v", get(m, "view", "badge", "label"))
	}
	// Frames without pieces (a link-seeder before them): the divider.
	if get(m, "view", "bar", "mode") != "divider" || m["pieces"] != nil {
		t.Errorf("no pieces: bar %v, pieces %v", get(m, "view", "bar"), m["pieces"])
	}
}

// A link whose copy Vault holds is played from the copy: the stream says the
// copy and never opens link-seeder's stats stream, whose open checks the
// source -- a source that was gone was refused and logged on every view of
// the page (url-import Э3 stage test, 2026-12-11). A copy still being made
// leaves the stream as it was: the source is what is read. The copy serves
// a viewer without a pledge too, shown to them as the cache (vaultShown).
func TestStatusStream_LinkCopyAsksNothingOfTheSource(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		res   *vaultModels.Resource
		mine  bool
		key   string
		opens bool
	}{
		{"copy stored", &vaultModels.Resource{Funded: true, Vaulted: true, VaultedAt: &at}, true, statusview.KeyLinkCopied, false},
		{"copy stored, no pledge", &vaultModels.Resource{Funded: true, Vaulted: true, VaultedAt: &at}, false, statusview.KeyCached, false},
		{"copy being made", &vaultModels.Resource{Funded: true}, true, "", true},
		{"no copy", nil, false, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			node := newFakeNode(t, nil, func(n *fakeNode) {
				n.rid = linkPageID
				n.stats = []statFrame{{0, linkFrameJSON(43, "ok", 1000)}}
			})
			v := fakeStatusVault{res: c.res}
			if c.mine {
				v.pledge = &vaultModels.Pledge{}
			}
			msgs := linkStream(t, node, v, asViewer)
			m := until(t, msgs, 6*time.Second, "a status", func(m map[string]any) bool { return m["view"] != nil })
			if c.key != "" && get(m, "view", "key") != c.key {
				t.Errorf("view %v, want %s", get(m, "view", "key"), c.key)
			}
			time.Sleep(500 * time.Millisecond)
			if got := node.statOpens.Load() > 0; got != c.opens {
				t.Errorf("stats streams opened: %v (%d), want %v", got, node.statOpens.Load(), c.opens)
			}
		})
	}
}

// A copy whose source is gone (url-import Э3): the stream says the copy to
// its pledger, not "source unavailable" -- with no LINK_VAULT anywhere: it gates pledges, not
// what Vault holds. link-seeder is not asked (above); were it, its frames
// would say gone.
func TestStatusStream_LinkCopyOutranksTheSource(t *testing.T) {
	node := newFakeNode(t, nil, func(n *fakeNode) {
		n.rid = linkPageID
		n.stats = []statFrame{{0, linkFrameJSON(43, "gone", 0)}}
	})
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	msgs := linkStream(t, node, fakeStatusVault{res: &vaultModels.Resource{Funded: true, Vaulted: true, VaultedAt: &at}, pledge: &vaultModels.Pledge{}}, asViewer)
	m := until(t, msgs, 5*time.Second, "the copy", func(m map[string]any) bool { return get(m, "view", "key") == statusview.KeyLinkCopied })
	if get(m, "view", "badge", "label") != "Vault copy of 2026-12-20" {
		t.Errorf("badge %v", get(m, "view", "badge", "label"))
	}
}

// A clip without a strong ETag (rest-api's link: kind clip, strong false):
// link-seeder keeps none of its chunks, and the stream draws no cache (R13)
// -- another viewer's read is not "Source ▸ Cache 0%" but nothing moving
// here. A strong clip keeps the chain to the cache.
func TestStatusStream_ClipWithoutAStrongETagDrawsNoCache(t *testing.T) {
	for _, c := range []struct {
		strong bool
		key    string
		cache  bool
	}{
		{false, statusview.KeyIdleTorrent, false},
		{true, statusview.KeySourceCaching, true},
	} {
		node := newFakeNode(t, nil, func(n *fakeNode) {
			n.rid = linkPageID
			n.resource = fmt.Sprintf(`{"id":%q,"name":"clip.mp4","size":104857600,`+
				`"link":{"kind":"clip","host":"posts.example.org","secure":true,"strong":%v}}`, linkPageID, c.strong)
			n.stats = []statFrame{{0, linkFrameJSON(0, "ok", 3355443)}}
		})
		msgs := linkStream(t, node, nil)
		m := until(t, msgs, 5*time.Second, "the source read", func(m map[string]any) bool { return get(m, "view", "key") != nil })
		if get(m, "view", "key") != c.key || get(m, "view", "nodes", 1, "show") != c.cache || get(m, "view", "details", "rows", 1, "show") != c.cache {
			t.Errorf("strong %v: %v, cache node %v, cache row %v; want %s, %v", c.strong, get(m, "view", "key"),
				get(m, "view", "nodes", 1, "show"), get(m, "view", "details", "rows", 1, "show"), c.key, c.cache)
		}
	}
}

// A link's frames that carry pieces draw them as a torrent's do (design
// §11): the bar in the torrent's colours on the badge while the file is not
// whole -- and nothing hatched, whatever a frame says of a swarm: the source
// has the whole file. The whole file is the divider and sends no pieces, its
// source's refusal too (owner, 2026-12-13); a chunk evicted brings the bar
// back on the next message, whole again takes it away -- one stream.
func TestStatusStream_LinkPiecesDrawTheBar(t *testing.T) {
	with := func(frame, extra string) string { return strings.TrimSuffix(frame, "}") + "," + extra + "}" }
	half := `"pieces":[{"position":0,"complete":true,"priority":0},{"position":1,"complete":true,"priority":0},` +
		`{"position":2,"complete":false,"priority":0},{"position":3,"complete":false,"priority":0}],` +
		`"availability_known":true,"availability":0.5,"missing":[{"start":2,"end":4}],"wanted_missing":2`
	rest := `"pieces":[{"position":2,"complete":true,"priority":0},{"position":3,"complete":true,"priority":0}]`
	evicted := `"pieces":[{"position":3,"complete":false,"priority":0}]`
	back := `"pieces":[{"position":3,"complete":true,"priority":0}]`
	node := newFakeNode(t, nil, func(n *fakeNode) {
		n.rid = linkPageID
		n.stats = []statFrame{
			{0, with(linkFrameJSON(50, "ok", 0), half)},
			{2 * time.Second, with(linkFrameJSON(100, "ok", 0), rest)},
			{4 * time.Second, with(linkFrameJSON(75, "ok", 0), evicted)},
			{6 * time.Second, with(linkFrameJSON(100, "ok", 0), back)},
			{8 * time.Second, linkFrameJSON(100, "unreachable", 0)},
		}
	})
	msgs := linkStream(t, node, nil)
	for i, c := range []struct {
		key string
		bar bool
	}{
		{statusview.KeySourceCached, true},
		{statusview.KeyCached, false},
		{statusview.KeySourceCached, true}, // a chunk evicted
		{statusview.KeyCached, false},
		{statusview.KeySourceUnavailable, false}, // over the whole file
	} {
		m := until(t, msgs, 5*time.Second, c.key, func(m map[string]any) bool { return get(m, "view", "key") == c.key })
		if c.bar && (get(m, "view", "bar", "mode") != "pieces" || get(m, "view", "bar", "tone") != "flow" || m["pieces"] == nil) {
			t.Errorf("%d %s: bar %v, pieces %v, want the bar", i, c.key, get(m, "view", "bar"), m["pieces"])
		}
		if !c.bar && (get(m, "view", "bar", "mode") != "divider" || m["pieces"] != nil) {
			t.Errorf("%d %s: bar %v, pieces %v, want the divider", i, c.key, get(m, "view", "bar"), m["pieces"])
		}
		if m["missing"] != nil {
			t.Errorf("%d %s: hatched %v", i, c.key, m["missing"])
		}
	}
}

// rowVault is Vault's row for the status loop, changed by the test under an
// open stream; pledge is the viewer's own (nil: none).
type rowVault struct {
	row    *atomic.Pointer[vaultModels.Resource]
	pledge *vaultModels.Pledge
}

func (v rowVault) GetPledge(context.Context, *auth.User, *vaultModels.Resource) (*vaultModels.Pledge, error) {
	return v.pledge, nil
}

func (v rowVault) GetResource(context.Context, string) (*vaultModels.Resource, error) {
	return v.row.Load(), nil
}

func (v rowVault) GetVaultAPIResource(context.Context, string) (*vault.Resource, error) {
	return nil, nil
}

// A stream opened before Vault stored a link's copy stays open after it, and
// link-seeder's frames still carry the pieces: the stored copy draws the
// divider and sends no pieces, as a torrent's vaulted and as a page opened
// after the copy (owner, 2026-12-13). Before it the cache's bar; while the
// copy is made, the bar as before. Signed in, so Vault is read every two
// seconds (vaultPollTicks).
func TestStatusStream_LinkCopyStoredDrawsTheDivider(t *testing.T) {
	half := `,"pieces":[{"position":0,"complete":true,"priority":0},{"position":1,"complete":false,"priority":0}]}`
	node := newFakeNode(t, nil, func(n *fakeNode) {
		n.rid = linkPageID
		n.stats = []statFrame{{0, strings.TrimSuffix(linkFrameJSON(50, "ok", 0), "}") + half}}
	})
	var row atomic.Pointer[vaultModels.Resource]
	h := &Handler{api: testAPI(t, node.srv), offers: liveOffers(), statusVault: rowVault{row: &row, pledge: &vaultModels.Pledge{}}}
	srv := statusServer(t, h, "free", "5M", func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), auth.UserContext{}, &models.User{UserID: uuid.NewV4()}))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	msgs, _, _ := sseStream(ctx, t, srv.URL+"/"+linkPageID+"/status?_csrf=tok&session=1")
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		row *vaultModels.Resource
		key string
		bar bool
	}{
		{nil, statusview.KeySourceCached, true},
		{&vaultModels.Resource{Funded: true}, statusview.KeyLinkCopying, true},
		{&vaultModels.Resource{Funded: true, Vaulted: true, VaultedAt: &at}, statusview.KeyLinkCopied, false},
	} {
		row.Store(c.row)
		m := until(t, msgs, 5*time.Second, c.key, func(m map[string]any) bool { return get(m, "view", "key") == c.key })
		if c.bar && (get(m, "view", "bar", "mode") != "pieces" || m["pieces"] == nil) {
			t.Errorf("%s: bar %v, pieces %v, want the bar", c.key, get(m, "view", "bar"), m["pieces"])
		}
		if !c.bar && (get(m, "view", "bar", "mode") != "divider" || m["pieces"] != nil || m["active"] != nil || m["pieces_label"] != nil) {
			t.Errorf("%s: bar %v, pieces %v, active %v, label %v, want the divider and nothing of the pieces",
				c.key, get(m, "view", "bar"), m["pieces"], m["active"], m["pieces_label"])
		}
	}
}

// Pieces with none complete -- link-seeder with its cache off lists every
// chunk complete: false while it reads -- keep the divider and send no
// pieces; the first complete piece draws the bar.
func TestStatusStream_LinkPiecesNoneCompleteKeepTheDivider(t *testing.T) {
	with := func(frame, extra string) string { return strings.TrimSuffix(frame, "}") + "," + extra + "}" }
	none := `"pieces":[{"position":0,"complete":false,"priority":1},{"position":1,"complete":false,"priority":0},` +
		`{"position":2,"complete":false,"priority":0},{"position":3,"complete":false,"priority":0}]`
	first := `"pieces":[{"position":0,"complete":true,"priority":0}]`
	node := newFakeNode(t, nil, func(n *fakeNode) {
		n.rid = linkPageID
		n.stats = []statFrame{
			{0, with(linkFrameJSON(0, "ok", 3355443), none)},
			{2 * time.Second, with(linkFrameJSON(25, "ok", 3355443), first)},
		}
	})
	msgs := linkStream(t, node, nil)
	m := until(t, msgs, 5*time.Second, "the source read", func(m map[string]any) bool { return get(m, "view", "key") == statusview.KeySourceCaching })
	if get(m, "view", "bar", "mode") != "divider" || m["pieces"] != nil {
		t.Errorf("none complete: bar %v, pieces %v", get(m, "view", "bar"), m["pieces"])
	}
	m = until(t, msgs, 5*time.Second, "the first piece kept", func(m map[string]any) bool { return m["progress"] == 25.0 })
	if get(m, "view", "key") != statusview.KeySourceCaching || get(m, "view", "bar", "mode") != "pieces" || m["pieces"] == nil {
		t.Errorf("one complete: %v, bar %v, pieces %v", get(m, "view", "key"), get(m, "view", "bar"), m["pieces"])
	}
}
