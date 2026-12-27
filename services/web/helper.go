package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	h "github.com/dustin/go-humanize"
	"github.com/webtor-io/web-ui/helpers"
	"html/template"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"strconv"
	"strings"
	"time"

	hc "github.com/webtor-io/web-ui/handlers/common"
	"github.com/webtor-io/web-ui/handlers/static"
	"github.com/webtor-io/web-ui/services/abuse_store"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/embed"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/platforms"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/vault"

	"github.com/gin-gonic/gin"
	"github.com/urfave/cli"

	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/obfuscator"
)

func (s *Helper) MakeJobLogURL(lang string, j *job.Job) string {
	return LangURL(lang, fmt.Sprintf("/queue/%v/job/%v/log", j.Queue, j.ID))
}

func (s *Helper) Log(err error) error {
	log.Error(err)
	return err
}

func ShortErr(err error) string {
	return strings.Split(err.Error(), ":")[0]
}
func LongErr(err error) template.HTML {
	parts := strings.Split(err.Error(), ": ")
	for i, p := range parts {
		parts[i] = template.HTMLEscapeString(p)
	}
	parts[0] = "<strong>" + parts[0] + "</strong>"
	return template.HTML(strings.Join(parts, "<br />"))
}

func wantsJSON(c *gin.Context) bool {
	return strings.Contains(c.GetHeader("Accept"), "application/json")
}

// RefuseTooMany turns a visitor away from a route that takes forms. The page's
// own scripts get TooManyRequests and leave the page as it is: a redirect would
// replace the card a retry was pressed in, or reload a page that shows no
// ?err=. A browser's own navigation gets the redirect.
func RefuseTooMany(c *gin.Context, retryAfter time.Duration, serr *UserError) {
	if wantsJSON(c) || c.GetHeader("X-Requested-With") == "XMLHttpRequest" {
		TooManyRequests(c, retryAfter, ClassifyError(serr))
		return
	}
	RedirectWithError(c, serr)
}

func RedirectWithErrorAndPath(c *gin.Context, path string, serr error) {
	errKey := ClassifyError(serr)
	args := ErrArgsOf(serr)
	// The return URL of a form on a magnet page is that magnet, trackers
	// and their passkeys included: the redirect keeps it, the log does not.
	log.WithError(serr).WithField("error_key", errKey).WithField("path", helpers.RedactURL(path)).Warn("redirect with error")

	if wantsJSON(c) {
		body := gin.H{"status": "error", "message": errKey}
		if args != nil {
			body["count"], body["full"] = args.Count, args.Full
		}
		c.JSON(http.StatusOK, body)
		return
	}
	u, err := url.Parse(path)
	if err != nil || u == nil {
		c.Redirect(http.StatusFound, path)
		return
	}
	q := u.Query()
	q.Set("status", "error")
	q.Set("err", errKey)
	q.Set("from", c.Request.URL.Path)
	// The return URL is the page the form was on, which may itself be the
	// answer to an earlier error: its numbers must not outlive their key.
	q.Del(errCountParam)
	q.Del(errFullParam)
	if args != nil {
		q.Set(errCountParam, strconv.Itoa(args.Count))
		q.Set(errFullParam, strconv.Itoa(args.Full))
	}
	u.RawQuery = q.Encode()
	c.Redirect(http.StatusFound, u.String())
}

// The numbers of an ErrArgs travel next to ?err= in the redirect.
const (
	errCountParam = "err_count"
	errFullParam  = "err_full"
)

// ErrArgsFromQuery reads back what RedirectWithErrorAndPath put next to
// ?err=, or nil. The URL is anyone's to write, so only what an infohash can
// be passes: a count of 1 to 1000 characters, a full length of 40 or 32.
func ErrArgsFromQuery(q url.Values) *ErrArgs {
	n, err := strconv.Atoi(q.Get(errCountParam))
	if err != nil || n < 1 || n > 1000 {
		return nil
	}
	full, err := strconv.Atoi(q.Get(errFullParam))
	if err != nil || (full != 40 && full != 32) {
		return nil
	}
	return &ErrArgs{Count: n, Full: full}
}

func RedirectWithError(c *gin.Context, serr error) {
	RedirectWithErrorAndPath(c, ReturnURL(c), serr)
}

