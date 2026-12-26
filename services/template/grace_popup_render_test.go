package template_test

import (
	"bytes"
	"fmt"
	"html"
	"html/template"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	uuid "github.com/satori/go.uuid"
	proto "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/offer/offertest"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/web"
)

// gracePopup is the popup at the end of the free window (#grace-cta).
var gracePopup = regexp.MustCompile(`(?s)<dialog class="modal" id="grace-cta".*?</dialog>`)

// popupViewer is a free viewer's page in the arm, a guest's or an account's.
func popupViewer(lang, arm string, signedIn bool) *web.Context {
	c := &web.Context{Lang: lang, Arm: arm, User: &auth.User{}, ApiClaims: &api.Claims{Rate: "5M"},
		Claims: &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Name: "free"}}}}
	if signedIn {
		c.User.ID = uuid.NewV4()
	}
	return c
}

// popupStream is a file known to need more than the plan's speed, with the
// free window of applyGraceRules.
func popupStream(svc *i18n.Service, c *web.Context) *scripts.StreamContent {
	sc := graceStream(scripts.NewCapCard(svc, c))
	sc.StatusOverCap = true
	return sc
}

// popupTemplate is capCardTemplate with the popup's own partials, telling a
// guest from an account and who had the plan's trial.
func popupTemplate(t *testing.T, svc *i18n.Service, o *offer.Offer) *template.Template {
	t.Helper()
	wh := &web.Helper{}
	tpl, err := capCardTemplate(t, svc, o).Funcs(template.FuncMap{
		"hasAuth": wh.HasAuth, "hadTrial": wh.HadTrial, "signInURL": wh.SignInURL,
		"speedCTA": func(lang string, former bool, from string, line bool) (*offer.SpeedCTA, error) {
			return offer.SpeedCTAOf(o, lang, former, from, line)
		},
	}).ParseFiles("../../templates/partials/action/grace_popup.html", "../../templates/partials/offer/speed-cta.html")
	if err != nil {
		t.Fatal(err)
	}
	return tpl
}

// filmTry is the try of the file in this state, of 40 Mbps for 4 days on 3 files.
func filmTry(state reward.State) *reward.Status {
	return &reward.Status{Kind: reward.KindFilm, State: state, Resources: 3, Days: 4, Rate: 40}
}

// popupOf is the popup alone for the viewer of c, "" where there is none.
func popupOf(t *testing.T, svc *i18n.Service, o *offer.Offer, c *web.Context, film *reward.Status) string {
	t.Helper()
	sc := popupStream(svc, c)
	sc.Film = film
	return gracePopup.FindString(renderPopupView(t, popupTemplate(t, svc, o), c, sc))
}

// said is the text of a rendered popup.
func said(p string) string {
	return strings.TrimSpace(html.UnescapeString(regexp.MustCompile(`(<[^>]*>|[ \n]+)+`).ReplaceAllString(p, " ")))
}

