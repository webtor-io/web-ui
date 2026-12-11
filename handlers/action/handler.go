package action

import (
	"context"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/services/auth"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"

	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/services/turnstile"

	sess "github.com/webtor-io/web-ui/handlers/session"
	j "github.com/webtor-io/web-ui/jobs"
	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/stremio"
	"github.com/webtor-io/web-ui/services/web"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/template"
)

// maxSelectedPaths and maxSelectedPathsEncodedLen mirror the rest-api
// bounds on the partial-archive selection (count, and percent-encoded byte
// length added to the signed download URL — edge proxies cap request lines
// at ~8k).
const (
	maxSelectedPaths           = 1024
	maxSelectedPathsEncodedLen = 6000
)

type PostArgs struct {
	ResourceID          string
	ItemID              string
	ApiClaims           *api.Claims
	UserClaims          *claims.Data
	Purge               bool
	ForceSlow           bool
	Debug               string
	ArchiveFormat       string
	SelectedPaths       []string
	VideoStreamUserData *models.VideoStreamUserData
}

type TrackPutArgs struct {
	ID         string `json:"id"`
	ResourceID string `json:"resourceID"`
	ItemID     string `json:"itemID"`
}

type PostData struct {
	Job  *job.Job
	Args *PostArgs
}

type Handler struct {
	jobs     *j.Jobs
	tb       template.Builder[*web.Context]
	api      *api.Api
	verifier ActionVerifier
	prefs    PreferredLangStore
	// links is RESOURCE_LINKS_REQUIRE_SIGN_IN: who may act on a resource.
	links sess.ResourceLinks
}

// PreferredLangStore keeps an account's preferred language. Satisfied by
// *streamprefs.Service.
type PreferredLangStore interface {
	SetPreferredLang(ctx context.Context, user *auth.User, code string) error
}

// ActionVerifier checks the Turnstile token a job start carries. Satisfied
// by *turnstile.Service; a nil verifier means the widget is not configured
// and nothing is checked.
type ActionVerifier interface {
	Validate(token string, remoteIP string) error
}

func RegisterHandler(r *gin.Engine, tm *template.Manager[*web.Context], jobs *j.Jobs, apiSvc *api.Api, verifier ActionVerifier, prefs PreferredLangStore, links sess.ResourceLinks) {
	h := &Handler{
		tb:       tm.MustRegisterViews("action/**/*").WithHelper(NewHelper()),
		jobs:     jobs,
		api:      apiSvc,
		verifier: verifier,
		prefs:    prefs,
		links:    links,
	}
	r.POST("/download-file", func(c *gin.Context) {
		h.post(c, "download")
	})
	r.POST("/download-dir", func(c *gin.Context) {
		h.post(c, "download")
	})
	r.POST("/preview-image", func(c *gin.Context) {
		h.post(c, "preview-image")
	})
	r.POST("/stream-audio", func(c *gin.Context) {
		h.post(c, "stream-audio")
	})
	r.POST("/stream-video", func(c *gin.Context) {
		h.post(c, "stream-video")
	})
	// What is inside the file, before a download (docs/file_info.md): a job
	// start like the others -- Turnstile for anonymous starts included.
	r.POST("/file-info", func(c *gin.Context) {
		h.post(c, "file-info")
	})
	r.PUT("/stream-video/subtitle", func(c *gin.Context) {
		if err := putTrackChoice(c, trackSubtitle, h.links); err != nil {
			_ = c.Error(err)
		}
	})
	r.PUT("/stream-video/preferred-lang", h.putPreferredLang)
	r.PUT("/stream-video/audio", func(c *gin.Context) {
		if err := putTrackChoice(c, trackAudio, h.links); err != nil {
			_ = c.Error(err)
		}
	})
}

// PreferredLangPutArgs is the body of PUT /stream-video/preferred-lang.
// An empty lang clears the choice: the browser decides again.
type PreferredLangPutArgs struct {
	Lang string `json:"lang"`
}

// putPreferredLang stores the language the viewer picked in the player's
// subtitles dialog. For an account that is the profile's preferred
// language itself -- one setting, shown in two places -- and for a viewer
// without one it is kept in the session, where the stream job reads it
// (VideoStreamUserData.PreferredLang).
func (s *Handler) putPreferredLang(c *gin.Context) {
	a := PreferredLangPutArgs{}
	if err := c.BindJSON(&a); err != nil {
		return
	}
	code, err := preferredLangCode(a.Lang)
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if u := auth.GetUserFromContext(c); u != nil && u.HasAuth() {
		if err := s.prefs.SetPreferredLang(c.Request.Context(), u, code); err != nil {
			_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to store the preferred language"))
			return
		}
		c.Status(http.StatusNoContent)
		return
	}
	session := sessions.Default(c)
	if code == "" {
		session.Delete(models.PreferredLangSessionKey)
	} else {
		session.Set(models.PreferredLangSessionKey, code)
	}
	if err := session.Save(); err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to save the session"))
		return
	}
	c.Status(http.StatusNoContent)
}

