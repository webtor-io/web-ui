package template_test

import (
	"bytes"
	"context"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	cp "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/web"
)

type saleCatalog struct{ c *payments.Catalog }

func (s saleCatalog) Catalog(context.Context) (*payments.Catalog, error) { return s.c, nil }

// The sale as production runs it: no code, 40% off the first year.
var (
	saleEnd  = time.Date(2027, 1, 9, 18, 0, 0, 0, time.UTC)
	saleRow  = payments.Discount{PercentOff: 40, PeriodDays: 365, ExpiresAt: saleEnd}
	saleNow  = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	freeTier = &claims.Data{Context: &cp.Context{Tier: &cp.Tier{Id: 0, Name: "free"}}}
)

// renderSaleBanner renders partials/sale_banner.html the way main.html does —
// with the bare *web.Context — over the real locales, the real isPaid and
// localTimeHTML, and saleOffer read through the offers service at saleNow.
func renderSaleBanner(t *testing.T, lang string, c *claims.Data, ds ...payments.Discount) string {
	t.Helper()
	return renderSaleBannerIn(t, &web.Context{Lang: lang, Claims: c}, ds...)
}

func renderSaleBannerIn(t *testing.T, ctx *web.Context, ds ...payments.Discount) string {
	t.Helper()
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { locales.Close() })
	h := i18n.NewHelper(i18n.New(locales.FS()))
	// A checkout: only the provider's applies the sale (offer.Service.Sale).
	checkout := func(string, int, bool) string { return "https://checkout.example/" }
	offers := offer.New(saleCatalog{&payments.Catalog{Discounts: ds}}, checkout)
	offers.Refresh(context.Background())
	wh := &web.Helper{}
	tpl, err := template.New("sale_banner.html").Funcs(template.FuncMap{
		"t":             h.T,
		"tpHTML":        h.TpHTML,
		"langPath":      i18n.LangPath,
		"asset":         func(p string) template.HTML { return template.HTML("[asset:" + p + "]") },
		"isPaid":        wh.IsPaid,
		"localTimeHTML": wh.LocalTimeHTML,
		"saleOffer":     func() *payments.Discount { return offers.Sale(saleNow) },
	}).ParseFiles("../../templates/partials/sale_banner.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "sale_banner", ctx); err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := buf.String()
	for _, bad := range []string{"<no value>", "sale.banner", "{{"} {
		if strings.Contains(out, bad) {
			t.Errorf("%s: output has %q:\n%s", ctx.Lang, bad, out)
		}
	}
	return out
}

func TestSaleBannerShownToFree(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	for _, lang := range i18n.SupportedLangs {
		out := renderSaleBanner(t, lang, freeTier, saleRow)
		for _, want := range []string{
			`id="sale-banner"`,
			"40",
			`<time datetime="2027-01-09T18:00:00Z" data-localize-date="datetime"`,
			`href="` + i18n.LangPath(lang, "/donate") + `"`,
			`data-umami-impression="sale-shown"`,
			`data-umami-event="sale-click"`,
			`data-umami-event="sale-dismiss"`,
			"data-promo-dismiss",
			`aria-label="` + template.HTMLEscapeString(h.T(lang, "sale.banner.dismiss")) + `"`,
			"[asset:sale/banner.js]",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %s:\n%s", lang, want, out)
			}
		}
		// The asset script runs with its parent as this (lib/av.js), so it
		// sits inside the strip; the pre-hide script comes right after it.
		asset, end, hide := strings.Index(out, "[asset:sale/banner.js]"), strings.LastIndex(out, "</div>"), strings.Index(out, "localStorage.getItem")
		if asset < 0 || hide < 0 || asset > end || hide < end {
			t.Errorf("%s: the asset script not inside the strip, or no pre-hide script after it:\n%s", lang, out)
		}
	}
}

// The provider gives the sale to new paying members only: a trialist, a
// Friends Pass recipient and a paying member (claims tier ≠ 0 for all three)
// see no strip, and neither does a viewer whose claims are unknown.
func TestSaleBannerHiddenForPaidTiers(t *testing.T) {
	paid := &claims.Data{Context: &cp.Context{Tier: &cp.Tier{Id: 2, Name: "silver"}}}
	for name, c := range map[string]*claims.Data{"tier 2": paid, "no claims": nil} {
		if out := renderSaleBanner(t, "en", c, saleRow); strings.Contains(out, "sale-banner") {
			t.Errorf("%s: a strip:\n%s", name, out)
		}
	}
}

