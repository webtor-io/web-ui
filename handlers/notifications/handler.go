// Package notifications renders the in-app notification feed: the list page
// behind the navbar bell, and the action that clears its unread count.
//
// Two-level handler pattern (per CLAUDE.md): this file only unpacks the
// request and maps errors onto status codes; the actual reads and writes
// live in services/notification.
package notifications

import (
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/webtor-io/web-ui/handlers/donate"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/notification"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

// feedLimit mirrors the retention cap in notification.go's cron path
// (notificationFeedCap) -- a user can never have more rows than that
// surviving pruning, so asking the store for more would be pointless.
const feedLimit = 100

type Handler struct {
	ns      *notification.Service
	billing notification.Billing
	offers  *offer.Service
	tb      *template.BuilderWithLayout[*web.Context]
}

// Item is one row of the feed.
//
// It exists rather than handing models.Notification straight to the view,
// and the reason is Body's type. The stored body is a message fragment
// produced by html/template (services/notification.render), so the view has
// to print it as markup -- printed as a plain string it comes out as visible
// tags, which is exactly what this feed used to show. template.HTML is how a
// Go template is told "this is already markup", and naming it here keeps
// that decision in one place, next to the reason it is safe: the fragment's
// interpolated data -- torrent and resource names, which users control --
// was escaped when the fragment was rendered. Nothing that did not come out
// of that renderer may be assigned to this field.
type Item struct {
	Title     string
	Body      template.HTML
	ReadAt    *time.Time
	CreatedAt time.Time
}

// Data is what the list view renders.
type Data struct {
	Notifications []Item
}

// NewItem builds a feed row from a stored notification. Exported so the
// render test drives the same conversion the handler does.
func NewItem(n models.Notification) Item {
	return Item{
		Title:     n.Title,
		Body:      template.HTML(n.Body),
		ReadAt:    n.ReadAt,
		CreatedAt: n.CreatedAt,
	}
}

func RegisterHandler(r *gin.Engine, tm *template.Manager[*web.Context], ns *notification.Service, billing notification.Billing, offers *offer.Service) {
	h := &Handler{
		ns:      ns,
		billing: billing,
		offers:  offers,
		tb:      tm.MustRegisterViews("notifications/*").WithLayout("main"),
	}
	gr := r.Group("/notifications")
	gr.GET("", auth.HasAuth, h.list)
	gr.POST("/read", auth.HasAuth, h.markRead)
	// Dev-only: the letters this service sends fire on events a developer
	// cannot replay at will (a tier turning paid happens once per account),
	// so the only way to look at one before a customer does is to render it
	// on demand. Not registered at all under GIN_MODE=release — same gate as
	// the streaming-error debug modals and the onboarding preview.
	if gin.Mode() != gin.ReleaseMode {
		gr.GET("/preview/tier-welcome", h.previewTierWelcome)
		gr.GET("/preview/winback", h.previewWinBack)
		gr.GET("/preview/pass-ending", h.previewPassEnding)
	}
}

// previewTierWelcome renders the tier welcome letter as HTML.
//
//	?tier=silver         tier id (bronze|silver|gold; default silver)
//	?lang=ru             letter language (default: the request's language)
//	?stremio=0 ?vault=0 ?discover=0  hide a "start here" block (default: all shown)
//	?billing=0           render as a deployment with no billing provider
//	?trial=0             drop the trial sentence (with ?known=1: a paid, non-trial member)
//	?known=1             as if the event carried is_free_trial + next_charge_date (in 7 days)
//	?unlinked=1          add the "Link Patreon" block of a patron whose email landed on an unused account
func (h *Handler) previewTierWelcome(c *gin.Context) {
	tier := c.DefaultQuery("tier", "silver")
	lang := c.Query("lang")
	if lang == "" {
		lang = i18n.GetLang(c)
	}
	on := func(name string) bool { return c.DefaultQuery(name, "1") != "0" }
	w := notification.TierWelcome{
		Tier:         tier,
		Benefits:     donate.TierBenefits(tier, h.offers.Catalog().TierNamed(tier)),
		ShowStremio:  on("stremio"),
		ShowVault:    on("vault"),
		ShowDiscover: on("discover"),
	}
	if on("billing") {
		w.Billing = h.billing
		if on("trial") {
			w.Billing.TrialDays = h.offers.TrialDays(tier)
			if w.Billing.TrialDays == 0 {
				// A dev machine usually has no catalog: preview the trial
				// sentence with a sample length rather than hide it.
				w.Billing.TrialDays = 7
			}
		}
	}
	// ?known=1 pretends the event carried the membership facts: a trial (or
	// not, with ?trial=0) charging in a week.
	if c.Query("known") == "1" {
		isTrial := on("trial")
		w.IsFreeTrial = &isTrial
		next := time.Now().AddDate(0, 0, 7)
		w.NextCharge = &next
	}
	if c.Query("unlinked") == "1" {
		w.Unlinked = true
		w.PatreonEmail = "patron@example.com"
	}
	subject, letter, err := h.ns.PreviewTierWelcome(lang, w)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}
	// The subject is not part of the document; show it where a mail client
	// would, above the body.
	bar := fmt.Sprintf(`<p style="font:13px/1.4 monospace;color:#888;border-bottom:1px solid #ddd;padding-bottom:8px">Subject: %s</p>`, html.EscapeString(subject))
	letter = strings.Replace(letter, "<body>", "<body>"+bar, 1)
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(letter))
}

