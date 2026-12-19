package gift

import (
	"context"
	"html/template"
	"time"

	log "github.com/sirupsen/logrus"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

// What the claims say about a gift. None of it is gated by FRIENDS_PASS: a
// gift redeemed where the flag is on shows wherever the claims carry it.

const (
	endingWindow = 72 * time.Hour      // the strip before the gift ends
	endedWindow  = 14 * 24 * time.Hour // the strip after it ended
)

// GiftRecipient is the gift branch of the tier card.
type GiftRecipient struct {
	Tier      string        // the gift's tier, display name
	UntilHTML template.HTML // when the gift ends, date and time
	// Paying: the recipient pays for a tier (lower than the gift's), so the
	// billing block stays under the branch.
	Paying bool
	// RealFree: without the gift the account is free.
	RealFree bool
	// VaultSaved: what the recipient keeps in Vault, nil for nothing or
	// without Vault. Set by the profile, which has the pledges.
	VaultSaved *vault.VaultSaved
}

// RecipientFor is the gift branch, nil when no pass gave this answer's tier.
func RecipientFor(d *claims.Data) *GiftRecipient {
	exp := claims.PassExpiresAt(d)
	if exp == nil {
		return nil
	}
	rt := claims.RealTierName(d)
	return &GiftRecipient{
		Tier:      offer.DisplayTierName(d.GetContext().GetTier().GetName()),
		UntilHTML: web.LocalTimeHTML(*exp, true),
		Paying:    claims.PaidTierID(d) > 0,
		RealFree:  rt == "" || rt == "free",
	}
}

// EndNotice is the gift's end strip: the gift ends soon (Tier, AtHTML) or
// ended (Ended; the tier is not named).
type EndNotice struct {
	Ended  bool
	Tier   string
	AtHTML template.HTML
}

// EndNoticeFor is the strip to show at now, nil for none: within 72 h before
// the gift ends, unless the recipient pays for a tier, and within 14 days
// after it ended.
func EndNoticeFor(d *claims.Data, now time.Time) *EndNotice {
	if exp := claims.PassExpiresAt(d); exp != nil {
		if left := exp.Sub(now); left > 0 && left <= endingWindow && claims.PaidTierID(d) == 0 {
			return &EndNotice{
				Tier:   offer.DisplayTierName(d.GetContext().GetTier().GetName()),
				AtHTML: web.LocalTimeHTML(*exp, true),
			}
		}
		return nil
	}
	if ended := claims.PassEndedAt(d); ended != nil && now.Sub(*ended) <= endedWindow {
		return &EndNotice{Ended: true}
	}
	return nil
}

// Announce is "you can now give your friends N <unit> of <Tier>", from the
// catalog's current gift.
type Announce struct {
	Tier, Unit string
	N          int
}

// Announce is the announce for a member who really pays for Silver or Gold,
// not below the gift's tier; nil without Giving or a catalog with
// friends_pass.
func (g *Gifts) Announce(d *claims.Data) *Announce {
	cat, fp := g.catalog()
	if fp == nil {
		return nil
	}
	paid := int(claims.PaidTierID(d))
	t := cat.Tier(paid)
	if t == nil || (t.Name != "silver" && t.Name != "gold") || paid < fp.TierID {
		return nil
	}
	unit, n := offer.PassTerm(fp.Days)
	return &Announce{Tier: offer.DisplayTierName(fp.TierName), Unit: unit, N: n}
}

// Helper exposes gifts to templates: giftAnnounce, giftStrip,
// giftVaultSaved.
type Helper struct {
	g  *Gifts
	pg *cs.PG
}

func NewHelper(g *Gifts, pg *cs.PG) *Helper { return &Helper{g: g, pg: pg} }

// GiftAnnounce: {{ with giftAnnounce $.Claims }}…{{ end }}
func (h *Helper) GiftAnnounce(d *claims.Data) *Announce { return h.g.Announce(d) }

// GiftStrip: {{ with giftStrip $.Claims }}…{{ end }}
func (h *Helper) GiftStrip(d *claims.Data) *EndNotice { return EndNoticeFor(d, h.g.now()) }

// GiftVaultSaved is the Vault line of the gift's end strip:
// {{ with giftVaultSaved $.User }}…{{ end }}, called only where the strip is
// due. Read only; nil for an anonymous visitor, without Vault, or when the
// read fails: the strip then goes without it.
func (h *Helper) GiftVaultSaved(u *auth.User) *vault.VaultSaved {
	if u == nil || !u.HasAuth() || h.g.vault == nil {
		return nil
	}
	db := h.pg.Get()
	if db == nil {
		return nil
	}
	// A template func has no request context.
	ctx, cancel := context.WithTimeout(context.Background(), renderTimeout)
	defer cancel()
	s, err := vault.LoadSaved(ctx, db, u.ID, h.g.vault.GetExpirePeriod())
	if err != nil {
		log.WithError(err).WithField("user_id", u.ID).Warn("gift end strip: vault read failed")
		return nil
	}
	return s
}
