package offer

// VaultCTA sells the promo plan's Vault. GB 0: the size is not said.
type VaultCTA struct {
	GB        int64
	TrialDays int // > 0: the trial starts, else the price
	Amount    string
	// URL has no language prefix; Target is trial or donate.
	URL, Tier, From, Target string
	// Line: the page's own button works, so this one is an outline, no fill.
	Line bool
}

// VaultCTAOf is nil when the promo plan has no Vault. vp is the torrent's size
// in points, 0: none in particular. A Vault that does not hold it, or has no
// limit to name, is sold without its size.
func VaultCTAOf(promo *Offer, former bool, from string, vp float64) *VaultCTA {
	if promo == nil || !promo.HasVault {
		return nil
	}
	c := &VaultCTA{URL: "/donate", Tier: promo.Tier, From: from, Target: "donate"}
	switch {
	case promo.VaultPoints == 0 || vp > float64(promo.VaultPoints):
	case StartsTrial(promo) && !former:
		c.GB, c.TrialDays, c.URL, c.Target = promo.VaultPoints, promo.TrialDays, TrialPath(from), "trial"
	case promo.MonthlyUSD != "":
		c.GB, c.Amount = promo.VaultPoints, promo.MonthlyUSD
	}
	return c
}

// VaultCTA is VaultCTAOf on the promo plan as this render sees it; line: see
// the field. Template usage:
//
//	{{ with vaultCTA (hadTrial $.Claims) "vault-page" 0 true }}…{{ end }}
func (h *Helper) VaultCTA(former bool, from string, vp float64, line bool) *VaultCTA {
	c := VaultCTAOf(h.s.Promo(), former, from, vp)
	if c != nil {
		c.Line = line
	}
	return c
}