// previewWinBack renders the winback letter as HTML, with the live discount
// code from the catalog or a sample one when there is none (a dev machine
// usually has no webhook).
//
//	?reason=trial    a cancelled trial (default: a declined card the provider gave up on)
//	?tier=silver     the trial's tier, named for ?reason=trial only (default silver)
//	?lang=ru         letter language (default: the request's language)
//	?percent=50      override the code's discount
//	?days=365        override the plan length the code discounts (30|365)
func (h *Handler) previewWinBack(c *gin.Context) {
	lang := c.Query("lang")
	if lang == "" {
		lang = i18n.GetLang(c)
	}
	d := payments.Discount{Code: "SAMPLE50", PercentOff: 50, PeriodDays: 30, ExpiresAt: time.Now().AddDate(0, 6, 0)}
	if live := h.offers.Discount(time.Now()); live != nil {
		d = *live
	}
	if v, err := strconv.Atoi(c.Query("percent")); err == nil {
		d.PercentOff = v
	}
	if v, err := strconv.Atoi(c.Query("days")); err == nil {
		d.PeriodDays = v
	}
	w := notification.WinBack{Reason: notification.WinBackPaymentFailed, Discount: d}
	if c.Query("reason") == "trial" {
		w.Reason = notification.WinBackTrialEnded
		w.Tier = c.DefaultQuery("tier", "silver")
	}
	if t := h.offers.Catalog().TierNamed("free"); t != nil && t.DownloadRate != nil {
		w.CapMbps = *t.DownloadRate
	}
	if promo := h.offers.Promo(); promo != nil {
		w.CheckoutURL = h.offers.DiscountCheckout(promo.Tier, &d)
	}
	subject, letter, err := h.ns.PreviewWinBack(lang, w)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}
	bar := fmt.Sprintf(`<p style="font:13px/1.4 monospace;color:#888;border-bottom:1px solid #ddd;padding-bottom:8px">Subject: %s</p>`, html.EscapeString(subject))
	letter = strings.Replace(letter, "<body>", "<body>"+bar, 1)
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(letter))
}

// previewPassEnding renders the letter a few days before a Friends Pass gift
// ends, with the catalog's free cap and promo plan, or sample ones when there
// is no catalog (a dev machine usually has no webhook).
//
//	?tier=silver   the gift's tier (default silver)
//	?lang=ru       letter language (default: the request's language)
//	?catalog=0     as if the catalog were down: no speed, no trial, /donate
//	?vault=0       nothing saved in Vault: no Vault line
func (h *Handler) previewPassEnding(c *gin.Context) {
	lang := c.Query("lang")
	if lang == "" {
		lang = i18n.GetLang(c)
	}
	l := notification.PassEndingLetter{
		Tier:      c.DefaultQuery("tier", "silver"),
		ExpiresAt: time.Now().Add(72 * time.Hour).Truncate(time.Hour),
	}
	if c.Query("catalog") != "0" {
		l.FreeRateMbps, l.Promo = h.offers.FreeRateMbps(), h.offers.Promo()
		if l.FreeRateMbps == 0 && l.Promo == nil {
			l.FreeRateMbps, l.Promo = 5, &offer.Offer{Tier: "silver", TrialDays: 7}
		}
	}
	if c.Query("vault") != "0" {
		l.Vault = &vault.VaultSaved{Count: 2, Bytes: 12 << 30, DeleteAfter: 7 * 24 * time.Hour}
	}
	subject, letter, err := h.ns.PreviewPassEnding(lang, l)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}
	bar := fmt.Sprintf(`<p style="font:13px/1.4 monospace;color:#888;border-bottom:1px solid #ddd;padding-bottom:8px">Subject: %s</p>`, html.EscapeString(subject))
	letter = strings.Replace(letter, "<body>", "<body>"+bar, 1)
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(letter))
}

func (h *Handler) list(c *gin.Context) {
	user := auth.GetUserFromContext(c)

	list, err := h.ns.ListByUser(c.Request.Context(), user.ID, feedLimit)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	items := make([]Item, len(list))
	for i, n := range list {
		items[i] = NewItem(n)
	}

	ctx := web.NewContext(c)
	h.tb.Build("notifications/get").HTML(http.StatusOK, ctx.WithData(&Data{Notifications: items}))
}

// markRead clears the unread count and sends the user back where they came
// from -- the bell is reachable from every page, so there is no single
// canonical "back".
func (h *Handler) markRead(c *gin.Context) {
	user := auth.GetUserFromContext(c)

	if err := h.ns.MarkAllRead(c.Request.Context(), user.ID); err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	c.Redirect(http.StatusFound, i18n.LangPath(i18n.GetLang(c), "/notifications"))
}
