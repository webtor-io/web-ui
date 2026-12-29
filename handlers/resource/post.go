package resource

import (
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"time"

	"github.com/pkg/errors"
	"github.com/webtor-io/web-ui/handlers/common"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	sv "github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/web"

	"github.com/gin-gonic/gin"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/job"
)

type PostArgs struct {
	File        []byte
	Query       string
	Instruction string
	HintVideoID string
	Claims      *api.Claims
	MagnetWait  time.Duration
	Debug       string
	// Link is an http(s) address the form passes to rest-api (LINKS): the
	// load job stores it as it is, and there is no hash before the job.
	Link bool
	// Pick is the infohash (lowercase) or the clip's position chosen on the
	// link_several card; the same link goes to rest-api with it. Only for a
	// link.
	Pick string
	// Autoplay is a demo item's submit (autoplay=1): the resource page
	// starts playing once loaded, Play (the file, when the values name one)
	// or its own choice. The log host puts both on the redirect, ?file= and
	// #action=stream (partials/load/progress), not the job: its log is
	// replayed to others.
	Autoplay bool
	Play     string
}

// errLinkRate is the form's link limiter turning a visitor away (link.rate).
var errLinkRate = errors.New("too many links from this visitor")

// errLoadRate is loadLimiter turning a visitor away (error.load_rate).
var errLoadRate = errors.New("too many torrents from this visitor")

// claimsUID is the signed-in visitor's uid, "" for a guest.
func claimsUID(c *gin.Context) string {
	if cl := api.GetClaimsFromContext(c); cl != nil {
		return cl.Uid
	}
	return ""
}

func (s *Handler) bindArgs(c *gin.Context) (*PostArgs, error) {
	file, _ := c.FormFile("resource")
	instruction, _ := c.GetPostForm("instruction")
	query, _ := c.GetPostForm("resource")
	if query == "" {
		query = web.MagnetPathQuery(c.Request.URL)
	}
	link := false
	if v, ok := sv.LinkVersionQuery(query); ok && s.linksOn {
		// "Open the new version": before ResolveQueryHash, which would take
		// the ID for an infohash and open the old version.
		query, link = v, true
	} else if query != "" {
		// The error is logged (RedirectWithError): RefusedQuery keeps a
		// private tracker's key out of it. Under LINKS an http(s) address is
		// not refused: rest-api opens it.
		_, _, err := sv.ResolveQueryHash(query)
		link = err != nil && s.linksOn && sv.IsLinkQuery(query, err)
		if err != nil && !link {
			return &PostArgs{Query: query}, sv.RefusedQuery(err, query)
		}
	}

	if file == nil && query == "" {
		return nil, errors.Errorf("no resource provided")
	}

	var fd []byte

	if file != nil {
		if file.Size > api.MaxTorrentSize {
			return nil, errors.Errorf("wrong resource provided: %d bytes is too large for a torrent", file.Size)
		}
		f, err := file.Open()
		if err != nil {
			return nil, err
		}
		defer func(f multipart.File) {
			_ = f.Close()
		}(f)
		fd, err = io.ReadAll(f)
		if err != nil {
			return nil, err
		}
	}

	hintVideoID, _ := c.GetPostForm("hint_video_id")

	// "magnet-wait=long" is the dead-magnet card's retry: ten minutes instead
	// of one. Only that value means anything; the ordinary submit has none.
	var magnetWait time.Duration
	if v, _ := c.GetPostForm("magnet-wait"); v == "long" {
		magnetWait = scripts.MagnetWaitLong
	}
	// Dev-only failure playback; the query form works on the magnet GET route
	// too (/magnet:?xt=...&debug=magnet_dead).
	debug := ""
	if gin.Mode() != gin.ReleaseMode {
		if v, ok := c.GetPostForm("debug"); ok {
			debug = v
		} else {
			debug = c.Query("debug")
		}
	}

	pick := ""
	if link {
		pv, _ := c.GetPostForm("pick")
		pick, _ = sv.PickHash(pv)
	}

	autoplay := c.PostForm("autoplay") == "1"
	play := ""
	if v := c.PostForm("play"); autoplay && sv.ValidPlayPath(v) {
		play = v
	}

	return &PostArgs{
		Autoplay:    autoplay,
		Play:        play,
		Pick:        pick,
		File:        fd,
		Query:       query,
		Claims:      api.GetClaimsFromContext(c),
		Instruction: instruction,
		HintVideoID: hintVideoID,
		MagnetWait:  magnetWait,
		Debug:       debug,
		Link:        link,
	}, nil
}

type PostData struct {
	Job              *job.Job
	Args             *PostArgs
	Instruction      string
	Tool             *common.Tool
	ContinueWatching []*models.WatchHistory
	// Autoplay is a demo item's submit (PostArgs.Autoplay): the log host puts
	// its File, when named, and #action=stream on the redirect
	// (partials/load/progress). A pointer the partial asks `has . "Autoplay"`
	// of: other data render it too, with Args of their own.
	Autoplay *Autoplay
}