// ReturnURL is the page a form was on (X-Return-Url, lib/async.js), for the
// redirect that follows its action; "" when the form came without a script.
// The page's address is anyone's to write in a link: at webtor.io//host/x its
// path is "//host/x", and a redirect there sends the script to that host, whose
// answer it puts into the page. Such an address becomes the home page. It is
// checked as it came and as the redirects write it anew: url.URL turns
// "/%2Fhost/a|b" into "//host/a%7Cb".
func ReturnURL(c *gin.Context) string {
	ret := c.GetHeader("X-Return-Url")
	u, err := url.Parse(ret)
	if ret == "" || auth.IsSafeReturnPath(ret) && (err != nil || auth.IsSafeReturnPath(u.String())) {
		return ret
	}
	return i18n.LangPath(i18n.GetLang(c), "/")
}

// TooManyRequests answers a script's call that a limiter turned away: 429, when
// to come back, and the text of key as "error", for the script to show.
func TooManyRequests(c *gin.Context, retryAfter time.Duration, key string) {
	log.WithField("error_key", key).WithField("path", c.FullPath()).Warn("too many requests")
	c.Header("Retry-After", strconv.Itoa(int(math.Ceil(retryAfter.Seconds()))))
	c.JSON(http.StatusTooManyRequests, gin.H{"error": i18n.T(c, key)})
}

func RedirectWithSuccess(c *gin.Context) {
	RedirectWithSuccessAndMessage(c, "")
}

func RedirectWithSuccessAndMessage(c *gin.Context, message string) {
	RedirectWithStepDone(c, message, false)
}

// RedirectWithStepDone is RedirectWithSuccessAndMessage for an action that may
// have finished a step of the checklist: with step (StepPending, asked before
// the action) the toast comes with confetti (app/layout.js).
func RedirectWithStepDone(c *gin.Context, message string, step bool) {
	message = i18n.T(c, message)
	if wantsJSON(c) {
		resp := gin.H{"status": "success"}
		if message != "" {
			resp["message"] = message
		}
		c.JSON(http.StatusOK, resp)
		return
	}
	ret := ReturnURL(c)
	u, err := url.Parse(ret)
	if err != nil || u == nil {
		// if return url is invalid, attempt a plain redirect without query mutation
		c.Redirect(http.StatusFound, ret)
		return
	}
	q := u.Query()
	q.Set("status", "success")
	q.Set("from", c.Request.URL.Path)
	if message != "" {
		q.Set("message", message)
	}
	// The return URL may be the answer to an earlier action.
	q.Del("step_done")
	if step {
		q.Set("step_done", "1")
	}
	u.RawQuery = q.Encode()
	c.Redirect(http.StatusFound, u.String())
}

// WantsJSON reports whether the request prefers a JSON response.
// Exported so handlers can check before calling custom redirect logic.
func WantsJSON(c *gin.Context) bool {
	return wantsJSON(c)
}

func (s *Helper) ShortErr(err error) string {
	return ShortErr(err)
}

func (s *Helper) LongErr(err error) template.HTML {
	return LongErr(err)
}

// BitsForHumans is the template-side size formatter; one arithmetic for the
// whole UI (helpers.Bytes: base 1024, KB/MB/GB, no-break space). It used to be
// go-humanize's base-1000 Bytes, so a directory's SSR size and the JS sum of
// its files disagreed by 5–7% on the same bytes.
func (s *Helper) BitsForHumans(b int64) string {
	if b < 0 {
		b = 0
	}
	return helpers.Bytes(uint64(b))
}

// softBreaks puts a break opportunity after the dots and underscores of a
// release name: "Some.Show.2026.1080p.WEB-DL" has none (a hyphen is one of
// its own), so break-words cut it mid-word ("W|EB-DL").
var softBreaks = strings.NewReplacer(".", ".<wbr>", "_", "_<wbr>")

// SoftBreak is name, escaped, wrapping between its dotted parts. For text
// only: an attribute (title=) takes the name itself.
func (s *Helper) SoftBreak(name string) template.HTML {
	return template.HTML(softBreaks.Replace(template.HTMLEscapeString(name)))
}

func (s *Helper) Dev() bool {
	return gin.Mode() == "debug"
}

func (s *Helper) Has(obj any, fieldName string) bool {
	value := reflect.Indirect(reflect.ValueOf(obj))
	field := value.FieldByName(fieldName)
	return field.IsValid() && !field.IsNil()
}

func (s *Helper) SeoFriendly(text string) string {
	return strings.ReplaceAll(text, "→", "to")
}

