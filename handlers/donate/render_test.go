package donate

import (
	"bytes"
	"context"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
	cp "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/offer/offertest"
	np "github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/web"
)

type catalogSource struct{ c *np.Catalog }

func (s catalogSource) Catalog(context.Context) (*np.Catalog, error) { return s.c, nil }

// renderDonate renders donate/index.html the way the page does: the cards
// from buildCards over cat, the promo offer from the offers service over
// offerCat (the same catalog in production, read through its own cache).
func renderDonate(t *testing.T, lang string, cat, offerCat *np.Catalog, patreonOn bool) string {
	t.Helper()
	return renderDonateAs(t, lang, cat, offerCat, patreonOn, false, &auth.User{}, "")
}

// renderDonateAs renders as viewer u with the claims tier, the link offered
// or not.
func renderDonateAs(t *testing.T, lang string, cat, offerCat *np.Catalog, patreonOn, linkOn bool, u *auth.User, tier string) string {
	t.Helper()
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { locales.Close() })
	h := i18n.NewHelper(i18n.New(locales.FS()))
	var src offer.Source
	if offerCat != nil {
		src = catalogSource{offerCat}
	}
	var checkout offer.Checkout
	if patreonOn {
		checkout = patreonCheckout
	}
	offers := offer.New(src, checkout)
	offers.Refresh(context.Background())
	oh := offer.NewHelper(offers, nil)
	tpl, err := template.New("index.html").Funcs(template.FuncMap{
		"t":             h.T,
		"tp":            h.Tp,
		"tpHTML":        h.TpHTML,
		"localTimeHTML": web.LocalTimeHTML,
		"tn":            h.Tn,
		"langPath":      i18n.LangPath,
		"asset":         func(string) template.HTML { return "" },
		"promoOffer":    oh.PromoOffer,
		"trialURL":      oh.TrialURL,
		"hasAuth":       func(u *auth.User) bool { return u != nil && u.HasAuth() },
		"tierName":      func(c *claims.Data) string { return c.Context.Tier.Name },
	}).ParseFiles("../../templates/views/donate/index.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var buf bytes.Buffer
	d := buildCards(cat, patreonOn, true, today)
	d.PatreonLinkEnabled = linkOn
	data := struct {
		Lang, CSRF, ErrKey string
		Data               *donateData
		User               *auth.User
		Claims             *claims.Data
	}{Lang: lang, Data: d, User: u, Claims: &claims.Data{}}
	data.Claims.Context = &cp.Context{Tier: &cp.Tier{Name: tier}}
	if err := tpl.ExecuteTemplate(&buf, "main", data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	return buf.String()
}

type donateLink struct{ event, tier, cadence, href string }

func donateLinks(out string) []donateLink {
	var ls []donateLink
	for _, c := range offertest.Links(out) {
		ls = append(ls, donateLink{c.Event, c.Attrs["data-umami-event-tier"], c.Attrs["data-umami-event-cadence"], c.Href})
	}
	return ls
}

// The promo plan's trial starts through /trial on /donate too — the plaque
// and the promo card's monthly Join, which on Patreon is the same trial
// checkout. Every other link names a particular plan and stays direct.
func TestDonateStartsThePromoTrialThroughTrial(t *testing.T) {
	cat := catalog(prodPrices()...)
	for _, lang := range []string{"en", "ru"} {
		trial := i18n.LangPath(lang, "/trial") + "?from=donate"
		want := map[donateLink]bool{
			{"donate-patreon-join", "silver", "1", trial}:                                  true,
			{"donate-trial-plaque", "", "", trial}:                                         true,
			{"donate-patreon-join", "silver", "12", patreonCheckout("silver", 365, false)}: true,
			{"donate-patreon-join", "bronze", "1", patreonCheckout("bronze", 30, false)}:   true,
			{"donate-patreon-join", "bronze", "12", patreonCheckout("bronze", 365, false)}: true,
			{"donate-patreon-join", "gold", "1", patreonCheckout("gold", 30, false)}:       true,
			{"donate-patreon-join", "gold", "12", patreonCheckout("gold", 365, false)}:     true,
		}
		got := map[donateLink]bool{}
		for _, l := range donateLinks(renderDonate(t, lang, cat, cat, true)) {
			if !strings.HasPrefix(l.event, "donate-patreon-join") && l.event != "donate-trial-plaque" {
				continue
			}
			got[l] = true
			if !want[l] {
				t.Errorf("%s: unexpected link %+v", lang, l)
			}
			if offertest.IsTrialLink(l.href) {
				if from, ok := offertest.TrialFrom(l.href); !ok || from != offer.FromDonate {
					t.Errorf("%s: %s links to %q, want /trial?from=donate", lang, l.event, l.href)
				}
			}
		}
		for l := range want {
			if !got[l] {
				t.Errorf("%s: missing link %+v", lang, l)
			}
		}
	}
}

// Nothing on /donate links to /trial unless the trial is the promo plan's
// and /trial would start it — the card's own trial checkout otherwise.
func TestDonateKeepsDirectLinksWithoutAPromoTrial(t *testing.T) {
	notPromo := prodPrices()
	notPromo[4].IsPromo = false // silver monthly keeps its trial
	notPromo[1].IsPromo = true  // gold annual is on sale, without one
	cases := []struct {
		name          string
		cat, offerCat *np.Catalog
		patreonOn     bool
		plaque        string // the plaque's href, "" = no plaque
	}{
		// Silver's trial is not what /trial sells: the card keeps its checkout.
		{"trial not on the promo plan", catalog(notPromo...), catalog(notPromo...), true, patreonCheckout("silver", 30, true)},
		// The offers have not seen the promo trial yet (their catalog is
		// refreshed on its own): the card's checkout, not a /trial that
		// would not start the trial.
		{"offers without a catalog", catalog(prodPrices()...), nil, true, patreonCheckout("silver", 30, true)},
		// Patreon off: no trial to start anywhere.
		{"no patreon", catalog(prodPrices()...), catalog(prodPrices()...), false, ""},
	}
	for _, c := range cases {
		out := renderDonate(t, "en", c.cat, c.offerCat, c.patreonOn)
		plaque := ""
		for _, l := range donateLinks(out) {
			if offertest.IsTrialLink(l.href) {
				t.Errorf("%s: %s links to /trial: %q", c.name, l.event, l.href)
			}
			if l.event == "donate-trial-plaque" {
				plaque = l.href
			}
		}
		if plaque != c.plaque {
			t.Errorf("%s: plaque %q, want %q", c.name, plaque, c.plaque)
		}
	}
}

var linkedAt = time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)

