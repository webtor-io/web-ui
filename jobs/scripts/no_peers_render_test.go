package scripts

import (
	"bytes"
	"html/template"
	"os"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/web"
)

// The no-peers modal has three variants keyed on Reason; each must resolve in
// every locale, say the right thing, and offer the retry form.
func TestNoPeersModalRenders(t *testing.T) {
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatalf("locales: %v", err)
	}
	defer locales.Close()
	helper := i18n.NewHelper(i18n.New(locales.FS()))
	var promo *offer.Offer
	tpl, err := template.New("no_peers.html").Funcs(template.FuncMap{
		"t":          helper.T,
		"tp":         helper.Tp,
		"tn":         helper.Tn,
		"langPath":   func(lang, p string) string { return p },
		"promoOffer": func() *offer.Offer { return promo },
		"trialURL":   offer.TrialURL,
		"hasAuth":    (*web.Helper)(nil).HasAuth,
		"signInURL":  web.SignInURL,
	}).ParseFiles("../../templates/views/action/errors/no_peers.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	trial := &offer.Offer{Tier: "silver", PeriodDays: 30, RateMbps: 50, VaultPoints: 250, HasVault: true, TrialDays: 7, URL: "https://checkout.example/trial"}
	type ctx struct {
		Lang string
		Arm  string
		Data *NoPeersData
	}
	base := NoPeersData{TierName: "free", VaultTryDays: 7, Resubmit: Resubmit{Endpoint: "/stream-video", ResourceID: "abc", ItemID: "i1", LogTargetID: "i1"}}

	cases := []struct {
		reason string
		arm    string // "" is the control group: the card as it was
		offer  *offer.Offer
		data   func() NoPeersData
		want   []string
		banned []string
	}{
		// A dead swarm sells Vault, at the promo plan's trial through /trial.
		{"dead", "", trial, func() NoPeersData { d := base; d.Reason = "dead"; d.ElapsedSec = 60; return d },
			[]string{"no active seeders", "donate-no-peers", `href="/trial?from=no-peers"`, "Save to Vault", "7 days free · cancel anytime", "Vault saves the torrent", "another torrent", "no-peers-retry", `reason: 'dead'`},
			[]string{"received from", "Mbps"}},
		// Nothing to sell (no catalog): no button, no Vault promise, and the
		// alternative stands on its own instead of dangling after an "or".
		{"dead", "", nil, func() NoPeersData { d := base; d.Reason = "dead"; d.ElapsedSec = 60; return d },
			[]string{"no active seeders", "Try another torrent with more seeders", "no-peers-retry"},
			[]string{"donate-no-peers", "Vault saves the torrent", "or try another torrent"}},
		// A promo plan without Vault has nothing to say about a dead swarm.
		{"dead", "", &offer.Offer{Tier: "bronze", RateMbps: 20, HasVault: false}, func() NoPeersData { d := base; d.Reason = "dead"; return d },
			[]string{"no active seeders"},
			[]string{"donate-no-peers", "Vault saves the torrent"}},
		// Paying: the instruction, never an upsell.
		{"dead", "", trial, func() NoPeersData { d := base; d.TierName = "silver"; d.Reason = "dead"; return d },
			[]string{"Save it to Vault"},
			[]string{"donate-no-peers", "days free"}},
		{"slow", "", trial, func() NoPeersData {
			d := base
			d.Reason, d.Peers, d.Seeders, d.Leechers, d.Bytes, d.BytesRaw, d.ElapsedSec = "slow", 3, 1, 2, "340 KiB", 340*1024, 120
			return d
		}, []string{"crawling", "not your plan", "340 KiB", "from 3 peers", "in 120\u00a0s", "no-peers-retry", `reason: 'slow'`}, []string{"donate-no-peers", "another torrent"}},
		{"timeout", "", trial, func() NoPeersData { d := base; d.Reason = "timeout"; d.ElapsedSec = 180; return d },
			[]string{"not enough data", "no-peers-retry", `reason: 'timeout'`}, []string{"donate-no-peers", "another torrent"}},
		// A private tracker that refuses: the seeders may be there, so the
		// words are not "no seeders"; Vault could not fetch it and a retry
		// would be refused too, so neither is offered. The passkey in the
		// store may be another user's: nothing is said about an account.
		{"refused", "", trial, func() NoPeersData { d := base; d.Reason = "refused"; d.ElapsedSec = 60; return d },
			[]string{"private tracker", "your own torrent client", `reason: 'refused'`},
			[]string{"donate-no-peers", "Vault", "no-peers-retry", "no active seeders", "another torrent", "your account"}},
		{"refused", "", trial, func() NoPeersData { d := base; d.TierName = "silver"; d.Reason = "refused"; return d },
			[]string{"private tracker"},
			[]string{"Save it to Vault", "no-peers-retry", "another torrent"}},
		// The user's own key was refused (Own, see ownKeyRefused): the
		// tracker's answer to them, a client whitelist first (nothing to fix
		// here: their own client), then what they can check, none of the
		// tracker's own words. Still no retry and no Vault.
		{"refused, own key", "", trial, func() NoPeersData { d := base; d.Reason = "refused"; d.Own = true; d.ElapsedSec = 60; return d },
			[]string{"turned down your request", "approved torrent clients", "your usual torrent client", "your passkey has changed", "no restrictions", `reason: 'refused'`},
			[]string{"letting us through", "refused our request", "donate-no-peers", "Vault", "no-peers-retry", "another torrent"}},
		// The next-steps treatment, dead swarm: nobody has to wait here, Vault
		// keeps trying for as long as it is set to. The offer is the panel's
		// one filled button, so the retry beside it is outlined.
		{"dead", nextstep.ArmTreatment, trial, func() NoPeersData { d := base; d.Reason = "dead"; d.ElapsedSec = 60; return d },
			[]string{"We&#39;ll grab it when one shows up", "keeps trying for 7\u00a0days", "email you", "btn-sm btn-soft-cyan\" data-umami-event=\"donate-no-peers", `href="/trial?from=no-peers"`, "7 days free · cancel anytime", "Try another torrent", "btn-ghost border border-w-line\" data-umami-event=\"no-peers-retry"},
			[]string{"no active seeders", "Vault saves the torrent", "or try another", "text-w-pinkL"}},
		// Vault is theirs, but their copy was not read, so the card has no
		// button: the heading promises nothing, the words say what to do.
		{"dead", nextstep.ArmTreatment, trial, func() NoPeersData { d := base; d.TierName = "silver"; d.Reason = "dead"; return d },
			[]string{"no active seeders", "Save it to Vault and don&#39;t wait here", "keeps trying for 7\u00a0days"},
			[]string{"grab it when one", "email you", "donate-no-peers", "days free"}},
		// Nothing to sell, or no waiting period set: no promise of it.
		{"dead", nextstep.ArmTreatment, nil, func() NoPeersData { d := base; d.Reason = "dead"; return d },
			[]string{"no active seeders", "Try another torrent"}, []string{"Vault", "grab it", "text-w-cyan"}},
		{"dead", nextstep.ArmTreatment, trial, func() NoPeersData { d := base; d.Reason = "dead"; d.VaultTryDays = 0; return d },
			[]string{"no active seeders", "Vault saves the torrent"}, []string{"keeps trying", "text-w-cyan"}},
		// Vault cannot reach a tracker that refuses, and a slow swarm is there.
		{"refused", nextstep.ArmTreatment, trial, func() NoPeersData { d := base; d.TierName = "silver"; d.Reason = "refused"; return d },
			[]string{"private tracker"}, []string{"Vault", "keeps trying", "text-w-cyan"}},
		{"slow", nextstep.ArmTreatment, trial, func() NoPeersData { d := base; d.TierName = "silver"; d.Reason = "slow"; d.Peers = 2; return d },
			[]string{"crawling"}, []string{"Vault", "keeps trying", "text-w-cyan"}},
		{"timeout", nextstep.ArmTreatment, trial, func() NoPeersData { d := base; d.TierName = "silver"; d.Reason = "timeout"; return d },
			[]string{"not enough data"}, []string{"Vault", "keeps trying", "text-w-cyan"}},
	}
	for _, c := range cases {
		promo = c.offer
		d := c.data()
		arm := c.arm
		if arm == "" {
			arm = nextstep.ArmControl
		}
		out := renderModal(t, tpl, "en", &ctx{Lang: "en", Arm: arm, Data: &d})
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s %s: missing %q:\n%s", c.reason, c.arm, w, out)
			}
		}
		for _, b := range c.banned {
			if strings.Contains(out, b) {
				t.Errorf("%s %s: must not contain %q", c.reason, c.arm, b)
			}
		}
		for _, lang := range i18n.SupportedLangs {
			if o := renderModal(t, tpl, lang, &ctx{Lang: lang, Arm: arm, Data: &d}); strings.Contains(o, "action.noPeers.") || strings.Contains(o, "offer.") {
				t.Errorf("%s lang=%s: unresolved key", c.reason, lang)
			}
		}
	}
}

func renderModal(t *testing.T, tpl *template.Template, lang string, data any) string {
	t.Helper()
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", data); err != nil {
		t.Fatalf("execute lang=%s: %v", lang, err)
	}
	return buf.String()
}

// The own-key card (Р14) speaks of the user's key for a refused tracker and
// a user with a uid: the seeder announces with the record of the user asking.
func TestOwnKeyRefused(t *testing.T) {
	user := &api.Claims{Uid: "76543210fedcba9876543210fedcba9876543210"}
	for _, c := range []struct {
		name   string
		reason string
		cl     *api.Claims
		want   bool
	}{
		{"refused, uid", "refused", user, true},
		{"dead", "dead", user, false},
		{"no uid", "refused", &api.Claims{}, false},
		{"no claims", "refused", nil, false},
	} {
		if got := ownKeyRefused(c.reason, c.cl); got != c.want {
			t.Errorf("%s: ownKeyRefused = %v, want %v", c.name, got, c.want)
		}
	}
}
