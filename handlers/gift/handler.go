package gift

import (
	"context"
	"html/template"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/handlers/donate"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	tpl "github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

// A /pass/* call on the way to a page gets renderTimeout, one that changes
// something writeTimeout; the shared client's own 30 s is the outer bound.
const (
	renderTimeout = 3 * time.Second
	writeTimeout  = 10 * time.Second
)

// codeRe is the shape of a link code. Anything else is "not found" without
// asking the webhook.
var codeRe = regexp.MustCompile("^[A-Za-z2-7]{26}$")

type tierRefresher interface {
	Refresh(*claims.Request) (*claims.Data, error)
}

// vpUpdater is nil when Vault is off.
type vpUpdater interface {
	UpdateUserVP(context.Context, *auth.User) (*vaultModels.UserVP, error)
}

type firstSeen interface {
	AccountFirstSeen(*auth.User) (time.Time, error)
}

type Handler struct {
	g      *Gifts
	claims tierRefresher
	vault  vpUpdater
	seen   firstSeen
	limit  *libapi.RateLimiter
	tb     tpl.Builder[*web.Context]
}

// page is what templates/views/gift/get.html shows.
type page struct {
	View        string // "anon" | "confirm" | "success" | "refused"
	Reason      string // refusal code (contract §1.3) or "unavailable"; Umami gift-refused-shown
	LinkState   string // gift-page-shown state: peek state, "not_found", "unavailable"
	Code        string // anon/confirm only
	LinkURL     string // the link to copy: a "self" refusal only
	Tier, Unit  string
	N           int
	Mine        bool
	ExpiresHTML template.HTML // link expiry (anon note)
	EndsHTML    template.HTML // pass end if redeemed now, a date (confirm)
	EmailHTML   template.HTML // the visitor's address (confirm)
	UntilHTML   template.HTML // pass end (success)
	Benefits    []offer.Benefit
}

// TierHTML is the tier for the anon heading, in the brand gradient.
func (p *page) TierHTML() template.HTML {
	return template.HTML(`<span class="gradient-text">` + template.HTMLEscapeString(p.Tier) + `</span>`)
}

// emailHTML is an address in a sentence: escaped, and broken across lines
// only when it is wider than the line, never at its own hyphens.
func emailHTML(email string) template.HTML {
	return template.HTML(`<span class="inline-block max-w-full break-all">` + template.HTMLEscapeString(email) + `</span>`)
}

// Group is the refusal's text: gift.refused.<Group>.title and .text.
func (p *page) Group() string { return refusedText(p.Reason) }

// RegisterHandler mounts /gift whatever the gate says: a closed gate answers
// "unavailable", never 404. POST /profile/gift/link, the giver block's form,
// is 404 without Giving.
func RegisterHandler(r *gin.Engine, tm *tpl.Manager[*web.Context], g *Gifts, cl *claims.Claims, v *vault.Vault, a *auth.Auth, rdb redis.UniversalClient) {
	h := &Handler{g: g, claims: cl, seen: a, limit: linkLimiter(rdb), tb: tm.MustRegisterViews("gift/*").WithLayout("main")}
	// Only a non-nil Vault goes into the interface: a nil *vault.Vault there
	// is not == nil.
	if v != nil {
		h.vault = v
	}
	h.routes(r)
}

func (h *Handler) routes(r *gin.Engine) {
	r.GET("/gift/:code", h.get)
	r.POST("/gift/:code", h.post)
	gr := r.Group("/profile/gift")
	gr.Use(auth.HasAuth)
	gr.POST("/link", h.createLink)
}

// get shows the link and activates nothing: messenger previews and mail
// scanners open links. The anonymous visitor's button is a GET with
// ?sign-in=1, so it needs no session CSRF (a messenger's browser may have no
// session), and /login comes back to this same address, now the
// confirmation.
func (h *Handler) get(c *gin.Context) {
	code, ok := h.open(c)
	if !ok {
		return
	}
	u := auth.GetUserFromContext(c)
	if !u.HasAuth() && c.Query("sign-in") != "" {
		web.RedirectToSignIn(c, "gift")
		return
	}
	h.show(c, h.peek(c.Request.Context(), code, u))
}

func (h *Handler) post(c *gin.Context) {
	code, ok := h.open(c)
	if !ok {
		return
	}
	u := auth.GetUserFromContext(c)
	if !u.HasAuth() {
		web.RedirectToSignIn(c, "gift")
		return
	}
	p, cl := h.redeem(c.Request.Context(), code, u)
	// The layout (navbar, window._tier, tier_source) reads the claims from
	// the request, and the middleware's answer predates the redeem. An
	// administrator keeps the middleware's own, which are not the provider's.
	if cl != nil && !auth.IsAdmin(c) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), claims.Context{}, cl))
	}
	h.show(c, p)
}

