package event

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"time"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/handlers/donate"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/notification"
	"github.com/webtor-io/web-ui/services/offer"
)

// userUpdatedMsg is the webhook service's user.updated event. Email is the
// contract every version has had; the rest arrived in 2026-09 so the welcome
// letter can name the trial and the charge date instead of hedging, and so a
// failed first charge can be told from a failed renewal. All optional — an
// older publisher sends only the email.
type userUpdatedMsg struct {
	Email            string `json:"email"`
	Source           string `json:"source"`
	Event            string `json:"event"`
	PatronStatus     string `json:"patron_status"`
	IsFreeTrial      *bool  `json:"is_free_trial"`
	NextChargeDate   string `json:"next_charge_date"`
	LastChargeStatus string `json:"last_charge_status"`
	// LifetimeSupportCents is what the member has ever paid; nil when the
	// publisher did not say, which is never read as "paid nothing".
	LifetimeSupportCents *int `json:"lifetime_support_cents"`
	// Friends Pass (source "pass"): UserID names the account, and pass.ended
	// carries no email at all. PassExpiresAt and TierName come only with
	// pass.redeemed: the gift's end and its tier.
	UserID        string     `json:"user_id"`
	PassExpiresAt *time.Time `json:"pass_expires_at"`
	TierName      string     `json:"tier_name"`
}

// userUpdated brings an account in line with its claims after a membership
// changed. Three paths:
//   - with user_id (Friends Pass: pass.redeemed, pass.ended) the account is
//     the one with that id, userUpdatedByID;
//   - otherwise by email: pickAccount finds the account, or makes one for a
//     payer who has none;
//   - pass.ended and billing.expired (endsMembership) without user_id go by
//     email too, but only find the account: a deleted one must not come back.
//
// An account that is not there is acknowledged with an Info line, not an
// error: settle (handler.go) answers an error with an immediate Nak, and with
// no maxDeliver the message would come back for as long as the stream keeps it.
func (h *Handler) userUpdated(msg []byte) error {
	var m userUpdatedMsg
	if err := json.Unmarshal(msg, &m); err != nil {
		return err
	}
	if m.UserID != "" {
		return h.userUpdatedByID(context.Background(), m)
	}
	if m.Email == "" {
		return nil
	}

	ctx := context.Background()

	// 1. Get new claims by email. Refresh, not Get: the payer's own page views
	// may have cached "free" in both web-ui and claims-provider a moment ago,
	// and the event arrives right after the membership changed.
	cl, err := h.claims.Refresh(&claims.Request{Email: m.Email})
	if err != nil {
		return err
	}

	db := h.pg.Get()
	user, linked, isNew, err := pickAccount(ctx, db, m, cl)
	if err != nil {
		return err
	}
	if user == nil {
		log.WithField("email", m.Email).WithField("event", m.Event).Info("user.updated: no account with this email")
		return nil
	}
	// The linked account's tier is its own answer (its email and Patreon
	// id), not the one for Patreon's email, read past both caches as above.
	if linked {
		if cl, err = h.claims.Refresh(&claims.Request{Email: user.Email, PatreonUserID: user.PatreonUserID}); err != nil {
			return err
		}
	}

	// 2. UpdateUserTier
	prevTier, err := writeRealTier(ctx, db, user, cl)
	if err != nil {
		return err
	}

	// 2b. Welcome a freshly paid account. Done here, off the event, and not
	// from the page request that also syncs the tier (services/claims): the
	// request path is whatever the browser asks for first — a poster, an
	// async fragment — and has no business sending mail. The notification's
	// dedupe key makes a second trigger safe should one ever be added.
	// Failing to greet must not fail the tier sync: log and carry on.
	if h.ns != nil && welcomeNeeded(prevTier, user.Tier) {
		// The usage check costs a query, so only where it decides the link
		// hint. A failed check means no hint, not no letter.
		unused := false
		if h.patreonLink && m.Source == "patreon" && !linked && !isNew {
			if u, err := models.AccountUnused(ctx, db, user.UserID); err != nil {
				log.WithError(err).WithField("email", m.Email).Warn("tier welcome goes without the link hint: account usage unknown")
			} else {
				unused = u
			}
		}
		unlinked := h.patreonLink && unlinkedHint(m, linked, isNew, unused)
		if err := h.sendTierWelcome(ctx, db, user, m, unlinked); err != nil {
			log.WithError(err).WithField("email", m.Email).Warn("failed to send tier welcome")
		}
	}

	// 2c. A membership that ended without a single payment: offer the way
	// back. Same rule as the welcome — failing to write must not fail the
	// tier sync. Not while a gift pass wins in the claims: the letter says
	// the speed is capped again, and the gift's tier is what the account has.
	if h.ns != nil && claims.PassExpiresAt(cl) == nil {
		if reason := winbackReason(m, time.Now(), h.winbackTrialEndedFrom); reason != 0 {
			if err := h.sendWinBack(user, prevTier, reason); err != nil {
				log.WithError(err).WithField("email", m.Email).Warn("failed to send winback letter")
			}
		}
	}

	// 3. The Vault balance, if Vault exists
	if err := h.updateVault(ctx, user, m.Event); err != nil {
		return err
	}

	log.WithField("email", m.Email).WithField("linked", linked).Info("user updated successfully")
	return nil
}

