package profile

import (
	"bytes"
	"context"
	"html"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/web"
)

// newStremioRenderer renders the block for an account with this title to try
// (nil: nothing to say of one) and these plans on sale (nil: none).
func newStremioRenderer(t *testing.T, title *reward.Title, offers *offer.Service) *template.Template {
	t.Helper()
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	page := (*web.Helper)(nil)
	tmpl, err := template.New("stremio.html").Funcs(template.FuncMap{
		"t":                     h.T,
		"tp":                    h.Tp,
		"tn":                    h.Tn,
		"tnw":                   h.Tnw,
		"tpHTML":                h.TpHTML,
		"langPath":              func(lang, p string) string { return "[" + lang + "]" + p },
		"domain":                func() string { return "https://webtor.io" },
		"domainWithoutProtocol": func() string { return "webtor.io" },
		"json":                  func(v any) template.JS { return template.JS(`"` + strings.ReplaceAll(v.(string), `"`, `\"`) + `"`) },
		"asset":                 func(name string) template.HTML { return template.HTML("<!-- asset " + name + " -->") },
		"localTimeHTML":         page.LocalTimeHTML,
		"hadTrial":              page.HadTrial,
		"withContext":           page.WithContext,
		"isPaid":                page.IsPaid,
		"stremioCTA":            offer.NewHelper(offers, nil).StremioCTA,
		// As reward.Helper: the control group is told nothing.
		"stremioTitle": func(_ *auth.User, _ *claims.Data, arm string) *reward.Title {
			if arm == nextstep.ArmControl {
				return nil
			}
			return title
		},
	}).ParseFiles("../../templates/partials/profile/stremio.html", "../../templates/partials/profile/stremio_trial.html", "../../templates/partials/offer/stremio-label.html", "../../templates/partials/icons.html")
	if err != nil {
		t.Fatal(err)
	}
	return tmpl
}

func renderStremio(t *testing.T, tmpl *template.Template, lang, token string) string {
	t.Helper()
	return renderStremioFor(t, tmpl, token, &web.Context{Lang: lang, User: &auth.User{}, Arm: nextstep.ArmTreatment})
}

func renderStremioFor(t *testing.T, tmpl *template.Template, token string, ctx *web.Context) string {
	t.Helper()
	ctx.CSRF = "csrf-tok"
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "profile/stremio", &web.CtxData{Ctx: ctx, Data: token}); err != nil {
		t.Fatalf("lang=%s: %v", ctx.Lang, err)
	}
	return buf.String()
}

// Fresh account: Install is the primary action and mints the token through
// the generate form; the link-only path stays available; every locale resolves.
func TestStremioBlockFreshOffersOneClickInstall(t *testing.T) {
	tmpl := newStremioRenderer(t, nil, nil)
	for _, lang := range i18n.SupportedLangs {
		out := renderStremio(t, tmpl, lang, "")
		for _, want := range []string{
			`data-stremio-generate`, `data-stremio-install`,
			`data-umami-event="stremio-install-addon" data-umami-event-stage="fresh"`,
			`data-umami-event="stremio-generate-addon-url"`,
			`https://www.stremio.com/downloads`,
			`/stremio/url/generate`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("lang=%s: fresh block lacks %s", lang, want)
			}
		}
		if strings.Contains(out, "profile.stremio.") {
			t.Errorf("lang=%s: unresolved translation key:\n%s", lang, out)
		}
		if strings.Contains(out, "data-stremio-deeplink") {
			t.Errorf("lang=%s: no token, no deep link", lang)
		}
	}
}

