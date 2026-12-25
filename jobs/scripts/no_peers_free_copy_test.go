package scripts

import (
	"context"
	"html"
	"html/template"
	"os"
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
	proto "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/web"
)

const cardID = "13579bdf02468ace13579bdf02468ace13579bdf"

// noPeersCard renders the real no-seeders card with a promo plan whose trial
// the checkout can start.
func noPeersCard(t *testing.T) func(lang, arm string, u *auth.User, d NoPeersData) string {
	t.Helper()
	funcs := offerFuncsWith(t, prodCatalog(), func(tier string, _ int, trial bool) string {
		return "https://checkout.example/" + tier
	})
	funcs["langPath"] = i18n.LangPath
	tpl, err := template.New("no_peers.html").Funcs(funcs).ParseFiles("../../templates/views/action/errors/no_peers.html")
	if err != nil {
		t.Fatal(err)
	}
	return func(lang, arm string, u *auth.User, d NoPeersData) string {
		t.Helper()
		d.VaultTryDays = 7
		d.Resubmit = Resubmit{Endpoint: "/stream-video", ResourceID: cardID, ItemID: "i1", LogTargetID: "i1"}
		return strings.TrimSpace(renderModal(t, tpl, lang, &web.Context{Lang: lang, Arm: arm, User: u, Data: &d}))
	}
}

// The card without a free copy, byte for byte as it was before there was one,
// and the one for a viewer on a plan, with the button and, unread, without it.
// The goldens are not recorded again.
func TestNoPeersCardGolden(t *testing.T) {
	card := noPeersCard(t)
	dead := NoPeersData{Reason: "dead", ElapsedSec: 60}
	offered := dead
	offered.FreeCopy = &reward.Status{State: reward.StateAvailable}
	slow := NoPeersData{Reason: "slow", Peers: 3, Seeders: 1, Leechers: 2, Bytes: "340 KiB", BytesRaw: 340 * 1024, ElapsedSec: 120}
	timeout := NoPeersData{Reason: "timeout", Peers: 7, Seeders: 2, Leechers: 5, Bytes: "6.0 MiB", BytesRaw: 6 * 1024 * 1024, ElapsedSec: 180}
	refused := NoPeersData{Reason: "refused", ElapsedSec: 60}
	own := refused
	own.Own = true
	for _, c := range []struct {
		name, arm, tier string
		d               NoPeersData
	}{
		{"control_dead_free", nextstep.ArmControl, "free", dead},
		{"control_dead_silver", nextstep.ArmControl, "silver", dead},
		{"treatment_dead_free", nextstep.ArmTreatment, "free", dead},
		{"treatment_dead_silver", nextstep.ArmTreatment, "silver", offered},
		{"treatment_dead_silver_unread", nextstep.ArmTreatment, "silver", dead},
		{"control_slow_free", nextstep.ArmControl, "free", slow},
		{"control_timeout_free", nextstep.ArmControl, "free", timeout},
		{"control_refused_free", nextstep.ArmControl, "free", refused},
		{"control_own_free", nextstep.ArmControl, "free", own},
	} {
		c.d.TierName = c.tier
		golden := "testdata/no_peers_" + c.name + ".golden.html"
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatal(err)
		}
		u := &auth.User{}
		if c.d.FreeCopy != nil {
			u.ID = uuid.NewV4()
		}
		if got := card("en", c.arm, u, c.d); got != strings.TrimSpace(string(want)) {
			t.Errorf("the card changed from %s:\n%s", golden, got)
		}
	}
}