// preferredLangCode validates what the picker sent: "" (clear) or the code
// of a language the platform knows.
func preferredLangCode(v string) (string, error) {
	code := strings.TrimSpace(v)
	if code == "" {
		return "", nil
	}
	if stremio.LanguageByCode(code) == nil {
		return "", errors.Errorf("unknown language %q", code)
	}
	return code, nil
}

// trackKind names which of the two track choices a PUT carries.
type trackKind int

const (
	trackSubtitle trackKind = iota
	trackAudio
)

// putTrackChoice writes one track choice into the session and leaves the
// other one exactly as it was.
//
// The reason it has to read before it writes: UpdateSessionData writes both
// keys and *deletes* the one whose field is empty, so a handler that built a
// fresh VideoStreamUserData wiped the other choice on every save. The
// sequence that loses a viewer's subtitle is short and ordinary -- pick a
// subtitle chip, switch the audio track, reload -- and the damage is not
// cosmetic any more: ud.SubtitleID is rung 1 of applyLadder, the source of
// ListItem.Saved, and the seed for the client's manualSubtitleRef, so losing
// it also re-arms the audio-switch rule against the viewer. The client's own
// persistTrackChoice already sequences the two kinds apart so neither can
// cancel the other's retry; this is the same rule on the server side.
//
// The resource must be one this visitor may open (links,
// RESOURCE_LINKS_REQUIRE_SIGN_IN), as for a job start: an empty 401 otherwise.
func putTrackChoice(c *gin.Context, kind trackKind, links sess.ResourceLinks) error {
	a := TrackPutArgs{}
	if err := c.BindJSON(&a); err != nil {
		return err
	}
	if !links.MayOpen(c, a.ResourceID) {
		sess.LogRefusal(sess.ReasonResourceLinks, "action", http.StatusUnauthorized)
		c.AbortWithStatus(http.StatusUnauthorized)
		return nil
	}
	// Settings must be non-nil: FetchSessionData reads UserLang off it.
	vsud := models.NewVideoStreamUserData(a.ResourceID, a.ItemID, &models.StreamSettings{})
	vsud.FetchSessionData(c)
	switch kind {
	case trackSubtitle:
		vsud.SubtitleID = a.ID
	case trackAudio:
		vsud.AudioID = a.ID
	}
	return vsud.UpdateSessionData(c)
}

func (s *Handler) bindPostArgs(c *gin.Context) (*PostArgs, error) {
	rID, ok := c.GetPostFormArray("resource-id")
	if !ok {
		return nil, errors.Errorf("no resource id provided")
	}
	iID, ok := c.GetPostFormArray("item-id")
	if !ok {
		return nil, errors.Errorf("no item id provided")
	}

	purge := false
	if v, ok := c.GetPostForm("purge"); ok && v == "true" {
		purge = true
	}

	forceSlow := false
	if v, ok := c.GetPostForm("force-slow"); ok && v == "true" {
		forceSlow = true
	}

	// Dev-only: lets the client force a specific error path via
	// `?debug=slow_download|no_peers` on the resource hash. Ignored in
	// release builds so the parameter can't be abused in prod — except
	// `debug=tier:free`, which only ever downgrades (a paid viewer sees
	// the page as a free one) and is therefore safe everywhere.
	debug := ""
	if v, ok := c.GetPostForm("debug"); ok {
		if gin.Mode() != gin.ReleaseMode || v == scripts.DebugTierFree {
			debug = v
		}
	}

	// Only the directory-download forms post this field ("tar" is the UI
	// default: no per-file checksums → a resumed download never unpacks as
	// "corrupt"; "zip" stays available from the format dropdown). Gate on
	// field presence, not on the action name — both /download-file and
	// /download-dir run action "download", so the action can't tell them
	// apart. Forms without the field (streams, previews, single files)
	// keep it empty and rest-api applies its own default.
	archiveFormat := ""
	if v, ok := c.GetPostForm("archive-format"); ok {
		archiveFormat = "tar"
		if v == "zip" {
			archiveFormat = "zip"
		}
	}

	// Optional partial-archive selection: file/folder paths ticked in the
	// listing's select mode, one repeated "paths" field per path (select.js
	// keeps both TAR and ZIP forms in sync). Values stay verbatim — torrent
	// path components may legally contain whitespace — and get sorted so the
	// job cache key and everything downstream (rest-api URL, archiver ETag)
	// see the selection as a set. rest-api validates entries against the
	// torrent manifest.
	var selectedPaths []string
	if vs, ok := c.GetPostFormArray("paths"); ok {
		encodedLen := 0
		for _, p := range vs {
			if p == "" {
				continue
			}
			encodedLen += len(url.QueryEscape(p)) + len("&paths=")
			selectedPaths = append(selectedPaths, p)
		}
		if len(selectedPaths) > maxSelectedPaths {
			return nil, errors.Errorf("too many paths selected (max %d)", maxSelectedPaths)
		}
		if encodedLen > maxSelectedPathsEncodedLen {
			return nil, errors.Errorf("selected paths too long (max %d encoded bytes)", maxSelectedPathsEncodedLen)
		}
		sort.Strings(selectedPaths)
		selectedPaths = slices.Compact(selectedPaths)
	}

	vsud := models.NewVideoStreamUserData(rID[0], iID[0], &models.StreamSettings{})
	vsud.FetchSessionData(c)
	vsud.Carry = carryFromForm(c.PostForm)
	// The browser's HEVC passthrough declaration and, on a restart after a
	// passthrough failed, why (models.DecodeRequest). Allowlisted: the
	// values reach the transcoder's query and a metric label.
	vsud.DecodeRequest = models.ParseDecodeRequest(c.PostForm("decode"), c.PostForm("decode-fallback"), c.PostForm("decode-class"))

	return &PostArgs{
		ResourceID:          rID[0],
		ItemID:              iID[0],
		VideoStreamUserData: vsud,
		Purge:               purge,
		ForceSlow:           forceSlow,
		Debug:               debug,
		ArchiveFormat:       archiveFormat,
		SelectedPaths:       selectedPaths,
	}, nil
}

