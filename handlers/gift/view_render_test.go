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
	proto "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/handlers/donate"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/web"
)

var (
	unresolvedKey       = regexp.MustCompile(`gift\.[a-z]`)
	spaceAfterFullWidth = regexp.MustCompile(`[。：，！？；] `)
)

// giftView is the real templates/views/gift/get.html with the real locales,
// under a head that puts its blocks where the layout does: <title> (RCDATA)
// and meta tags. promo is the promo plan as promoOffer answers it; isPaid
// is web-ui's one answer, claims.Paid.
func giftView(h *i18n.Helper, promo func() *offer.Offer) *template.Template {
	tpl := template.Must(template.New("page").Funcs(template.FuncMap{
		"t":               h.T,
		"tp":              h.Tp,
		"tn":              h.Tn,
		"tnHTML":          h.TnHTML,
		"tpHTML":          h.TpHTML,
		"langPath":        func(lang, p string) string { return "[" + lang + "]" + p },
		"asset":           func(string) template.HTML { return "" },
		"domain":          func() string { return "https://webtor.example" },
		"hasAuth":         func(u *auth.User) bool { return u != nil && u.HasAuth() },
		"promoOffer":      promo,
		"trialURL":        offer.TrialURL,
		"isPaid":          claims.Paid,
		"displayTierName": offer.DisplayTierName,
	}).Parse(`<title>{{ template "title" . }}</title>{{ template "description" . }}{{ template "og" . }}{{ template "main" . }}`))
	return template.Must(tpl.ParseFiles("../../templates/views/gift/get.html"))
}