type Helper struct {
	assetsHost     string
	assetsPath     string
	useAuth        bool
	domain         string
	demoMagnet     string
	demoTorrent    string
	demoHash       string // DEMO_MAGNET's infohash, "" without one
	demoFile       string
	demoIMDBID     string
	ah             *static.AssetHashes
	useAbuseStore  bool
	useSuperTokens bool
	apiDocsURL     string
	embedEnabled   bool
	uploadsEnabled bool
	linksEnabled   bool
	// linkVaultEnabled: LINK_VAULT with Vault, see LinkVaultEnabled.
	linkVaultEnabled bool
	sites            *platforms.List
	demo             []common.DemoExample
}

// NewHelper reads its flags; demo is DEMO_EXAMPLES as common.DemoExamples
// read it at start, once for the helper and the resource handler.
func NewHelper(c *cli.Context, sites *platforms.List, demo []common.DemoExample) *Helper {
	demoHash, _, _ := common.ResolveQueryHash(c.String(common.DemoMagnetFlag))
	return &Helper{
		demoMagnet:       c.String(common.DemoMagnetFlag),
		demoTorrent:      c.String(common.DemoTorrentFlag),
		demoHash:         demoHash,
		demoFile:         c.String(common.DemoFileFlag),
		demoIMDBID:       c.String(common.DemoIMDBIDFlag),
		assetsHost:       c.String(static.AssetsHostFlag),
		assetsPath:       c.String(static.AssetsPathFlag),
		useAbuseStore:    c.Bool(abuse_store.UseFlag),
		domain:           c.String(common.DomainFlag),
		ah:               static.NewAssetHashes(c.String(static.AssetsPathFlag)),
		useSuperTokens:   c.String(auth.SupertokensHostFlag) != "",
		apiDocsURL:       libapi.PublicEndpoint(c) + "/docs/index.html",
		embedEnabled:     embed.Enabled(c),
		uploadsEnabled:   uploads.Enabled(c),
		linksEnabled:     c.Bool(common.LinksFlag),
		linkVaultEnabled: c.Bool(common.LinkVaultFlag) && vault.Configured(c),
		sites:            sites,
		demo:             demo,
	}
}

// UploadsEnabled: does this instance take uploads.
// Template usage: {{ if uploadsEnabled }}
func (s *Helper) UploadsEnabled() bool {
	return s.uploadsEnabled
}

// LinksEnabled: does the form take web addresses (LINKS).
// Template usage: {{ if linksEnabled }}
func (s *Helper) LinksEnabled() bool {
	return s.linksEnabled
}

// LinkVaultEnabled: LINK_VAULT with Vault configured: links may be saved to
// Vault here (url-import Э3). The flag without Vault changes nothing; the
// start line is vault.New's (common.LinkVault).
// Template usage: {{ if linkVaultEnabled }}
func (s *Helper) LinkVaultEnabled() bool {
	return s.linkVaultEnabled
}

// PlatformSites: the platforms the site names now, in list order
// (LINK_PLATFORMS_FILE, services/platforms); none without the list.
// Template usage: {{ with platformSites }}
func (s *Helper) PlatformSites() []platforms.Site {
	return s.sites.Sites()
}

// PlatformNames: the labels of PlatformSites joined by sep, "" with none.
// Template usage: {{ platformNames (t $.Lang "home.listSeparator") }}
func (s *Helper) PlatformNames(sep string) string {
	var labels []string
	for _, p := range s.sites.Sites() {
		labels = append(labels, p.Label)
	}
	return strings.Join(labels, sep)
}

// DemoExamples: the items of the "Try the demo" menu, in DEMO_EXAMPLES order,
// those this instance opens: a torrent always, a page or a file with LINKS, a
// post with LINKS while the site names its platform (the list, live), its
// Label taken from the list. Nothing to show, the DEMO_MAGNET torrent alone;
// without DEMO_MAGNET either, none: no demo at all.
// Template usage: {{ $demos := demoExamples }}
func (s *Helper) DemoExamples() []common.DemoExample {
	var out []common.DemoExample
	for _, e := range s.demo {
		switch {
		case e.Kind == "torrent":
		case !s.linksEnabled:
			continue
		case e.Kind == "post":
			site, ok := s.sites.Site(e.Platform)
			if !ok {
				continue
			}
			e.Label = site.Label
		}
		out = append(out, e)
	}
	if len(out) == 0 && s.demoMagnet != "" {
		return []common.DemoExample{{Kind: "torrent", URL: s.demoMagnet}}
	}
	return out
}

// UploadOwned: is id an account's own upload.
// Template usage: {{ if uploadOwned .ID }}
func (s *Helper) UploadOwned(id string) bool {
	return uploads.Owned(id)
}