// open sets what every /gift answer carries and answers what needs no
// webhook: a closed gate, a code not shaped like one. ok: go on with code.
func (h *Handler) open(c *gin.Context) (code string, ok bool) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Robots-Tag", "noindex")
	code = c.Param("code")
	switch {
	case !h.g.On():
		h.show(c, unavailable())
	case !codeRe.MatchString(code):
		h.show(c, refused("not_found", "not_found"))
	default:
		return code, true
	}
	return "", false
}

// show answers 200 for every view, refusals and "unavailable" included.
func (h *Handler) show(c *gin.Context, p *page) {
	h.tb.Build("gift/get").HTML(http.StatusOK, web.NewContext(c).WithData(p))
}

// peek is the page for a link: its gift, or why not. A signed-in visitor's
// account goes along, so the webhook can say before the button what redeem
// would refuse them; without its first sighting the page is the confirmation,
// and redeem decides.
func (h *Handler) peek(ctx context.Context, code string, u *auth.User) *page {
	in := payments.PassPeekRequest{Code: code}
	if u.HasAuth() {
		pu := passUser(u)
		in.UserID, in.Email, in.PatreonUserID = pu.UserID, pu.Email, pu.PatreonUserID
		if first, err := h.seen.AccountFirstSeen(u); err != nil {
			log.WithError(err).WithField("user_id", in.UserID).Warn("gift: failed to read when the account was first seen, peeking without it")
		} else {
			in.AccountFirstSeenAt = first
		}
	}
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	p, err := h.g.pass.Peek(ctx, in)
	if err != nil {
		log.WithError(err).WithField("user_id", in.UserID).Error("gift: failed to peek the link")
		return unavailable()
	}
	if !p.OK {
		return refused(p.Reason, p.Reason)
	}
	switch p.State {
	case "active":
		if p.Refusal != "" {
			return h.refusedLink(code, p.Refusal, p.State)
		}
	case "redeemed":
		if !p.Mine {
			return refused("used", p.State)
		}
		if p.PassExpiresAt == nil {
			log.WithField("user_id", in.UserID).Error("gift: the link is mine without a pass end")
			return unavailable()
		}
		return success(p.TierName, p.Days, *p.PassExpiresAt, true)
	case "expired":
		return refused("expired", p.State)
	case "revoked":
		return refused("not_found", p.State)
	default:
		log.WithField("state", p.State).Warn("gift: unknown link state")
		return unavailable()
	}
	pg := &page{View: "anon", LinkState: p.State, Code: code, ExpiresHTML: web.LocalTimeHTML(p.ExpiresAt, false)}
	if u.HasAuth() {
		pg.View = "confirm"
		// The webhook ends the pass days after the redeem; a date is all
		// this shows.
		pg.EndsHTML = web.LocalTimeHTML(time.Now().UTC().AddDate(0, 0, p.Days), false)
		pg.EmailHTML = emailHTML(u.Email)
	}
	pg.quote(p.TierName, p.Days)
	if cat, _ := h.g.catalog(); cat != nil {
		pg.Benefits = donate.TierBenefits(p.TierName, cat.Tier(p.TierID))
	}
	return pg
}

