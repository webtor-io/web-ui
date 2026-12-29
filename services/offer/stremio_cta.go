package offer

// StremioCTA sells the promo plan beside a title to try in Stremio: with it any
// title plays there. No days and no amount: the button names only the plan.
type StremioCTA struct {
	TrialDays int // > 0: the trial starts, else the price
	Amount    string
	// URL has no language prefix; Target is trial or donate.
	URL, Target string
	Over        bool // the title on trial has been watched: go on, not start
}

// StremioCTAOf is nil when nothing is on sale. former has spent the plan's
// trial; from is the surface, one of TrialFroms.
func StremioCTAOf(promo *Offer, former bool, from string, over bool) *StremioCTA {
	switch {
	case promo == nil:
		return nil
	case StartsTrial(promo) && !former:
		return &StremioCTA{TrialDays: promo.TrialDays, URL: TrialPath(from), Target: "trial", Over: over}
	}
	return &StremioCTA{Amount: promo.MonthlyUSD, URL: "/donate", Target: "donate", Over: over}
}

// StremioCTA is StremioCTAOf on the promo plan as this render sees it. Template
// usage:
//
//	{{ with stremioCTA (hadTrial $.Claims) "stremio-profile" $over }}…{{ end }}
func (h *Helper) StremioCTA(former bool, from string, over bool) *StremioCTA {
	return StremioCTAOf(h.s.Promo(), former, from, over)
}