// UploadHomeHosted: does id's content live on its home node, not in a
// swarm: an upload ID of any kind.
// Template usage: {{ if uploadHomeHosted .ID }}
func (s *Helper) UploadHomeHosted(id string) bool {
	return uploads.HomeHosted(id)
}

// EmbedEnabled: does this instance serve embeds to other sites. Pages that
// offer embedding (the player's Embed dialog, the SDK card) render only then.
// Template usage: {{ if embedEnabled }}
func (s *Helper) EmbedEnabled() bool {
	return s.embedEnabled
}

// ApiDocsURL is where the Swagger reference lives for this deployment — the
// dedicated api.<domain> host when one is configured, the mount path otherwise.
// Same derivation the profile page uses; a hardcoded /api/v1/... link would be
// wrong exactly when API_DOMAIN is set.
// Template usage: {{ apiDocsURL }}
func (s *Helper) ApiDocsURL() string {
	return s.apiDocsURL
}

func (s *Helper) TimeBetween(from string, to string) bool {
	ft, err := time.Parse(time.DateTime, from)
	if err != nil {
		log.WithError(err).WithField("from", from).Error("failed to parse 'from' time in TimeBetween")
		return false
	}
	tt, err := time.Parse(time.DateTime, to)
	if err != nil {
		log.WithError(err).WithField("to", to).Error("failed to parse 'to' time in TimeBetween")
		return false
	}
	now := time.Now()
	return now.After(ft) && now.Before(tt)
}

func (s *Helper) CheckProb(probability float64) bool {
	// Ensure the probability is within bounds [0.0, 1.0]
	if probability < 0.0 || probability > 1.0 {
		log.WithField("probability", probability).Error("probability must be between 0 and 1 in CheckProb")
		return false
	}
	// Generate a random float between 0 and 1
	return rand.Float64() < probability
}

func (s *Helper) HasAds(c *claims.Data) bool {
	if c == nil {
		return false
	}
	return !c.Claims.Site.NoAds
}

func (s *Helper) IsPaid(c *claims.Data) bool {
	if c == nil {
		return true
	}
	return c.Context.Tier.Id != 0
}

// HadTrial: the account is on no plan and has spent the plan's trial, so
// nothing it is offered may say "free".
// Template usage: {{ hadTrial $.Claims }}
func (s *Helper) HadTrial(c *claims.Data) bool {
	return !claims.Paid(c) && claims.HadTrial(c)
}

// UploadCap is the account's upload quota for people ("50 GB"), or "" with
// no claims to read the tier from.
// Template usage: {{ with uploadCap $.Claims }}
func (s *Helper) UploadCap(c *claims.Data) string {
	limit, err := uploads.Limit(c)
	if err != nil {
		return ""
	}
	return helpers.Bytes(uint64(limit))
}

func (s *Helper) TierName(c *claims.Data) string {
	if c == nil {
		return "free"
	}
	return c.Context.Tier.Name
}

// TierSource is where the tier of this answer comes from, for Umami's
// tier_source: "pass" while a friend's gift gives it, else "".
// Template usage: {{ .Claims | tierSource }}
func (s *Helper) TierSource(c *claims.Data) string {
	if claims.PassExpiresAt(c) != nil {
		return "pass"
	}
	return ""
}

// Viewer is who is looking, for Umami's viewer: one word where tier, is_authed
// and tier_source take three, and the only one that tells a running trial
// from a paid plan. Free goes by the tier's name, not its id: the claims made
// up without a provider are tier 1 "free". docs/analytics.md has the words.
// Template usage: {{ .Claims | viewer .User }}
func (s *Helper) Viewer(u *auth.User, c *claims.Data) string {
	switch {
	case !u.HasAuth():
		return "guest"
	case claims.PassExpiresAt(c) != nil:
		return "gift"
	case s.TierName(c) == "free" && claims.HadTrial(c):
		return "former"
	case s.TierName(c) == "free":
		return "free"
	case c.GetContext().GetTierPeriod().GetState() == "trial":
		return "trial"
	}
	return "paid"
}

func (s *Helper) UseSuperTokens() bool {
	return s.useSuperTokens
}

func (s *Helper) HasAuth(u *auth.User) bool {
	return u.HasAuth()
}

func (s *Helper) UseAbuseStore() bool {
	return s.useAbuseStore
}

func (s *Helper) Domain() string {
	return s.domain
}

func (s *Helper) DomainWithoutProtocol() string {
	return strings.TrimPrefix(strings.TrimPrefix(s.domain, "https://"), "http://")
}