func TestGiftViewRendersInEveryLocale(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	tpl := giftView(h, func() *offer.Offer { return nil })

	rate, vp := int64(50), int64(50)
	benefits := donate.TierBenefits("gold", &payments.Tier{TierID: 3, Name: "gold", DownloadRate: &rate, VaultPoints: &vp})
	expires := web.LocalTimeHTML(time.Date(2027, 1, 25, 10, 0, 0, 0, time.UTC), false)
	until := web.LocalTimeHTML(time.Date(2027, 1, 10, 15, 4, 5, 0, time.UTC), true)
	ends := web.LocalTimeHTML(time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC), false)
	quote := func(p page) *page {
		p.Tier, p.Unit, p.N = "Gold", "weeks", 1
		return &p
	}
	views := map[string]*page{
		"anon":    quote(page{View: "anon", LinkState: "active", Code: giftCode, ExpiresHTML: expires, Benefits: benefits}),
		"confirm": quote(page{View: "confirm", LinkState: "active", Code: giftCode, ExpiresHTML: expires, EndsHTML: ends, EmailHTML: emailHTML("viewer@example.com"), Benefits: benefits}),
		"success": quote(page{View: "success", LinkState: "redeemed", UntilHTML: until}),
		"mine":    quote(page{View: "success", LinkState: "redeemed", Mine: true, UntilHTML: until}),
	}
	for _, reason := range []string{"not_found", "used", "expired", "not_new", "already_received", "has_tier", "self", "unavailable"} {
		views["refused "+reason] = &page{View: "refused", Reason: reason, LinkState: "active"}
	}
	views["refused self"].LinkURL = "https://webtor.example/gift/" + giftCode
	user := &auth.User{ID: uuid.NewV4(), Email: "viewer@example.com"}
	if len(i18n.SupportedLangs) != 12 {
		t.Fatalf("locales %q, want all 12", i18n.SupportedLangs)
	}

	for _, lang := range i18n.SupportedLangs {
		for name, p := range views {
			ctx := &web.Context{Lang: lang, CSRF: "tok", Data: p, User: &auth.User{}}
			if p.View == "confirm" || p.View == "success" {
				ctx.User = user
			}
			var buf bytes.Buffer
			if err := tpl.ExecuteTemplate(&buf, "page", ctx); err != nil {
				t.Fatalf("%s %s: %v", lang, name, err)
			}
			out := buf.String()
			for _, bad := range []string{"{{", "<no value>"} {
				if strings.Contains(out, bad) {
					t.Errorf("%s %s: output has %q", lang, name, bad)
				}
			}
			if k := unresolvedKey.FindString(out); k != "" {
				t.Errorf("%s %s: an unresolved key %q", lang, name, k)
			}
			title := out[:strings.Index(out, "</title>")]
			if strings.Contains(title, "&lt;") || strings.Contains(title, "<time") {
				t.Errorf("%s %s: <title> carries markup: %q", lang, name, title)
			}
			for _, want := range []string{
				`data-umami-impression="gift-page-shown"`,
				`data-umami-impression-state="` + p.LinkState + `"`,
				`og:image" content="https://webtor.example/gift-card.png"`,
				`og:image:width" content="1200"`,
				`og:image:height" content="630"`,
				`name="twitter:card" content="summary_large_image"`,
			} {
				if !strings.Contains(out, want) {
					t.Errorf("%s %s: no %s", lang, name, want)
				}
			}
			// A page's header starts with its H1 (docs/uikit.html): nothing
			// badge-like between the section's start and the first <h1>.
			if main := out[strings.Index(out, "<section"):]; !strings.Contains(main, "<h1") || strings.Contains(main[:strings.Index(main, "<h1")], "badge") {
				t.Errorf("%s %s: a badge above the H1, or no H1", lang, name)
			}
			// No full stop right after a date: ru Intl with a year ends on
			// "г." (docs/i18n.md).
			if strings.Contains(out, "</time>.") || strings.Contains(out, "</time>。") {
				t.Errorf("%s %s: a full stop right after a date", lang, name)
			}
			// One main button per screen, pink and full width (spec FP-08 B2),
			// its label 1rem as the mockup's .btn-lg, not daisyUI's 1.125rem.
			const mainBtn = `class="btn btn-pink btn-lg w-full text-base"`
			var wants []string
			switch p.View {
			case "anon":
				wants = []string{`href="[` + lang + `]/gift/` + giftCode + `?sign-in=1" ` + mainBtn, `data-umami-impression-auth="anon"`,
					`<span class="gradient-text">Gold</span>`}
			case "confirm":
				// The pass's end date, in the sentence with the address.
				wants = []string{`action="[` + lang + `]/gift/` + giftCode + `"`, `name="_csrf"`, `value="tok"`, `<button type="submit" ` + mainBtn + ` data-umami-event="gift-activate"`,
					string(ends), `<span class="inline-block max-w-full break-all">viewer@example.com</span>`, `data-umami-impression-auth="user"`}
			case "success":
				wants = []string{`href="[` + lang + `]/" ` + mainBtn + `>` + template.HTMLEscapeString(h.T(lang, "gift.watch")) + `<`,
					`href="[` + lang + `]/profile" class="btn btn-soft w-full"`}
			case "refused":
				wants = []string{`data-umami-impression="gift-refused-shown" data-umami-impression-reason="` + p.Reason + `"`}
			}
			for _, want := range wants {
				if !strings.Contains(out, want) {
					t.Errorf("%s %s: no %s", lang, name, want)
				}
			}
			// No promo plan here: no refusal has a pink button (the trial's
			// is TestGiftRefusalsToTheMockup's).
			if n, want := strings.Count(out, "btn-pink"), map[bool]int{true: 0, false: 1}[p.View == "refused"]; n != want {
				t.Errorf("%s %s: %d pink buttons, want %d", lang, name, n, want)
			}
			// The view alone: the real layout prints the path, code included.
			// The giver's own link is there to copy.
			if p.View != "anon" && p.View != "confirm" && p.Reason != "self" && strings.Contains(out, giftCode) {
				t.Errorf("%s %s: the view puts the code where no button needs it", lang, name)
			}
		}
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "page", &web.Context{Lang: "ru", Data: views["anon"], User: &auth.User{}}); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); !strings.Contains(out, `og:title" content="Вам подарили 1`+" "+`неделю Gold"`) {
		t.Errorf("ru og:title does not quote the link: %q", out[:min(len(out), 600)])
	}
	buf.Reset()
	if err := tpl.ExecuteTemplate(&buf, "page", &web.Context{Lang: "en", Data: views["anon"], User: &auth.User{}}); err != nil {
		t.Fatal(err)
	}
	// og:description quotes what the link's tier includes (spec: og:title and
	// og:description from the link's gift), after the lead: a messenger shows
	// two lines, and "no card, no subscription" is what they must carry.
	ogDesc := regexp.MustCompile(`og:description" content="([^"]*)"`)
	m := ogDesc.FindStringSubmatch(buf.String())
	if lead := template.HTMLEscapeString(h.T("en", "gift.lead")) + " \u00b7 "; m == nil || !strings.HasPrefix(m[1], lead) || !strings.Contains(m[1][len(lead):], "Download speed up to 50\u00a0Mbps") {
		t.Errorf("en og:description: %q, want the lead, then the tier", m)
	}
	// A refusal's is its text alone.
	buf.Reset()
	if err := tpl.ExecuteTemplate(&buf, "page", &web.Context{Lang: "en", Data: views["refused expired"], User: &auth.User{}}); err != nil {
		t.Fatal(err)
	}
	if m := ogDesc.FindStringSubmatch(buf.String()); m == nil || m[1] != template.HTMLEscapeString(h.T("en", "gift.refused.expired.text")) {
		t.Errorf("en refused og:description: %q", m)
	}
}