// Only the card that says Vault keeps trying asks for the viewer's copy, on a
// plan or free, and only in the treatment; it waits for the answer for 3 s at
// most.
func TestFreeCopyIsOnlyForTheTreatmentsDeadCard(t *testing.T) {
	dead := &NoPeersError{Reason: "dead"}
	for _, c := range []struct {
		name  string
		err   error
		set   func(*ErrorWrapperScript)
		calls int
	}{
		{"dead", dead, nil, 1},
		{"slow", &NoPeersError{Reason: "slow"}, nil, 0},
		{"timeout", &NoPeersError{Reason: "timeout"}, nil, 0},
		{"refused", &NoPeersError{Reason: "refused"}, nil, 0},
		{"a bare deadline", context.DeadlineExceeded, nil, 0},
		{"control", dead, func(s *ErrorWrapperScript) { s.c.Arm = nextstep.ArmControl }, 0},
		{"on a plan", dead, func(s *ErrorWrapperScript) { s.c.Claims.Context.Tier.Name = "silver" }, 1},
		{"Vault does not keep trying", dead, func(s *ErrorWrapperScript) { s.vaultTryDays = 0 }, 0},
		{"no free copies here", dead, func(s *ErrorWrapperScript) { s.freeCopy = nil }, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			calls := 0
			s := &ErrorWrapperScript{
				Script: job.NewScript(func(*job.Job) error { return c.err }),
				c: &web.Context{Lang: "en", Arm: nextstep.ArmTreatment,
					Claims: &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Name: "free"}}}},
				action:       "stream-video",
				vaultTryDays: 7,
				freeCopy: func(ctx context.Context) *reward.Status {
					calls++
					if d, ok := ctx.Deadline(); !ok || time.Until(d) > 3*time.Second {
						t.Errorf("deadline %v (%v), want one within 3 s", d, ok)
					}
					return &reward.Status{State: reward.StateAvailable}
				},
			}
			if c.set != nil {
				c.set(s)
			}
			want := "copy="
			if c.calls > 0 {
				want += "available"
			}
			if cards := noPeersFromRun(t, `copy={{ with .Data.FreeCopy }}{{ .State }}{{ end }}`, s); len(cards) != 1 || cards[0] != want {
				t.Errorf("cards %q, want one %q", cards, want)
			}
			if calls != c.calls {
				t.Errorf("asked %d times, want %d", calls, c.calls)
			}
		})
	}
}

func freeCopyCard(st reward.State) NoPeersData {
	return NoPeersData{TierName: "free", Reason: "dead", ElapsedSec: 60, FreeCopy: &reward.Status{State: st, Days: 3, MaxGB: 20}}
}

// The free copy takes the place of the trial. Its button opens the Save to
// Vault window over this page, out of the dialog the card may be in; a guest's
// goes by way of the sign-in, back to this torrent with the window open.
func TestFreeCopyButtonOpensTheVaultWindow(t *testing.T) {
	card := noPeersCard(t)
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	const window, retry = "?pledge-form=true&surface=no-peers", `class="btn btn-sm btn-ghost border border-w-line" data-umami-event="no-peers-retry"`
	for _, lang := range i18n.SupportedLangs {
		page := i18n.LangPath(lang, "/"+cardID)
		for _, c := range []struct {
			name         string
			u            *auth.User
			want, banned []string
		}{
			{"signed in", &auth.User{ID: uuid.NewV4()},
				[]string{`href="` + page + `?pledge-form=true&amp;surface=no-peers"`, `data-async-target="#pledge-modal"`, `data-async-push-state="false"`, `this.closest('dialog')`, `d.close()`},
				[]string{"/login"}},
			{"a guest", &auth.User{},
				[]string{`href="` + html.EscapeString(web.SignInURL(lang, "vault", "/"+cardID+window)) + `"`},
				[]string{"#pledge-modal"}},
		} {
			out := card(lang, nextstep.ArmTreatment, c.u, freeCopyCard(reward.StateAvailable))
			for _, w := range append(c.want, html.EscapeString(h.T(lang, "action.noPeers.wait.title")), "btn-soft-cyan", `data-umami-event="reward-offer-click" data-umami-event-kind="vault" data-umami-event-surface="no-peers"`, retry) {
				if !strings.Contains(out, w) {
					t.Errorf("%s, %s: no %q:\n%s", lang, c.name, w, out)
				}
			}
			for _, b := range append(c.banned, "/trial", "donate-no-peers", "_csrf", "action.noPeers.", "vault.reward.", "<no value>") {
				if strings.Contains(out, b) {
					t.Errorf("%s, %s: %q in the card:\n%s", lang, c.name, b, out)
				}
			}
			if n := strings.Count(out, "track('reward-offered', {kind: 'vault', surface: 'no-peers'})"); n != 1 {
				t.Errorf("%s, %s: reward-offered tracked %d times", lang, c.name, n)
			}
			if n := strings.Count(out, "btn-soft-cyan"); n != 1 {
				t.Errorf("%s, %s: %d filled buttons, want the offer's alone", lang, c.name, n)
			}
			// The days Vault keeps trying, then the note: the copy's days and size.
			for _, n := range []string{"7\u00a0", "3\u00a0", "20\u00a0"} {
				if !strings.Contains(out, n) {
					t.Errorf("%s, %s: no %q", lang, c.name, n)
				}
			}
		}
	}
}