// renderPopupView is the stream's whole view for the viewer of c.
func renderPopupView(t *testing.T, tpl *template.Template, c *web.Context, sc *scripts.StreamContent) string {
	t.Helper()
	c.Data = sc
	var b bytes.Buffer
	if err := tpl.ExecuteTemplate(&b, "main", c); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// The control group's popup, and everybody's where nothing is on sale, byte for
// byte as it was before there was a try of a film: the whole view in English,
// a guest's and an account's, and the popup alone in every language and for
// every state of the promo plan. A try to have changes nothing for the control
// group. The golden is not recorded again.
func TestGracePopupControlIsUnchanged(t *testing.T) {
	const golden, noSale = "testdata/grace_popup_control.golden.html", "=== nothing on sale\n"
	svc := i18n.New(os.DirFS("../../locales"))
	popup := func(b *strings.Builder, name, lang, arm string, o *offer.Offer, freeRate int, film *reward.Status) {
		c := popupViewer(lang, arm, false)
		sc := popupStream(svc, c)
		sc.GraceFreeRateMbps, sc.Film = freeRate, film
		p := gracePopup.FindString(renderPopupView(t, popupTemplate(t, svc, o), c, sc))
		if p == "" {
			t.Fatalf("%s, %s: no popup", name, lang)
		}
		fmt.Fprintf(b, "=== popup, %s, %s\n%s\n", name, lang, p)
	}
	render := func(b *strings.Builder, arm string, o *offer.Offer, film *reward.Status) {
		for _, signedIn := range []bool{false, true} {
			c := popupViewer("en", arm, signedIn)
			sc := popupStream(svc, c)
			sc.Film = film
			fmt.Fprintf(b, "=== view, signed in %v\n%s\n", signedIn, renderPopupView(t, popupTemplate(t, svc, o), c, sc))
		}
		for _, lang := range i18n.SupportedLangs {
			popup(b, "a guest", lang, arm, o, 5, film)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	_, wantNoSale, _ := strings.Cut(string(want), noSale)
	for name, film := range map[string]*reward.Status{"no try": nil, "a spent try": filmTry(reward.StateUsed), "a try to have": filmTry(reward.StateAvailable)} {
		var control, treatment strings.Builder
		render(&control, nextstep.ArmControl, trialOffer, film)
		popup(&control, "no trial to start", "en", nextstep.ArmControl, checkoutOffer, 5, film)
		popup(&control, "no checkout", "en", nextstep.ArmControl, donateOffer, 5, film)
		popup(&control, "the plan's speed not known", "en", nextstep.ArmControl, trialOffer, 0, film)
		control.WriteString(noSale)
		render(&control, nextstep.ArmControl, nil, film)
		if control.String() != string(want) {
			t.Errorf("%s: control changed from %s:\n%s", name, golden, control.String())
		}
		if name == "a try to have" { // it stands without a plan to sell too
			continue
		}
		render(&treatment, nextstep.ArmTreatment, nil, film)
		if treatment.String() != wantNoSale {
			t.Errorf("%s, nothing on sale: changed from %s:\n%s", name, golden, treatment.String())
		}
	}
}

// The three things the popup says to all but the control group, each in one
// frame with one action and one way to go on, and the plan button first under
// it: an outline beside an action that works, filled beside one that does not.
func TestGracePopupFaces(t *testing.T) {
	svc := i18n.New(os.DirFS("../../locales"))
	light := func(sc *scripts.StreamContent) { sc.StatusOverCap, sc.StatusFitsCap = false, true }
	unknown := func(sc *scripts.StreamContent) { sc.StatusOverCap = false }
	const start, signIn, plan = "start", "sign in", "plan"
	for _, c := range []struct {
		name     string
		signedIn bool
		film     *reward.Status
		edit     func(*scripts.StreamContent)
		face     string
	}{
		{"an account, a try to have", true, filmTry(reward.StateAvailable), nil, start},
		{"a guest, a try to have", false, filmTry(reward.StateAvailable), nil, signIn},
		{"not asked, or not read", true, nil, nil, plan},
		{"no terms", false, filmTry(reward.StateNone), nil, plan},
		{"spent", true, filmTry(reward.StateUsed), nil, plan},
		{"the plan's speed is enough", true, filmTry(reward.StateAvailable), light, plan},
		{"the speed it needs is not known", false, filmTry(reward.StateAvailable), unknown, plan},
	} {
		for _, o := range []*offer.Offer{trialOffer, nil} {
			if o == nil && c.face == plan {
				continue // the popup as it was: TestGracePopupControlIsUnchanged
			}
			v := popupViewer("ru", nextstep.ArmTreatment, c.signedIn)
			sc := popupStream(svc, v)
			sc.Film = c.film
			if c.edit != nil {
				c.edit(sc)
			}
			p := gracePopup.FindString(renderPopupView(t, popupTemplate(t, svc, o), v, sc))
			name := fmt.Sprintf("%s, on sale %v", c.name, o != nil)
			count := func(s string, want int) {
				t.Helper()
				if n := strings.Count(p, s); n != want {
					t.Errorf("%s: %d of %q, want %d:\n%s", name, n, s, want, p)
				}
			}
			is := func(b bool) int {
				if b {
					return 1
				}
				return 0
			}
			sale := is(o != nil)
			count(`<div class="offer-card modal-box `, 1)
			count(` tabindex="-1" autofocus>`, 1)
			if !regexp.MustCompile(`<div class="offer-card-in">\s*<svg [^>]*class="w-5 h-5"[^>]*><path [^>]*/></svg>\s*<h4 id="grace-cta-title">[^<]+</h4>\s*<p class="offer-card-text">[^<]+</p>\s*<div class="offer-card-act"><(a|button) [^>]*>[^<]+</(a|button)></div>`).MatchString(p) {
				t.Errorf("%s: not one frame with an icon, a title, a text and an action:\n%s", name, p)
			}
			count(`<svg `, 1)
			count("film-start", is(c.face == start))
			// A live region is read out only if it was there, empty, before its words.
			count(`film-failed empty:mt-0!" role="status" data-failed="Не получилось включить полную скорость. Попробуйте ещё раз."></p>`, is(c.face == start))
			count(`<a class="btn btn-soft-cyan film-sign-in" href="/ru/login?from=film&amp;return-url=`, is(c.face == signIn))
			count("/login", is(c.face == signIn))
			count(`<button type="button" class="btn btn-soft-cyan" disabled>`, is(c.face == plan))
			count("disabled", is(c.face == plan))
			count(`data-umami-event="reward-offer-click" data-umami-event-kind="film" data-umami-event-surface="grace"`, is(c.face != plan))
			count("reward-offer-click", is(c.face != plan))
			count("btn-glint", sale)
			count("btn-line", sale*is(c.face != plan))
			count(` target="_blank"`, sale)
			count(` target=`, sale) // the sign-in stays in this tab
			count(`data-umami-event="donate-grace"`, sale)
			count("grace-cta-continue", 1)
			foot := regexp.MustCompile(`<div class="offer-card-foot">\s*<(a|button) [^>]*class="([^"]*)"`).FindStringSubmatch(p)
			if foot == nil || strings.Contains(foot[2], "offer-card-plan") != (o != nil) {
				t.Errorf("%s: the lower row starts with %v", name, foot)
			}
			for _, not := range []string{"grace-cta-close", "отмена в любой момент", "pink", `btn-soft"`, `btn-soft `, "data-async-target"} {
				count(not, 0)
			}
		}
	}
	// The whole file is being tried: its window has no end, so nothing waits there.
	for _, arm := range []string{nextstep.ArmTreatment, nextstep.ArmControl} {
		v := popupViewer("ru", arm, true)
		sc := popupStream(svc, v)
		sc.Film, sc.GraceDurationSec = filmTry(reward.StateActive), scripts.WholeFilmSec
		out := renderPopupView(t, popupTemplate(t, svc, trialOffer), v, sc)
		if strings.Contains(out, "grace-cta") || !strings.Contains(out, `data-grace-duration-sec="2147483647"`) {
			t.Errorf("%s: the whole file: %s", arm, gracePopup.FindString(out))
		}
	}
}

// The plan button by the promo plan and the viewer, whether there is a try
// beside it or not: where it leads and what it says.
func TestGracePlanButton(t *testing.T) {
	const nb, nobr = "\u00a0", "\u2060"
	const speed = "Все видео до 50" + nb + "Мбит/" + nobr + "с" + nb + "— "
	svc := i18n.New(os.DirFS("../../locales"))
	with := func(o offer.Offer, edit func(*offer.Offer)) *offer.Offer {
		o.MonthlyUSD = "5"
		if edit != nil {
			edit(&o)
		}
		return &o
	}
	type want struct{ target, href, text string }
	trial := func(text string) want { return want{"trial", "/ru/trial?from=grace", text} }
	free, price := speed+"7"+nb+"дней"+nb+"бесплатно", speed+"$5"+nb+"в"+nb+"месяц"
	donate := want{"donate", "/ru/donate", price}
	const bare = "Оформить подписку"
	for name, c := range map[string]struct {
		o              *offer.Offer
		isNew, hadOnce want
	}{
		"trial":                           {with(*trialOffer, nil), trial(free), donate},
		"checkout cannot start the trial": {with(*checkoutOffer, nil), want{"checkout", checkoutOffer.URL, price}, donate},
		"no membership provider":          {with(*donateOffer, nil), donate, donate},
		"another catalog": {with(*trialOffer, func(o *offer.Offer) { o.RateMbps, o.TrialDays = 100, 14 }),
			trial("Все видео до 100" + nb + "Мбит/" + nobr + "с" + nb + "— 14" + nb + "дней" + nb + "бесплатно"),
			want{"donate", "/ru/donate", strings.Replace(price, "50", "100", 1)}},
		"no speed limit":   {with(*trialOffer, func(o *offer.Offer) { o.RateMbps = 0 }), trial(bare), want{"donate", "/ru/donate", bare}},
		"no monthly price": {with(*trialOffer, func(o *offer.Offer) { o.MonthlyUSD = "" }), trial(free), want{"donate", "/ru/donate", bare}},
	} {
		for _, film := range []*reward.Status{nil, filmTry(reward.StateAvailable)} {
			for _, former := range []bool{false, true} {
				v := popupViewer("ru", nextstep.ArmTreatment, true)
				v.Claims.Context.HadTrial = former
				p := popupOf(t, svc, c.o, v, film)
				w := c.isNew
				if former {
					w = c.hadOnce
				}
				m := regexp.MustCompile(`<a class="[^"]*offer-card-plan"[^>]*>([^<]*)</a>`).FindStringSubmatch(p)
				if m == nil {
					t.Fatalf("%s: no plan button:\n%s", name, p)
				}
				l := offertest.Links(m[0])[0]
				if got := (want{l.Target, l.Href, html.UnescapeString(m[1])}); got != w {
					t.Errorf("%s, a try %v, had the trial %v: %q, want %q", name, film != nil, former, got, w)
				}
				if former && strings.Contains(p, "бесплатн") {
					t.Errorf("%s: \"free\" to somebody who had the trial:\n%s", name, p)
				}
			}
		}
	}
}

// The guest's way back is this very file, whatever its name holds, through
// everything that escapes it: the link, /login, and the link after it.
func TestFilmReturnURL(t *testing.T) {
	svc := i18n.New(os.DirFS("../../locales"))
	signIn := func(path string) url.Values {
		t.Helper()
		c := popupViewer("ru", nextstep.ArmTreatment, false)
		sc := popupStream(svc, c)
		sc.Film, sc.Item.PathStr, sc.Resource.ID = filmTry(reward.StateAvailable), path, strings.Repeat("a", 40)
		p := gracePopup.FindString(renderPopupView(t, popupTemplate(t, svc, trialOffer), c, sc))
		m := regexp.MustCompile(`film-sign-in" href="([^"]*)"`).FindStringSubmatch(p)
		if m == nil {
			t.Fatalf("no sign-in link:\n%s", p)
		}
		u, err := url.Parse(html.UnescapeString(m[1]))
		if err != nil || u.Path != "/ru/login" || u.Query().Get("from") != "film" {
			t.Fatalf("%s: %v, %v", m[1], u, err)
		}
		return u.Query()
	}
	const path = `/A & B/100% #1 c+d.mkv`
	ret := signIn(path).Get("return-url") // as gin reads it into the session
	if !auth.IsSafeReturnPath(ret) {
		t.Errorf("/login would not keep %q", ret)
	}
	h := i18n.NewHelper(svc)
	form, err := template.New("form.html").Funcs(template.FuncMap{"t": h.T, "langPath": i18n.LangPath}).ParseFiles("../../templates/partials/auth/form.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := form.Parse(`{{ define "job/log" }}{{ end }}`); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := form.ExecuteTemplate(&b, "auth/form", map[string]any{"Ctx": &web.Context{Lang: "ru"}, "Data": map[string]any{"ReturnURL": ret}}); err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`id="return-url"[^>]* href="([^"]*)"`).FindStringSubmatch(b.String())
	if m == nil {
		t.Fatalf("no way back:\n%s", b.String())
	}
	back, err := url.Parse(html.UnescapeString(m[1]))
	if err != nil || back.Path != "/ru/"+strings.Repeat("a", 40) || back.Query().Get("file") != path || back.Fragment != "action=stream" {
		t.Errorf("back at %q (%v): file %q", m[1], err, back.Query().Get("file"))
	}

	// Too long for the session: the sign-in stays, without a way back.
	if q := signIn("/" + strings.Repeat("ж", 200) + ".mkv"); q.Has("return-url") {
		t.Errorf("a name of 200 letters goes along: %.80q", q.Get("return-url"))
	}
}

// Every number is the terms', the catalog's or the window's: this file's speed is
// the try's, the plan button's the plan's; how long a try runs and on how many
// files is not said. And every language says it all.
func TestGracePopupNumbers(t *testing.T) {
	const nb, nobr = "\u00a0", "\u2060"
	svc := i18n.New(os.DirFS("../../locales"))
	render := func(lang string, signedIn bool, film *reward.Status, sec int) string {
		c := popupViewer(lang, nextstep.ArmTreatment, signedIn)
		sc := popupStream(svc, c)
		sc.Film, sc.GraceDurationSec = film, sec
		return said(gracePopup.FindString(renderPopupView(t, popupTemplate(t, svc, trialOffer), c, sc)))
	}
	const mbps = nb + "Мбит/" + nobr + "с"
	const planButton, slow = " Все видео до 50" + mbps + nb + "— 7" + nb + "дней" + nb + "бесплатно", " Смотреть на 5" + nb + "Мбит/с"
	const title, over = "Досмотрите это видео на полной скорости", " 21" + nb + "пробная минута на полной скорости закончилась."
	const need, off = " Чтобы смотреть дальше на полной скорости, нужна подписка.", " Смотреть на полной скорости"
	try := filmTry(reward.StateAvailable)
	for name, c := range map[string]struct{ got, want string }{
		"a guest":    {render("ru", false, try, 1260), title + over + " Войдите в аккаунт, и до конца будет до 40" + mbps + "." + " Войти и досмотреть" + planButton + slow},
		"an account": {render("ru", true, try, 1260), title + over + " Можно включить до 40" + mbps + " до конца видео." + " Досмотреть на полной скорости" + planButton + slow},
		"21 minutes": {render("ru", true, nil, 1260), "Пробная 21" + nb + "минута закончилась" + need + off + planButton + slow},
		"20 minutes": {render("ru", false, nil, 1200), "Пробные 20" + nb + "минут закончились" + need + off + planButton + slow},
	} {
		if c.got != c.want {
			t.Errorf("%s:\n%q, want\n%q", name, c.got, c.want)
		}
	}
	for _, lang := range i18n.SupportedLangs {
		for _, out := range []string{render(lang, false, try, 1200), render(lang, true, try, 1200), render(lang, true, nil, 1200)} {
			if m := regexp.MustCompile(`(?i)(reward|grace|action|vault)\.\w+|\{\{|<no value>|silver`).FindString(out); m != "" {
				t.Errorf("%s: %q in %q", lang, m, out)
			}
			if got := len(regexp.MustCompile(`\d+`).FindAllString(out, -1)); got != 4+strings.Count(out, "40") {
				t.Errorf("%s: %d numbers in %q", lang, got, out)
			}
		}
	}
}