func (s *Helper) DemoMagnet() template.URL {
	return template.URL(s.demoMagnet)
}

func (s *Helper) DemoTorrent() template.URL {
	return template.URL(s.demoTorrent)
}

// DemoHash: DEMO_MAGNET's infohash, "" without one.
// Template usage: {{ with demoHash }}
func (s *Helper) DemoHash() string {
	return s.demoHash
}

// DemoFile: DEMO_FILE, a file in DEMO_MAGNET's torrent from its root
// ("/<name>"), "" unset.
// Template usage: {{ with demoFile }}
func (s *Helper) DemoFile() string {
	if s.demoFile == "" {
		return ""
	}
	return "/" + strings.TrimPrefix(s.demoFile, "/")
}

// DemoFileName: DEMO_FILE's last element, the name in its directory.
// Template usage: {{ demoFileName }}
func (s *Helper) DemoFileName() string {
	return path.Base(s.DemoFile())
}

// DemoIMDBID: DEMO_IMDB_ID, the IMDb id of DEMO_MAGNET's film.
// Template usage: {{ demoIMDBID }}
func (s *Helper) DemoIMDBID() string {
	return s.demoIMDBID
}

func (s *Helper) Obfuscate(in string) string {
	return obfuscator.Obfuscate(in)
}

func (s *Helper) Base64(in []byte) string {
	return base64.StdEncoding.EncodeToString(in)
}

func (s *Helper) Json(in any) template.JS {
	out, _ := json.Marshal(in)
	return template.JS(out)
}

func (s *Helper) Asset(in string) template.HTML {
	t := ""
	if strings.HasSuffix(in, ".js") {
		t = "<script type=\"text/javascript\" async src=\"%v\"></script>"
	} else if strings.HasSuffix(in, ".css") && s.Dev() {
		in = strings.TrimSuffix(in, ".css") + ".js"
		t = "<script type=\"text/javascript\" src=\"%v\"></script>"
	} else if strings.HasSuffix(in, ".css") {
		t = "<link href=\"%v\" rel=\"stylesheet\"/>"
	}
	path := s.assetsHost + "/assets/" + in
	if !s.Dev() {
		hash, _ := s.ah.Get(in)
		path += "?" + hash
	}
	return template.HTML(fmt.Sprintf(t, path))
}

func (s *Helper) DevAsset(in string) template.HTML {
	if s.Dev() {
		return s.Asset("dev/" + in)
	}
	return ""
}

func (s *Helper) Pwd(in string) string {
	parts := strings.Split(in, "/")
	pwd := strings.Join(parts[:len(parts)-1], "/")
	if pwd == "" {
		pwd = "/"
	}
	return pwd
}

func (s *Helper) Now() time.Time {
	return time.Now()
}

// NewYear reports whether the hero wears its New Year look
// (views/index.html, "hero_snow").
func (s *Helper) NewYear() bool {
	return isNewYear(time.Now())
}

// isNewYear holds for the two weeks on either side of 1 January, every year:
// 18 December to 14 January, both days included, in UTC.
func isNewYear(t time.Time) bool {
	_, m, d := t.UTC().Date()
	return m == time.December && d >= 18 || m == time.January && d <= 14
}

// LocalTimeHTML is the package's LocalTimeHTML for templates: a moment that
// lib/localDate.js rewrites into the viewer's zone. For a moment no handler
// prepares, such as the sale's end in the layout's strip.
// Template usage: {{ localTimeHTML .ExpiresAt true }}
func (s *Helper) LocalTimeHTML(t time.Time, withTime bool) template.HTML {
	return LocalTimeHTML(t, withTime)
}

func (s *Helper) Float1(f float64) string {
	return fmt.Sprintf("%.1f", f)
}

func (s *Helper) ProfileName(u *auth.User) string {
	if n := s.AccountName(u); n != "" {
		return n
	}
	return "profile"
}

// AccountName is the name the signed-in account is shown by, "" when it has
// none worth showing. Pages that act on the account name it with this, so a
// line like "Signed in as …" is left out rather than filled with a placeholder.
func (s *Helper) AccountName(u *auth.User) string {
	if u == nil ||
		strings.HasSuffix(u.Email, "@privaterelay.appleid.com") ||
		u.Email == "" {
		return ""
	}
	return u.Email
}

// KebabToSnake converts kebab-case strings to snake_case
func (s *Helper) KebabToSnake(str string) string {
	return strings.ReplaceAll(str, "-", "_")
}

