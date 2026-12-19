package notification

import (
	"time"

	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/vault"
)

const (
	passEndingKey      = "pass-ending"
	passEndingTemplate = "pass-ending.html"
)

// PassEndingLetter is what the letter before a Friends Pass gift ends says:
// the gift and its end from the webhook's list, the rest from this run.
type PassEndingLetter struct {
	Tier      string    // the gift's tier (tier_name of /pass/ending)
	ExpiresAt time.Time // pass_expires_at
	// FreeRateMbps is the free cap the account goes back to (the catalog's),
	// 0 leaves the speed out of the sentence.
	FreeRateMbps int
	// Promo is the plan in-app offers sell; its trial is offered only when
	// the checkout can start it (offer.StartsTrial). nil: no catalog, the
	// letter links /donate.
	Promo *offer.Offer
	// Vault is what the recipient has saved there, nil for nothing.
	Vault *vault.VaultSaved
}

// SendPassEnding tells a Friends Pass recipient, a few days ahead, that the
// gift ends: what stops working, how to keep the plan, and what happens to
// their files and Vault. Once per account, ever (sendOnce, migration 82): the
// daily run sees a pass on three runs, the first one mails, and a letter
// whose send failed is not tried again -- its entry is in the feed. written:
// this call wrote the entry; false when an earlier one owns the letter.
func (s *Service) SendPassEnding(to string, userID uuid.UUID, l PassEndingLetter) (written bool, err error) {
	return s.sendOnce(to, userID, passEndingKey, passEndingTemplate, func(lang string) (string, any) {
		return s.passEndingSubject(lang, l), s.passEndingData(l)
	})
}

// PreviewPassEnding renders the letter as it would go on the wire, without
// journaling or sending it -- for the dev-only preview route. Returns
// subject and HTML.
func (s *Service) PreviewPassEnding(lang string, l PassEndingLetter) (string, string, error) {
	body, err := s.render(passEndingTemplate, lang, s.passEndingData(l))
	if err != nil {
		return "", "", err
	}
	letter, err := s.wrapEmail(body, lang)
	if err != nil {
		return "", "", err
	}
	return s.passEndingSubject(lang, l), letter, nil
}

func (s *Service) passEndingSubject(lang string, l PassEndingLetter) string {
	return s.T(lang, "email.passEnding.subject", "Tier", offer.DisplayTierName(l.Tier))
}

func (s *Service) passEndingData(l PassEndingLetter) map[string]any {
	const campaign = "pass-ending"
	d := map[string]any{
		// The gift's tier by its brand, as in the gift's welcome: the
		// recipient is not a backer.
		"Tier":       offer.DisplayTierName(l.Tier),
		"Date":       giftUntil(&l.ExpiresAt),
		"FreeRate":   l.FreeRateMbps,
		"DonateURL":  withUTM(s.domain+"/donate", campaign),
		"SupportURL": withUTM(s.domain+"/support", campaign),
		"Vault":      l.Vault,
	}
	if offer.StartsTrial(l.Promo) {
		// /trial redirects on the server, so the utm never reaches Umami;
		// the surface in ?from= is what tells the letter from the strip.
		d["TrialURL"] = withUTM(s.domain+offer.TrialPath(offer.FromPassEndingEmail), campaign)
		d["TrialDays"] = l.Promo.TrialDays
		d["PromoTier"] = offer.DisplayTierName(l.Promo.Tier)
	}
	return d
}