func (s *Handler) post(c *gin.Context, action string) {
	var (
		d         PostData
		err       error
		args      *PostArgs
		actionJob *job.Job
	)
	postTpl := s.tb.Build("action/post")
	args, err = s.bindPostArgs(c)
	if err != nil {
		postTpl.HTML(
			http.StatusBadRequest,
			web.NewContext(c).WithData(d).WithErr(errors.Wrap(err, "wrong args provided")),
		)
		return
	}
	d.Args = args
	// RESOURCE_LINKS_REQUIRE_SIGN_IN: an anonymous visitor starts nothing on
	// a resource they did not add in this session -- the page itself sent
	// them to sign in. Before Turnstile: no token is spent on a refusal.
	if !s.links.MayOpen(c, args.ResourceID) {
		sess.LogRefusal(sess.ReasonResourceLinks, "action", http.StatusUnauthorized)
		postTpl.HTML(
			http.StatusUnauthorized,
			web.NewContext(c).WithData(d).WithErr(web.NewUserError("error.unauthorized", errors.New("resource links require sign-in"))),
		)
		return
	}
	// Anonymous job starts carry a Turnstile token from the invisible
	// widget on the page (assets/src/js/lib/turnstileAction.js). A bot
	// that cannot run the widget gets the card and no seeder is touched;
	// a signed-in person is not asked. Fail closed: a missing token is a
	// refusal, otherwise skipping the script would be the bypass.
	if err := s.verifyAction(c); err != nil {
		logRefusal(c, action, err)
		postTpl.HTML(
			http.StatusBadRequest,
			web.NewContext(c).WithData(d).WithErr(web.NewUserError("error.turnstile_failed", err)),
		)
		return
	}
	logFallbackPass(c, action)
	notePassthroughFallback(action, args.VideoStreamUserData)
	actionJob, err = s.jobs.Action(
		web.NewContext(c),
		args.ResourceID,
		args.ItemID,
		action,
		&models.StreamSettings{},
		args.Purge,
		args.VideoStreamUserData,
		args.ForceSlow,
		args.Debug,
		args.ArchiveFormat,
		args.SelectedPaths,
	)
	if err != nil {
		postTpl.HTML(
			http.StatusBadRequest,
			web.NewContext(c).WithData(d).WithErr(errors.Wrap(err, "failed to start downloading")),
		)
		return
	}
	d.Job = actionJob
	postTpl.HTML(http.StatusOK, web.NewContext(c).WithData(d))
}

// verifyAction runs the Turnstile check for anonymous requests when a
// verifier is configured. The client's address is what Cloudflare saw
// (CF-Connecting-IP), not the edge's; without the header siteverify simply
// skips the address match.
func (s *Handler) verifyAction(c *gin.Context) error {
	if s.verifier == nil || isNilVerifier(s.verifier) {
		return nil
	}
	// GetUserFromContext hands back an empty User for a guest; signed in
	// means an account id.
	if u := auth.GetUserFromContext(c); u != nil && u.ID != uuid.Nil {
		return nil
	}
	return s.verifier.Validate(c.PostForm("cf-turnstile-response"), c.GetHeader("CF-Connecting-IP"))
}