// Printf formats a string using fmt.Sprintf
func (s *Helper) Printf(format string, args ...any) string {
	return fmt.Sprintf(format, args...)
}

// Tools returns the tool pages listed now (hc.ListedTools): a platform page
// only while the platform list has it.
func (s *Helper) Tools() []hc.Tool {
	return hc.ListedTools()
}

// RelatedTools are the cards under a tool page (hc.Related): the other
// listed pages of its kind.
func (s *Helper) RelatedTools(t *hc.Tool) []hc.Tool {
	return hc.Related(t)
}

// ToolFaq is the page's own FAQ pairs (Tool.FaqPairs), nil on the home page,
// where $.Data.Tool is a nil pointer a template cannot call a method on.
func (s *Helper) ToolFaq(t *hc.Tool) [][2]string {
	if t == nil {
		return nil
	}
	return t.FaqPairs()
}

// Duration is d in the viewer's language, in its two largest units: "45 min",
// "13 h 20 min", "24 h", "6 d 23 h". The units are the download ETA's
// (offer.eta.*): abbreviated, so no plural forms, short enough for the Vault
// table's narrow column on a phone. Every space in it is a no-break one, the
// one between its parts too: the strings keep a plain space there (the
// download ETA may wrap between them), and a phone broke "13 h / 20 min",
// the one number a frozen pledge's line is there to say. Rounded up to the
// minute (the hour from 48 h): what it counts is a wait -- a freeze, an
// expiry -- and "13 h" said of 13 h 20 min sends the user back into a
// refusal. Days only from 48 h, so the 24 h freeze reads "24 h", not "1 d".
// Template usage: {{ duration $.Lang .Data.FreezePeriod }}
func (s *Helper) Duration(lang string, d time.Duration) string {
	key, data := durationParts(d)
	return strings.ReplaceAll(i18n.TranslateWithLocalizerData(i18n.GlobalService().Localizer(lang), key, data), " ", "\u00a0")
}

// durationParts rounds before it splits, so 59 min 30 s is "1 h", never
// "60 min", and 6 d 23 h 30 min is "7 d", never "6 d 24 h". Under a minute
// is "1 min": never "0 min", and no seconds.
func durationParts(d time.Duration) (string, map[string]any) {
	mins := int((d + time.Minute - 1) / time.Minute)
	if mins < 1 {
		mins = 1
	}
	if mins < 60 {
		return "offer.eta.min", map[string]any{"M": mins}
	}
	if mins < 48*60 {
		if mins%60 == 0 {
			return "offer.eta.h", map[string]any{"H": mins / 60}
		}
		return "offer.eta.hMin", map[string]any{"H": mins / 60, "M": mins % 60}
	}
	hours := (mins + 59) / 60
	if hours%24 == 0 {
		return "offer.eta.d", map[string]any{"D": hours / 24}
	}
	return "offer.eta.dH", map[string]any{"D": hours / 24, "H": hours % 24}
}

// TimeAgo formats a time.Time into a relative string like "3 hours ago"
func (s *Helper) TimeAgo(t time.Time) string {
	return h.Time(t)
}

// TimeAgoLang formats a time.Time into a localized relative string.
// Each unit is one plural message, so the count picks its form: "2 часа
// назад", "5 часов назад", "21 час назад", and "1 hour ago" from the same
// key's "one" form.
// Template usage: {{ timeAgoLang $.Lang .CreatedAt }}
func (s *Helper) TimeAgoLang(lang string, t time.Time) string {
	d := time.Since(t)
	loc := i18n.GlobalService().Localizer(lang)

	var key string
	var n int
	switch {
	case d < time.Minute:
		return i18n.TranslateWithLocalizer(loc, "time.now")
	case d < time.Hour:
		key, n = "time.minutes", int(d.Minutes())
	case d < 24*time.Hour:
		key, n = "time.hours", int(d.Hours())
	case d < 7*24*time.Hour:
		key, n = "time.days", int(d.Hours()/24)
	case d < 30*24*time.Hour:
		key, n = "time.weeks", int(d.Hours()/(24*7))
	case d < 365*24*time.Hour:
		key, n = "time.months", int(d.Hours()/(24*30))
	default:
		key, n = "time.years", int(d.Hours()/(24*365))
	}
	return i18n.TranslateWithLocalizerPlural(loc, key, n, nil)
}

// Deref dereferences a pointer to float64, returning 0 if the pointer is nil
func (s *Helper) DerefFloat64(f *float64) float64 {
	if f == nil {
		return 0
	}
	return *f
}

