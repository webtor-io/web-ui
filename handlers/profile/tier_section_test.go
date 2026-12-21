package profile

import (
	"bytes"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/handlers/gift"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/notification"
	"github.com/webtor-io/web-ui/services/vault"
	web "github.com/webtor-io/web-ui/services/web"
)

// The partial reads claims through two field paths and two helpers; the test
// supplies the same shapes by hand so it exercises the template, not the
// claims client.
type tierTestClaims struct {
	Context struct{ Tier struct{ Name string } }
	Claims  struct{ Connection struct{ Rate *uint64 } }
}

type tierTestCtx struct {
	Lang   string
	CSRF   string
	User   *auth.User
	Claims *tierTestClaims
	Data   *Data
}

func newTierRenderer(t *testing.T) *template.Template {
	t.Helper()
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	tmpl, err := template.New("tier.html").Funcs(template.FuncMap{
		"t":        h.T,
		"tp":       h.Tp,
		"tpHTML":   h.TpHTML,
		"tn":       h.Tn,
		"langPath": func(lang, p string) string { return "[" + lang + "]" + p },
		"tierName": func(c *tierTestClaims) string { return c.Context.Tier.Name },
		"hasAds":   func(*tierTestClaims) bool { return false },
		"asset":    func(name string) template.HTML { return template.HTML("[asset:" + name + "]") },
		// services/web WithContext, with the test's context type.
		"withContext": func(ctx, data any) map[string]any { return map[string]any{"Ctx": ctx, "Data": data} },
	}).ParseFiles("../../templates/partials/profile/tier.html", "../../templates/partials/gift/vault_saved.html")
	if err != nil {
		t.Fatal(err)
	}
	return tmpl
}

func renderTier(t *testing.T, tmpl *template.Template, lang, tier string, d *Data) string {
	t.Helper()
	return renderTierAs(t, tmpl, lang, tier, d, &auth.User{})
}

func renderTierAs(t *testing.T, tmpl *template.Template, lang, tier string, d *Data, u *auth.User) string {
	t.Helper()
	cl := &tierTestClaims{}
	cl.Context.Tier.Name = tier
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "profile/tier", &tierTestCtx{Lang: lang, CSRF: "csrf-token", User: u, Claims: cl, Data: d}); err != nil {
		t.Fatalf("lang=%s tier=%s: %v", lang, tier, err)
	}
	return buf.String()
}

var patreonBilling = notification.Billing{
	Provider:       "Patreon",
	ManageURL:      "https://www.patreon.com/settings/memberships",
	CancelGuideURL: "https://support.patreon.com/hc/en-us/articles/360005502572-Canceling-a-paid-membership",
	TrialDays:      7,
}

func TestTierCardNamesTheBillingProviderOnPaidTiers(t *testing.T) {
	tmpl := newTierRenderer(t)
	for _, lang := range i18n.SupportedLangs {
		out := renderTier(t, tmpl, lang, "silver", &Data{Billing: patreonBilling})
		if !strings.Contains(out, patreonBilling.ManageURL) || !strings.Contains(out, `data-umami-event="profile-billing-manage"`) {
			t.Errorf("lang=%s: paid card must link the provider's manage page", lang)
		}
		if !strings.Contains(out, patreonBilling.CancelGuideURL) || !strings.Contains(out, `data-umami-event="profile-billing-cancel-guide"`) {
			t.Errorf("lang=%s: paid card must link the cancellation guide", lang)
		}
		if strings.Count(out, "Patreon") < 2 {
			t.Errorf("lang=%s: both the sentence and the button must name the provider", lang)
		}
		if strings.Contains(out, "profile.billing.") || strings.Contains(out, "{{.Provider}}") {
			t.Errorf("lang=%s: unresolved translation:\n%s", lang, out)
		}
	}
}

// Nothing to manage on the free tier, and nothing to say where no provider is
// configured — a self-hosted instance handing out tiers has no Patreon page.
func TestTierCardStaysSilentOnFreeTierAndWithoutProvider(t *testing.T) {
	tmpl := newTierRenderer(t)
	for name, tc := range map[string]struct {
		tier    string
		billing notification.Billing
	}{
		"free tier":   {"free", patreonBilling},
		"no provider": {"silver", notification.Billing{}},
	} {
		out := renderTier(t, tmpl, "en", tc.tier, &Data{Billing: tc.billing})
		if strings.Contains(out, "profile-billing-manage") || strings.Contains(out, "patreon.com") {
			t.Errorf("%s: billing line must not render:\n%s", name, out)
		}
	}
}

