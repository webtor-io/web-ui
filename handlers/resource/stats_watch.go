package resource

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/torrent-store/links"
	"github.com/webtor-io/web-ui/helpers"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/ratemeter"
	vault "github.com/webtor-io/web-ui/services/vault"

	vaultModels "github.com/webtor-io/web-ui/models/vault"
)

// statsWatch follows the seeder's stats stream (thp ?stats) for statusLoop:
// it connects (tryConnectStats), folds the frames into what the status says
// about the torrent, and reopens the stream when it closes and something is
// left to watch. statusLoop owns it: every method but dial's goroutine runs
// on the loop's goroutine, which selects on results and ch. Timers (after)
// only start a dial.
type statsWatch struct {
	rid     string
	connect func(ctx context.Context) statsConn
	after   afterFunc
	jitter  func() float64
	results chan statsConn
	// ch is the stream now open; nil while there is none.
	ch <-chan api.EventData

	last          *TorrentStatsData
	pieces        pieceMap
	rate          *ratemeter.Meter
	lastCompleted int
	// lastProgressAt is zero until Completed first grows on this stream;
	// firstStatsAt starts the observation window.
	lastProgressAt, firstStatsAt time.Time
	// gapRate is what the last growth brought over the gap before it, when
	// that gap was longer than pieceGap; 0 after a growth that came sooner.
	// The meter takes a jump in over the second it arrived in, and a slow
	// swarm's 4 MiB every 27 s read 13-22 Mbps instead of 1.2 (status
	// draws the lower). They were taken for piece verification when this
	// went in (d9c5791e); where they come from is not established, nor
	// whether those frames were live -- a live frame's Completed takes
	// chunks as they arrive, a cold one's whole pieces from disk
	// (statsWatch.frame). The gap counts only while a piece was wanted
	// (wantedSince, zero while the last frame wanted none): the seeder
	// fetches on demand, and a fast swarm the viewer's reader paces idles
	// until the readahead reaches the next piece -- over the whole gap that
	// read the reader's pace, the cap, as the swarm's.
	gapRate     float64
	wantedSince time.Time
	// liveSince is when this stream's frames turned live (zero while cold).
	liveSince time.Time
	// stale: the stream closed and a reconnect is pending. The last known
	// status keeps being shown (a frozen 51% beats a false "idle"), without
	// speed and without the paused/no-seeders verdicts — we do not know.
	// Seeder pods are rotated on every deploy, which closes every stream
	// they held; the download continues on the new pod.
	stale      bool
	reconnects int
	// openedAt is when the stream now open connected. planned: the stream
	// that closed last had lived statsLived -- the seeder's 30-minute cap
	// or its pod going away, not a download that broke -- and its
	// reopening is not judged by progress (reopenable).
	openedAt time.Time
	planned  bool
	// unavailable: the stats connection failed for a reason other than
	// "cached". Rendering that as idle made an upstream 429 or 5xx look like
	// a dead torrent; "unknown" says what we actually know — nothing.
	unavailable bool
	// answered: the stream has said something -- its first frame, or that
	// there is no stream (cached, failed). Until then the status is a
	// guess (statusLoop holds the first message back).
	answered  bool
	stopRetry func() bool
	// link: rid is a web link (link-seeder's stream: a source, no swarm --
	// linkStatus). class: the last open's refusal (statsConn.class).
	link  bool
	class string
	// restLink: rest-api's link of rid as the last open that read it said
	// (statsConn.link); nil until one did.
	restLink *api.ResourceLink
}

func newStatsWatch(rid string, connect func(ctx context.Context) statsConn, after afterFunc) *statsWatch {
	return &statsWatch{rid: rid, link: links.Is(rid), connect: connect, after: after, jitter: rand.Float64, results: make(chan statsConn, 1), rate: ratemeter.New(0.4)}
}

// dial connects off the loop and reports on results. A result nobody will
// read (the status stream ended) is dropped; its stream ends with ctx.
func (w *statsWatch) dial(ctx context.Context) {
	go func() {
		res := w.connect(ctx)
		select {
		case w.results <- res:
		case <-ctx.Done():
		}
	}()
}

