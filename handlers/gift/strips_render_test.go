package gift

import (
	"bytes"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

var (
	stripTitle = regexp.MustCompile(`(?s)<strong[^>]*>(.*?)</strong>`)
	// The strip's text column: the title, the trial line, the Vault line.
	stripText = regexp.MustCompile(`(?s)<p class="flex-\[1_1_20rem\][^"]*">(.*?)</p>`)
)

// The real partials/gift/strips.html with the real locales; what the claims
// and the catalog say comes from stubs.
func TestGiftStripsRenderInEveryLocale(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	var (
		strip *EndNotice
		ann   *Announce
		promo *offer.Offer
		saved *vault.VaultSaved
		// Who giftVaultSaved was asked about, nil while it was not called.
		savedFor *auth.User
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
		"giftVaultSaved":  func(u *auth.User) *vault.VaultSaved { savedFor = u; return saved },
		"withContext":     func(ctx *web.Context, data any) *web.CtxData { return &web.CtxData{Ctx: ctx, Data: data} },
		"promoOffer":      func() *offer.Offer { return promo },
		"trialURL":        offer.TrialURL,
		"displayTierName": offer.DisplayTierName,
	}).ParseFiles("../../templates/partials/gift/strips.html", "../../templates/partials/gift/vault_saved.html"))
	if len(i18n.SupportedLangs) != 12 {
		t.Fatalf("locales %q, want all 12", i18n.SupportedLangs)
	}
	user := &auth.User{ID: uuid.NewV4()}
	entry := "gift/strips" // the home page's; the profile's at the end
	render := func(lang string) string {
		t.Helper()
		savedFor = nil
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, entry, &web.Context{Lang: lang, User: user}); err != nil {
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
	kept := &vault.VaultSaved{Count: 2, Bytes: 12 << 30, DeleteAfter: 7 * 24 * time.Hour}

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
				if n := strings.Count(out, ` data-hint="strip"`); n != 1 {
					t.Errorf("%s: %d hint candidates, want the strip:\n%s", name, n, out)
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
				if savedFor != user {
					t.Errorf("%s: giftVaultSaved asked about %v, want the page's user", name, savedFor)
				}
				if strings.Contains(out, "12\u00a0GB") {
					t.Errorf("%s: nothing saved in Vault, yet a Vault line:\n%s", name, out)
				}

				// Something saved: its line in the strip's text, under the
				// title, not a flex item of its own between it and the button.
				saved = kept
				out = render(lang)
				saved = nil
				text := stripText.FindStringSubmatch(out)
				line := `<span class="block text-w-sub">` + esc(h.Tp(lang, "gift.vault.saved", "Count", 2, "Size", "12\u00a0GB"))
				if text == nil || !strings.Contains(text[1], line) {
					t.Errorf("%s: no Vault line %q in the strip's text:\n%s", name, line, out)
				}
				if strings.Contains(out, "gift.vault.") {
					t.Errorf("%s: a raw gift.vault key:\n%s", name, out)
				}
			}
		}

		// The announce has no Vault line, and does not ask for one.
		strip, ann, promo, saved = nil, announce, trial, kept
		out := render(lang)
		saved = nil
		if savedFor != nil || strings.Contains(out, "12\u00a0GB") {
			t.Errorf("%s announce: a Vault line or a Vault read:\n%s", lang, out)
		}
		if n := strings.Count(out, ` data-hint="strip"`); n != 1 {
			t.Errorf("%s announce: %d hint candidates, want the strip:\n%s", lang, n, out)
		}
		for _, want := range []string{
			`data-dismiss-key="gift-announce-dismissed" data-umami-impression="gift-announce-shown"`,
			`href="[` + lang + `]/profile#gift" data-umami-event="gift-announce-click"`,
			esc(h.Tn(lang, "gift.announce.weeks", 2, "Tier", "Silver")),
			esc(h.T(lang, "gift.announce.cta")),
			"[asset:gift/strip.js]",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s announce: no %s:\n%s", lang, want, out)
			}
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

	// The profile (gift/strips-profile): the tier card under the strip says
	// what Vault keeps while the gift lasts, so the ending strip neither says
	// nor reads it; the ended strip, with no gift block in the card, does.
	entry = "gift/strips-profile"
	for _, lang := range i18n.SupportedLangs {
		line := `<span class="block text-w-sub">` + esc(h.Tp(lang, "gift.vault.saved", "Count", 2, "Size", "12\u00a0GB"))
		strip, ann, promo, saved = &EndNotice{Tier: "Silver", AtHTML: at}, nil, trial, kept
		out := render(lang)
		if savedFor != nil || strings.Contains(out, "12\u00a0GB") {
			t.Errorf("%s profile ending: a Vault line or a Vault read:\n%s", lang, out)
		}
		if !strings.Contains(out, `data-dismiss-key="gift-ending-dismissed"`) || !strings.Contains(out, esc(h.T(lang, "gift.dismiss"))) {
			t.Errorf("%s profile ending: not the ending strip:\n%s", lang, out)
		}
		strip = &EndNotice{Ended: true}
		out = render(lang)
		if savedFor != user || !strings.Contains(out, line) {
			t.Errorf("%s profile ended: no Vault line %q:\n%s", lang, line, out)
		}
		strip, ann, saved = nil, announce, nil
		if out := render(lang); !strings.Contains(out, `data-dismiss-key="gift-announce-dismissed"`) {
			t.Errorf("%s profile announce: %s", lang, out)
		}
	}
}

// The profile draws its strips through gift/strips-profile, the home page
// through gift/strips: which one decides whether the ending strip repeats
// the tier card's Vault line.
func TestStripEntryPerPage(t *testing.T) {
	for file, want := range map[string]string{
		"../../templates/views/profile/get.html": `{{ template "gift/strips-profile" $ }}`,
		"../../templates/views/index.html":       `{{ template "gift/strips" $ }}`,
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s: no %s", file, want)
		}
	}
}