// The button starts the flow, so it is a POST carrying the CSRF token: the
// GET of the same URL only asks (handlers/patreonlink confirm).
func TestTierOffersPatreonLinkOnFree(t *testing.T) {
	out := renderTier(t, newTierRenderer(t), "en", "free", &Data{PatreonLinkEnabled: true})
	for _, want := range []string{`<form method="post" action="[en]/profile/patreon/link"`, `name="_csrf" value="csrf-token"`, `data-umami-event="profile-patreon-link"`, "Link Patreon"} {
		if !strings.Contains(out, want) {
			t.Errorf("free card must contain %q:\n%s", want, out)
		}
	}
}

func TestTierHidesPatreonLinkWhenPaidOrUnconfigured(t *testing.T) {
	tmpl := newTierRenderer(t)
	for name, c := range map[string]struct {
		tier string
		on   bool
	}{"paid": {"silver", true}, "unconfigured": {"free", false}} {
		if out := renderTier(t, tmpl, "en", c.tier, &Data{PatreonLinkEnabled: c.on}); strings.Contains(out, "/profile/patreon/link") {
			t.Errorf("%s: link must not render", name)
		}
	}
}

// Where a Patreon sign-in lands, at any tier. A link made with the button
// shows its date and Unlink, and hides "Link Patreon" (unlink first). An id
// a Patreon sign-in attached says so without Unlink: the next sign-in would
// attach it again. "No membership yet" only on the free tier, and the tier
// is never said to come from Patreon.
func TestTierShowsWherePatreonSignInLands(t *testing.T) {
	tmpl := newTierRenderer(t)
	id := "777"
	// 01:30 MSK on the 12th is still the 11th in UTC, the date shown.
	at := time.Date(2026, 12, 12, 1, 30, 0, 0, time.FixedZone("MSK", 3*3600))
	linked := &auth.User{PatreonUserID: &id, PatreonLinkedAt: &at}
	signedIn := &auth.User{PatreonUserID: &id}
	const (
		linkedOn = "Patreon linked on 2026-12-11"
		signIn   = "Signing in with Patreon opens this account."
		noTier   = "no active membership yet"
		unlink   = `href="[en]/profile/patreon/unlink"`
		link     = `action="[en]/profile/patreon/link"`
		// The linkedPaid banner's claim; the status itself never makes it.
		fromPatreon = "your plan is now active"
	)
	for name, c := range map[string]struct {
		tier    string
		u       *auth.User
		off     bool
		want    []string
		mustNot []string
	}{
		"linked, free":     {"free", linked, false, []string{linkedOn, signIn, noTier, unlink, `data-umami-event="profile-patreon-unlink"`}, []string{link}},
		"linked, paid":     {"silver", linked, false, []string{linkedOn, signIn, unlink}, []string{noTier, link, fromPatreon}},
		"sign-in, paid":    {"silver", signedIn, false, []string{signIn}, []string{linkedOn, unlink, link}},
		"sign-in, free":    {"free", signedIn, false, []string{signIn, link}, []string{linkedOn, unlink, noTier}},
		"no id, free":      {"free", &auth.User{}, false, []string{link}, []string{signIn, linkedOn, unlink}},
		"no id, paid":      {"silver", &auth.User{}, false, nil, []string{signIn, linkedOn, unlink, link}},
		"linked, flow off": {"free", linked, true, nil, []string{signIn, linkedOn, unlink, link}},
	} {
		out := renderTierAs(t, tmpl, "en", c.tier, &Data{PatreonLinkEnabled: !c.off}, c.u)
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: missing %q:\n%s", name, w, out)
			}
		}
		for _, w := range c.mustNot {
			if strings.Contains(out, w) {
				t.Errorf("%s: must not contain %q:\n%s", name, w, out)
			}
		}
	}
	// Every language renders the linked status with the date and no raw key.
	for _, lang := range i18n.SupportedLangs {
		out := renderTierAs(t, tmpl, lang, "free", &Data{PatreonLinkEnabled: true}, linked)
		if !strings.Contains(out, "2026-12-11") {
			t.Errorf("%s: link date missing:\n%s", lang, out)
		}
		for _, bad := range []string{"profile.patreon.", "<no value>", "{{"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: %q in output:\n%s", lang, bad, out)
			}
		}
	}
}