// userUpdatedByID handles an event that names the account by id (Friends
// Pass). pickAccount is not asked: its first step is the account linked to
// the Patreon id in the claims, and the event already says which account it
// is. The claims are refreshed with the account's email and Patreon id, the
// key Vault reads them by: with the email alone a linked recipient's balance
// would be recounted from a cached answer where the gift is still alive.
// The log carries the id and the event, never the email.
func (h *Handler) userUpdatedByID(ctx context.Context, m userUpdatedMsg) error {
	l := log.WithField("user_id", m.UserID).WithField("event", m.Event)
	id, err := uuid.FromString(m.UserID)
	if err != nil {
		l.Info("user.updated: user_id does not parse, dropped")
		return nil
	}
	db := h.pg.Get()
	user, err := models.GetUserByID(ctx, db, id)
	if err != nil {
		return err
	}
	if user == nil {
		l.Info("user.updated: no account with this id")
		return nil
	}
	cl, err := h.claims.Refresh(&claims.Request{Email: user.Email, PatreonUserID: user.PatreonUserID})
	if err != nil {
		return err
	}
	if _, err := writeRealTier(ctx, db, user, cl); err != nil {
		return err
	}
	// Greeting must not fail the sync, as with the tier welcome.
	if m.Event == "pass.redeemed" && h.ns != nil && m.PassExpiresAt != nil && m.TierName != "" {
		if err := h.sendGiftWelcome(ctx, db, user, m); err != nil {
			l.WithError(err).Warn("failed to send gift welcome")
		}
	}
	if err := h.updateVault(ctx, user, m.Event); err != nil {
		return err
	}
	l.Info("user updated successfully")
	return nil
}

// endsMembership: the event says a gift pass or a crypto period is over.
// Such an event finds the account and never makes one: GetOrCreateUser would
// bring a deleted account back.
func endsMembership(m userUpdatedMsg) bool {
	return m.Event == "pass.ended" || m.Event == "billing.expired"
}

// writeRealTier writes the claims' tier without a gift pass
// (claims.RealTierName) to "user".tier and returns the tier it replaced.
func writeRealTier(ctx context.Context, db *pg.DB, user *models.User, cl *claims.Data) (prev string, err error) {
	prev = user.Tier
	if tier := claims.RealTierName(cl); user.Tier != tier {
		user.Tier = tier
		if err := models.UpdateUserTier(ctx, db, user); err != nil {
			return prev, err
		}
	}
	return prev, nil
}

// updateVault recounts the account's Vault balance from the claims just
// refreshed. pass.redeemed creates the balance row, as the synchronous call
// after /pass/redeem does (handlers/gift): should that one have failed, the
// event is the only one left to do it. Every other event updates only a
// balance that exists.
func (h *Handler) updateVault(ctx context.Context, user *models.User, event string) error {
	if h.vault == nil {
		return nil
	}
	u := &auth.User{
		ID:            user.UserID,
		Email:         user.Email,
		PatreonUserID: user.PatreonUserID,
	}
	var err error
	if event == "pass.redeemed" {
		_, err = h.vault.UpdateUserVP(ctx, u)
	} else {
		_, err = h.vault.UpdateUserVPIfExists(ctx, u)
	}
	return err
}

