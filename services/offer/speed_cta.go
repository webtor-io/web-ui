package offer

import "github.com/webtor-io/web-ui/services/i18n"

// SpeedCTA sells the promo plan's speed. Mbps 0: neither it nor the term is
// said, and the button names only the plan.
type SpeedCTA struct {
	Mbps      int
	TrialDays int // > 0: the trial starts, else the price
	Amount    string
	// URL is the whole link; Target is trial, checkout or donate.
	URL, From, Target string
	// Line: the page's own button works, so this one is an outline, no fill.
	Line bool
}

// SpeedCTAOf is nil when nothing is on sale. The trial goes through /trial, a
// plan without one to its checkout; former has spent the trial and picks a
// plan on /donate. An unknown from is an error, as in TrialURL.
func SpeedCTAOf(promo *Offer, lang string, former bool, from string, line bool) (*SpeedCTA, error) {
	trial, err := TrialURL(lang, from, promo)
	if err != nil || promo == nil {
		return nil, err
	}
	c := &SpeedCTA{URL: i18n.LangPath(lang, "/donate"), From: from, Target: "donate", Line: line}
	switch {
	case former:
	case trial != "":
		c.URL, c.Target = trial, "trial"
	case promo.URL != "":
		c.URL, c.Target = promo.URL, "checkout"
	}
	switch {
	case promo.RateMbps == 0:
	case c.Target == "trial":
		c.Mbps, c.TrialDays = promo.RateMbps, promo.TrialDays
	case promo.MonthlyUSD != "":
		c.Mbps, c.Amount = promo.RateMbps, promo.MonthlyUSD
	}
	return c, nil
}

// SpeedCTA is SpeedCTAOf on the promo plan as this render sees it. Template
// usage:
//
//	{{ template "offer/speed-cta" withContext $ (speedCTA $.Lang (hadTrial $.Claims) "grace" true) }}
func (h *Helper) SpeedCTA(lang string, former bool, from string, line bool) (*SpeedCTA, error) {
	return SpeedCTAOf(h.s.Promo(), lang, former, from, line)
}