// Autoplay is what a demo item starts once loaded: File, or the page's own
// choice of file when empty.
type Autoplay struct {
	File string
}

func (s *Handler) post(c *gin.Context) {
	// Ensure RedirectWithError has a valid return URL (missing for magnet GET routes)
	if c.GetHeader("X-Return-Url") == "" {
		c.Request.Header.Set("X-Return-Url", "/")
	}

	args, err := s.bindArgs(c)
	if err != nil {
		web.RedirectWithError(c, errors.Wrap(err, "wrong args provided"))
		return
	}
	// Per visitor (api.VisitorKey: the account when signed in, else the
	// address the nearest proxy saw). A link costs a probe of someone else's
	// site (rest-api): ten, then six a minute. Everything else has a bucket
	// of its own, a wide one (loadBurst).
	limiter, refusal := s.loadLimiter, web.NewUserError("error.load_rate", errLoadRate)
	if args.Link {
		limiter, refusal = s.linkLimiter, web.NewUserError("link.rate", errLinkRate)
	}
	if limiter != nil {
		if retryAfter, ok := limiter.Take(api.VisitorKey(c.Request, claimsUID(c))); !ok {
			web.RefuseTooMany(c, retryAfter, refusal)
			return
		}
	}

	la := &scripts.LoadArgs{
		Query:       args.Query,
		File:        args.File,
		HintVideoID: args.HintVideoID,
		MagnetWait:  args.MagnetWait,
		Debug:       args.Debug,
		Link:        args.Link,
		Pick:        args.Pick,
		Source:      "site",
	}
	// A link has no hash until rest-api answers inside the job: the job
	// signs its redirect for this session's key instead (session.OwnKey).
	if args.Link && s.keepsOwnAdds(c) {
		la.OwnKey = session.OwnKey(c)
	}
	loadJob, hash, err := s.jobs.Load(c.Request.Context(), web.NewContext(c), la)
	if errors.Is(err, context.Canceled) {
		// The client left before its job was queued: nobody to answer.
		// web.ErrorHandler records it as 499.
		_ = c.Error(err)
		return
	}
	// A refusal with its own key (the pod's cap on link loads) keeps it:
	// ClassifyError reads the key off a *UserError only when unwrapped.
	var ue *web.UserError
	if errors.As(err, &ue) {
		web.RedirectWithError(c, ue)
		return
	}
	if err != nil {
		web.RedirectWithError(c, errors.Wrap(err, "failed to load resource"))
		return
	}

	// The visitor's own add, by infohash: what the resource page and the
	// magnet link check. A link has no hash yet: its infohash comes from
	// rest-api inside the job, and its own add rides on the redirect.
	if hash != "" && s.keepsOwnAdds(c) {
		session.AddResource(c, hash)
	}

	if c.GetHeader("Accept") == "application/json" {
		c.JSON(http.StatusAccepted, gin.H{
			"job_log_url": web.LangURL(i18n.GetLang(c), fmt.Sprintf("/queue/%v/job/%v/log", loadJob.Queue, loadJob.ID)),
		})
		return
	}

	s.tb.Build("index").HTML(http.StatusAccepted, web.NewContext(c).WithData(newPostData(loadJob, args)))
}

// keepsOwnAdds says whether this visitor's own adds are kept in the session:
// only where something reads them. Not for a signed-in visitor under
// RESOURCE_LINKS_REQUIRE_SIGN_IN or MAGNET_LINKS_REQUIRE_SIGN_IN, who opens
// every link anyway: the list is never evicted from the session (4096
// bytes), per-file track choices are, and 50 hashes left room for three
// files' choices instead of eight.
func (s *Handler) keepsOwnAdds(c *gin.Context) bool {
	return !s.useDirectLinks || ((s.links.RequireSignIn || s.links.MagnetRequireSignIn) && !auth.GetUserFromContext(c).HasAuth())
}

// newPostData is the page a submit answers with: the view it was submitted
// from, now carrying the load job's log.
//
// A tool page's forms send the page's path in the hidden `instruction` field.
// Without the Tool the answer rendered the home page's H1 and <title> under
// the tool's URL (the POST answers 202, so the address bar does not move) —
// someone who came to convert a magnet saw the page change its mind. The
// Tool also puts the tool's slug into the log host (partials/load/progress),
// which is how it reaches the resource page after the redirect. The value is
// looked up in common.Tools, so a forged one is dropped, Instruction included:
// an unknown instruction used to render neither the home body nor a tool's.
func newPostData(j *job.Job, args *PostArgs) PostData {
	d := PostData{Job: j, Args: args}
	if args.Autoplay {
		d.Autoplay = &Autoplay{File: args.Play}
	}
	if t := common.ToolByURL(args.Instruction); t != nil {
		d.Tool = t
		d.Instruction = t.Url
	}
	return d
}
