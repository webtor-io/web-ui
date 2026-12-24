package vault

import (
	"bytes"
	"html"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	proto "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/offer/offertest"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

// The strip over a free copy whose days are over, from the real templates in
// every locale: whose copy it is, escaped, until when it is kept, and the
// button to the trial, or to the plans for an account that had its trial.
func TestRewardStripRenders(t *testing.T) {
	ih, wh := i18n.NewHelper(i18n.New(os.DirFS("../../locales"))), &web.Helper{}
	tpl := template.Must(template.New("strip").Funcs(template.FuncMap{
		"t": ih.T, "tp": ih.Tp, "tn": ih.Tn, "tpHTML": ih.TpHTML,
		"langPath":      i18n.LangPath,
		"softBreak":     wh.SoftBreak,
		"localTimeHTML": wh.LocalTimeHTML,
		"asset":         func(p string) template.HTML { return template.HTML("[asset:" + p + "]") },
		"withContext":   func(ctx *web.Context, data any) *web.CtxData { return &web.CtxData{Ctx: ctx, Data: data} },
		"promoOffer": func() *offer.Offer {
			return &offer.Offer{Tier: "silver", PeriodDays: 30, TrialDays: 7, MonthlyUSD: "5"}
		},
		"trialURL":        offer.TrialURL,
		"displayTierName": offer.DisplayTierName,
		"rewardEnd":       reward.NewHelper(&reward.Service{}).RewardEnd,
		// Named by the other strips of the file, never drawn here.
		"giftStrip": func(any) any { return nil }, "giftAnnounce": func(any) any { return nil }, "giftVaultSaved": func(any) any { return nil },
	}).ParseFiles("../../templates/partials/reward/strip.html", "../../templates/partials/reward/end_cta.html", "../../templates/partials/gift/strips.html"))
	end := &vault.RewardEnd{ResourceID: vaultedHash, Name: `Sample.<b>"2026"</b>`, KeptUntil: time.Date(2026, 12, 30, 15, 4, 5, 0, time.UTC)}
	unresolved := regexp.MustCompile(`(reward|donate|gift)\.[a-z]+[."]`)
	free := map[string]string{"en": "free", "ru": "бесплатно", "de": "kostenlos"}
	if len(i18n.SupportedLangs) != 12 {
		t.Fatalf("locales %q, want all 12", i18n.SupportedLangs)
	}
	for _, lang := range i18n.SupportedLangs {
		for _, former := range []bool{false, true} {
			ctx := &web.Context{Lang: lang, Claims: &claims.Data{Context: &proto.Context{Tier: &proto.Tier{}, HadTrial: former}}}
			var buf bytes.Buffer
			if err := tpl.ExecuteTemplate(&buf, "reward/strip", &web.CtxData{Ctx: ctx, Data: end}); err != nil {
				t.Fatalf("%s: %v", lang, err)
			}
			out := buf.String()
			name := `Sample.<wbr>&lt;b&gt;&#34;2026&#34;&lt;/b&gt;`
			for _, want := range []string{
				ih.Tp(lang, "reward.strip.vault", "Name", name, "Date", string(web.LocalTimeHTML(end.KeptUntil, false))),
				name, `<time datetime="2026-12-30T15:04:05Z" data-localize-date="date"`,
				`data-hint="strip"`, `data-dismiss-key="reward-end-vault-dismissed"`,
				"data-promo-dismiss", "[asset:gift/strip.js]",
			} {
				if strings.Count(out, want) != 1 {
					t.Errorf("%s: want one %s:\n%s", lang, want, out)
				}
			}
			if strings.Contains(out, "<b>") || strings.Contains(out, "{{") || strings.Contains(out, "<no value>") || unresolved.MatchString(out) {
				t.Errorf("%s: a live tag or unresolved text:\n%s", lang, out)
			}
			href := i18n.LangPath(lang, "/trial?from=reward-end-vault")
			if former {
				href = i18n.LangPath(lang, "/donate")
			}
			if ls := offertest.Links(out); len(ls) != 1 || ls[0].Href != href || ls[0].Event != "reward-end-click" {
				t.Errorf("%s former %v: links %+v, want one to %s", lang, former, ls, href)
			}
			button := out[strings.Index(out, "<a "):]
			if w := free[lang]; w != "" && strings.Contains(button, w) == former {
				t.Errorf("%s former %v: %q on the button or under it is not %v:\n%s", lang, former, w, !former, button)
			}
			if former && strings.Contains(out, "/trial") {
				t.Errorf("%s: a trial for an account that had one:\n%s", lang, out)
			}
		}
	}
}

// On /vault the strip stands over the numbers and the table, for the account
// the page is of, and the page without one is what it was.
func TestVaultPageHasTheRewardStrip(t *testing.T) {
	tpl := parseVault(t)
	render := func(end *vault.RewardEnd) string {
		t.Helper()
		tpl.Funcs(template.FuncMap{"rewardEndStrip": func(u, d any) *vault.RewardEnd {
			if u != "the user" || d != "the claims" {
				t.Errorf("asked about %v, %v", u, d)
			}
			return end
		}})
		var page bytes.Buffer
		if err := tpl.ExecuteTemplate(&page, "main", vaultView{Lang: "en", User: "the user", Claims: "the claims", Data: pledgeData()}); err != nil {
			t.Fatal(err)
		}
		return page.String()
	}
	plain := render(nil)
	if strings.Contains(plain, "[strip") {
		t.Error("a strip with nothing over")
	}
	const strip = "[strip name]"
	out := render(&vault.RewardEnd{Name: "name"})
	if i, j := strings.Index(out, strip), strings.Index(out, "<!-- Content stats"); i < 0 || j >= 0 && i > j || i > strings.Index(out, "vault-pledges") {
		t.Errorf("the strip is at %d, the numbers at %d:\n%s", i, j, html.EscapeString(out[:min(len(out), 2000)]))
	}
	if strings.Replace(out, strip, "", 1) != plain {
		t.Error("the strip changed the rest of the page")
	}
}
