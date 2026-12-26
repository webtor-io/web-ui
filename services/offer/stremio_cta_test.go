package offer

import (
	"reflect"
	"testing"
)

// What the button says and where it leads: the trial, the price, or neither.
func TestStremioCTA(t *testing.T) {
	promo := func(days int, usd string) *Offer {
		return &Offer{Tier: "silver", PeriodDays: 30, MonthlyUSD: usd, TrialDays: days, URL: "https://checkout.example/silver"}
	}
	trial := func(days int) *StremioCTA {
		return &StremioCTA{TrialDays: days, URL: "/trial?from=stremio-profile", Target: "trial"}
	}
	donate := func(usd string) *StremioCTA { return &StremioCTA{Amount: usd, URL: "/donate", Target: "donate"} }
	for name, c := range map[string]struct {
		promo  *Offer
		former bool
		want   *StremioCTA
	}{
		"the trial":                    {promo(7, "5"), false, trial(7)},
		"the catalog's days":           {promo(14, ""), false, trial(14)},
		"had a trial":                  {promo(7, "5"), true, donate("5")},
		"had a trial, no price":        {promo(7, ""), true, donate("")},
		"the plan has no trial":        {promo(0, "5"), false, donate("5")},
		"nothing on sale, not a panic": {nil, true, nil},
	} {
		if got := StremioCTAOf(c.promo, c.former); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}

	if got := NewHelper(loaded(prodCatalog(), checkoutAll), nil).StremioCTA(false); got == nil || got.Target != "trial" {
		t.Errorf("the helper: %+v", got)
	}
	if got := NewHelper(New(nil, nil), nil).StremioCTA(false); got != nil {
		t.Errorf("no catalog: %+v, want nil", got)
	}
}
