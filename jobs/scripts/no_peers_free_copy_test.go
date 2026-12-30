package scripts

import (
	"context"
	"fmt"
	"html"
	"html/template"
	"maps"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
	proto "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/embed"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer/offertest"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

const cardID = "13579bdf02468ace13579bdf02468ace13579bdf"

// noPeersFiles are the no-seeders card's templates.
var noPeersFiles = []string{
	"../../templates/views/action/errors/no_peers.html", "../../templates/partials/no_peers/card.html",
	"../../templates/partials/vault/cta.html", "../../templates/partials/icons.html",
}

// noPeersCard renders the real no-seeders card with a promo plan whose trial
// the checkout can start.
func noPeersCard(t *testing.T) func(lang, arm string, u *auth.User, d NoPeersData) string {
	t.Helper()
	card := noPeersCardWith(t, prodCatalog())
	return func(lang, arm string, u *auth.User, d NoPeersData) string {
		t.Helper()
		return card(&web.Context{Lang: lang, Arm: arm, User: u}, d)
	}
}

func noPeersCardWith(t *testing.T, cat *payments.Catalog) func(c *web.Context, d NoPeersData) string {
	t.Helper()
	funcs := offerFuncsWith(t, cat, func(tier string, _ int, trial bool) string {
		return "https://checkout.example/" + tier
	})
	funcs["langPath"] = i18n.LangPath
	tpl, err := template.New("no_peers.html").Funcs(funcs).ParseFiles(noPeersFiles...)
	if err != nil {
		t.Fatal(err)
	}
	return func(c *web.Context, d NoPeersData) string {
		t.Helper()
		d.VaultTryDays = 7
		d.Resubmit = Resubmit{Endpoint: "/stream-video", ResourceID: cardID, ItemID: "i1", LogTargetID: "i1"}
		c.Data = &d
		return strings.TrimSpace(renderModal(t, tpl, c.Lang, c))
	}
}

// The control group's card and an embed's, whatever the arm, byte for byte as
// it was before there was a trial copy. What the card knows of one changes
// nothing in it. The goldens are not recorded again.
func TestNoPeersCardGolden(t *testing.T) {
	card := noPeersCard(t)
	dead := NoPeersData{Reason: "dead", ElapsedSec: 60}
	slow := NoPeersData{Reason: "slow", Peers: 3, Seeders: 1, Leechers: 2, Bytes: "340 KiB", BytesRaw: 340 * 1024, ElapsedSec: 120}
	timeout := NoPeersData{Reason: "timeout", Peers: 7, Seeders: 2, Leechers: 5, Bytes: "6.0 MiB", BytesRaw: 6 * 1024 * 1024, ElapsedSec: 180}
	refused := NoPeersData{Reason: "refused", ElapsedSec: 60}
	own := refused
	own.Own = true
	for _, c := range []struct {
		name, tier string
		d          NoPeersData
	}{
		{"dead_free", "free", dead},
		{"dead_silver", "silver", dead},
		{"slow_free", "free", slow},
		{"timeout_free", "free", timeout},
		{"refused_free", "free", refused},
		{"own_free", "free", own},
	} {
		c.d.TierName = c.tier
		golden := "testdata/no_peers_control_" + c.name + ".golden.html"
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatal(err)
		}
		embed := c.d
		embed.Embed = true
		for who, got := range map[string]string{
			"the control group": card("en", nextstep.ArmControl, &auth.User{}, c.d),
			"an embed":          card("en", nextstep.ArmTreatment, &auth.User{}, embed),
		} {
			if got != strings.TrimSpace(string(want)) {
				t.Errorf("%s: the card changed from %s:\n%s", who, golden, got)
			}
		}
		if got := card("en", nextstep.ArmTreatment, &auth.User{}, c.d); got == strings.TrimSpace(string(want)) {
			t.Errorf("%s: the treatment's card is the control group's", c.name)
		}
	}
}