// viewer is a signed-in viewer, linked to Patreon with the button at
// linkedAt when it is set.
func viewer(linkedAt *time.Time) *auth.User {
	return &auth.User{ID: uuid.NewV4(), Email: "a@b.c", PatreonLinkedAt: linkedAt}
}

func TestDonateOffersPatreonLinkToSignedInFree(t *testing.T) {
	cat := catalog(prodPrices()...)
	const link, event = "/profile/patreon/link", `data-umami-event="donate-patreon-link"`
	for _, lang := range []string{"en", "ru"} {
		out := renderDonateAs(t, lang, cat, cat, true, true, viewer(nil), "free")
		if !strings.Contains(out, i18n.LangPath(lang, link)) || !strings.Contains(out, event) {
			t.Errorf("%s: signed-in free viewer must get the link", lang)
		}
		if strings.Contains(out, "donate.patreon.") || strings.Contains(out, "profile.patreon.") {
			t.Errorf("%s: raw key in output", lang)
		}
	}
	for name, out := range map[string]string{
		"anonymous":   renderDonateAs(t, "en", cat, cat, true, true, &auth.User{}, "free"),
		"paid":        renderDonateAs(t, "en", cat, cat, true, true, viewer(nil), "silver"),
		"disabled":    renderDonateAs(t, "en", cat, cat, true, false, viewer(nil), "free"),
		"patreon off": renderDonateAs(t, "en", cat, cat, false, true, viewer(nil), "free"),
		// As on the profile: unlink first to link another.
		"linked": renderDonateAs(t, "en", cat, cat, true, true, viewer(&linkedAt), "free"),
	} {
		if strings.Contains(out, link) {
			t.Errorf("%s: link must not render", name)
		}
	}
}