func TestTierShowsLinkOutcome(t *testing.T) {
	tmpl := newTierRenderer(t)
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	for _, lang := range []string{"en", "ru"} {
		for key, impression := range map[string]string{
			"profile.patreon.linkedPaid":    "patreon-link-paid",
			"profile.patreon.linkedFree":    "patreon-link-free",
			"profile.patreon.failed":        "patreon-link-failed",
			"profile.patreon.linkedPending": "",
			"profile.patreon.unlinked":      "",
		} {
			out := renderTier(t, tmpl, lang, "silver", &Data{PatreonResult: key})
			// Every result shows its copy; pending most of all, which keeps
			// a provider failure from looking like nothing happened.
			if copy := template.HTMLEscapeString(h.T(lang, key)); !strings.Contains(out, copy) {
				t.Errorf("%s %s: banner copy %q missing", lang, key, copy)
			}
			if impression != "" && !strings.Contains(out, `data-umami-impression="`+impression+`"`) {
				t.Errorf("%s %s: missing impression %s", lang, key, impression)
			}
			// Nothing sends a data-umami-impression on its own: the av
			// binding in private_refusal.js does, for the element its script
			// sits in.
			if impression != "" {
				_, banner, _ := strings.Cut(out, `data-umami-impression="`+impression+`"`)
				banner, _, _ = strings.Cut(banner, "</div>")
				if !strings.Contains(banner, "[asset:private_refusal.js]") {
					t.Errorf("%s %s: impression %s is never sent: no private_refusal.js inside its element", lang, key, impression)
				}
			}
			if impression == "" && strings.Contains(out, "data-umami-impression") {
				t.Errorf("%s %s: must carry no impression", lang, key)
			}
			if strings.Contains(out, "profile.patreon.") {
				t.Errorf("%s %s: raw key in output:\n%s", lang, key, out)
			}
		}
	}
	// A key that is not ours renders no banner here.
	if out := renderTier(t, tmpl, "en", "silver", &Data{ErrKey: "profile.email.sent"}); strings.Contains(out, "profile.email") || strings.Contains(out, "alert") {
		t.Errorf("foreign key leaked into the tier card")
	}
}

func TestSplitErrKey(t *testing.T) {
	for _, k := range []string{"profile.patreon.linkedPaid", "profile.patreon.linkedFree", "profile.patreon.linkedPending", "profile.patreon.failed", "profile.patreon.unlinked"} {
		if e, p := splitErrKey(k); e != "" || p != k {
			t.Errorf("%s: got err=%q patreon=%q", k, e, p)
		}
	}
	if e, p := splitErrKey("profile.email.invalid"); e != "profile.email.invalid" || p != "" {
		t.Errorf("foreign key: got err=%q patreon=%q", e, p)
	}
}

// A section that prints ErrKey in red must stay clean for a Patreon result.
func TestPatreonResultIsNotPrintedAsErrorElsewhere(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	tmpl, err := template.New("t").Funcs(template.FuncMap{
		"t": h.T, "tp": h.Tp, "tn": h.Tn,
		"isPaid":   func(any) bool { return false },
		"asset":    func(string) template.HTML { return "" },
		"langPath": func(lang, p string) string { return "[" + lang + "]" + p },
	}).ParseFiles("../../templates/partials/profile/torznab_indexers.html")
	if err != nil {
		t.Fatal(err)
	}
	e, p := splitErrKey("profile.patreon.linkedPaid")
	var buf bytes.Buffer
	ctx := map[string]any{"Lang": "en", "Claims": nil, "Data": &Data{ErrKey: e, PatreonResult: p}}
	if err := tmpl.ExecuteTemplate(&buf, "profile/torznab_indexers", ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "text-error") || strings.Contains(buf.String(), "Patreon linked") {
		t.Error("Patreon result leaked into the Torznab section")
	}
}