// The card of a swarm that gives nothing or too little asks for the viewer's
// copy, on a plan or free, and only in the treatment; it waits for the answer for
// 3 s at most. With nobody seen and nothing received it is not known to be the
// swarm's fault.
func TestFreeCopyIsOnlyForTheTreatmentsSwarmCard(t *testing.T) {
	dead := &NoPeersError{Reason: "dead"}
	for _, c := range []struct {
		name  string
		err   error
		set   func(*ErrorWrapperScript)
		calls int
	}{
		{"dead", dead, nil, 1},
		{"slow", &NoPeersError{Reason: "slow", Peers: 3}, nil, 1},
		{"slow, the peers gone", &NoPeersError{Reason: "slow", Bytes: 1}, nil, 1},
		{"slow, a silent seeder", &NoPeersError{Reason: "slow"}, nil, 0},
		{"timeout", &NoPeersError{Reason: "timeout", Peers: 3}, nil, 1},
		{"timeout, a silent seeder", &NoPeersError{Reason: "timeout"}, nil, 0},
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
				freeCopy: func(ctx context.Context) *vault.Copy {
					calls++
					if d, ok := ctx.Deadline(); !ok || time.Until(d) > 3*time.Second {
						t.Errorf("deadline %v (%v), want one within 3 s", d, ok)
					}
					return &vault.Copy{Reason: vault.ReasonTry}
				},
			}
			if c.set != nil {
				c.set(s)
			}
			want := "copy="
			if c.calls > 0 {
				want += "try"
			}
			if cards := noPeersFromRun(t, `copy={{ with .Data.FreeCopy }}{{ .Reason }}{{ end }}`, s); len(cards) != 1 || cards[0] != want {
				t.Errorf("cards %q, want one %q", cards, want)
			}
			if calls != c.calls {
				t.Errorf("asked %d times, want %d", calls, c.calls)
			}
		})
	}
}

// A start from another site's player (dsd) draws its card as an embed's.
func TestEmbedsCardIsMarked(t *testing.T) {
	for _, dsd := range []*embed.DomainSettingsData{nil, {}} {
		r, _ := Action(nil, nil, nil, nil, nil, nil, nil, nil, &web.Context{Lang: "en", Arm: nextstep.ArmTreatment, ApiClaims: &api.Claims{}}, cardID, "i1", "stream-video",
			&models.StreamSettings{}, dsd, models.NewVideoStreamUserData(cardID, "i1", &models.StreamSettings{}), WarmupSettings{}, GraceSettings{}, false, false, "", "", nil, "")
		s := r.(*ErrorWrapperScript)
		s.Script = job.NewScript(func(*job.Job) error { return &NoPeersError{Reason: "dead"} })
		want := fmt.Sprintf("embed=%v", dsd != nil)
		if cards := noPeersFromRun(t, `embed={{ .Data.Embed }}`, s); len(cards) != 1 || cards[0] != want {
			t.Errorf("cards %q, want one %q", cards, want)
		}
	}
}

// copyCard is a free viewer's card on a dead swarm; the terms are 3 days and
// 20 GB, the torrent is 11.2 GB.
func copyCard(why vault.Reason, st reward.State) NoPeersData {
	return NoPeersData{TierName: "free", Reason: "dead", ElapsedSec: 60, FreeCopy: &vault.Copy{
		Reason: why, Status: &reward.Status{State: st, Resources: 1, Days: 3, MaxGB: 20}, Required: 11.2}}
}

// because is the card d for another verdict on the swarm.
func because(reason string, d NoPeersData) NoPeersData {
	d.Reason = reason
	return d
}

// The trial starts from the card: one press of a signed-in viewer sends the
// form the Save to Vault window sends, and closes the dialog the card may be
// in. A guest signs in first, and the press is noted for the way back. A
// private torrent asks first, in the window, so neither starts anything. A dead
// swarm and a slow one are counted apart.
func TestFreeCopyButtonStartsTheLoad(t *testing.T) {
	for reason, surface := range map[string]string{"dead": "no-peers", "slow": "slow-peers", "timeout": "slow-peers"} {
		t.Run(reason, func(t *testing.T) { testFreeCopyButton(t, reason, surface) })
	}
}