// The tier and the address go into a sentence as HTML: escaped.
func TestGiftHTMLPiecesAreEscaped(t *testing.T) {
	if got := (&page{Tier: `<b>Gold</b>`}).TierHTML(); strings.Contains(string(got), "<b>") {
		t.Errorf("TierHTML = %q", got)
	}
	if got := emailHTML(`"<b>"@example.com`); strings.Contains(string(got), "<b>") {
		t.Errorf("emailHTML = %q", got)
	}
}

// Each refusal as the Refusals mockup draws it (spec FP-08 B2, Refusals
// 1–7, m1): its icon and tone — pink, the link does not work; cyan, it
// works but not for this account; amber, later — and its one button.
func TestGiftRefusalsToTheMockup(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	trial := &offer.Offer{Tier: "silver", TrialDays: 7, URL: "https://checkout.example/trial"}
	promo := trial
	tpl := giftView(h, func() *offer.Offer { return promo })
	tier := func(id uint32) *claims.Data { return &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: id}}} }
	free, paid := tier(0), tier(2)
	render := func(lang string, p *page, cl *claims.Data) string {
		t.Helper()
		var buf bytes.Buffer
		ctx := &web.Context{Lang: lang, CSRF: "tok", Data: p, User: &auth.User{ID: uuid.NewV4(), Email: "viewer@example.com"}, Claims: cl}
		if err := tpl.ExecuteTemplate(&buf, "page", ctx); err != nil {
			t.Fatalf("%s %s: %v", lang, p.Reason, err)
		}
		return buf.String()
	}
	// between is the part of s from the first from to the next to after it.
	between := func(s, from, to string) string {
		i := strings.Index(s, from)
		if i < 0 {
			return ""
		}
		s = s[i:]
		if j := strings.Index(s, to); j >= 0 {
			return s[:j]
		}
		return s
	}
	const (
		pink, cyan, amber = "bg-w-pink/10 text-w-pinkL", "bg-w-cyan/10 text-w-cyan", "bg-warning/10 text-warning"
	)
	icons := map[string]string{
		"cross":  `<path d="M15 9l-6 6M9 9l6 6"/>`,
		"clock":  `<polyline points="12 6 12 12 16 14"/>`,
		"person": `<circle cx="12" cy="7" r="4"/>`,
		"gift":   `<path d="M2 7h20v5H2z"/>`,
		"heart":  `<path d="M4.318 6.318`,
		"link":   `<path d="M10 13a5 5 0 0 0 7.54.54`,
		"bang":   `<path d="M12 8v4M12 16h.01"/>`,
	}
	esc := template.HTMLEscapeString
	home := func(lang string) string {
		return `<a href="[` + lang + `]/" class="btn btn-soft btn-sm">` + esc(h.T(lang, "gift.home")) + `</a>`
	}
	plans := func(lang string) string {
		return `<a href="[` + lang + `]/donate" class="btn btn-soft btn-sm">` + esc(h.T(lang, "gift.plans")) + `</a>`
	}
	link := "https://webtor.example/gift/" + giftCode
	copyLink := func(lang string) string {
		return `<button type="button" class="btn btn-soft btn-sm gap-1.5" data-gift-copy="` + link + `" data-copied-text="` + esc(h.T(lang, "profile.gift.copied")) + `">`
	}
	trialBtn := func(lang string) string {
		href, _ := offer.TrialURL(lang, offer.FromFriendsPassRefused, trial)
		return `<a href="` + href + `" class="btn btn-pink btn-lg w-full text-base">` + esc(h.Tn(lang, "donate.patreon.trial", 7, "Tier", "Silver")) + `</a>`
	}
	cases := []struct {
		reason, tone, icon string
		button             func(lang string) string
	}{
		{"not_found", pink, "cross", home},
		{"used", pink, "cross", home},
		{"giver_not_paying", pink, "cross", home},
		{"expired", pink, "clock", home},
		{"not_new", cyan, "person", trialBtn}, // free, and the promo plan has a trial
		{"already_received", cyan, "gift", plans},
		{"has_tier", cyan, "heart", plans},
		{"patreon_history", cyan, "heart", plans},
		{"self", cyan, "link", copyLink},
		{"unavailable", amber, "bang", home},
	}
	for _, lang := range i18n.SupportedLangs {
		for _, c := range cases {
			p := refused(c.reason, "active")
			if c.reason == "self" {
				p.LinkURL = link
			}
			out := render(lang, p, free)
			card := between(out, `data-umami-impression="gift-refused-shown"`, "</h1>")
			badge := between(card, `<div class="w-10 h-10`, "</div>")
			if !strings.Contains(badge, c.tone) {
				t.Errorf("%s %s: icon not in %q: %s", lang, c.reason, c.tone, badge)
			}
			for name, path := range icons {
				if strings.Contains(badge, path) != (name == c.icon) {
					t.Errorf("%s %s: icon %s drawn %v, want only %s: %s", lang, c.reason, name, strings.Contains(badge, path), c.icon, badge)
				}
			}
			buttons := between(out, `<div class="mt-1.5">`, "</section>")
			if want := c.button(lang); !strings.Contains(buttons, want) {
				t.Errorf("%s %s: no %s in %s", lang, c.reason, want, buttons)
			}
			if n := strings.Count(buttons, `class="btn `); n != 1 {
				t.Errorf("%s %s: %d buttons, want 1: %s", lang, c.reason, n, buttons)
			}
			if n, want := strings.Count(out, "btn-pink"), map[bool]int{true: 1, false: 0}[c.reason == "not_new"]; n != want {
				t.Errorf("%s %s: %d pink buttons, want %d", lang, c.reason, n, want)
			}
		}

		// "Not new" leads into the trial with the plan's name, never a
		// literal one: one paragraph, one string, so each locale joins its
		// own sentences (zh with no space after 。).
		out := render(lang, refused("not_new", "active"), free)
		intro := `<p class="text-sm text-w-sub leading-relaxed">` + esc(h.Tp(lang, "gift.refused.notNew.textTrial", "Tier", "Silver")) + `</p>`
		if !strings.Contains(out, intro) {
			t.Errorf("%s not_new: no %q", lang, intro)
		}
		if m := spaceAfterFullWidth.FindString(out); m != "" {
			t.Errorf("%s not_new: a space after full-width punctuation %q", lang, m)
		}
		// Where the site would not offer this visitor the trial — paying,
		// no claims to tell, a promo plan without a trial, nothing on
		// sale — only "Home", and no lead-in.
		for name, run := range map[string]func() string{
			"paid":     func() string { return render(lang, refused("not_new", "active"), paid) },
			"noClaims": func() string { return render(lang, refused("not_new", "active"), nil) },
			"noTrial": func() string {
				promo = &offer.Offer{Tier: "silver", URL: "https://checkout.example/plain"}
				defer func() { promo = trial }()
				return render(lang, refused("not_new", "active"), free)
			},
			"noPromo": func() string {
				promo = nil
				defer func() { promo = trial }()
				return render(lang, refused("not_new", "active"), free)
			},
		} {
			out := run()
			if !strings.Contains(out, home(lang)) || strings.Contains(out, "btn-pink") || strings.Contains(out, "trial") {
				t.Errorf("%s not_new %s: want Home alone: %s", lang, name, between(out, `data-umami-impression="gift-refused-shown"`, "</section>"))
			}
		}

		// "Not found" is not "used": an unknown, mistyped or revoked code.
		gone, notFound := render(lang, refused("used", "redeemed"), free), render(lang, refused("not_found", "not_found"), free)
		goneText, notFoundText := esc(h.T(lang, "gift.refused.gone.text")), esc(h.T(lang, "gift.refused.notFound.text"))
		if goneText == notFoundText || !strings.Contains(gone, goneText) || !strings.Contains(notFound, notFoundText) || strings.Contains(notFound, goneText) {
			t.Errorf("%s: not_found reads %q, used %q", lang, notFoundText, goneText)
		}

		// The giver's own link: without JS the address as text, and the
		// button that does nothing there hidden.
		self := &page{View: "refused", Reason: "self", LinkState: "active", LinkURL: link}
		if want := `<noscript><style>[data-gift-copy]{display:none}</style><p class="font-mono text-[13px] text-w-text break-all">` + link + `</p></noscript>`; !strings.Contains(render(lang, self, free), want) {
			t.Errorf("%s self: no %s", lang, want)
		}
	}
}
