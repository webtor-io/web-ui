package gift

import (
	"bytes"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/web"
)

var stripTitle = regexp.MustCompile(`(?s)<strong[^>]*>(.*?)</strong>`)

// The real partials/gift/strips.html with the real locales; what the claims
// and the catalog say comes from stubs.
func TestGiftStripsRenderInEveryLocale(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	var (
		strip *EndNotice
		ann   *Announce
		promo *offer.Offer
	)
	tpl := template.Must(template.New("strips").Funcs(template.FuncMap{
		"t":               h.T,
		"tp":              h.Tp,
		"tn":              h.Tn,
		"tpHTML":          h.TpHTML,
		"langPath":        func(lang, p string) string { return "[" + lang + "]" + p },
		"asset":           func(p string) template.HTML { return template.HTML("[asset:" + p + "]") },
		"giftStrip":       func(*claims.Data) *EndNotice { return strip },
		"giftAnnounce":    func(*claims.Data) *Announce { return ann },
		"promoOffer":      func() *offer.Offer { return promo },
		"trialURL":        offer.TrialURL,
		"displayTierName": offer.DisplayTierName,
	}).ParseFiles("../../templates/partials/gift/strips.html"))
	if len(i18n.SupportedLangs) != 12 {
		t.Fatalf("locales %q, want all 12", i18n.SupportedLangs)
	}
	render := func(lang string) string {
		t.Helper()
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, "gift/strips", &web.Context{Lang: lang}); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		out := buf.String()
		for _, bad := range []string{"{{", "<no value>", "donate.patreon"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: output has %q:\n%s", lang, bad, out)
			}
		}
		if k := unresolvedKey.FindString(out); k != "" {
			t.Errorf("%s: an unresolved key %q", lang, k)
		}
		return out
	}
	esc := template.HTMLEscapeString
	at := web.LocalTimeHTML(time.Date(2027, 1, 10, 15, 4, 5, 0, time.UTC), true)
	trial := &offer.Offer{Tier: "silver", TrialDays: 7}
	plans := &offer.Offer{Tier: "silver"}
	announce := &Announce{Tier: "Silver", Unit: "weeks", N: 2}

	for _, lang := range i18n.SupportedLangs {
		trialHref := `href="/` + lang + `/trial?from=friends-pass-end"`
		if lang == "en" {
			trialHref = `href="/trial?from=friends-pass-end"`
		}
		for _, kind := range []string{"ending", "ended"} {
			for _, p := range []*offer.Offer{trial, plans, nil} {
				// The announce is due as well: the gift's end goes first.
				strip, ann, promo = &EndNotice{Ended: kind == "ended", Tier: "Silver", AtHTML: at}, announce, p
				name := lang + " " + kind
				out := render(lang)
				if n := strings.Count(out, "data-dismiss-key="); n != 1 {
					t.Errorf("%s: %d strips, want one", name, n)
				}
				for _, want := range []string{
					`data-dismiss-key="gift-` + kind + `-dismissed"`,
					`data-umami-impression="gift-` + kind + `-shown"`,
					`aria-label="` + esc(h.T(lang, "gift.dismiss")) + `"`,
					"data-promo-dismiss",
					"[asset:gift/strip.js]",
				} {
					if !strings.Contains(out, want) {
						t.Errorf("%s: no %s:\n%s", name, want, out)
					}
				}
				if strings.Contains(out, "gift-announce-dismissed") {
					t.Errorf("%s: the announce next to the end strip", name)
				}
				m := stripTitle.FindStringSubmatch(out)
				if m == nil {
					t.Fatalf("%s: no title:\n%s", name, out)
				}
				if kind == "ended" && strings.Contains(m[1], "Silver") {
					t.Errorf("%s: the ended title names the tier: %q", name, m[1])
				}
				if kind == "ending" && !strings.Contains(m[1], `<time datetime="2027-01-10T15:04:05Z"`) {
					t.Errorf("%s: the ending title has no date: %q", name, m[1])
				}
				click := `data-umami-event="gift-` + kind + `-click"`
				switch p {
				case trial:
					label := h.T(lang, "gift.ended.cta")
					if kind == "ending" {
						label = h.Tp(lang, "gift.ending.cta", "Tier", "Silver")
					}
					// The trial line under the title, not run on after its date.
					trialLine := `<span class="block text-w-sub">` + esc(h.Tn(lang, "donate.patreon.trial", 7, "Tier", "Silver")) + "</span>"
					for _, want := range []string{trialHref, click, `data-umami-event-target="trial"`, esc(label), trialLine} {
						if !strings.Contains(out, want) {
							t.Errorf("%s with a trial: no %s:\n%s", name, want, out)
						}
					}
				case plans:
					for _, want := range []string{`href="[` + lang + `]/donate"`, click, `data-umami-event-target="donate"`, ">" + esc(h.T(lang, "gift.plans")) + "</a>"} {
						if !strings.Contains(out, want) {
							t.Errorf("%s without a trial: no %s:\n%s", name, want, out)
						}
					}
					if strings.Contains(out, "/trial") {
						t.Errorf("%s without a trial links to /trial:\n%s", name, out)
					}
				case nil:
					if strings.Contains(out, "<a ") || strings.Contains(out, "data-umami-event=") {
						t.Errorf("%s with nothing on sale has a CTA:\n%s", name, out)
					}
				}
			}
		}

		strip, ann, promo = nil, announce, trial
		out := render(lang)
		for _, want := range []string{
			`data-dismiss-key="gift-announce-dismissed"`,
			`href="[` + lang + `]/profile#gift"`,
			esc(h.Tn(lang, "gift.announce.weeks", 2, "Tier", "Silver")),
			esc(h.T(lang, "gift.announce.cta")),
			"[asset:gift/strip.js]",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s announce: no %s:\n%s", lang, want, out)
			}
		}
		if strings.Contains(out, "data-umami-impression") {
			t.Errorf("%s announce: an impression", lang)
		}

		strip, ann = nil, nil
		if out := render(lang); strings.TrimSpace(out) != "" {
			t.Errorf("%s: no strip due, yet %q", lang, out)
		}
	}

	strip, ann, promo = &EndNotice{Tier: "Silver", AtHTML: at}, nil, trial
	if out := render("ru"); !strings.Contains(out, "Подарок Silver закончится") {
		t.Errorf("ru ending: %s", out)
	}
	strip = &EndNotice{Ended: true}
	if out := render("ru"); !strings.Contains(out, "Подарок друга закончился") {
		t.Errorf("ru ended: %s", out)
	}
	strip, ann = nil, announce
	if out := render("ru"); !strings.Contains(out, "Теперь вы можете дарить друзьям 2\u00a0недели Silver") {
		t.Errorf("ru announce: %s", out)
	}
}