func testFreeCopyButton(t *testing.T, reason, surface string) {
	card := noPeersCard(t)
	click := `data-umami-event="reward-offer-click" data-umami-event-kind="vault" data-umami-event-surface="` + surface + `"`
	window, note := "?pledge-form=true&surface="+surface, `data-save-at-sign-in="`+cardID+`" data-save-to="vault"`
	account, guest := &auth.User{ID: uuid.NewV4()}, &auth.User{}
	for _, lang := range i18n.SupportedLangs {
		link := `href="` + i18n.LangPath(lang, "/"+cardID) + `?pledge-form=true&amp;surface=` + surface + `" data-async-target="#pledge-modal"`
		signIn := `href="` + html.EscapeString(web.SignInURL(lang, "vault", "/"+cardID+window)) + `"`
		for _, c := range []struct {
			name         string
			u            *auth.User
			private      bool
			want, banned []string
		}{
			{"signed in", account, false,
				[]string{`<form class="offer-card-act" action="` + i18n.LangPath(lang, "/vault/add") + `" method="post" data-async-target="#pledge-modal" data-async-push-state="false" onsubmit="var d=this.closest('dialog');if(d)d.close()">`,
					`name="resource_id" value="` + cardID + `"`, `name="reward" value="1"`, `name="surface" value="` + surface + `"`},
				[]string{"pledge-form", "/login", "data-save-"}},
			{"signed in, private", account, true,
				[]string{link, `this.closest('dialog')`, `d.close()`},
				[]string{"/vault/add", `name="reward"`, "/login", "data-save-"}},
			{"a guest", guest, false, []string{signIn, note}, []string{"/vault/add", "#pledge-modal"}},
			{"a guest, private", guest, true, []string{signIn}, []string{"/vault/add", "#pledge-modal", "data-save-"}},
		} {
			d := because(reason, copyCard(vault.ReasonTry, reward.StateAvailable))
			d.FreeCopy.Private = c.private
			out := card(lang, nextstep.ArmTreatment, c.u, d)
			for _, w := range append(c.want, click) {
				if !strings.Contains(out, w) {
					t.Errorf("%s, %s: no %q:\n%s", lang, c.name, w, out)
				}
			}
			for _, b := range append(c.banned, "_csrf") {
				if strings.Contains(out, b) {
					t.Errorf("%s, %s: %q in the card:\n%s", lang, c.name, b, out)
				}
			}
			if n := strings.Count(out, "track('reward-offered', {kind: 'vault', surface: '"+surface+"'})"); n != 1 {
				t.Errorf("%s, %s: reward-offered tracked %d times", lang, c.name, n)
			}
		}
	}
}