// The expired-session interstitial renders a signed-in viewer as anonymous
// until it reloads into the real page (web.Context.SessionRefresh), so a
// paying member would see the strip there: none on it, as no "Donate" in
// its navbar.
func TestSaleBannerNotOnSessionRefresh(t *testing.T) {
	out := renderSaleBannerIn(t, &web.Context{Lang: "en", Claims: freeTier, SessionRefresh: true}, saleRow)
	if strings.Contains(out, "sale-banner") {
		t.Errorf("a strip on the interstitial:\n%s", out)
	}
}

func TestSaleBannerNoSale(t *testing.T) {
	expired := saleRow
	expired.ExpiresAt = saleNow
	for name, ds := range map[string][]payments.Discount{
		"no discounts": nil,
		"a code row":   {{Code: "SAMPLE50", PercentOff: 50, PeriodDays: 365, ExpiresAt: saleEnd}},
		"expired":      {expired},
		"first month":  {{PercentOff: 40, PeriodDays: 30, ExpiresAt: saleEnd}},
	} {
		if out := renderSaleBanner(t, "en", freeTier, ds...); strings.TrimSpace(out) != "" {
			t.Errorf("%s: %q", name, out)
		}
	}
}

// A tap anywhere on the strip opens /donate: the link's ::after fills the
// strip (#sale-banner is the nearest positioned box), and the × sits above
// it at the right edge, so it still dismisses.
func TestSaleBannerWholeStripLinks(t *testing.T) {
	out := renderSaleBanner(t, "en", freeTier, saleRow)
	for _, want := range []string{
		`class="link link-hover font-medium after:absolute after:inset-0" data-umami-event="sale-click"`,
		`absolute right-2 top-1/2 -translate-y-1/2 z-10" aria-label=`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s:\n%s", want, out)
		}
	}
	// Nothing positioned between the strip and the link, or ::after would
	// cover that box instead of the strip.
	inner := out[strings.Index(out, `id="sale-banner"`):strings.Index(out, `data-umami-event="sale-click"`)]
	if strings.Count(inner, "relative") != 1 || strings.Contains(inner, "absolute right") {
		t.Errorf("a positioned box between the strip and its link:\n%s", inner)
	}
}

// Dismissed until this sale ends: the key carries its end, so the next sale
// (another expires_at) shows again.
func TestSaleBannerDismissKey(t *testing.T) {
	out := renderSaleBanner(t, "en", freeTier, saleRow)
	if !strings.Contains(out, `data-dismiss-key="sale-dismissed-1799517600"`) {
		t.Errorf("no dismiss key:\n%s", out)
	}
}

func TestSaleBannerRussian(t *testing.T) {
	out := renderSaleBanner(t, "ru", freeTier, saleRow)
	for _, want := range []string{"Скидка 40", "на первый год"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
}

// The strip lives outside #main, so only an update key draws it again on an
// async navigation. Without one it kept what the entry page drew: a member
// who signed in (the sign-in pages render before the session exists, then go
// on by an async click) kept the strip, a language switch left it in the old
// language with the old /donate, and it outlived the sale. Every key #main
// asks the server for is swapped in by layout.js.
func TestSaleBannerFollowsAsyncNavigation(t *testing.T) {
	layout, err := os.ReadFile("../../templates/layouts/main.html")
	if err != nil {
		t.Fatal(err)
	}
	js, err := os.ReadFile("../../assets/src/js/app/layout.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(layout), `<div id="sale-strip">{{ template "sale_banner" $ }}</div>`) {
		t.Error("the strip is not in its slot #sale-strip")
	}
	main := regexp.MustCompile(`<main id="main"[^>]*>`).FindString(string(layout))
	if !strings.Contains(main, "data-async-update-salebanner=\"{{`{{ template \"sale_banner\" . }}`}}\"") {
		t.Errorf("#main does not ask for the strip: %s", main)
	}
	if !strings.Contains(string(js), "getElementById('sale-strip')") {
		t.Error("layout.js does not swap the strip into #sale-strip")
	}
	for _, m := range regexp.MustCompile(`data-async-update-([a-z]+)=`).FindAllStringSubmatch(main, -1) {
		if !strings.Contains(string(js), "key === '"+m[1]+"'") {
			t.Errorf("layout.js does not handle the update key %q", m[1])
		}
	}
}