// result folds a connection attempt into the watch.
func (w *statsWatch) result(ctx context.Context, res statsConn, now time.Time) {
	w.class = res.class
	if res.link != nil {
		w.restLink = res.link
	}
	w.ch = res.ch
	log.WithField("resourceID", w.rid).WithField("connected", res.ch != nil).WithField("msg", res.msg).Info("status: stats connection result")
	if res.ch != nil {
		w.stale = false
		w.liveSince = time.Time{}
		w.openedAt = now
	}
	if res.ch == nil {
		w.answered = true
	}
	// If export says content is cached (no torrent_client_stat), mark as cached
	if res.msg == "cached" {
		w.last = &TorrentStatsData{Total: 1, Completed: 1, Seeders: 0}
	} else if res.ch == nil {
		if w.stale && w.reopenable(now) {
			w.reconnect(ctx)
		} else {
			w.unavailable = true
			if w.stale {
				// Retries exhausted: stop pretending to know.
				w.last = nil
				w.stale = false
			}
		}
	}
}

// frame folds one stats event into the watch; false: there is nothing to
// send for it.
func (w *statsWatch) frame(ev api.EventData, now time.Time) bool {
	if ev.Status == api.StatTerminated {
		// The seeder pod is going away and says so with every counter
		// zero; the stream ends right after. Read as stats, it was a
		// torrent with nothing stored: "idle", and the close then
		// reconnected to nothing (shouldReconnect wants something stored)
		// -- a deploy mid-download read "idle" for good. Skipped, the close
		// goes through shouldReconnect with the real progress, and the new
		// pod picks the download up.
		log.WithField("resourceID", w.rid).Debug("status: seeder terminating")
		return false
	}
	w.answered = true
	w.pieces.apply(ev)
	fill, active := w.pieces.buckets()
	// Completed is the torrent's bytes on the seeder. On a live frame (the
	// pod holds the torrent; the page asks for the root, torrent-web-seeder
	// torrentStat → t.BytesCompleted) the unverified chunks of its pieces
	// are included; on a cold one (coldStat) it is the completed pieces in
	// the pod's .torrent.db, whole pieces at a time. Both feed the meter
	// and gapRate, ev.Live is read only below. Its delta per second is the
	// swarm's useful throughput — the download speed a torrent client
	// would show.
	// It can drop (a failed hash check, an eviction): the meter re-primes.
	rps := w.rate.Sample(int64(ev.Completed), now)
	if w.firstStatsAt.IsZero() {
		w.firstStatsAt = now
		w.lastCompleted = ev.Completed
	} else if ev.Completed != w.lastCompleted {
		since := w.lastProgressAt
		if since.IsZero() {
			since = w.firstStatsAt
		}
		if w.wantedSince.After(since) {
			since = w.wantedSince
		}
		w.gapRate = 0
		if gap := now.Sub(since); !w.wantedSince.IsZero() && gap > pieceGap && ev.Completed > w.lastCompleted {
			w.gapRate = float64(ev.Completed-w.lastCompleted) / gap.Seconds()
		}
		w.lastCompleted = ev.Completed
		w.lastProgressAt = now
	}
	if !hasActive(active) {
		w.wantedSince = time.Time{}
	} else if w.wantedSince.IsZero() {
		w.wantedSince = now
	}
	live := ev.Live == nil || *ev.Live
	if !live {
		w.liveSince = time.Time{}
	} else if w.liveSince.IsZero() {
		w.liveSince = now
	}
	w.last = &TorrentStatsData{
		Live:              live,
		Rate:              rps,
		Total:             ev.Total,
		Completed:         ev.Completed,
		Seeders:           ev.Seeders,
		Leechers:          ev.Leechers,
		Peers:             ev.Peers,
		Fill:              fill,
		Active:            active,
		PiecesDone:        w.pieces.done(),
		PiecesTotal:       len(w.pieces.complete),
		Holes:             w.pieces.holes(),
		AvailabilityKnown: ev.AvailabilityKnown,
		Availability:      ev.Availability,
		WantedMissing:     ev.WantedMissing,
		ReaderMissing:     ev.ReaderMissing,
		Source:            ev.Source,
	}
	log.WithField("resourceID", w.rid).WithField("completed", ev.Completed).WithField("total", ev.Total).WithField("peers", ev.Peers).WithField("seeders", ev.Seeders).WithField("leechers", ev.Leechers).Debug("status: got stats event")
	return true
}

