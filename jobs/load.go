package j

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/torrent-store/links"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/thumbnail"
	"github.com/webtor-io/web-ui/services/web"

	"github.com/webtor-io/web-ui/services/job"
)

// perUserLoad says the load runs as the user's own: what rest-api answers an
// upload or a magnet with tr= depends on who asks (a private torrent is
// stored for that user, never for a guest). A bare magnet's answer does not.
func perUserLoad(args *scripts.LoadArgs) bool {
	return args.File != nil || common.QueryHasTrackers(args.Query)
}

// loadJobID is the load job's id: sha1(hash/lang) for the shared run,
// sha1(hash/lang/uid) for the user's own. A guest's uid is empty, and
// "hash/lang/" is still not the shared run's key.
func loadJobID(c *web.Context, args *scripts.LoadArgs, hash string) string {
	key := hash + "/" + c.Lang
	if perUserLoad(args) {
		uid := ""
		if c.ApiClaims != nil {
			uid = c.ApiClaims.Uid
		}
		key += "/" + uid
	}
	return fmt.Sprintf("%x", sha1.Sum([]byte(key)))
}

// linkJobID is a link's load job id: its own run on every submit. The link
// has no hash before rest-api answers, and loadJobID would give every
// address in a language one id, sha1("/<lang>"); the link itself is not a
// key either, since it must not reach the job store. A guest's uid is empty.
func linkJobID(c *web.Context) string {
	uid := ""
	if c.ApiClaims != nil {
		uid = c.ApiClaims.Uid
	}
	return fmt.Sprintf("%x", sha1.Sum([]byte("link/"+uid+"/"+uuid.NewV4().String())))
}

// linkJobsPerPod is how many link runs one pod holds at once. A link run
// waits on rest-api's probe of someone else's site, up to ten minutes; past
// the cap a link is turned away (link.busy) instead of queueing.
const linkJobsPerPod = 20

// ErrLinkBusy is a link turned away by linkJobsPerPod.
var ErrLinkBusy = errors.New("too many link loads on this pod")

// uploadKey says which uploads are one: the same load job id (hash, lang,
// uid) and the same bytes. A guest's uid is empty, as in the id.
func uploadKey(id string, file []byte) string {
	return fmt.Sprintf("%s/%x", id, sha256.Sum256(file))
}

// uploadDone forgets the run in flight under key, if it is still j.
func (s *Jobs) uploadDone(key string, j *job.Job) {
	s.uploadsMu.Lock()
	defer s.uploadsMu.Unlock()
	if s.uploads[key] == j {
		delete(s.uploads, key)
	}
}