// Every face of the treatment's card: why the trial can or cannot be had here,
// in words and numbers of the account's terms; one main button and one way to
// try again; the plan's button first in the foot, for a viewer without a plan,
// an outline exactly where the card's own button works. A slow swarm's card is
// the same under its own title, and as it was where no copy was read.
func TestNoPeersCardSaysWhy(t *testing.T) {
	onSale, nothing := noPeersCardWith(t, prodCatalog()), noPeersCardWith(t, nil)
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	account, guest := &auth.User{ID: uuid.NewV4()}, &auth.User{}
	old := &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Name: "free"}, HadTrial: true}} // the plan's trial, spent
	stats := func(d NoPeersData) NoPeersData {
		d.Peers, d.Bytes, d.BytesRaw = 3, "340 KiB", 340*1024
		return d
	}
	member := func(cp *vault.Copy) NoPeersData {
		return NoPeersData{TierName: "silver", Reason: "dead", ElapsedSec: 60, FreeCopy: cp}
	}
	big := copyCard(vault.ReasonTooBig, reward.StateAvailable)
	big.FreeCopy.Required = 20.1
	huge := big
	huge.FreeCopy = &vault.Copy{Reason: vault.ReasonTooBig, Status: big.FreeCopy.Status, Required: 260}
	unread := copyCard("", "")
	unread.FreeCopy = nil
	key := func(k string) func(lang string) string { return func(l string) string { return h.T(l, k) } }
	tryDays := func(k string) func(lang string) string { return func(l string) string { return h.Tn(l, k, 7) } }
	terms := func(l string) string {
		return h.Tp(l, "vault.reward.terms", "GB", 20, "Keep", h.Tn(l, "vault.reward.days", 3))
	}
	limit := func(size string) func(string) string {
		return func(l string) string { return h.Tp(l, "vault.reward.limit", "GB", 20, "Size", size) }
	}
	type says = []func(lang string) string
	const title, waits, need, more, alt, alone = "action.noPeers.title", "action.noPeers.wait.title", "vault.plan.need", "vault.plan.needMore", "action.noPeers.wait.alt", "action.noPeers.altSearchAlone"
	const slow = "action.noPeers.slowTitle"
	const start, off, again = "start", "disabled", "retry" // what stands beside the words
	const trial, price, bare = "trial", "price", "bare"    // what the plan's button says
	for _, c := range []struct {
		name   string
		card   func(*web.Context, NoPeersData) string
		u      *auth.User
		claims *claims.Data
		d      NoPeersData
		title  string
		text   says
		hint   string // "" is none
		act    string // "" is none
		plan   string // "" is none
	}{
		{"try", onSale, account, nil, copyCard(vault.ReasonTry, reward.StateAvailable), waits, says{tryDays("action.noPeers.wait.free"), terms}, alt, start, trial},
		{"try, a guest", onSale, guest, nil, copyCard(vault.ReasonTry, reward.StateAvailable), waits, says{tryDays("action.noPeers.wait.free"), terms}, alt, start, trial},
		{"try, after the plan's trial", onSale, account, old, copyCard(vault.ReasonTry, reward.StateAvailable), waits, says{tryDays("action.noPeers.wait.free"), terms}, alt, start, price},
		{"try, a swarm that sent something", onSale, account, nil, stats(copyCard(vault.ReasonTry, reward.StateAvailable)), waits, says{tryDays("action.noPeers.wait.free"), terms}, "action.noPeers.stats", start, trial},
		{"try, nothing to sell", nothing, account, nil, copyCard(vault.ReasonTry, reward.StateAvailable), waits, says{tryDays("action.noPeers.wait.free"), terms}, alt, start, ""},
		{"too big", onSale, account, nil, big, title, says{limit("21"), key(need)}, alt, off, trial},
		{"too big, a guest", onSale, guest, nil, big, title, says{limit("21"), key(need)}, alt, off, trial},
		{"too big for the plan as well", onSale, account, nil, huge, title, says{limit("260"), key(need)}, alt, off, bare},
		{"used", onSale, account, nil, copyCard(vault.ReasonUsed, reward.StateUsed), title, says{key(more)}, alt, off, trial},
		{"used, after the plan's trial", onSale, account, old, copyCard(vault.ReasonUsed, reward.StateUsed), title, says{key(more)}, alt, off, price},
		{"plan", onSale, account, nil, copyCard(vault.ReasonPlan, reward.StateNone), title, says{key(need)}, alt, off, trial},
		{"unread", onSale, guest, nil, unread, title, says{key(need)}, alt, off, trial},
		{"too big, nothing to sell", nothing, account, nil, big, title, nil, alone, again, ""},
		{"used, nothing to sell", nothing, account, nil, copyCard(vault.ReasonUsed, reward.StateUsed), title, nil, alone, again, ""},
		{"unread, nothing to sell", nothing, guest, nil, unread, title, nil, alone, again, ""},
		{"on its way", onSale, account, nil, copyCard(vault.ReasonOwn, reward.StatePending), waits, says{key("action.noPeers.wait.kept")}, alone, again, trial},
		// "We'll grab it when one shows up" is not said of a copy that is in.
		{"in", onSale, account, nil, copyCard(vault.ReasonOwn, reward.StateActive), title, says{key("action.noPeers.wait.ready")}, alone, again, trial},
		{"on a plan", onSale, account, nil, member(&vault.Copy{Reason: vault.ReasonTry}), title, says{tryDays("action.noPeers.wait.free")}, alt, start, ""},
		{"on a plan, on its way", onSale, account, nil, member(&vault.Copy{Reason: vault.ReasonOwn, Status: &reward.Status{State: reward.StatePending}}), waits, says{key("action.noPeers.wait.kept")}, alone, again, ""},
		{"on a plan, in", onSale, account, nil, member(&vault.Copy{Reason: vault.ReasonOwn, Status: &reward.Status{State: reward.StateActive}}), title, says{key("action.noPeers.wait.ready")}, alone, again, ""},
		{"on a plan, unread", onSale, account, nil, member(nil), title, says{key("action.noPeers.vaultUse")}, alone, again, ""},
		{"slow, try", onSale, account, nil, stats(because("slow", copyCard(vault.ReasonTry, reward.StateAvailable))), slow, says{tryDays("action.noPeers.wait.free"), terms}, "action.noPeers.stats", start, trial},
		{"slow, try, a guest", onSale, guest, nil, stats(because("slow", copyCard(vault.ReasonTry, reward.StateAvailable))), slow, says{tryDays("action.noPeers.wait.free"), terms}, "action.noPeers.stats", start, trial},
		{"slow, too big", onSale, account, nil, stats(because("slow", big)), slow, says{limit("21"), key(need)}, "action.noPeers.stats", off, trial},
		{"slow, used", onSale, account, old, stats(because("slow", copyCard(vault.ReasonUsed, reward.StateUsed))), slow, says{key(more)}, "action.noPeers.stats", off, price},
		{"slow, used, nothing to sell", nothing, account, nil, stats(because("slow", copyCard(vault.ReasonUsed, reward.StateUsed))), slow, says{key("action.noPeers.slowBody")}, "action.noPeers.stats", again, ""},
		{"slow, on its way", onSale, account, nil, stats(because("slow", copyCard(vault.ReasonOwn, reward.StatePending))), slow, says{key("action.noPeers.wait.kept")}, "action.noPeers.stats", again, trial},
		{"slow, in", onSale, account, nil, stats(because("slow", copyCard(vault.ReasonOwn, reward.StateActive))), slow, says{key("action.noPeers.wait.ready")}, "action.noPeers.stats", again, trial},
		{"slow, on a plan", onSale, account, nil, stats(because("slow", member(&vault.Copy{Reason: vault.ReasonTry}))), slow, says{tryDays("action.noPeers.wait.free")}, "action.noPeers.stats", start, ""},
		{"slow, on a plan, unread", onSale, account, nil, stats(because("slow", member(nil))), slow, says{key("action.noPeers.slowBody")}, "action.noPeers.stats", again, ""},
		{"timeout, try", onSale, account, nil, because("timeout", copyCard(vault.ReasonTry, reward.StateAvailable)), "action.noPeers.timeoutTitle", says{tryDays("action.noPeers.wait.free"), terms}, alt, start, trial},
		{"timeout, used, nothing to sell", nothing, account, nil, because("timeout", copyCard(vault.ReasonUsed, reward.StateUsed)), "action.noPeers.timeoutTitle", says{key("action.noPeers.timeoutBody")}, "", again, ""},
		{"refused, whatever the copy", onSale, account, nil, because("refused", copyCard(vault.ReasonTry, reward.StateAvailable)), "action.noPeers.refusedTitle", says{key("action.noPeers.refusedBody")}, "", "", ""},
		{"slow, unread", onSale, account, nil, stats(NoPeersData{TierName: "free", Reason: "slow"}), slow, says{key("action.noPeers.slowBody")}, "action.noPeers.stats", again, ""},
		{"timeout, unread", onSale, account, nil, NoPeersData{TierName: "free", Reason: "timeout"}, "action.noPeers.timeoutTitle", says{key("action.noPeers.timeoutBody")}, "", again, ""},
		{"refused", onSale, account, nil, NoPeersData{TierName: "free", Reason: "refused"}, "action.noPeers.refusedTitle", says{key("action.noPeers.refusedBody")}, "", "", ""},
		{"refused, own key", onSale, account, nil, NoPeersData{TierName: "free", Reason: "refused", Own: true}, "action.noPeers.own.title", says{key("action.noPeers.own.body")}, "", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, lang := range i18n.SupportedLangs {
				out := c.card(&web.Context{Lang: lang, Arm: nextstep.ArmTreatment, User: c.u, Claims: c.claims}, c.d)
				in, foot, _ := strings.Cut(out, `<div class="offer-card-foot">`)
				says := func(what, in, re, want string) {
					t.Helper()
					got := ""
					if m := regexp.MustCompile(`(?s)` + re).FindStringSubmatch(in); m != nil {
						got = strings.TrimSpace(html.UnescapeString(m[1]))
					}
					if got != want {
						t.Errorf("%s: %s is %q, want %q", lang, what, got, want)
					}
				}
				count := func(in, sub string, want int) {
					t.Helper()
					if n := strings.Count(in, sub); n != want {
						t.Errorf("%s: %d of %s, want %d:\n%s", lang, n, sub, want, out)
					}
				}
				var text []string
				for _, f := range c.text {
					text = append(text, f(lang))
				}
				hint := ""
				switch {
				case c.hint == "action.noPeers.stats":
					hint = h.Tn(lang, c.hint, 3, "Bytes", "340 KiB", "Peers", 3, "Sec", c.d.ElapsedSec)
				case c.hint != "":
					hint = h.T(lang, c.hint)
				}
				says("the title", in, `<h3>(.*?)</h3>`, h.T(lang, c.title))
				says("the text", in, `<p class="offer-card-text">(.*?)</p>`, strings.Join(text, " "))
				// The Vault's layers exactly where the Vault is spoken of.
				layers := 0
				if strings.Contains(strings.Join(text, " "), "Vault") {
					layers = 1
				}
				count(in, `<path d="M12 2 2 7l10 5 10-5z" />`, layers)
				says("the hint", in, `<p class="offer-card-hint[^"]*">(.*?)</p>`, hint)

				// The one main button, and the one way to try again.
				const retry = ` data-umami-event="no-peers-retry"`
				main, quiet, disabled := 1, 0, 0
				switch c.act {
				case "":
					main = 0
				case again:
					says("the main button", in, `<button type="submit" class="btn btn-soft-cyan"`+retry+`[^>]*>(.*?)</button>`, h.T(lang, "action.noPeers.retry"))
				default:
					quiet = 1
					says("the main button", in, `class="btn btn-soft-cyan"[^>]*><span>(.*?)&nbsp;<svg`, h.T(lang, "vault.startInBackground"))
				}
				if c.act == off {
					disabled = 1
				}
				count(in, `offer-card-act"`, main)
				count(in, `class="btn `, main)
				count(foot, `class="btn btn-ghost border border-w-line"`+retry, quiet)
				count(out, retry, main) // beside a Vault's button or in its place
				count(out, " disabled", disabled)
				count(in, `<button type="button" class="btn btn-soft-cyan" disabled>`, disabled)

				// The plan's button.
				event, from := map[string]string{"data-umami-event": "donate-no-peers", "data-umami-event-tier": "free", "data-umami-event-reason": "dead"}, "no-peers"
				if c.d.Reason != "dead" {
					event, from = map[string]string{"data-umami-event": "donate-vault", "data-umami-event-surface": "slow-peers"}, "slow-peers"
				}
				var plan []offertest.CTA
				for _, l := range offertest.Links(out) {
					if l.Event == event["data-umami-event"] {
						plan = append(plan, l)
					}
				}
				if c.plan == "" {
					count(out, "btn-glint", 0)
					if len(plan) != 0 || offertest.IsTrialLink(out) {
						t.Errorf("%s: a plan is sold: %+v", lang, plan)
					}
				} else {
					want, href, target := h.T(lang, "vault.dashboard.upsellCTA"), i18n.LangPath(lang, "/donate"), "donate"
					switch c.plan {
					case trial:
						want, href, target = h.Tn(lang, "vault.plan.trial", 7, "GB", 250), i18n.LangPath(lang, "/trial?from="+from), "trial"
					case price:
						want = h.Tp(lang, "vault.plan.price", "GB", 250, "Amount", "5")
					}
					class := "btn btn-soft-cyan btn-glint btn-line offer-card-plan"
					if c.act == off {
						class = "btn btn-soft-cyan btn-glint offer-card-plan"
					}
					says("the first in the foot", foot, `^\s*<a [^>]*>(.*?)</a>`, want)
					count(out, "btn-glint", 1)
					maps.Copy(event, map[string]string{"class": class, "href": href, "target": "_blank", "rel": "noopener", "data-umami-event-target": target})
					if len(plan) != 1 || !maps.Equal(plan[0].Attrs, event) {
						t.Errorf("%s: the plan's button is %+v, want one %q to %s", lang, plan, class, href)
					}
				}
				says("the way out", foot, `<button type="button" class="btn btn-ghost text-w-sub closeable-close">(.*?)</button>`, h.T(lang, "action.noPeers.gotIt"))
				for _, b := range []string{"action.noPeers.", "vault.reward.", "vault.plan.", "vault.start", "<no value>"} {
					count(out, b, 0)
				}
			}
		})
	}
}

