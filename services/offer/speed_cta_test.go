package offer

import (
	"reflect"
	"testing"
)

// What the button says and where it leads: the speed and the trial, the speed
// and the price, or neither.
func TestSpeedCTA(t *testing.T) {
	promo := func(edit func(*Offer)) *Offer {
		o := &Offer{Tier: "silver", PeriodDays: 30, RateMbps: 50, MonthlyUSD: "5", TrialDays: 7, URL: "https://checkout.example/silver"}
		if edit != nil {
			edit(o)
		}
		return o
	}
	cta := func(mbps, days int, amount, url, target string) *SpeedCTA {
		return &SpeedCTA{Mbps: mbps, TrialDays: days, Amount: amount, URL: url, From: FromGrace, Target: target}
	}
	const trial, checkout, donate = "/ru/trial?from=grace", "https://checkout.example/silver", "/ru/donate"
	for name, c := range map[string]struct {
		promo  *Offer
		former bool
		want   *SpeedCTA
	}{
		"the trial":                    {promo(nil), false, cta(50, 7, "", trial, "trial")},
		"the catalog's numbers":        {promo(func(o *Offer) { o.RateMbps, o.TrialDays = 100, 14 }), false, cta(100, 14, "", trial, "trial")},
		"a trial, no monthly price":    {promo(func(o *Offer) { o.MonthlyUSD = "" }), false, cta(50, 7, "", trial, "trial")},
		"a trial, no limit":            {promo(func(o *Offer) { o.RateMbps = 0 }), false, cta(0, 0, "", trial, "trial")},
		"had a trial":                  {promo(nil), true, cta(50, 0, "5", donate, "donate")},
		"had a trial, no price":        {promo(func(o *Offer) { o.MonthlyUSD = "" }), true, cta(0, 0, "", donate, "donate")},
		"had a trial, no limit":        {promo(func(o *Offer) { o.RateMbps = 0 }), true, cta(0, 0, "", donate, "donate")},
		"the plan has no trial":        {promo(func(o *Offer) { o.TrialDays = 0 }), false, cta(50, 0, "5", checkout, "checkout")},
		"no trial, had one before":     {promo(func(o *Offer) { o.TrialDays = 0 }), true, cta(50, 0, "5", donate, "donate")},
		"no trial, no checkout":        {promo(func(o *Offer) { o.TrialDays, o.URL = 0, "" }), false, cta(50, 0, "5", donate, "donate")},
		"nothing on sale, not a panic": {nil, false, nil},
	} {
		if got, err := SpeedCTAOf(c.promo, "ru", c.former, FromGrace, false); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, c.want)
		}
		if got, err := SpeedCTAOf(c.promo, "ru", c.former, "a typo", false); err == nil || got != nil {
			t.Errorf("%s: %+v for an unknown surface, want an error", name, got)
		}
	}

	h := NewHelper(loaded(prodCatalog(), checkoutAll), nil)
	if got, err := h.SpeedCTA("en", false, FromDownloadWatch, true); err != nil || got == nil || !got.Line || got.URL != "/trial?from=download-watch" {
		t.Errorf("the helper: %+v, %v", got, err)
	}
	if got, err := NewHelper(New(nil, nil), nil).SpeedCTA("en", false, FromGrace, true); err != nil || got != nil {
		t.Errorf("no catalog: %+v, %v; want nil", got, err)
	}
}