// closed: the stream ended — seeder gone or connection dropped. The last
// status stays on screen while a reconnect is due; it is forgotten only
// when there is nothing worth reconnecting for.
//
// A stream that lived statsLived ended as the seeder ends every one at 30
// minutes (torrent-web-seeder Stat.StatStream), or with its pod: the budget
// starts over, and it is reopened whatever the progress. Reopening is
// cheap -- the seeder's stream only peeks, it never loads the torrent -- and
// not reopening left a paused download "idle" for as long as the tab
// stayed open, and an active one after its fifth half hour.
func (w *statsWatch) closed(ctx context.Context, now time.Time) {
	w.ch = nil
	w.planned = !w.openedAt.IsZero() && now.Sub(w.openedAt) >= statsLived
	l := log.WithField("resourceID", w.rid).WithField("lived", now.Sub(w.openedAt).Round(time.Second))
	w.openedAt = time.Time{}
	if w.planned {
		w.reconnects = 0
	}
	switch {
	case !w.link && w.last != nil && w.last.whole():
		// The seeder closes the stream once the torrent is complete:
		// nothing is left to reconnect for, and nothing to forget either
		// -- the torrent is in the cache. Forgotten, it read "idle"
		// ("Webtor ожидает" on a complete torrent, 2026-09-25). Nothing moves on
		// it any more. Not a link's: link-seeder never ends at 100%, and
		// only its stream notices a whole file's source changed or gone.
		l.Info("status: stats stream ended, torrent complete")
		w.last.Rate, w.last.Active = 0, nil
	case w.reopenable(now):
		if w.planned {
			l.Info("status: stats stream ended")
		} else {
			l.Warn("status: stats channel closed")
		}
		w.stale = true
		w.reconnect(ctx)
	default:
		l.Warn("status: stats channel closed")
		w.last = nil
	}
}

// reopenable: a closed stream (or a failed reopen) is worth another try --
// within the budget, for a torrent not yet whole; after a stream that
// lived, whatever the progress, otherwise only for a download in progress
// (shouldReconnect). A link's is reopened whatever the progress, within
// the budget (a stream that lived gives it back, as a torrent's).
func (w *statsWatch) reopenable(now time.Time) bool {
	if w.link {
		return w.reconnects < statsRetries
	}
	if w.planned {
		return w.last != nil && !w.last.whole() && w.reconnects < statsRetries
	}
	return shouldReconnect(w.last, w.reconnects, sinceProgress(w.lastProgressAt, now))
}

// reconnect schedules the next connection with backoff (retryDelay: a
// seeder rollout closes every stream of a pod at once, and they must not
// all come back in the same millisecond).
func (w *statsWatch) reconnect(ctx context.Context) {
	w.reconnects++
	delay := retryDelay(w.reconnects, w.jitter())
	log.WithField("resourceID", w.rid).WithField("attempt", w.reconnects).WithField("in", delay).WithField("planned", w.planned).Info("status: stats stream closed, reconnecting")
	w.stopRetry = w.after(delay, func() {
		if ctx.Err() == nil {
			w.dial(ctx)
		}
	})
}

// tick re-samples the meter with the unchanged counter: the seeder only
// sends events when something changed, so a swarm that stopped sends
// nothing, and the speed has to decay instead of freezing at the last
// value it had when the bytes stopped.
func (w *statsWatch) tick(now time.Time) {
	if w.last != nil && w.ch != nil {
		w.last.Rate = w.rate.Sample(int64(w.lastCompleted), now)
	}
}

