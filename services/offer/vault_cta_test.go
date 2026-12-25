package offer

import (
	"reflect"
	"testing"
)

// What the button says and where it leads: the size and the trial, the size
// and the price, or neither.
func TestVaultCTA(t *testing.T) {
	promo := func(edit func(*Offer)) *Offer {
		o := &Offer{Tier: "silver", PeriodDays: 30, VaultPoints: 50, HasVault: true, MonthlyUSD: "5", TrialDays: 7, URL: "u"}
		if edit != nil {
			edit(o)
		}
		return o
	}
	trial := func(gb int64) *VaultCTA {
		return &VaultCTA{GB: gb, TrialDays: 7, URL: "/trial?from=vault-window", Tier: "silver", From: FromVaultWindow, Target: "trial"}
	}
	price := &VaultCTA{GB: 50, Amount: "5", URL: "/donate", Tier: "silver", From: FromVaultWindow, Target: "donate"}
	bare := &VaultCTA{URL: "/donate", Tier: "silver", From: FromVaultWindow, Target: "donate"}
	for name, c := range map[string]struct {
		promo  *Offer
		former bool
		vp     float64
		want   *VaultCTA
	}{
		"the trial":                    {promo(nil), false, 0, trial(50)},
		"a larger Vault":               {promo(func(o *Offer) { o.VaultPoints = 250 }), false, 60, trial(250)},
		"holds it exactly":             {promo(nil), false, 50, trial(50)},
		"does not hold it":             {promo(nil), false, 50.01, bare},
		"60 GB at 50, had a trial":     {promo(nil), true, 60, bare},
		"had a trial":                  {promo(nil), true, 0, price},
		"the plan has no trial":        {promo(func(o *Offer) { o.TrialDays = 0 }), false, 0, price},
		"no trial, no monthly price":   {promo(func(o *Offer) { o.TrialDays, o.MonthlyUSD = 0, "" }), false, 0, bare},
		"a trial, no monthly price":    {promo(func(o *Offer) { o.MonthlyUSD = "" }), false, 0, trial(50)},
		"had a trial, no price":        {promo(func(o *Offer) { o.MonthlyUSD = "" }), true, 0, bare},
		"unlimited":                    {promo(func(o *Offer) { o.VaultPoints = 0 }), false, 0, bare},
		"the plan has no Vault":        {promo(func(o *Offer) { o.VaultPoints, o.HasVault = 0, false }), false, 0, nil},
		"nothing on sale, not a panic": {nil, false, 0, nil},
	} {
		if got := VaultCTAOf(c.promo, c.former, FromVaultWindow, c.vp); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}

	h := NewHelper(loaded(prodCatalog(), checkoutAll), nil)
	if got := h.VaultCTA(false, FromVaultPage, 0, true); got == nil || !got.Line || got.GB != 250 || got.URL != "/trial?from=vault-page" {
		t.Errorf("the helper: %+v", got)
	}
	if got := NewHelper(New(nil, nil), nil).VaultCTA(false, FromVaultPage, 0, true); got != nil {
		t.Errorf("no catalog: %+v, want nil", got)
	}
}
