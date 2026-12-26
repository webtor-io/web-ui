package offer

// StremioCTA sells the promo plan beside a title to try in Stremio: with it any
// title plays there. No days and no amount: the button names only the plan.
type StremioCTA struct {
	TrialDays int // > 0: the trial starts, else the price
	Amount    string
	// URL has no language prefix; Target is trial or donate.
	URL, Target string
}

// StremioCTAOf is nil when nothing is on sale. former has spent the trial.
func StremioCTAOf(promo *Offer, former bool) *StremioCTA {
	switch {
	case promo == nil:
		return nil
	case StartsTrial(promo) && !former:
		return &StremioCTA{TrialDays: promo.TrialDays, URL: TrialPath(FromStremioProfile), Target: "trial"}
	}
	return &StremioCTA{Amount: promo.MonthlyUSD, URL: "/donate", Target: "donate"}
}

// StremioCTA is StremioCTAOf on the promo plan as this render sees it. Template
// usage:
//
//	{{ with stremioCTA (hadTrial $.Claims) }}…{{ end }}
func (h *Helper) StremioCTA(former bool) *StremioCTA {
	return StremioCTAOf(h.s.Promo(), former)
}