// Load queues the load job for args and returns it with the torrent's
// infohash (the job's id is not the hash). reqCtx is the request's: a client
// gone by the time the upload is read and parsed gets no job, since nobody
// would read its log and the run would still send the whole file to rest-api.
func (s *Jobs) Load(reqCtx context.Context, c *web.Context, args *scripts.LoadArgs) (j *job.Job, hash string, err error) {
	ls, hash, err := scripts.Load(s.api, s.i18n, c, args)
	if err != nil {
		return
	}
	if err = reqCtx.Err(); err != nil {
		return
	}
	id := loadJobID(c, args, hash)
	if args.Link {
		id = linkJobID(c)
	}
	// An upload purges, so each one used to start its own run, and a browser
	// that sent one file three times had rest-api read and parse it three
	// times at once. The same bytes from the same caller while a run is in
	// flight join that run instead. Only while it runs: the next upload once
	// it has ended runs again, as before.
	key := ""
	if args.File != nil {
		key = uploadKey(id, args.File)
		s.uploadsMu.Lock()
		defer s.uploadsMu.Unlock()
		if j, ok := s.uploads[key]; ok {
			return j, hash, nil
		}
	}
	// A link takes a slot (linkJobsPerPod) for its run, given back when the
	// script ends, or when ctx does for a run the job store refused (the
	// script never starts); ctx ends 60 s after the run.
	release := func() {}
	if args.Link {
		if s.linkRuns.Add(1) > linkJobsPerPod {
			s.linkRuns.Add(-1)
			return nil, "", web.NewUserError("link.busy", ErrLinkBusy)
		}
		release = sync.OnceFunc(func() { s.linkRuns.Add(-1) })
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	perUser := perUserLoad(args)
	// A load job's log is kept in Redis, so a second visit replays the first
	// run — including a failure. The dead-magnet retry must run again, not
	// replay the card it was clicked on; the dev playback likewise. An
	// upload goes by its own per-user run and still runs again every time.
	// Purge drops the stored log first.
	purge := args.MagnetWait > 0 || args.Debug != "" || args.File != nil
	j = s.q.GetOrCreate("load").Enqueue(ctx, cancel, id, job.NewScript(func(j *job.Job) (err error) {
		defer release()
		if key != "" {
			defer s.uploadDone(key, j)
		}
		if perUser || args.Link {
			// Not kept for replay: the same user's next magnet may carry a
			// new passkey and must reach rest-api. Not purge on every magnet
			// either: /magnet:?… loads on every GET, and a reload would send
			// it to rest-api again. A link's run has an id nobody asks for
			// again (linkJobID): kept, its log would only sit in the store.
			j.DoNotCache()
		}
		err = ls.Run(ctx, j)
		if me, ok := err.(*scripts.MagnetError); ok {
			// A magnet that did not become a torrent gets a card, not a red
			// line: what happened, how long we looked, and a retry that
			// waits ten minutes — the ordinary minute is rarely the reason
			// (measured 2026-09-04: 5 of 60 resolve on a warm client), but
			// the user decides. "user error shown" keeps the err_key metric.
			return s.renderMagnetError(c, j, args, me, hash)
		}
		var pe *api.PrivateError
		if errors.As(err, &pe) {
			if pe.Code == api.CodeLinkSeveral && len(pe.Candidates) > 0 {
				return s.renderLinkPick(c, j, args, pe)
			}
			return s.renderPrivateError(c, j, pe, hash)
		}
		if err != nil {
			return
		}
		rID := j.Context.Value("respID").(string)
		if s.enricher.HasMappers() {
			j.InProgress(s.T(c, "job.enrichingContent"))
			enrichErr := s.enricher.Enrich(ctx, rID, false, args.HintVideoID)
			if enrichErr != nil {
				j.Warn(enrichErr)
			} else {
				j.Done()
			}
		}
		if s.poster != nil && links.Is(rID) {
			s.waitPoster(ctx, c.ApiClaims, rID)
		}
		j.Redirect(web.LangURL(c.Lang, s.resourcePath(j, args, rID)), s.T(c, "job.redirecting"))
		return
	}), purge, s.errorFormatter(c))
	if args.Link {
		context.AfterFunc(ctx, release)
	}
	if key != "" {
		if s.uploads == nil {
			s.uploads = map[string]*job.Job{}
		}
		s.uploads[key] = j
		// A run the job store refused never starts the script, so the
		// script's own uploadDone never comes; ctx ends 60 s after the run.
		context.AfterFunc(ctx, func() { s.uploadDone(key, j) })
	}
	return
}

// clipPosterWait is how long a link's load waits for its picture before the
// redirect. A var for the tests.
var clipPosterWait = 10 * time.Second

// waitPoster makes a link's picture (a clip's post picture, else a frame;
// another link has none: ErrNoSource) and waits for it clipPosterWait at
// most, so the page opened next does not show a 404 poster the edge keeps
// for an hour. Past the wait it goes on in the background with the two
// minutes generateThumbnailAsync gives it.
func (s *Jobs) waitPoster(ctx context.Context, claims *api.Claims, rID string) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		pctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := s.poster(pctx, claims, rID); err != nil && !errors.Is(err, thumbnail.ErrNoSource) {
			log.WithError(err).WithField("resource_id", rID).Warn("link poster generation failed")
		}
	}()
	select {
	case <-done:
	case <-time.After(clipPosterWait):
	case <-ctx.Done():
	}
}

// resourcePath is where a finished load goes: the resource page, and for a
// link with an own key (a guest under RESOURCE_LINKS_REQUIRE_SIGN_IN) the
// session's own add signed for that key, which the page records; for a link
// of the demo menu (args.Demo) the demo token, which the page records too.
// A failed signature costs the guest the sign-in page, or the demo its ads,
// not the load. Only a link's own run: a query whose hash token won
// (scripts.Load clears Link) runs the hash's shared run, whose log is
// replayed to every later visitor.
func (s *Jobs) resourcePath(j *job.Job, args *scripts.LoadArgs, rID string) string {
	q := url.Values{}
	sign := func(param string, tok string, err error) {
		if err != nil {
			j.Warn(err)
			return
		}
		q.Set(param, tok)
	}
	if args.Link && args.OwnKey != "" {
		tok, err := session.SignOwnAdd(s.secret, args.OwnKey, rID, time.Now())
		sign(session.OwnAddParam, tok, err)
	}
	if args.Link && args.Demo != "" {
		tok, err := session.SignDemo(s.secret, rID, args.Demo, time.Now())
		sign(session.DemoParam, tok, err)
	}
	if len(q) == 0 {
		return "/" + rID
	}
	return "/" + rID + "?" + q.Encode()
}

// MagnetErrorData feeds templates/views/load/errors/magnet.html.
type MagnetErrorData struct {
	Kind      string // dead | invalid | private
	WaitedSec int
	Long      bool // the ten-minute attempt is what failed
	// Magnet is what the retry submits when the browser cannot give it the
	// query it submitted: the infohash alone, never the query. The card is
	// kept in the job store and replayed to whoever loads the same torrent
	// in the same language, through a log endpoint that needs no account,
	// and a magnet's tr= can carry a private tracker's passkey. The retry
	// takes the query from the log host, which was rendered for this
	// browser only (partials/load/progress.html, progressLog.js).
	Magnet string
	// Pick is a link's chosen torrent or clip (link_several), sent with the
	// retry: an infohash or a clip's position, as the choice card holds.
	Pick        string
	HintVideoID string
}