// pickAccount chooses the account an event updates. The account that
// pressed "Link Patreon" for the patron in the claims (Context.PatreonUserId)
// comes first: Patreon's email may name another account or none, and must
// then neither touch the other one nor create a ghost. Without a link, the
// account is found by email and made when there is none — except on
// pass.ended and billing.expired (endsMembership), which only find it and
// return a nil account when there is none.
//
// claims-provider returns PatreonUserId only for an active member. An event
// that ends a membership (declined, former, members:delete) carries none and
// goes by email to the account with the Patreon email, even when the patron
// linked another one; the linked account's tier follows on its next page view
// (claims middleware) and its Vault points on the next `vault reap` resync
// (hourly in production). The fix is the Patreon user id in user.updated
// itself, routed here first: a webhook change, not done yet.
func pickAccount(ctx context.Context, db *pg.DB, m userUpdatedMsg, cl *claims.Data) (u *models.User, linked, isNew bool, err error) {
	if id := cl.GetContext().GetPatreonUserId(); id != "" {
		u, err = models.GetUserByLinkedPatreonID(ctx, db, id)
		if err != nil {
			return nil, false, false, err
		}
		if u != nil {
			return u, true, false, nil
		}
	}
	if endsMembership(m) {
		u, err = models.GetUserByEmail(ctx, db, m.Email)
		return u, false, false, err
	}
	u, isNew, err = models.GetOrCreateUser(ctx, db, m.Email, nil)
	return u, false, isNew, err
}

// unlinkedHint says whether the welcome tells the patron how to link Patreon
// to the account they use: a Patreon membership (crypto payments carry no
// Patreon email), not linked, on an account this event created or one with
// no trace of use — a sign the patron uses Webtor under another email.
func unlinkedHint(m userUpdatedMsg, linked, isNew, unused bool) bool {
	return m.Source == "patreon" && !linked && (isNew || unused)
}

// welcomeNeeded is the one decision worth pinning with a test: greet on the
// step from nothing/free to a paid tier, and only then. Paid-to-paid changes
// (an upgrade, or a downgrade that is still paid) are not a first welcome,
// and going free is the opposite of one.
func welcomeNeeded(prev, next string) bool {
	return freeTier(prev) && !freeTier(next)
}

func freeTier(t string) bool { return t == "" || t == "free" }

// winbackReason says whether this event ends a membership that never paid
// a cent, and how it ended; 0 when it does not. Only the end counts: the
// provider's discount codes are for people without a paid membership, and a
// declined card keeps the membership in the provider's retry state for about
// a month (median 31 days, trials of 2026-07-20..08-31).
//
//   - Trial cancelled: the trial's members:delete, which lands exactly when
//     the trial runs out (677 of 681 cancelled trials ended this way). Sent
//     only from trialEndedFrom on — zero keeps this reason off.
//   - Card declined until the provider gave up: former_patron with the last
//     charge Declined. About a quarter of such ends carry no charge status
//     and are missed rather than confused with a cancelled trial.
//
// Lifetime support must be a known 0: a publisher that does not say is
// never read as "paid nothing", and anyone who ever paid is not a new
// member the code could be for.
func winbackReason(m userUpdatedMsg, now, trialEndedFrom time.Time) notification.WinBackReason {
	if m.LifetimeSupportCents == nil || *m.LifetimeSupportCents != 0 {
		return 0
	}
	switch {
	case m.Event == "members:delete" && m.IsFreeTrial != nil && *m.IsFreeTrial:
		if trialEndedFrom.IsZero() || now.Before(trialEndedFrom) {
			return 0
		}
		return notification.WinBackTrialEnded
	case m.PatronStatus == "former_patron" && m.LastChargeStatus == "Declined":
		return notification.WinBackPaymentFailed
	}
	return 0
}

// sendWinBack writes the letter unless there is no live code or the account
// is in the control group (winbackHeldOut).
func (h *Handler) sendWinBack(user *models.User, prevTier string, reason notification.WinBackReason) error {
	w := winbackLetter(h.offers, prevTier, reason, time.Now())
	if w == nil {
		log.WithField("user_id", user.UserID).Info("winback letter not sent: no live discount code")
		return nil
	}
	if winbackHeldOut(user.UserID, h.winbackHoldout) {
		log.WithField("user_id", user.UserID).WithField("reason", reason).Info("winback letter held out: control group")
		return nil
	}
	to := notification.RecipientEmail(user.Email, user.NotificationEmail)
	return h.ns.SendWinBack(to, user.UserID, *w)
}