// On a plan the same button opens the same window, for points: nothing in the
// address, the words or the events speaks of the free copy. The heading does
// not promise to fetch the torrent: the points are counted only in the window.
func TestPlanButtonOpensTheVaultWindow(t *testing.T) {
	card := noPeersCard(t)
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	for _, lang := range i18n.SupportedLangs {
		out := card(lang, nextstep.ArmTreatment, &auth.User{ID: uuid.NewV4()},
			NoPeersData{TierName: "silver", Reason: "dead", FreeCopy: &reward.Status{State: reward.StateAvailable}})
		for _, w := range []string{
			`href="` + i18n.LangPath(lang, "/"+cardID) + `?pledge-form=true" data-async-target="#pledge-modal" data-async-push-state="false" onclick="var d=this.closest('dialog');if(d)d.close();if(!document.getElementById('pledge-modal'))this.target='_top'"`,
			`data-umami-event="vault-clicked" data-umami-event-location="no-peers">` + html.EscapeString(h.T(lang, "vault.keepAvailable")) + `</a>`,
			html.EscapeString(h.T(lang, "action.noPeers.title")),
			template.HTMLEscapeString(string(h.Tn(lang, "action.noPeers.wait.use", 7))),
			`class="btn btn-sm btn-ghost border border-w-line" data-umami-event="no-peers-retry"`,
		} {
			if !strings.Contains(out, w) {
				t.Errorf("%s: no %q:\n%s", lang, w, out)
			}
		}
		for _, b := range []string{html.EscapeString(h.T(lang, "action.noPeers.wait.title")), "surface", "reward-", "/login", "/trial", "donate-no-peers", "GB", "action.noPeers.", "vault.keepAvailable", "<no value>"} {
			if strings.Contains(out, b) {
				t.Errorf("%s: %q in the card:\n%s", lang, b, out)
			}
		}
		if n := strings.Count(out, "btn-soft-cyan"); n != 1 {
			t.Errorf("%s: %d filled buttons, want the Vault's alone", lang, n)
		}
	}
}

// A copy already asked for on this torrent, free or on a plan: the card says
// where it is, and neither offers nor sells. "Try again" is the button to press
// then.
func TestCopyAlreadyRunning(t *testing.T) {
	card := noPeersCard(t)
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	for _, lang := range i18n.SupportedLangs {
		for st, key := range map[reward.State]struct{ title, body string }{
			reward.StatePending: {"action.noPeers.wait.title", "action.noPeers.wait.kept"},
			// "We'll grab it when one shows up" is not said of a copy that is in.
			reward.StateActive: {"action.noPeers.title", "action.noPeers.wait.ready"},
		} {
			for _, tier := range []string{"free", "silver"} {
				d := freeCopyCard(st)
				d.TierName = tier
				out := card(lang, nextstep.ArmTreatment, &auth.User{ID: uuid.NewV4()}, d)
				for _, k := range []string{key.title, key.body} {
					if text := h.T(lang, k); text == k || !strings.Contains(out, html.EscapeString(text)) {
						t.Errorf("%s, %s, %s: no %s (%q):\n%s", lang, tier, st, k, text, out)
					}
				}
				if !strings.Contains(out, `class="btn btn-sm btn-soft-cyan" data-umami-event="no-peers-retry"`) {
					t.Errorf("%s, %s, %s: no filled retry:\n%s", lang, tier, st, out)
				}
				for _, b := range []string{"reward-offer-click", "reward-offered", "vault-clicked", "/trial", "donate-no-peers"} {
					if strings.Contains(out, b) {
						t.Errorf("%s, %s, %s: %q in the card", lang, tier, st, b)
					}
				}
			}
		}
	}
}