func newMagnetErrorData(args *scripts.LoadArgs, me *scripts.MagnetError, hash string) *MagnetErrorData {
	d := &MagnetErrorData{
		Kind:        me.Kind,
		WaitedSec:   int(me.Waited.Round(time.Second).Seconds()),
		Long:        me.Long,
		Magnet:      "magnet:?xt=urn:btih:" + hash,
		HintVideoID: args.HintVideoID,
	}
	if args.Link {
		// A link has no hash before rest-api answers; the retry takes the
		// link from the log host and sends it with magnet-wait=long, and
		// with the pick that led here.
		d.Magnet, d.Pick = "", args.Pick
	}
	return d
}

// magnetErrKey is the err_key a magnet card is counted under in "user error
// shown": the key the same failure reads as a plain line.
func magnetErrKey(me *scripts.MagnetError) string {
	switch me.Kind {
	case "invalid":
		return "error.magnet_invalid"
	case "private":
		return "error.private_magnet"
	}
	return "error.magnet_no_metadata"
}

func (s *Jobs) renderMagnetError(c *web.Context, j *job.Job, args *scripts.LoadArgs, me *scripts.MagnetError, hash string) error {
	key := magnetErrKey(me)
	if me.Kind == "private" {
		// The refusal answers the link that was submitted (no tracker in
		// it), not the torrent. The stored card goes when this run retires,
		// so a later magnet with the tracker runs instead of replaying it.
		j.DoNotCache()
	}
	log.WithError(me).WithField("err_key", key).WithField("long", me.Long).WithField("waited_s", int(me.Waited.Seconds())).Info("user error shown")
	data := newMagnetErrorData(args, me, hash)
	tpl := s.tb.Build("load/errors/magnet").WithLayoutBody(`{{ template "main" . }}`)
	str, terr := tpl.ToString(c.WithData(data))
	if terr != nil {
		return terr
	}
	j.Fail()
	j.Custom("load/errors/magnet", strings.TrimSpace(str))
	return nil
}

// privateRefusalCard is the card of a refusal in the load log. The advice
// "add it to My files" is given only where uploads are on.
func privateRefusalCard(pe *api.PrivateError, signedIn, uploadsOn bool, hash string) *web.PrivateRefusal {
	r := web.NewPrivateRefusal(pe, signedIn, hash)
	r.Target = "#log-load"
	r.OwnFile = r.OwnFile && uploadsOn
	return r
}

// renderPrivateError shows rest-api's answer named by a code (Р13) as the
// private card: why, and the way out, an account or the user's own .torrent.
// Not the dead card: no peer and no retry change it. Not kept for replay: a
// magnet with tr= and an upload run as the user's own and are not kept
// anyway, but a bare magnet's 429 or 503 runs the shared run, and the next
// visitor of the hash must reach rest-api, not this card. Returned as Shown,
// not nil: the run counts as the refusal it is, rejected for 403/422 and an
// error for 503/429 (Р6), and the card is not followed by a red line.
func (s *Jobs) renderPrivateError(c *web.Context, j *job.Job, pe *api.PrivateError, hash string) error {
	j.DoNotCache()
	r := privateRefusalCard(pe, c.User != nil && c.User.HasAuth(), s.uploadsOn, hash)
	log.WithError(pe).WithField("err_key", r.Key).Info("user error shown")
	tpl := s.tb.Build("load/errors/private").WithLayoutBody(`{{ template "main" . }}`)
	str, err := tpl.ToString(c.WithData(r))
	if err != nil {
		return err
	}
	j.Fail()
	j.Custom("load/errors/private", strings.TrimSpace(str))
	return job.Shown(pe)
}

// LinkPickData feeds templates/views/load/errors/link_pick.html.
type LinkPickData struct {
	Candidates  []api.LinkCandidate
	HintVideoID string
}

// Clips says the candidates are a post's clips, which have no infohash
// (link.severalClips); rest-api offers either torrents or clips, never both.
func (d *LinkPickData) Clips() bool {
	return len(d.Candidates) > 0 && d.Candidates[0].Infohash == ""
}

// renderLinkPick shows a link_several answer as a choice by name and size.
// The card goes to the job log (Redis): names, sizes, lengths and picks only,
// no magnet (a page's magnets carry private trackers' keys) and no link; the
// button's form takes the link from the browser (data-load-query) and adds
// the pick. Not kept for replay: a link's run is not (Task 5).
func (s *Jobs) renderLinkPick(c *web.Context, j *job.Job, args *scripts.LoadArgs, pe *api.PrivateError) error {
	log.WithError(pe).WithField("err_key", "link.several").Info("user error shown")
	tpl := s.tb.Build("load/errors/link_pick").WithLayoutBody(`{{ template "main" . }}`)
	str, err := tpl.ToString(c.WithData(&LinkPickData{Candidates: pe.Candidates, HintVideoID: args.HintVideoID}))
	if err != nil {
		return err
	}
	j.Fail()
	j.Custom("load/errors/link_pick", strings.TrimSpace(str))
	return job.Shown(pe)
}