// status is the torrent's status at now: Vault's word (db, apiRes) over
// what the stream says, with the caching verdicts. settling is the
// stream's half of it -- the view's hold has the other (statusLoop).
func (w *statsWatch) status(db *vaultModels.Resource, apiRes *vault.Resource, now time.Time) *TorrentStatus {
	if w.link {
		st := w.linkStatus()
		// A link's copy in Vault (url-import Э3): Vault's state over the
		// source's, its host and word kept for the details.
		if v := resolveVaultState(db, apiRes); v.State != "idle" {
			st.State, st.Progress, st.vaultedAt = v.State, v.Progress, v.vaultedAt
		}
		return st
	}
	if w.last != nil {
		// Zero over a closed stream too: we do not know, as for the
		// caching verdicts below.
		w.last.LiveFor = 0
		if !w.liveSince.IsZero() && !w.stale {
			w.last.LiveFor = now.Sub(w.liveSince)
		}
	}
	status := resolveStatus(db, apiRes, w.last)
	if w.gapRate > 0 && status.Rate > w.gapRate {
		status.Rate = w.gapRate
	}
	if status.State == "idle" && w.unavailable {
		status.State = "unknown"
	}
	if w.last != nil && !w.stale && !w.firstStatsAt.IsZero() {
		activity := hasActive(w.last.Active) || (!w.lastProgressAt.IsZero() && now.Sub(w.lastProgressAt) < settleAfter)
		switch judgeSwarm(status.State, now.Sub(w.firstStatsAt), w.last.LiveFor, activity, w.last.Live, w.last.Seeders, w.last.Peers) {
		case verdictChecking:
			status.Checking = true
		case verdictPaused:
			status.Paused = true
		case verdictNoSeeders:
			status.NoSeeders = true
		}
	}
	// A speed that reads as zero is zero: paused means nothing moves, and
	// below half a kilobyte the smoothed tail is noise, not throughput.
	if w.stale || status.Paused || status.NoSeeders || status.Checking || status.Rate < 512 {
		status.Rate = 0
	}
	// The chain's swarm moves while its bytes arrive, not while the
	// smoothed rate is still decaying from them (movingFor).
	status.swarmStill = w.lastProgressAt.IsZero() || now.Sub(w.lastProgressAt) >= movingFor
	// The first piece can arrive before the rate meter has an interval to
	// measure it over: settled once the swarm moved, or the window is over.
	status.settling = !w.firstStatsAt.IsZero() && now.Sub(w.firstStatsAt) < settleAfter
	return status
}

// shown is the status at now as the viewer is shown it: Vault's word only
// with a pledge of their own on the resource (mine), else the copy stored as
// the file whole in our cache, and nothing else of Vault (vaultShown).
func (w *statsWatch) shown(db *vaultModels.Resource, apiRes *vault.Resource, mine bool, now time.Time) *TorrentStatus {
	db, apiRes, kept := vaultShown(db, apiRes, mine)
	st := w.status(db, apiRes, now)
	if kept {
		return st.keptWhole()
	}
	return st
}

// linkStatus is a link's status: the cache's share from link-seeder's frames,
// the source's word and read rate -- no Vault, no swarm verdicts, no meter.
func (w *statsWatch) linkStatus() *TorrentStatus {
	st := resolveCachingState(w.last)
	if st.State == "idle" && w.unavailable {
		st.State = "unknown"
	}
	st.link, st.Rate = true, 0
	st.restLink = w.restLink
	// Nothing is missing from a source that holds the whole file: no hatch.
	st.Missing, st.holes = "", false
	if w.last != nil && w.last.Source != nil {
		st.host, st.sourceState = w.last.Source.Host, w.last.Source.State
		if !w.stale {
			st.Rate = float64(w.last.Source.Rate)
		}
	}
	if w.class != "" {
		st.sourceState = w.class
	}
	// Read and nothing kept yet: the source moves into a cache at 0%.
	if st.State == "idle" && st.Rate > 0 {
		st.State = "caching"
	}
	return st
}

// stop cancels a pending reconnect.
func (w *statsWatch) stop() {
	if w.stopRetry != nil {
		w.stopRetry()
	}
}

// statsConn is one attempt at the stats stream: the stream (nil when not
// connected), why not ("cached", or what failed), where the viewer's
// /session-stats stream is (from the same export response; zero when there
// was none) and the size the download ETA prices (0 unknown). class: a
// link's refusal at open ("blocked" for thp's bare 403), "" otherwise. link:
// rest-api's link field of a link (nil when not read).
type statsConn struct {
	ch      <-chan api.EventData
	msg     string
	session sessionTarget
	size    int64
	class   string
	link    *api.ResourceLink
}

