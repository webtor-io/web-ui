package profile

import (
	"bytes"
	"html/template"
	"os"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/notification"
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
	Claims *tierTestClaims
	Data   *Data
}

func newTierRenderer(t *testing.T) *template.Template {
	t.Helper()
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	tmpl, err := template.New("tier.html").Funcs(template.FuncMap{
		"t":        h.T,
		"tp":       h.Tp,
		"langPath": func(lang, p string) string { return "[" + lang + "]" + p },
		"tierName": func(c *tierTestClaims) string { return c.Context.Tier.Name },
		"hasAds":   func(*tierTestClaims) bool { return false },
		"asset":    func(name string) template.HTML { return template.HTML("[asset:" + name + "]") },
	}).ParseFiles("../../templates/partials/profile/tier.html")
	if err != nil {
		t.Fatal(err)
	}
	return tmpl
}

func renderTier(t *testing.T, tmpl *template.Template, lang, tier string, d *Data) string {
	t.Helper()
	cl := &tierTestClaims{}
	cl.Context.Tier.Name = tier
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "profile/tier", &tierTestCtx{Lang: lang, CSRF: "csrf-token", Claims: cl, Data: d}); err != nil {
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

func TestTierShowsLinkOutcome(t *testing.T) {
	tmpl := newTierRenderer(t)
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	for _, lang := range []string{"en", "ru"} {
		for key, impression := range map[string]string{
			"profile.patreon.linkedPaid":    "patreon-link-paid",
			"profile.patreon.linkedFree":    "patreon-link-free",
			"profile.patreon.failed":        "patreon-link-failed",
			"profile.patreon.linkedPending": "",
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
				t.Errorf("%s %s: pending must carry no impression", lang, key)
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
	for _, k := range []string{"profile.patreon.linkedPaid", "profile.patreon.linkedFree", "profile.patreon.linkedPending", "profile.patreon.failed"} {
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