// The annual cards show the sale's first-year price under the struck-out
// regular one, and the sale's chip stands next to the regular saving's.
func TestDonateRenderSale(t *testing.T) {
	const nb = "\u00a0"
	// The sale stacks on the annual saving: the cyan chip stays, the sale is
	// a second, pink chip that says it is extra, with its percent and its end
	// (owner, 19.12: no "+", no terms line).
	sale := []string{
		"</s>", "$2.25",
		`<span class="badge whitespace-nowrap bg-w-pink/10 border-w-pink/30 text-w-pinkL"><span>дополнительно −40% до <time datetime="2027-01-09T18:00:00Z" data-localize-date="date" class="whitespace-nowrap">2027-01-09</time></span></span>`,
		// Annual card: one line per price, the sale's pink like its chip.
		`<span class="block text-xs text-w-pinkL mt-1">$27 за первый год по` + nb + `акции</span>`,
		`<span class="block text-xs text-w-muted">далее $45 в` + nb + `год</span>`,
		// Monthly card: the annual sale price as a label for the switch.
		`<label for="donate-annual" class="block text-xs text-w-pinkL mt-1 cursor-pointer hover:underline" data-umami-event="donate-annual-nudge">$2.25/мес по` + nb + `акции`,
	}
	cat := onSale(catalog(prodPrices()...), annualSale())
	out := renderDonate(t, "ru", cat, cat, true)
	for _, s := range sale {
		if !strings.Contains(out, s) {
			t.Errorf("sale: missing %q", s)
		}
	}
	if !strings.Contains(out, "Скидка 25%") {
		t.Error("sale: the regular saving chip must stay next to the sale's")
	}
	if !strings.Contains(out, `id="donate-annual"`) {
		t.Error("sale: the nudge's label has no switch to point at")
	}
	// The nudges are labels of the switch too: without its own name a
	// screen reader reads every card's nudge as the switch's.
	if !strings.Contains(out, `id="donate-annual" aria-labelledby="donate-annual-words"`) || !strings.Contains(out, `<span id="donate-annual-words"`) {
		t.Error("sale: the switch is not named by its own words")
	}
	// Only the switch and its words toggle: a tap on a chip must not.
	if !regexp.MustCompile(`Оплата за год</span>\s*</label>\s*<span class="badge`).MatchString(out) {
		t.Error("sale: the chips are inside the switch's label")
	}
	for _, lang := range []string{"en", "ru"} {
		if out := renderDonate(t, lang, cat, cat, true); strings.Contains(out, "donate.sale.") {
			t.Errorf("%s: raw key in output", lang)
		}
	}

	// Crypto charges the full annual price: under the sale price its link
	// says so.
	if !strings.Contains(out, "или оплатить криптой · $45 одним платежом за год") {
		t.Error("sale: the crypto link does not name the full annual price")
	}
	// A fixed price box, so the toggle never moves the Join buttons; the
	// sale's lines need more of it in the tablet grid. "/ month" wraps whole.
	if !strings.Contains(out, `<div class="h-22 md:max-lg:h-32">`) || strings.Contains(out, "min-h-[4.5rem]") {
		t.Error("sale: the price box is not a fixed h-22 md:max-lg:h-32")
	}
	if !strings.Contains(out, `<span class="text-sm text-w-sub whitespace-nowrap">/ месяц</span>`) {
		t.Error("sale: the annual \"/ month\" may break apart")
	}

	out = renderDonate(t, "ru", catalog(prodPrices()...), nil, true)
	for _, s := range append(sale, `for="donate-annual"`, "−40%", "далее $") {
		if strings.Contains(out, s) {
			t.Errorf("no sale: %q rendered", s)
		}
	}
	if !strings.Contains(out, "Скидка 25%") {
		t.Error("no sale: the regular saving chip is missing")
	}
	if !strings.Contains(out, `<div class="h-[4.5rem]">`) {
		t.Error("no sale: the price box is not the fixed h-[4.5rem]")
	}
	if strings.Contains(out, "или оплатить криптой ·") {
		t.Error("no sale: the crypto link names a price")
	}
}