// DerefInt16 dereferences a pointer to int16, returning 0 if nil.
// Returns int for easy use in template comparisons.
func (s *Helper) DerefInt16(p *int16) int {
	if p == nil {
		return 0
	}
	return int(*p)
}

// Deref dereferences a pointer to string, returning "" if nil. Lets
// templates use `{{ if deref .Name }}` for nullable string columns.
func (s *Helper) Deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Seq returns a slice of consecutive integers [from..to] inclusive.
// Used in templates for star-rating loops: {{ range seq 1 10 }}.
func (s *Helper) Seq(from, to int) []int {
	if to < from {
		return nil
	}
	result := make([]int, 0, to-from+1)
	for i := from; i <= to; i++ {
		result = append(result, i)
	}
	return result
}

// --- i18n URL helpers ---

// LangInfo holds display info for the language switcher.
type LangInfo struct {
	Code    string
	Name    string
	URL     string
	Current bool
}

// HrefLang holds data for <link rel="alternate" hreflang="..."> tags.
type HrefLang struct {
	Lang string
	URL  string
}

// CtxData wraps arbitrary template data with the full web.Context.
// Used to pass context to sub-templates that receive non-Context data
// (e.g. ButtonItem, VaultButton) without polluting their structs.
//
// Template usage: {{ template "button" withContext $ (makeFileDownload $ .) }}
// In sub-template: {{ t .Ctx.Lang .Data.Name }}, {{ .Ctx.User | hasAuth }}, etc.
type CtxData struct {
	Ctx  *Context
	Data any
}

// WithContext wraps data with the full web.Context for sub-template rendering.
func (s *Helper) WithContext(ctx *Context, data any) *CtxData {
	return &CtxData{Ctx: ctx, Data: data}
}

// BlogLang maps the current site language to a blog language code.
// The Hugo blog only supports en and ru; everything else falls back to en.
// Template usage: {{ blogLang $.Lang }}
func (s *Helper) BlogLang(lang string) string {
	if lang == "ru" {
		return "ru"
	}
	return "en"
}

// LangURL returns the URL for a given language and path.
// English (default) has no prefix; other languages get /{lang}{path}.
func LangURL(lang string, path string) string {
	if lang == i18n.DefaultLang {
		return path
	}
	if path == "/" {
		return "/" + lang + "/"
	}
	return "/" + lang + path
}

// LangURL is the template-callable wrapper.
// Template usage: {{ langURL "ru" $.Path }}
func (s *Helper) LangURL(lang string, path string) string {
	return LangURL(lang, path)
}

// Langs returns info for all supported languages (for the language switcher).
// Template usage: {{ range langs $.Lang $.Path }}
//
// For non-default languages the switcher points at the prefixed URL
// (`/ru/foo`) — prefix match in the HTTP middleware updates the cookie
// automatically. For the default language (English) the switcher needs an
// explicit `?lang=en` hint so the middleware knows the user is *choosing*
// English rather than following an arbitrary bare URL; otherwise the cookie
// still holds the previous preference and the no-prefix redirect below would
// bounce the user back to the prefixed page.
func (s *Helper) Langs(currentLang string, path string) []LangInfo {
	langs := make([]LangInfo, 0, len(i18n.SupportedLangs))
	for _, code := range i18n.SupportedLangs {
		url := s.LangURL(code, path)
		if code == i18n.DefaultLang {
			if strings.Contains(url, "?") {
				url += "&lang=" + code
			} else {
				url += "?lang=" + code
			}
		}
		langs = append(langs, LangInfo{
			Code:    code,
			Name:    i18n.LangNames[code],
			URL:     url,
			Current: code == currentLang,
		})
	}
	return langs
}

// HrefLangs returns alternate-language links for SEO (hreflang tags).
// Template usage: {{ range hrefLangs $.Path }}
func (s *Helper) HrefLangs(path string) []HrefLang {
	links := make([]HrefLang, 0, len(i18n.SupportedLangs)+1)
	for _, code := range i18n.SupportedLangs {
		if code == i18n.DefaultLang {
			links = append(links, HrefLang{Lang: code, URL: s.domain + path})
		} else if path == "/" {
			links = append(links, HrefLang{Lang: code, URL: s.domain + "/" + code + "/"})
		} else {
			links = append(links, HrefLang{Lang: code, URL: s.domain + "/" + code + path})
		}
	}
	links = append(links, HrefLang{Lang: "x-default", URL: s.domain + path})
	return links
}