// notePassthroughFallback counts and logs a video start that restarts a
// file whose HEVC passthrough failed in the browser (decode-fallback;
// docs/player.md "Passthrough: errors and fallback"), so the alerts see
// fallbacks without Umami. Only past Turnstile: a refused start restarted
// nothing. Reports whether it was one.
func notePassthroughFallback(action string, vsud *models.VideoStreamUserData) bool {
	if action != "stream-video" || vsud == nil || vsud.FallbackReason == "" {
		return false
	}
	metrics.PassthroughFallback(vsud.FallbackReason, vsud.FallbackClass)
	log.WithFields(log.Fields{
		"reason":   vsud.FallbackReason,
		"class":    vsud.FallbackClass,
		"resource": vsud.ResourceID,
		"item":     vsud.ItemID,
	}).Info("passthrough fallback")
	return true
}

// logRefusal leaves one warning per refused start with what is needed to
// tell the cases apart: siteverify's codes (missing token = a client that
// never ran the widget; timeout-or-duplicate = a token used twice or too
// late), the country Cloudflare saw, the User-Agent and the referer. No
// token contents.
func logRefusal(c *gin.Context, action string, err error) {
	codes := "unknown"
	var ve *turnstile.VerifyError
	if errors.As(err, &ve) && len(ve.Codes) > 0 {
		codes = strings.Join(ve.Codes, ",")
	}
	// reason is what the client says happened when it sent no token
	// (turnstileAction.js: no-script, fallback-timeout, interactive-timeout,
	// no-box-timeout, widget-error…, with the elapsed ms; silent-fallback comes with a
	// token); "absent" means the request did not carry the field at all —
	// no script ran the interception.
	reason := c.PostForm("cf-turnstile-reason")
	if _, ok := c.GetPostForm("cf-turnstile-response"); !ok {
		reason = "absent"
	}
	log.WithFields(log.Fields{
		"action":    action,
		"codes":     codes,
		"reason":    reason,
		"token_len": len(c.PostForm("cf-turnstile-response")),
		"country":   c.GetHeader("CF-IPCountry"),
		"ua":        shortUA(c),
		"referer":   c.Request.Referer(),
	}).Warn("turnstile refused job start")
}

// logFallbackPass leaves an info line for a start whose token the page got
// only from the visible widget shown after the silent one ran out of time
// (turnstileAction.js, reason silent-fallback:<ms>). Until 2026-10-24 those
// were refused at 15 s; the count of these lines is the count of people that
// turned away.
func logFallbackPass(c *gin.Context, action string) {
	reason := c.PostForm("cf-turnstile-reason")
	if !strings.HasPrefix(reason, "silent-fallback:") {
		return
	}
	log.WithFields(log.Fields{
		"action":  action,
		"reason":  reason,
		"country": c.GetHeader("CF-IPCountry"),
		"ua":      shortUA(c),
	}).Info("turnstile passed after silent fallback")
}

func shortUA(c *gin.Context) string {
	ua := c.Request.UserAgent()
	if len(ua) > 120 {
		ua = ua[:120]
	}
	return ua
}

// isNilVerifier catches a typed nil (*turnstile.Service)(nil) stored in the
// interface, which is what the constructor returns when unconfigured.
func isNilVerifier(v ActionVerifier) bool {
	rv := reflect.ValueOf(v)
	return rv.Kind() == reflect.Ptr && rv.IsNil()
}

// carryFromForm reads the track choice a player hands over when it moves to
// the next file (models.TrackCarry). Every field is a short token the picker
// compares against its own values, never rendered or stored, so the only
// hygiene needed is a length cap -- a label is free text from a media file.
func carryFromForm(get func(string) string) *models.TrackCarry {
	cut := func(v string) string {
		v = strings.TrimSpace(v)
		if len(v) > 128 {
			v = v[:128]
		}
		return v
	}
	carry := &models.TrackCarry{
		AudioLang:        cut(get("carry-audio-lang")),
		AudioLabel:       cut(get("carry-audio-label")),
		SubtitleLang:     cut(get("carry-sub-lang")),
		SubtitleProvider: cut(get("carry-sub-provider")),
	}
	switch get("carry-sub") {
	case "on", "off":
		carry.Subtitles = get("carry-sub")
	}
	if *carry == (models.TrackCarry{}) {
		return nil
	}
	return carry
}
