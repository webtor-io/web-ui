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
	over := func(c *StremioCTA) *StremioCTA { c.Over = true; return c }
	for name, c := range map[string]struct {
		promo  *Offer
		former bool
		over   bool
		want   *StremioCTA
	}{
		"the trial":                    {promo(7, "5"), false, false, trial(7)},
		"the catalog's days":           {promo(14, ""), false, false, trial(14)},
		"had a trial":                  {promo(7, "5"), true, false, donate("5")},
		"had a trial, no price":        {promo(7, ""), true, false, donate("")},
		"the plan has no trial":        {promo(0, "5"), false, false, donate("5")},
		"the title is over":            {promo(7, "5"), false, true, over(trial(7))},
		"over, had a trial":            {promo(7, "5"), true, true, over(donate("5"))},
		"nothing on sale, not a panic": {nil, true, true, nil},
	} {
		if got := StremioCTAOf(c.promo, c.former, FromStremioProfile, c.over); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}

	if got := NewHelper(loaded(prodCatalog(), checkoutAll), nil).StremioCTA(false, FromDownloadTV, false); got == nil || got.URL != "/trial?from=download-tv" {
		t.Errorf("the helper: %+v", got)
	}
	if got := NewHelper(New(nil, nil), nil).StremioCTA(false, FromDownloadTV, false); got != nil {
		t.Errorf("no catalog: %+v, want nil", got)
	}
}
