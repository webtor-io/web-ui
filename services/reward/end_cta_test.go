package reward_test

import (
	"bytes"
	"flag"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/offer/offertest"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/web"
)

func TestRewardEnd(t *testing.T) {
	s := reward.New(cli.NewContext(cli.NewApp(), flag.NewFlagSet("", flag.ContinueOnError), nil), &cs.PG{}, nil, false)
	h := reward.NewHelper(s)
	answer := func(tier uint32, hadTrial bool) *claims.Data {
		return &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: tier}, HadTrial: hadTrial}}
	}
	end := func(d *claims.Data) reward.EndCTA { return h.RewardEnd(d, reward.KindVault, offer.FromRewardEndVault) }
	// A past trial means something on a free answer only.
	for _, c := range []struct {
		name   string
		d      *claims.Data
		former bool
	}{
		{"free, had a trial", answer(0, true), true},
		{"free", answer(0, false), false},
		{"paid, had a trial", answer(2, true), false},
		{"no claims", nil, false},
	} {
		if got, want := end(c.d), (reward.EndCTA{Kind: reward.KindVault, From: offer.FromRewardEndVault, Former: c.former}); got != want {
			t.Errorf("%s: %+v, want %+v", c.name, got, want)
		}
	}
	s.SetPatreonLink(true)
	if !end(nil).LinkPatreon {
		t.Error("the Patreon link is on, the button does not say so")
	}
}

// The real partials/reward/end_cta.html with the real locales, on every offer
// the catalog can give.
func TestRewardEndCTARendersInEveryLocale(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	var promo *offer.Offer
	tpl := template.Must(template.Must(template.New("page").Funcs(template.FuncMap{
		"t":               h.T,
		"tp":              h.Tp,
		"tn":              h.Tn,
		"langPath":        func(lang, p string) string { return "[" + lang + "]" + p },
		"withContext":     func(ctx *web.Context, data any) *web.CtxData { return &web.CtxData{Ctx: ctx, Data: data} },
		"promoOffer":      func() *offer.Offer { return promo },
		"trialURL":        offer.TrialURL,
		"displayTierName": offer.DisplayTierName,
	}).Parse(`{{ template "reward/end-cta" (withContext .C .E) }}`)).ParseFiles("../../templates/partials/reward/end_cta.html"))
	render := func(lang string, e reward.EndCTA, o *offer.Offer) string {
		t.Helper()
		promo = o
		var buf bytes.Buffer
		if err := tpl.Execute(&buf, map[string]any{"C": &web.Context{Lang: lang}, "E": e}); err != nil {
			t.Fatalf("%s %+v: %v", lang, e, err)
		}
		return buf.String()
	}
	monthly := &offer.Offer{Tier: "silver", PeriodDays: 30, TrialDays: 7, URL: "https://checkout.example/?trial", MonthlyUSD: "5"}
	annual := &offer.Offer{Tier: "silver", PeriodDays: 365, TrialDays: 7, URL: "https://checkout.example/?trial"}
	noTrial := &offer.Offer{Tier: "silver", PeriodDays: 30, URL: "https://checkout.example/", MonthlyUSD: "5"}
	unresolved := regexp.MustCompile(`(reward|donate)\.[a-z]+\.`)
	esc := template.HTMLEscapeString

	if len(i18n.SupportedLangs) != 12 {
		t.Fatalf("locales %q, want all 12", i18n.SupportedLangs)
	}
	for _, lang := range i18n.SupportedLangs {
		texts := map[string]string{
			"keep":     h.Tp(lang, "reward.end.keep", "Tier", "Silver"),
			"keepPaid": h.Tp(lang, "reward.end.keepPaid", "Tier", "Silver"),
			"trial":    h.Tn(lang, "donate.patreon.trial", 7, "Tier", "Silver"),
			"after":    h.Tp(lang, "donate.patreon.trialAfter", "Amount", "5"),
			"price":    h.Tp(lang, "reward.end.price", "Amount", "5"),
			"same":     h.T(lang, "reward.end.sameEmail"),
			"orLink":   h.T(lang, "reward.end.sameEmailOrLink"),
		}
		for _, former := range []bool{false, true} {
			for _, link := range []bool{false, true} {
				e := reward.EndCTA{Kind: reward.KindVault, From: offer.FromRewardEndVault, Former: former, LinkPatreon: link}
				for _, o := range []*offer.Offer{nil, noTrial} {
					if out := strings.TrimSpace(render(lang, e, o)); out != "" {
						t.Errorf("%s %+v on %+v: %q, want nothing", lang, e, o, out)
					}
				}
				for _, o := range []*offer.Offer{monthly, annual} {
					out := render(lang, e, o)
					name := lang
					if former {
						name += " former"
					}
					if link {
						name += " link"
					}
					if o == annual {
						name += " annual"
					}
					target, href, label, terms := "trial", i18n.LangPath(lang, offer.TrialPath(offer.FromRewardEndVault)), "keep", map[string]bool{"trial": true, "after": o == monthly}
					if former {
						target, href, label, terms = "donate", "["+lang+"]/donate", "keepPaid", map[string]bool{"price": o == monthly}
					}
					ls := offertest.Links(out)
					if len(ls) != 1 || ls[0].Event != "reward-end-click" || ls[0].Target != target || ls[0].Href != href ||
						ls[0].Attrs["data-umami-event-kind"] != "vault" || ls[0].Attrs["data-umami-event-surface"] != "strip" {
						t.Errorf("%s: links %+v, want one to %s", name, ls, href)
					}
					if !strings.Contains(out, ">"+esc(texts[label])+"</a>") {
						t.Errorf("%s: no button %q:\n%s", name, texts[label], out)
					}
					// >text<: the terms after a trial hold the bare price in some locales.
					for _, k := range []string{"trial", "after", "price"} {
						if strings.Contains(out, ">"+esc(texts[k])+"<") != terms[k] {
							t.Errorf("%s: %q shown is not %v:\n%s", name, texts[k], terms[k], out)
						}
					}
					if o == annual && strings.Contains(out, "$") {
						t.Errorf("%s: a price a month for a plan without one:\n%s", name, out)
					}
					hint, linked := "same", false
					if link {
						hint, linked = "orLink", true
					}
					if !strings.Contains(out, ">"+esc(texts[hint])+"<") || strings.Contains(out, `href="[`+lang+`]/profile/patreon/link"`) != linked {
						t.Errorf("%s: want the hint %q, linked %v:\n%s", name, texts[hint], linked, out)
					}
					for _, want := range []string{`data-umami-impression="reward-end-shown"`, `data-impression-scope="visit"`,
						`data-umami-impression-kind="vault"`, `data-umami-impression-surface="strip"`, `data-umami-impression-target="` + target + `"`} {
						if strings.Count(out, want) != 1 {
							t.Errorf("%s: want one %s:\n%s", name, want, out)
						}
					}
					if strings.Contains(out, "{{") || strings.Contains(out, "<no value>") || unresolved.MatchString(out) {
						t.Errorf("%s: unresolved text:\n%s", name, out)
					}
				}
			}
		}
	}
}