// LangPath prefixes a path with the language if not default.
// Template usage: {{ langPath $.Lang "/discover" }}
func (s *Helper) LangPath(lang string, path string) string {
	return s.LangURL(lang, path)
}

// PosterURL builds the unified resource-keyed poster URL, slotting in
// the auth-gated `/raw/` segment only when both conditions hold:
//   - the resource is classified as adult (isAdult=true), AND
//   - the request user has opted into seeing adult content unblurred
//     (ctx.UserSettings.ShowAdult=true)
//
// Non-adult resources never go through /raw/ — the endpoint would
// return the byte-identical image (no blur to suppress) at the cost
// of an extra auth check. Anonymous users get the default URL too;
// the /raw/ route requires sign-in.
//
// Exposed as both a package function (for handler-side callers and
// other helpers) and a Helper method (registered as the `posterURL`
// template func via reflection) so each call site picks the form
// that reads best at the call site.
//
// Template usage: {{ posterURL .ResourceID 240 .IsAdult $.Ctx }}
func PosterURL(resourceID string, width int, isAdult bool, ctx *Context) string {
	if isAdult && ctx != nil && ctx.UserSettings != nil && ctx.UserSettings.ShowAdult {
		return fmt.Sprintf("/lib/poster/raw/%s/%d.jpg", resourceID, width)
	}
	return fmt.Sprintf("/lib/poster/%s/%d.jpg", resourceID, width)
}

func (s *Helper) PosterURL(resourceID string, width int, isAdult bool, ctx *Context) string {
	return PosterURL(resourceID, width, isAdult, ctx)
}

// WithPosterVersion adds the matched title's video id, and a digest of its
// poster URL, to a /lib/poster/ URL. The picture follows the resource's match
// and the title's current poster, but the URL names the resource and is
// cached for a day (browsers, and Cloudflare, whose key has the query): a
// re-enrichment that matched another title, or a provider that changed the
// title's poster, left the old picture up for that day. Without a match there
// is nothing to add.
func WithPosterVersion(u, videoID, posterURL string) string {
	if u == "" || videoID == "" {
		return u
	}
	v := videoID
	if posterURL != "" {
		sum := sha256.Sum256([]byte(posterURL))
		v += fmt.Sprintf("-%x", sum[:4])
	}
	return u + "?v=" + url.QueryEscape(v)
}

// PersonPhotoWidth is the cast photo the strip draws: a 72×108 portrait at 2x.
const PersonPhotoWidth = 144

// PersonPhotoURL is the proxied cast photo for a TMDB profile image file
// name (enrich.CastMember.Profile), "" when there is none. Proxied like
// posters and episode stills, never hotlinked (handlers/library/person_photo.go).
//
// Template usage: {{ personPhotoURL .Profile }}
func PersonPhotoURL(profile string) string {
	if profile == "" {
		return ""
	}
	return fmt.Sprintf("/lib/person/photo/%s/%d.jpg", profile, PersonPhotoWidth)
}

func (s *Helper) PersonPhotoURL(profile string) string {
	return PersonPhotoURL(profile)
}

// ShowAdultBadge tells templates whether to render the 18+ overlay on
// an adult card. False for users who've opted in to see adult content
// unblurred — the badge would just clutter every card once the blur
// is gone. Returns false for non-adult resources unconditionally so
// templates can use this as a single guard without an outer
// `if .IsAdult` check.
//
// Template usage: {{ if showAdultBadge .IsAdult $.Ctx }}
func ShowAdultBadge(isAdult bool, ctx *Context) bool {
	if !isAdult {
		return false
	}
	if ctx != nil && ctx.UserSettings != nil && ctx.UserSettings.ShowAdult {
		return false
	}
	return true
}

func (s *Helper) ShowAdultBadge(isAdult bool, ctx *Context) bool {
	return ShowAdultBadge(isAdult, ctx)
}

// CanonicalURL returns the full canonical URL for the current page and language.
// Template usage: {{ canonicalURL $.Lang $.Path }}
func (s *Helper) CanonicalURL(lang string, path string) string {
	if lang == i18n.DefaultLang {
		return s.domain + path
	}
	if path == "/" {
		return s.domain + "/" + lang + "/"
	}
	return s.domain + "/" + lang + path
}

// SignInURL is the template form of the package function: {{ signInURL $.Lang "library" $.Path }}.
func (s *Helper) SignInURL(lang, from, returnPath string) string {
	return SignInURL(lang, from, returnPath)
}