// redeem activates the link for u, then makes this pod see the new tier and
// its Vault balance at once, so the success screen and the next request do.
// cl is the refreshed claims for the success screen, nil when there are none.
// Nothing is redeemed when the account's first sighting is unknown.
func (h *Handler) redeem(ctx context.Context, code string, u *auth.User) (p *page, cl *claims.Data) {
	l := log.WithField("user_id", u.ID)
	first, err := h.seen.AccountFirstSeen(u)
	if err != nil {
		l.WithError(err).Error("gift: failed to read when the account was first seen")
		return unavailable(), nil
	}
	patreonID := ""
	if u.PatreonUserID != nil {
		patreonID = *u.PatreonUserID
	}
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	// The email verbatim: the webhook looks it up as claims-provider is asked
	// with it (services/claims).
	r, err := h.g.pass.Redeem(wctx, payments.PassRedeem{
		Code:               code,
		UserID:             u.ID.String(),
		Email:              u.Email,
		PatreonUserID:      patreonID,
		AccountFirstSeenAt: first,
	})
	if err != nil {
		l.WithError(err).Error("gift: failed to redeem")
		return unavailable(), nil
	}
	if !r.OK {
		return h.refusedLink(code, r.Reason, redeemState(r.Reason)), nil
	}
	cl, err = h.claims.Refresh(&claims.Request{Email: u.Email, PatreonUserID: u.PatreonUserID})
	if err != nil {
		l.WithError(err).Warn("gift: redeemed, tier not refreshed")
		cl = nil
	}
	if h.vault != nil {
		if _, err := h.vault.UpdateUserVP(ctx, u); err != nil {
			l.WithError(err).Warn("gift: redeemed, vault balance not updated")
		}
	}
	l.Info("gift: redeemed")
	return success(r.TierName, r.Days, r.PassExpiresAt, false), cl
}

func (p *page) quote(tierName string, days int) {
	p.Tier = offer.DisplayTierName(tierName)
	p.Unit, p.N = offer.PassTerm(days)
}

func success(tierName string, days int, until time.Time, mine bool) *page {
	p := &page{View: "success", LinkState: "redeemed", Mine: mine, UntilHTML: web.LocalTimeHTML(until, true)}
	p.quote(tierName, days)
	return p
}

// refused is a refusal's page. A code without a text of its own reads as
// "unavailable", never as another refusal.
func refused(reason, state string) *page {
	if refusedText(reason) == "unavailable" {
		reason, state = "unavailable", "unavailable"
	}
	return &page{View: "refused", Reason: reason, LinkState: state}
}

func unavailable() *page { return refused("unavailable", "unavailable") }

// refusedLink is a refusal of a link the webhook knows. "self" is the giver
// on their own link: the page offers it to copy, as the giver block does.
func (h *Handler) refusedLink(code, reason, state string) *page {
	p := refused(reason, state)
	if reason == "self" {
		p.LinkURL = h.g.linkURL(code)
	}
	return p
}

// redeemState is the link's state a redeem refusal implies, in peek's words,
// for gift-page-shown.
func redeemState(reason string) string {
	switch reason {
	case "not_found", "expired":
		return reason
	case "used":
		return "redeemed"
	}
	return "active"
}

// refusedText groups refusal codes by what the recipient is told: "the giver
// stopped paying" and "used" read the same (spec §6.4). "not_found" is an
// unknown code, a mistyped one and a revoked link alike: its own text fits
// all three, and never says "used".
func refusedText(reason string) string {
	switch reason {
	case "used", "giver_not_paying":
		return "gone"
	case "not_found":
		return "notFound"
	case "expired":
		return "expired"
	case "not_new":
		return "notNew"
	case "already_received":
		return "alreadyReceived"
	case "has_tier", "patreon_history":
		return "history"
	case "self":
		return "self"
	case "unavailable":
		return "unavailable"
	}
	log.WithField("reason", reason).Warn("gift: a refusal code without a text, shown as unavailable")
	return "unavailable"
}