// tryConnectStats attempts to establish an SSE connection to the torrent-http-proxy
// for real-time torrent-level stats. Gets the root content ID from the list response,
// then uses ExportResourceContent to get the stat URL for the whole torrent. The
// same export response yields the viewer's /session-stats location — no extra
// call. file is the page's path, whose size prices the ETA.
// copyStored: a link whose copy Vault holds (linkCopyStored) -- the export
// and rest-api's link are read (the viewer's node, the size, the source's
// host for the panel), the stats stream, whose open checks the source, is not.
func (s *Handler) tryConnectStats(ctx context.Context, claims *api.Claims, resourceID string, file string, copyStored bool) statsConn {
	connCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// Get root content ID from list response
	list, err := s.api.ListResourceContentCached(connCtx, claims, resourceID, &api.ListResourceContentArgs{
		Output: api.OutputList,
		Limit:  1,
	})
	if err != nil {
		msg := fmt.Sprintf("list failed: %v", err)
		log.WithError(err).WithField("resourceID", resourceID).Warn("status: " + msg)
		return statsConn{msg: msg}
	}

	// Use root item ID (ListResponse embeds ListItem with ID)
	rootID := list.ID
	if rootID == "" {
		return statsConn{msg: "empty root ID"}
	}
	size := s.priceSize(connCtx, claims, resourceID, file, list.Size)

	// Get torrent-level export using root content ID
	exportResp, err := s.api.ExportResourceContent(connCtx, claims, resourceID, rootID, "")
	if err != nil {
		msg := fmt.Sprintf("export failed: %v", err)
		log.WithError(err).WithField("resourceID", resourceID).Warn("status: " + msg)
		return statsConn{msg: msg, size: size}
	}
	sess := sessionStatsTarget(exportResp, resourceID)
	// A link's "cached" is a torrent's word: a link-seeder 404 or a missing
	// stat URL says nothing about its source or cache -- "unknown".
	link := links.Is(resourceID)
	// rest-api's link says whether link-seeder keeps its chunks (a clip
	// without a strong ETag does not, and the panel draws no cache for it).
	// Not read, the cache is drawn, as before.
	var rl *api.ResourceLink
	if link {
		if r, err := s.api.GetResourceWithLink(connCtx, claims, resourceID); err != nil || r == nil {
			log.WithError(err).WithField("resourceID", resourceID).Warn("status: link not read")
		} else {
			rl = r.Link
		}
	}

	if link && copyStored {
		return statsConn{msg: "link copy in Vault", session: sess, size: size, link: rl}
	}

	statItem, ok := exportResp.ExportItems["torrent_client_stat"]
	if !ok || statItem.URL == "" {
		if link {
			return statsConn{msg: "no stats URL for a link", session: sess, size: size, link: rl}
		}
		// No stat URL means content is cached (rest-api skips torrent_client_stat for cached content)
		return statsConn{msg: "cached", session: sess, size: size}
	}

	// Check stats URL is accessible before opening SSE
	log.WithField("resourceID", resourceID).WithField("url", helpers.RedactURL(statItem.URL)).Info("status: connecting to stats SSE")

	// Open SSE connection to torrent-http-proxy (use parent ctx, not timeout ctx)
	ch, err := s.api.Stats(ctx, statItem.URL)
	if err != nil {
		// 404 from seeder means content is available (cached/vaulted)
		if !link && err.Error() == "cached" {
			return statsConn{msg: "cached", session: sess, size: size}
		}
		msg := fmt.Sprintf("stats SSE failed: %v", err)
		log.WithError(err).WithField("resourceID", resourceID).Warn("status: " + msg)
		conn := statsConn{msg: msg, session: sess, size: size, link: rl}
		// thp's bare 403 on a banned link ID: the file is blocked.
		var se *api.StatsError
		if link && errors.As(err, &se) && (&api.LinkCheck{Status: se.Status, LinkError: se.LinkError}).Class() == "blocked" {
			conn.class = "blocked"
		}
		return conn
	}
	log.WithField("resourceID", resourceID).Info("status: connected to torrent stats SSE")
	return statsConn{ch: ch, msg: "connected", session: sess, size: size, link: rl}
}

// priceSize is the size the download ETA prices: the page's file (or folder)
// when it names one rest-api knows, else the whole torrent. A failed lookup
// only costs the ETA its precision.
func (s *Handler) priceSize(ctx context.Context, claims *api.Claims, resourceID, file string, rootSize int64) int64 {
	if file == "" || file == "/" {
		return rootSize
	}
	l, err := s.api.ListResourceContentCached(ctx, claims, resourceID, &api.ListResourceContentArgs{Path: file, Output: api.OutputList, Limit: 1})
	if err != nil || l == nil || l.Size <= 0 {
		return rootSize
	}
	return l.Size
}