// On a plan the button opens the Save to Vault window, for points: nothing in
// the address, the words or the events speaks of the trial copy.
func TestPlanButtonOpensTheVaultWindow(t *testing.T) {
	card := noPeersCard(t)
	for i, lang := range i18n.SupportedLangs {
		out := card(lang, nextstep.ArmTreatment, &auth.User{ID: uuid.NewV4()},
			NoPeersData{TierName: "silver", Reason: []string{"dead", "slow", "timeout"}[i%3], FreeCopy: &vault.Copy{Reason: vault.ReasonTry}})
		w := `href="` + i18n.LangPath(lang, "/"+cardID) + `?pledge-form=true" data-async-target="#pledge-modal" data-async-push-state="false" onclick="var d=this.closest('dialog');if(d)d.close();if(!document.getElementById('pledge-modal'))this.target='_top'" data-umami-event="vault-clicked" data-umami-event-location="no-peers">`
		if !strings.Contains(out, w) {
			t.Errorf("%s: no %q:\n%s", lang, w, out)
		}
		for _, b := range []string{"surface", "reward", "/login", "/trial", "donate-no-peers", "GB", "/vault/add"} {
			if strings.Contains(out, b) {
				t.Errorf("%s: %q in the card:\n%s", lang, b, out)
			}
		}
	}
}

// Nothing is offered where nothing can be taken: a trial that is on, spent or
// too small is not an offer, and is not counted as one.
func TestOnlyATrialIsOffered(t *testing.T) {
	card := noPeersCard(t)
	for why, st := range map[vault.Reason]reward.State{
		vault.ReasonOwn: reward.StatePending, vault.ReasonTooBig: reward.StateAvailable, vault.ReasonUsed: reward.StateUsed, vault.ReasonPlan: reward.StateNone,
	} {
		out := card("en", nextstep.ArmTreatment, &auth.User{ID: uuid.NewV4()}, copyCard(why, st))
		for _, b := range []string{"reward-offer", "vault-clicked", "pledge-modal", "data-save-"} {
			if strings.Contains(out, b) {
				t.Errorf("%s: %q in the card:\n%s", why, b, out)
			}
		}
	}
}