// winbackLetter assembles the letter from the catalog, nil when there is no
// live code. The tier is named only for a cancelled trial — the event
// arrives while the account still holds the trial's tier; a declined card
// dropped it weeks earlier. The cap is the free tier's, which the account is
// back on; the button goes to the full-price checkout of the plan the app
// sells (the promo plan: Silver monthly today), where the code is typed in.
func winbackLetter(offers *offer.Service, prevTier string, reason notification.WinBackReason, now time.Time) *notification.WinBack {
	d := offers.Discount(now)
	if d == nil {
		return nil
	}
	w := &notification.WinBack{Reason: reason, Discount: *d}
	if reason == notification.WinBackTrialEnded && !freeTier(prevTier) {
		w.Tier = prevTier
	}
	if t := offers.Catalog().TierNamed("free"); t != nil && t.DownloadRate != nil {
		w.CapMbps = *t.DownloadRate
	}
	if promo := offers.Promo(); promo != nil {
		w.CheckoutURL = offers.DiscountCheckout(promo.Tier, d)
	}
	return w
}

// winbackHeldOut puts an account in the control group of the winback
// letter, percent out of 100. The bucket is the first 28 bits
// of md5(user_id) mod 100, so the split is stable across pods, restarts and
// Patreon's retries of the same card, and can be recomputed in SQL when the
// effect is measured:
//
//	('x' || substr(md5(user_id::text), 1, 7))::bit(28)::int % 100 < percent
func winbackHeldOut(userID uuid.UUID, percent int) bool {
	sum := md5.Sum([]byte(userID.String()))
	v, err := strconv.ParseUint(hex.EncodeToString(sum[:])[:7], 16, 32)
	if err != nil {
		return false
	}
	return int(v%100) < percent
}

// welcomeBase is what the tier welcome and the gift welcome share: the
// tier's benefit lines from the catalog and the "where to start" lines for
// what the account has not done yet.
func (h *Handler) welcomeBase(ctx context.Context, db *pg.DB, user *models.User, tier string) (notification.TierWelcome, error) {
	w := notification.TierWelcome{
		Tier:         tier,
		Benefits:     donate.TierBenefits(tier, h.offers.Catalog().TierNamed(tier)),
		ShowStremio:  true,
		ShowVault:    h.vault != nil,
		ShowDiscover: true,
	}
	// Skip the lines about things the account has already done. The
	// onboarding progress query answers exactly these questions; a nil
	// result (unknown account) keeps the defaults above.
	if p, err := models.GetOnboardingProgress(ctx, db, user.UserID, h.vault != nil); err != nil {
		return w, err
	} else if p != nil {
		w.ShowStremio = !p.HasStremio
		w.ShowVault = h.vault != nil && !p.HasVault
		w.ShowDiscover = !p.HasWatchlist
	}
	return w, nil
}

func (h *Handler) sendTierWelcome(ctx context.Context, db *pg.DB, user *models.User, m userUpdatedMsg, unlinked bool) error {
	w, err := h.welcomeBase(ctx, db, user, user.Tier)
	if err != nil {
		return err
	}
	w.Billing = h.billing
	w.IsFreeTrial = m.IsFreeTrial
	w.NextCharge = parseChargeDate(m.NextChargeDate)
	if w.Billing.Provider != "" {
		w.Billing.TrialDays = h.offers.TrialDays(user.Tier)
	}
	if unlinked {
		w.Unlinked = true
		w.PatreonEmail = m.Email
	}
	to := notification.RecipientEmail(user.Email, user.NotificationEmail)
	return h.ns.SendTierWelcome(to, user.UserID, w)
}

// sendGiftWelcome greets a Friends Pass recipient. The tier is the event's
// (the gift's), not user.Tier: that is the real tier, free for most
// recipients. The letter ends at the gift's end; SendGiftWelcome drops the
// billing block and the Patreon hint.
func (h *Handler) sendGiftWelcome(ctx context.Context, db *pg.DB, user *models.User, m userUpdatedMsg) error {
	w, err := h.welcomeBase(ctx, db, user, m.TierName)
	if err != nil {
		return err
	}
	w.GiftUntil = m.PassExpiresAt
	to := notification.RecipientEmail(user.Email, user.NotificationEmail)
	return h.ns.SendGiftWelcome(to, user.UserID, w)
}

// parseChargeDate reads Patreon's next_charge_date. Patreon sends RFC 3339
// with milliseconds ("2026-09-09T00:00:00.000+00:00"); anything unparseable
// is treated as unknown rather than failing the welcome.
func parseChargeDate(raw string) *time.Time {
	if raw == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return &t
		}
	}
	return nil
}