// Token state: the deep link is the primary action and carries the marker the
// module uses to auto-open it; copy and rotation remain.
func TestStremioBlockTokenLeadsWithDeepLink(t *testing.T) {
	tmpl := newStremioRenderer(t, nil, nil)
	out := renderStremio(t, tmpl, "en", "/s/abc/manifest.json")
	for _, want := range []string{
		`href="stremio://webtor.io/s/abc/manifest.json" data-stremio-deeplink`,
		`data-umami-event-stage="token"`,
		`value="https://webtor.io/s/abc/manifest.json"`,
		`/stremio/url/regenerate`,
		`stremio-copy-addon-url`,
		`https://www.stremio.com/downloads`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("token block lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, "data-stremio-generate") {
		t.Error("token state must not offer the generate form")
	}
}

// The block without a word about a trial title, in both its states: what the
// control group and an account on a plan see, byte for byte as it was before
// there was one. The golden is not recorded again. A viewer without a plan, with
// no title to try, is told that one is needed, and nothing else changes.
func TestStremioBlockWithoutATrialIsUnchanged(t *testing.T) {
	const golden = "testdata/stremio_block.golden.html"
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	member := claimstest.Free()
	member.Context.Tier.Id = 2
	needsPlan := regexp.MustCompile(`\n        <p class="text-sm text-w-sub leading-relaxed mb-5">(To watch in Stremio through Webtor, you need a subscription\.|Чтобы смотреть в Stremio через Webtor, нужна подписка\.)</p>`)
	for name, c := range map[string]struct {
		title  *reward.Title
		arm    string
		claims *claims.Data
		notes  int
	}{
		"on a plan":        {nil, nextstep.ArmTreatment, member, 0},
		"nothing to try":   {nil, nextstep.ArmTreatment, claimstest.Free(), 4},
		"control":          {titleTo(reward.StateAvailable, 1), nextstep.ArmControl, claimstest.Free(), 0},
		"control, nothing": {nil, nextstep.ArmControl, claimstest.Free(), 0},
	} {
		tmpl := newStremioRenderer(t, c.title, trialPlans())
		var got strings.Builder
		for _, lang := range []string{"en", "ru"} {
			for _, token := range []string{"", "/s/abc/manifest.json"} {
				ctx := &web.Context{Lang: lang, User: &auth.User{}, Claims: c.claims, Arm: c.arm}
				got.WriteString("=== " + lang + ", addon URL: " + token + "\n" + renderStremioFor(t, tmpl, token, ctx))
			}
		}
		if n := len(needsPlan.FindAllString(got.String(), -1)); n != c.notes {
			t.Errorf("%s: %d notes that a plan is needed, want %d", name, n, c.notes)
		}
		if out := needsPlan.ReplaceAllString(got.String(), ""); out != string(want) {
			t.Errorf("%s: the block changed from %s:\n%s", name, golden, out)
		}
	}
}

type catalogSource struct{ c *payments.Catalog }

func (s catalogSource) Catalog(context.Context) (*payments.Catalog, error) { return s.c, nil }

// trialPlans is a catalog whose promo plan has a week's trial.
func trialPlans(edit ...func(*payments.Price)) *offer.Service {
	price := payments.Price{TierID: 2, TierName: "silver", PeriodDays: 30, AmountUSD: 5, TrialDays: 7, IsPromo: true}
	for _, f := range edit {
		f(&price)
	}
	s := offer.New(catalogSource{&payments.Catalog{
		Tiers:  []payments.Tier{{TierID: 2, Name: "silver"}},
		Prices: []payments.Price{price},
	}}, func(tier string, _ int, _ bool) string { return "https://pay.example/" + tier })
	s.Refresh(context.Background())
	return s
}

// titleTo is an account with so many titles left to try, or with its one in the
// state.
func titleTo(state reward.State, left int) *reward.Title {
	st := &reward.Status{Kind: reward.KindStremio, State: state, Resources: left + 1, Used: 1, Days: 3}
	if state == reward.StateActive {
		st.Reward = &models.Reward{EndsAt: new(time.Date(2026, 12, 28, 11, 20, 0, 0, time.UTC))}
	}
	return &reward.Title{Status: st}
}

// The block's panel about a title to try: between the block's text and its
// button, in the frame of an offer card, one plan button and no other. It says
// what may still be chosen, until when the chosen one is open, or that the try
// is over; "free" is said of the plan's trial alone, and not to whoever had it.
func TestStremioTrialPanel(t *testing.T) {
	const nb = "\u00a0"
	former := claimstest.Free()
	former.Context.HadTrial = true
	yearly := func(p *payments.Price) { p.PeriodDays = 365 }
	const (
		how    = "Выбор закрепится, когда вы нажмёте «Смотреть» в Stremio, поменять его можно в первые 30" + nb + "минут."
		active = `Выбранный фильм или серия открыты до <time datetime="2026-12-28T11:20:00Z" data-localize-date="datetime" class="whitespace-nowrap">2026-12-28 11:20 UTC</time>`
		other  = "Не запускается? Откройте другой релиз. Выбрать другой фильм или серию можно в первые 30" + nb + "минут."
		used   = "Чтобы смотреть в Stremio дальше, нужна подписка."
		days   = nb + "— 7" + nb + "дней" + nb + "бесплатно"
		price  = nb + "— $5" + nb + "в" + nb + "месяц"
		trial  = "/trial?from=stremio-profile"
	)
	for _, c := range []struct {
		name   string
		title  *reward.Title
		claims *claims.Data
		offers *offer.Service
		// ru: the title, the text, the button; the button's address, "" for none.
		h3, text, button, href string
		line                   bool
	}{
		{"one to choose", titleTo(reward.StateAvailable, 1), nil, trialPlans(),
			"Попробуйте один" + nb + "фильм или серию без подписки", how, "Любые фильмы и серии" + days, trial, true},
		{"two to choose", titleTo(reward.StateAvailable, 2), nil, trialPlans(),
			"Попробуйте два" + nb + "фильма или серии без подписки", how, "Любые фильмы и серии" + days, trial, true},
		{"one to choose, had the trial", titleTo(reward.StateAvailable, 1), former, trialPlans(),
			"Попробуйте один" + nb + "фильм или серию без подписки", how, "Любые фильмы и серии" + price, "/donate", true},
		{"chosen", titleTo(reward.StateActive, 0), nil, trialPlans(), active, other, "Любые фильмы и серии" + days, trial, true},
		{"chosen, a trial of other days", titleTo(reward.StateActive, 0), nil, trialPlans(func(p *payments.Price) { p.TrialDays = 3 }),
			active, other, "Любые фильмы и серии" + nb + "— 3" + nb + "дня" + nb + "бесплатно", trial, true},
		{"chosen, had the trial", titleTo(reward.StateActive, 0), former, trialPlans(), active, other, "Любые фильмы и серии" + price, "/donate", true},
		{"chosen, nothing on sale", titleTo(reward.StateActive, 0), nil, nil, active, other, "", "", false},
		{"over", titleTo(reward.StateUsed, 0), nil, trialPlans(), "Пробный просмотр уже использован", used, "Продолжить" + days, trial, false},
		{"over, had the trial", titleTo(reward.StateUsed, 0), former, trialPlans(), "Пробный просмотр уже использован", used, "Продолжить" + price, "/donate", false},
		{"over, had the trial, no price a month", titleTo(reward.StateUsed, 0), former, trialPlans(yearly),
			"Пробный просмотр уже использован", used, "Разблокировать", "/donate", false},
	} {
		if c.claims == nil {
			c.claims = claimstest.Free()
		}
		tmpl := newStremioRenderer(t, c.title, c.offers)
		for _, lang := range i18n.SupportedLangs {
			for _, token := range []string{"", "/s/abc/manifest.json"} {
				name := c.name + ", " + lang + ", addon URL: " + token
				out := renderStremioFor(t, tmpl, token, &web.Context{Lang: lang, User: &auth.User{}, Claims: c.claims, Arm: nextstep.ArmTreatment})
				before, rest, ok := strings.Cut(out, `<div class="offer-card mb-5">`)
				if !ok || !strings.HasSuffix(strings.TrimSpace(before), "</p>") || strings.Contains(before, "btn") {
					t.Fatalf("%s: no panel right after the block's text:\n%s", name, out)
				}
				// The first of the block's own: the form, or the script with the URL.
				panel := rest[:regexp.MustCompile(`<form|<script`).FindStringIndex(rest)[0]]
				m := regexp.MustCompile(`(?s)^\s*<div class="offer-card-in [^"]*border[^"]*">\s*<svg .*?</svg>\s*<h3[^>]*>(.*?)</h3>\s*<p class="offer-card-text">([^<]*)</p>`).FindStringSubmatch(panel)
				if m == nil {
					t.Fatalf("%s: not an icon, a title and a text in a frame:\n%s", name, panel)
				}
				h3, text := m[1], html.UnescapeString(m[2])
				if words := regexp.MustCompile(`<[^>]*>`).ReplaceAllString(h3, ""); strings.HasSuffix(words, ".") || c.title.Left() > 0 && strings.ContainsAny(words, "0123456789") {
					t.Errorf("%s: the title %q", name, words)
				}
				button := ""
				links := regexp.MustCompile(`<a ([^>]*)>([^<]*)</a>`).FindAllStringSubmatch(panel, -1)
				if want := min(len(c.href), 1); len(links) != want || strings.Count(out, "btn-glint") != want || strings.Contains(panel, "<button") {
					t.Fatalf("%s: %d buttons, want %d, and the only glint of the block:\n%s", name, len(links), want, out)
				}
				for _, l := range links {
					class, target := "btn btn-soft-cyan btn-glint offer-card-plan", "donate"
					if c.line {
						class = "btn btn-soft-cyan btn-glint btn-line offer-card-plan"
					}
					if c.href == trial {
						target = "trial"
					}
					for _, want := range []string{`class="` + class + `"`, `href="[` + lang + `]` + c.href + `"`, `target="_blank" rel="noopener"`,
						`data-umami-impression="donate-stremio-shown"`, `data-umami-impression-state="` + string(c.title.State) + `"`, `data-umami-impression-target="` + target + `"`, `data-impression-scope="visit"`,
						`data-umami-event="donate-stremio"`, `data-umami-event-state="` + string(c.title.State) + `"`, `data-umami-event-target="` + target + `"`} {
						if !strings.Contains(l[1], want) {
							t.Errorf("%s: no %s on %s", name, want, l[1])
						}
					}
					button = html.UnescapeString(l[2])
				}
				if lang == "ru" && (h3 != c.h3 || text != c.text || button != c.button) {
					t.Errorf("%s:\n%q\n%q\n%q\nwant\n%q\n%q\n%q", name, h3, text, button, c.h3, c.text, c.button)
				}
				if free := strings.Count(strings.ToLower(panel), "бесплатн"); lang == "ru" && free > 0 && (free != 1 || c.href != trial) {
					t.Errorf("%s: %d times \"free\":\n%s", name, free, panel)
				}
				for _, not := range []string{"Silver", "Patreon", "stremio.try", "tryHow", "tryActive", "tryUsed", "<no value>", "disabled"} {
					if strings.Contains(out, not) {
						t.Errorf("%s: %q in the block:\n%s", name, not, out)
					}
				}
			}
		}
	}
}

// Both forms post on their own without JS too, so each carries the page's
// CSRF token: without it the POST is a 400 (the async path adds a header).
func TestStremioFormsCarryCSRF(t *testing.T) {
	tmpl := newStremioRenderer(t, nil, nil)
	for _, token := range []string{"", "/s/abc/manifest.json"} {
		out := renderStremio(t, tmpl, "en", token)
		if n := strings.Count(out, `<input type="hidden" name="_csrf" value="csrf-tok" />`); n != 1 || strings.Count(out, "<form") != 1 {
			t.Errorf("token %q: %d CSRF fields for %d forms, want one in the one form", token, n, strings.Count(out, "<form"))
		}
	}
}
