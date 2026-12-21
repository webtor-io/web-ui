package profile

import (
	"html/template"

	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/web"
)

// TierPeriod is the line under the tier name: the next charge, the end of
// access, or that a manual tier has none. Key is "profile.period."+state (or
// profile.period.perpetual), AtHTML the moment as a <time> tag that the
// browser rewrites into its own zone (web.LocalTimeHTML); empty without one.
type TierPeriod struct {
	Key    string
	AtHTML template.HTML
}

// Declined is the "payment declined" notice on a patron's free card.
// Charge (renewal|first) goes only to Umami and the log: the text is one.
type Declined struct {
	Charge string
}

// tierCard turns the claims answer into the tier card's period line, the
// declined notice and BillingElsewhere. claims-provider checks every date
// and condition; this only maps what it sent. An answer without the fields
// (an older provider, no provider) gives nil, nil, false: the card as before.
//
//   - the pass gave the tier → no period line (the gift branch shows its end);
//   - a period line only for a known state with a moment; any other state,
//     including one a newer provider adds, means no line;
//   - a manual tier without an end (source manual, no state, no moment) says
//     it has no end date; a Patreon period without an honest date says nothing;
//   - BillingElsewhere: the tier is paid outside Patreon (a known source and
//     no patreon.member row), so the "billed through Patreon" block hides;
//   - Declined only on a free tier and only where there is a page to fix the
//     payment on (manageURL): without it the notice would have no button.
func tierCard(cl *claims.Data, manageURL string) (tp *TierPeriod, dec *Declined, elsewhere bool) {
	ctx := cl.GetContext()
	if p := ctx.GetTierPeriod(); p != nil {
		elsewhere = p.GetSource() != "" && !p.GetPatreonMember()
		switch st := p.GetState(); st {
		case "renewing", "cancelled", "trial", "prepaid", "fixed":
			// AsTime only on a set Timestamp: on nil it gives 1970.
			if at := p.GetAt(); at != nil && claims.PassExpiresAt(cl) == nil {
				// The charge date goes without the time, every end of access with it.
				tp = &TierPeriod{Key: "profile.period." + st, AtHTML: web.LocalTimeHTML(at.AsTime(), st != "renewing")}
			}
		case "":
			if p.GetSource() == "manual" && p.GetAt() == nil && claims.PassExpiresAt(cl) == nil {
				tp = &TierPeriod{Key: "profile.period.perpetual"}
			}
		}
	}
	if d := ctx.GetPaymentDeclined(); d != nil && ctx.GetTier().GetId() == 0 && manageURL != "" {
		dec = &Declined{Charge: d.GetCharge()}
	}
	return tp, dec, elsewhere
}