// A gift from a friend that pays nothing: the branch under the tier's badges
// (the RecipientProfile mockup) with its end, the badge, the recipient's text
// and "Plans and prices" as a quiet link; no "manage on Patreon" block (there
// is nothing to manage), and the Patreon link question is offered: the gift
// counts as free.
func TestTierCardGiftBranch(t *testing.T) {
	tmpl := newTierRenderer(t)
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	g := &gift.GiftRecipient{Tier: "Silver", UntilHTML: `<time datetime="2027-01-10T15:04:05Z" data-localize-date="datetime">2027-01-10 15:04 UTC</time>`, RealFree: true}
	for _, lang := range i18n.SupportedLangs {
		out := renderTier(t, tmpl, lang, "silver", &Data{Billing: patreonBilling, Gift: g, PatreonLinkEnabled: true})
		until := string(h.TpHTML(lang, "profile.gift.until", "Date", g.UntilHTML))
		for _, want := range []string{
			until,
			template.HTMLEscapeString(h.Tp(lang, "profile.gift.recipientText", "Tier", "Silver")),
			// A quiet link, as "What is Vault?": no button in the card but
			// the Patreon one.
			`<a href="[` + lang + `]/donate" class="text-sm text-w-muted hover:text-w-sub link link-hover">` + template.HTMLEscapeString(h.T(lang, "profile.gift.plans")) + `</a>`,
			`action="[` + lang + `]/profile/patreon/link"`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("lang=%s: missing %q:\n%s", lang, want, out)
			}
		}
		if _, h2, _ := strings.Cut(out, "<h2"); !strings.Contains(strings.SplitN(h2, "</h2>", 2)[0], ">"+template.HTMLEscapeString(h.T(lang, "profile.gift.badge"))+"<") {
			t.Errorf("lang=%s: the heading carries no gift badge:\n%s", lang, out)
		}
		// The branch comes after the tier's badges, behind a rule.
		if i, j := strings.Index(out, `<div class="mt-5 pt-4 border-t border-w-line/40">`+"\n"), strings.Index(out, template.HTMLEscapeString(h.T(lang, "profile.tier.adFree"))); i < 0 || j < 0 || i < j || !strings.Contains(out[i:], until) {
			t.Errorf("lang=%s: the gift branch is not under the badges behind a rule:\n%s", lang, out)
		}
		// No pink buttons in the profile (owner, 19.12; docs/uikit.html).
		if strings.Contains(out, "btn-pink") {
			t.Errorf("lang=%s: btn-pink in the profile:\n%s", lang, out)
		}
		if strings.Contains(out, `data-umami-event="profile-billing-manage"`) {
			t.Errorf("lang=%s: a gift that pays nothing has no billing block:\n%s", lang, out)
		}
		// Once, as a direct child of the card root (av takes the parent).
		if n := strings.Count(out, "[asset:profile/tier.js]"); n != 1 || strings.Index(out, "[asset:profile/tier.js]") > strings.Index(out, "<h2") {
			t.Errorf("lang=%s: profile/tier.js %d times, or not before the heading:\n%s", lang, n, out)
		}
		for _, bad := range []string{"profile.gift.", "<no value>", "{{"} {
			if strings.Contains(out, bad) {
				t.Errorf("lang=%s: %q in output:\n%s", lang, bad, out)
			}
		}
	}
	out := renderTier(t, tmpl, "ru", "silver", &Data{Billing: patreonBilling, Gift: g, PatreonLinkEnabled: true})
	for _, want := range []string{"Подарок от друга — до", "Карта не привязана"} {
		if !strings.Contains(out, want) {
			t.Errorf("ru: missing %q", want)
		}
	}
	if strings.Contains(out, "12\u00a0GB") {
		t.Errorf("ru: nothing saved in Vault, yet a Vault line:\n%s", out)
	}

	// Something saved in Vault: its line under the gift's end, in every
	// language, as a quiet line of the branch.
	saved := *g
	saved.VaultSaved = &vault.VaultSaved{Count: 2, Bytes: 12 << 30, DeleteAfter: 7 * 24 * time.Hour}
	for _, lang := range i18n.SupportedLangs {
		out := renderTier(t, tmpl, lang, "silver", &Data{Billing: patreonBilling, Gift: &saved, PatreonLinkEnabled: true})
		line := `<p class="text-xs text-w-sub leading-relaxed max-w-[620px] mt-2">` +
			template.HTMLEscapeString(h.Tp(lang, "gift.vault.saved", "Count", 2, "Size", "12\u00a0GB"))
		if !strings.Contains(out, line) {
			t.Errorf("lang=%s: no Vault line %q:\n%s", lang, line, out)
		}
		if strings.Contains(out, "gift.vault.") {
			t.Errorf("lang=%s: a raw gift.vault key:\n%s", lang, out)
		}
	}
}

// Bronze bought under a Silver gift: the branch, the billing block under it
// (the way to cancel is not lost), no "No card attached" and no Patreon link
// question. No Vault line either: "deleted unless you subscribe" is not true
// of a subscriber, and neither the end strip nor the letter goes to them.
func TestTierCardGiftWithAPaidLowerTier(t *testing.T) {
	out := renderTier(t, newTierRenderer(t), "en", "silver", &Data{Billing: patreonBilling, PatreonLinkEnabled: true,
		Gift: &gift.GiftRecipient{Tier: "Silver", UntilHTML: "x", Paying: true,
			VaultSaved: &vault.VaultSaved{Count: 2, Bytes: 12 << 30, DeleteAfter: 7 * 24 * time.Hour}}})
	for _, want := range []string{"A gift from a friend — until x", `data-umami-event="profile-billing-manage"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"No card attached", "/donate", "/profile/patreon/link", "12\u00a0GB"} {
		if strings.Contains(out, bad) {
			t.Errorf("must not contain %q:\n%s", bad, out)
		}
	}
}

// A claims-provider older than Friends Pass (no Gift): the card as before,
// without the badge, the branch or its script.
func TestTierCardWithoutAGift(t *testing.T) {
	out := renderTier(t, newTierRenderer(t), "en", "silver", &Data{Billing: patreonBilling, PatreonLinkEnabled: true})
	for _, bad := range []string{">Gift<", "A gift from a friend", "/donate", "[asset:profile/tier.js]"} {
		if strings.Contains(out, bad) {
			t.Errorf("must not contain %q:\n%s", bad, out)
		}
	}
}

// Nothing in /profile is pink (owner, 19.12): the render tests above cover
// the tier card and the giver block in their states; this covers every
// template the page draws from, the strips included, whatever state renders
// them. The navbar's Donate is the layout's, not the page's.
func TestProfileHasNoPinkButton(t *testing.T) {
	files := []string{"../../templates/partials/gift/strips.html"}
	for _, pattern := range []string{"../../templates/views/profile/*.html", "../../templates/partials/profile/*.html"} {
		m, err := filepath.Glob(pattern)
		if err != nil || len(m) == 0 {
			t.Fatalf("%s: %v, %d files", pattern, err, len(m))
		}
		files = append(files, m...)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "btn-pink") {
			t.Errorf("%s: btn-pink in the profile", f)
		}
	}
}

var periodStates = []string{"renewing", "cancelled", "trial", "prepaid", "fixed"}

// The line under the tier's name (tierCard): in every language and state the
// moment is a <time> the browser rewrites, with the UTC ISO text left for a
// page without JS, no raw key, and the card's one profile/tier.js that does
// the rewrite.
func TestTierPeriodRowInEveryLanguage(t *testing.T) {
	tmpl := newTierRenderer(t)
	at := time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC)
	for _, lang := range i18n.SupportedLangs {
		for _, st := range periodStates {
			out := renderTier(t, tmpl, lang, "silver", &Data{TierPeriod: &TierPeriod{
				Key: "profile.period." + st, AtHTML: web.LocalTimeHTML(at, st != "renewing")}})
			for _, want := range []string{`<time datetime="2027-01-12T00:00:00Z"`, "2027-01-12"} {
				if !strings.Contains(out, want) {
					t.Errorf("%s %s: missing %q:\n%s", lang, st, want, out)
				}
			}
			for _, bad := range []string{"profile.period.", "{{", "<no value>"} {
				if strings.Contains(out, bad) {
					t.Errorf("%s %s: %q in output:\n%s", lang, st, bad, out)
				}
			}
			if n := strings.Count(out, "[asset:profile/tier.js]"); n != 1 {
				t.Errorf("%s %s: profile/tier.js %d times", lang, st, n)
			}
			// Under the heading, above the tier's badges.
			if h2, line, badge := strings.Index(out, "</h2>"), strings.Index(out, "<time"), strings.Index(out, "badge-sm"); !(h2 < line && line < badge) {
				t.Errorf("%s %s: the line is not between the heading and the badges:\n%s", lang, st, out)
			}
		}
	}
}

// A manual tier without an end: the line says so, with no date in it.
func TestTierPerpetualRowInEveryLanguage(t *testing.T) {
	tmpl := newTierRenderer(t)
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	for _, lang := range i18n.SupportedLangs {
		out := renderTier(t, tmpl, lang, "gold", &Data{TierPeriod: &TierPeriod{Key: "profile.period.perpetual"}})
		text := template.HTMLEscapeString(h.T(lang, "profile.period.perpetual"))
		if text == "" || text == "profile.period.perpetual" || !strings.Contains(out, text) {
			t.Errorf("%s: missing the no-end line %q:\n%s", lang, text, out)
		}
		for _, bad := range []string{"<time", "profile.period.", "{{", "<no value>"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: %q in output:\n%s", lang, bad, out)
			}
		}
		if h2, line, badge := strings.Index(out, "</h2>"), strings.Index(out, text), strings.Index(out, "badge-sm"); !(h2 < line && line < badge) {
			t.Errorf("%s: the line is not between the heading and the badges:\n%s", lang, out)
		}
	}
}

// ru Intl ends a date with a year in "г.": a dot right after it would double.
func TestPeriodKeysPutNoDotAfterDate(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	for _, lang := range i18n.SupportedLangs {
		for _, st := range periodStates {
			if s := h.Tp(lang, "profile.period."+st, "Date", "§"); !strings.Contains(s, "§") || strings.Contains(s, "§.") {
				t.Errorf("%s %s: %q", lang, st, s)
			}
		}
	}
}

// A tier paid outside Patreon (crypto, manual, no patreon.member row) has
// nothing to manage there; without the field the block stays as before.
func TestTierBillingElsewhereHidesPatreonBlock(t *testing.T) {
	tmpl := newTierRenderer(t)
	for elsewhere, want := range map[bool]bool{false: true, true: false} {
		out := renderTier(t, tmpl, "en", "silver", &Data{Billing: patreonBilling, BillingElsewhere: elsewhere})
		if got := strings.Contains(out, `data-umami-event="profile-billing-manage"`); got != want {
			t.Errorf("BillingElsewhere=%v: billing block %v, want %v", elsewhere, got, want)
		}
	}
}

// A patron whose card was declined is on the free card: the yellow notice
// with the way to fix it on Patreon, and none of the texts that would be
// wrong for them — "no membership yet", "link Patreon", the linkedFree
// flash's "refresh in a few minutes, relink".
func TestTierDeclinedBanner(t *testing.T) {
	tmpl := newTierRenderer(t)
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	d := &Data{Billing: patreonBilling, Declined: &Declined{Charge: "renewal"}, PatreonLinkEnabled: true}
	for _, lang := range i18n.SupportedLangs {
		out := renderTier(t, tmpl, lang, "free", d)
		for _, want := range []string{
			`data-umami-impression="profile-payment-declined-shown" data-umami-impression-kind="renewal"`,
			`<a href="https://www.patreon.com/settings/memberships" target="_blank" rel="noopener" data-umami-event="profile-payment-declined-fix" data-umami-event-kind="renewal"`,
			template.HTMLEscapeString(h.T(lang, "profile.declined.title")),
			template.HTMLEscapeString(h.T(lang, "profile.declined.text")),
			template.HTMLEscapeString(h.T(lang, "profile.declined.cta")),
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: missing %q:\n%s", lang, want, out)
			}
		}
		for _, bad := range []string{"profile.declined.", `role="alert"`, "<no value>"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: %q in output:\n%s", lang, bad, out)
			}
		}
		if n := strings.Count(out, "[asset:profile/tier.js]"); n != 1 {
			t.Errorf("%s: profile/tier.js %d times", lang, n)
		}
		// Right under the heading, above the tier's badges.
		if h2, b, badge := strings.Index(out, "</h2>"), strings.Index(out, "profile-payment-declined-shown"), strings.Index(out, "badge-sm"); !(h2 < b && b < badge) {
			t.Errorf("%s: the notice is not between the heading and the badges:\n%s", lang, out)
		}
	}

	id := "777"
	at := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	out := renderTierAs(t, tmpl, "en", "free", d, &auth.User{PatreonUserID: &id, PatreonLinkedAt: &at})
	if strings.Contains(out, "no active membership yet") || !strings.Contains(out, `href="[en]/profile/patreon/unlink"`) {
		t.Errorf("linked: \"no membership yet\" must go, Unlink must stay:\n%s", out)
	}
	if out := renderTier(t, tmpl, "en", "free", d); strings.Contains(out, template.HTMLEscapeString(h.T("en", "profile.patreon.linkQuestion"))) {
		t.Errorf("not linked: no link question beside the notice:\n%s", out)
	}
	flash := *d
	flash.PatreonResult = "profile.patreon.linkedFree"
	if out := renderTier(t, tmpl, "en", "free", &flash); strings.Contains(out, "patreon-link-free") {
		t.Errorf("the linkedFree flash beside the notice:\n%s", out)
	}
	if out := renderTier(t, tmpl, "en", "free", &Data{Billing: patreonBilling, PatreonLinkEnabled: true}); strings.Contains(out, "[asset:profile/tier.js]") || strings.Contains(out, "profile-payment-declined") {
		t.Errorf("no notice and no line: no notice and no script:\n%s", out)
	}
}
