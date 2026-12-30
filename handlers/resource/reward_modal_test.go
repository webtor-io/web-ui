package resource

import (
	"context"
	"flag"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/vault"
)

// openRewards is the reward service with everything it needs configured.
func openRewards(t *testing.T, pg *cs.PG) *reward.Service {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range reward.RegisterFlags(claims.RegisterClientFlags(auth.RegisterFlags(nil))) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--rewards", "--claims-provider-host=cp", "--override-user-email="}); err != nil {
		t.Fatal(err)
	}
	return reward.New(cli.NewContext(cli.NewApp(), fs, nil), pg, liveOffers(), true)
}

// rewardFormEnv prepares the pledge form as the page does, on a real Vault,
// reward service and Postgres. Every torrent is 2 GiB unless its row says
// otherwise.
type rewardFormEnv struct {
	h    *Handler
	pg   *cs.PG
	exec func(q string, args ...any)
	user func() uuid.UUID
	// points is how much of a Vault the claims give an account from its next
	// form on, nil for no limit; 0 when not set.
	points map[uuid.UUID]*uint64
}

func newRewardFormEnv(t *testing.T) *rewardFormEnv {
	t.Helper()
	db := pgtest.Start(t)
	pg := pgtest.CS(t, db)
	points := map[uuid.UUID]*uint64{}
	provider := &claimstest.Fake{}
	provider.Set(func(r *proto.GetRequest) *proto.GetResponse {
		total, ok := points[uuid.FromStringOrNil(strings.TrimSuffix(r.GetEmail(), "@example.com"))]
		if !ok {
			total = new(uint64)
		}
		return &proto.GetResponse{Context: &proto.Context{Tier: &proto.Tier{}}, Claims: &proto.Claims{Vault: &proto.Vault{Points: total}}}
	})
	_, v := pledgeVault(t, pg, claimstest.Serve(t, provider, &cs.PG{}))
	return &rewardFormEnv{
		points: points,
		h:      &Handler{vault: v, rewards: openRewards(t, pg)},
		pg:     pg,
		exec: func(q string, args ...any) {
			t.Helper()
			if _, err := db.Exec(q, args...); err != nil {
				t.Fatal(err)
			}
		},
		user: func() uuid.UUID { return newUploadPageUser(t, db) },
	}
}

func (e *rewardFormEnv) form(t *testing.T, u uuid.UUID, id, query, arm string, tier uint32) *VaultPledgeAddForm {
	t.Helper()
	gc, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest(http.MethodGet, "/"+id+"?pledge-form=true"+query, nil)
	d := claimstest.Free(&proto.Trial{Kind: proto.TrialKind_TRIAL_KIND_VAULT, Resources: 1, Days: 3, MaxGb: new(uint32(20))})
	d.Context.Tier.Id = tier
	ctx := context.WithValue(req.Context(), claims.Context{}, d)
	gc.Request = req.WithContext(nextstep.WithAssignment(ctx, nextstep.Assignment{Bucket: 3, Arm: arm}))
	f, err := e.h.prepareVaultPledgeAddForm(gc, &GetArgs{ID: id, User: &auth.User{ID: u, Email: u.String() + "@example.com"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

const (
	// With the time of the pledge there, if any, as the two are written together.
	takeReward = `INSERT INTO reward (user_id, kind, resource_id, days, ends_at, started_at) VALUES (?0, 1, ?1, 3, ?2,
		coalesce((SELECT created_at FROM vault.pledge WHERE user_id = ?0 AND resource_id = ?1), now()))`
	noPeers = "&surface=no-peers"
)

// The treatment is told what it can have here and how much space it takes; a
// control browser gets the form it always had. A trial copy already taken is on
// its torrent's form in both.
func TestPledgeFormHidesTheRewardFromControl(t *testing.T) {
	e := newRewardFormEnv(t)
	u, id, other := e.user(), fmt.Sprintf("%040x", 0x6100), fmt.Sprintf("%040x", 0x6101)
	check := func(arm, id string, want vault.Reason) {
		t.Helper()
		f := e.form(t, u, id, "", arm, 0)
		if f.Reason != want || f.RewardSurface != "modal" || (f.Space == nil) != (arm == nextstep.ArmControl) {
			t.Errorf("%s: reason %q, surface %q, space %+v; want reason %q", arm, f.Reason, f.RewardSurface, f.Space, want)
		}
	}
	check(nextstep.ArmTreatment, id, vault.ReasonTry)
	check(nextstep.ArmControl, id, "")
	e.exec(`INSERT INTO vault.resource (resource_id, required_vp, name) VALUES (?, 2, 'n')`, id)
	e.exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 2, true)`, id, u)
	e.exec(takeReward, u, id, nil)
	check(nextstep.ArmTreatment, id, vault.ReasonOwn)
	check(nextstep.ArmControl, id, vault.ReasonOwn)
	check(nextstep.ArmTreatment, other, vault.ReasonUsed)
	check(nextstep.ArmControl, other, "")
}

// The saved view of a trial copy says its date as long as the copy goes on it:
// in the hour between the end and the deletion, and on a plan whose points are
// taken. A copy the points keep is a pledge like any other.
func TestPledgeFormSaysATrialCopyThatGoes(t *testing.T) {
	e := newRewardFormEnv(t)
	for n, c := range []struct {
		name  string
		tier  uint32
		total *uint64
		ends  time.Duration
		want  vault.Reason
		state reward.State
	}{
		{"on", 0, new(uint64), time.Hour, vault.ReasonOwn, reward.StateActive},
		{"over, not deleted yet", 0, new(uint64), -time.Minute, vault.ReasonOwn, reward.StateUsed},
		{"on a plan without the points", 2, new(uint64(1)), time.Hour, vault.ReasonOwn, reward.StateActive},
		{"on a plan that keeps it", 2, nil, time.Hour, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, id := e.user(), fmt.Sprintf("%040x", 0x6180+n)
			e.exec(`INSERT INTO vault.resource (resource_id, required_vp, funded, vaulted, name) VALUES (?, 2, true, true, 'n')`, id)
			e.exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 2, true)`, id, u)
			e.exec(takeReward, u, id, time.Now().Add(c.ends))
			e.points[u] = c.total
			f := e.form(t, u, id, "", nextstep.ArmTreatment, c.tier)
			var state reward.State
			if f.Reward != nil {
				state = f.Reward.State
			}
			if f.Reason != c.want || state != c.state || !f.Funded {
				t.Errorf("reason %q, state %q, funded %v; want %q, %q", f.Reason, state, f.Funded, c.want, c.state)
			}
		})
	}
}

// no-peers and slow-peers are written only by an offer of the trial copy, and the
// arm is a browser's: such a link opened in another browser still gets the offer, or
// is told why there is none, in the window of the offer. An account on a plan
// gets the same window about its own space.
func TestTheCardsPromiseSurvivesAnotherBrowser(t *testing.T) {
	e := newRewardFormEnv(t)
	tpl := rewardModal(t)
	other := fmt.Sprintf("%040x", 0x62ff)
	spent := func(u uuid.UUID, _ string) { e.exec(takeReward, u, other, time.Now().Add(time.Hour)) }
	removed := func(u uuid.UUID, id string) {
		e.exec(`INSERT INTO vault.resource (resource_id, required_vp, vaulted, expired, name) VALUES (?, 2, true, true, 'n')`, id)
		e.exec(takeReward, u, id, time.Now().Add(time.Hour))
	}
	big := func(_ uuid.UUID, id string) {
		e.exec(`INSERT INTO vault.resource (resource_id, required_vp, name) VALUES (?, 20.1, 'n')`, id)
	}
	for n, c := range []struct {
		name, query string
		tier        uint32
		set         func(u uuid.UUID, id string)
		reason      vault.Reason
		surface     string
	}{
		{name: "offered", query: noPeers, reason: vault.ReasonTry, surface: "no-peers"},
		{name: "offered on a slow swarm", query: "&surface=slow-peers", reason: vault.ReasonTry, surface: "slow-peers"},
		{name: "no surface", surface: "modal"},
		{name: "an unknown surface", query: "&surface=x", surface: "other"},
		{name: "spent", query: noPeers, set: spent, reason: vault.ReasonUsed, surface: "no-peers"},
		{name: "spent, no surface", set: spent, surface: "modal"},
		{name: "over here", query: noPeers, set: func(u uuid.UUID, id string) { e.exec(takeReward, u, id, time.Now().Add(-time.Hour)) },
			reason: vault.ReasonUsed, surface: "no-peers"},
		// The pledge removed while the days run: nothing is kept until their end.
		{name: "removed here", query: noPeers, set: removed, reason: vault.ReasonUsed, surface: "no-peers"},
		{name: "removed here, no surface", set: removed, surface: "modal"},
		{name: "too big", query: noPeers, set: big, reason: vault.ReasonTooBig, surface: "no-peers"},
		{name: "too big, and spent", query: noPeers, set: func(u uuid.UUID, id string) { spent(u, id); big(u, id) }, reason: vault.ReasonUsed, surface: "no-peers"},
		{name: "somebody else's copy", query: noPeers, set: func(_ uuid.UUID, id string) {
			e.exec(`INSERT INTO vault.resource (resource_id, required_vp, vaulted, name) VALUES (?, 2, true, 'n')`, id)
		}, reason: vault.ReasonPlan, surface: "no-peers"},
		{name: "a pledge of one's own", query: noPeers, set: func(u uuid.UUID, id string) {
			e.exec(`INSERT INTO vault.resource (resource_id, required_vp, name) VALUES (?, 2, 'n')`, id)
			e.exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 2, false)`, id, u)
		}, reason: vault.ReasonPlan, surface: "no-peers"},
		{name: "on a plan", query: noPeers, tier: 2, surface: "no-peers"},
		// Last: the read fails from here on, and the subscription is the way
		// that holds for sure.
		{name: "not read", set: func(uuid.UUID, string) {
			gone := pgtest.CS(t, e.pg.Get()) // the reward service's own pool
			if err := gone.Get().Close(); err != nil {
				t.Fatal(err)
			}
			e.h.rewards = openRewards(t, gone)
		}, surface: "modal"},
		{name: "not read, promised", query: noPeers, reason: vault.ReasonPlan, surface: "no-peers"},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, id := e.user(), fmt.Sprintf("%040x", 0x6200+n)
			if c.set != nil {
				c.set(u, id)
			}
			f := e.form(t, u, id, c.query, nextstep.ArmControl, c.tier)
			if f.Reason != c.reason || f.RewardSurface != c.surface {
				t.Errorf("reason %q, surface %q; want %q, %q", f.Reason, f.RewardSurface, c.reason, c.surface)
			}
			promised := c.surface == "no-peers" || c.surface == "slow-peers"
			if out := renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: f}); (f.Space != nil) != promised || strings.Contains(out, "offer-card-in") != promised {
				t.Errorf("in the offer's window: want %v:\n%s", promised, out)
			}
		})
	}
}

// A start of the trial copy that was refused, in another tab or over the size:
// the window that says why and sells the plan is the answer, not an error, and
// to a viewer who has taken the plan meanwhile the window with their own space.
// Any other refusal is one, and so is every one in the control group.
func TestVaultModalAfterARefusal(t *testing.T) {
	e := newRewardFormEnv(t)
	u, id := e.user(), fmt.Sprintf("%040x", 0x6300)
	const after = "&from=/vault/add&status=error&err="
	for _, c := range []struct {
		name, arm, query string
		tier             uint32
		spent            bool
		status           string
	}{
		{"can still be taken", nextstep.ArmTreatment, after + "vault.reward.unavailable", 0, false, "error"},
		{"spent", nextstep.ArmTreatment, after + "vault.reward.unavailable", 0, true, ""},
		{"spent, over the size", nextstep.ArmTreatment, after + "vault.reward.tooBig", 0, true, ""},
		{"another reason", nextstep.ArmTreatment, after + "vault.noPoints", 0, true, "error"},
		{"a plan was taken in another tab", nextstep.ArmTreatment, after + "vault.reward.unavailable", 2, false, ""},
		{"on a plan, short of points", nextstep.ArmTreatment, after + "vault.noPoints", 2, false, "error"},
		{"on a plan, control", nextstep.ArmControl, after + "vault.reward.unavailable", 2, false, "error"},
		{"control", nextstep.ArmControl, after + "vault.reward.unavailable", 0, true, "error"},
		{"control, promised", nextstep.ArmControl, noPeers + after + "vault.reward.unavailable", 0, true, ""},
	} {
		if c.spent {
			e.exec(`DELETE FROM reward WHERE user_id = ?`, u)
			e.exec(takeReward, u, fmt.Sprintf("%040x", 0x63ff), nil)
		}
		if f := e.form(t, u, id, c.query, c.arm, c.tier); f.Status != c.status || (f.ErrKey != "") != (c.status != "") {
			t.Errorf("%s: status %q, error %q; want status %q", c.name, f.Status, f.ErrKey, c.status)
		}
	}
}

// windowOffers is a catalog that says how much Vault every plan has.
func windowOffers(edit ...func(*payments.Catalog)) *offer.Service {
	c := &payments.Catalog{
		Prices: []payments.Price{
			{TierID: 1, TierName: "bronze", PeriodDays: 365, AmountUSD: 18},
			{TierID: 2, TierName: "silver", PeriodDays: 30, AmountUSD: 5, TrialDays: 7, IsPromo: true},
			{TierID: 3, TierName: "gold", PeriodDays: 30, AmountUSD: 15},
		},
		Tiers: []payments.Tier{
			{TierID: 0, Name: "free", VaultPoints: new(int64)},
			{TierID: 1, Name: "bronze", VaultPoints: new(int64(50))},
			{TierID: 2, Name: "silver", VaultPoints: new(int64(250))},
			{TierID: 3, Name: "gold", VaultPoints: new(int64(1000))},
		},
	}
	for _, f := range edit {
		f(c)
	}
	s := offer.New(catalogSource{c}, func(tier string, _ int, _ bool) string { return "https://pay.example/" + tier })
	s.Refresh(context.Background())
	return s
}

// rewardModal is vaultModal with the plans on sale (nil: none) and the scripts
// by name.
func rewardModal(t *testing.T) *template.Template {
	t.Helper()
	return modalWith(t, windowOffers())
}

func modalWith(t *testing.T, offers *offer.Service) *template.Template {
	t.Helper()
	oh := offer.NewHelper(offers, nil)
	return vaultModal(t).Funcs(template.FuncMap{
		"hasPlans": oh.HasPlans,
		"vaultCTA": oh.VaultCTA,
		"asset":    func(name string) template.HTML { return template.HTML(name) },
	})
}

// modalScript counts the offer and localizes the date.
const modalScript = "private_refusal.js"

// The viewers of the window: a free account, one that had the plan's trial, a
// member.
var (
	freeViewer, formerViewer, memberViewer = claimstest.Free(), claimstest.Free(), claimstest.Free()

	_ = func() bool {
		formerViewer.Context.HadTrial, memberViewer.Context.Tier.Id = true, 2
		return true
	}()
)

// freeForm is a free account's form: no points, and trial terms of 7 days and
// 20 GB.
func freeForm(why vault.Reason, st reward.State, required float64) *VaultPledgeAddForm {
	f := memberForm(0, 0, required)
	f.Reason, f.Reward = why, &reward.Status{Kind: reward.KindVault, State: st, Resources: 1, Days: 7, MaxGB: 20}
	return f
}

// memberForm is the form of an account with so much of its Vault free.
func memberForm(available, total, required float64) *VaultPledgeAddForm {
	return withSpace(&VaultPledgeAddForm{Available: &available, Total: &total, Required: required, ResourceID: intentHash,
		FreezePeriod: freezePeriod, RewardSurface: "modal"})
}

func withSpace(f *VaultPledgeAddForm) *VaultPledgeAddForm {
	f.Space = newVaultSpace(f.Available, f.Total, f.Required, windowOffers().VaultAbove)
	return f
}

// savedForm is the saved view, over the trial copy st when there is one.
func savedForm(st *reward.Status) *VaultPledgeAddForm {
	f := memberForm(100, 250, 2)
	f.Funded = true
	if st != nil {
		f.Reason, f.Reward = vault.ReasonOwn, st
	}
	return f
}

// windowFace is one state of the window.
type windowFace struct {
	name string
	c    *claims.Data
	d    *GetData
}

// windowFaces are the states of both windows, one for every row of the table in
// docs/vault.md, "Pledge Add Modal".
func windowFaces() []windowFace {
	ends := time.Date(2026, 12, 27, 15, 4, 0, 0, time.UTC)
	add := func(f *VaultPledgeAddForm, edit ...func(*VaultPledgeAddForm)) *GetData {
		for _, e := range edit {
			e(f)
		}
		return &GetData{VaultPledgeAddForm: f, TorrentStatus: &TorrentStatus{State: "idle", vaultRow: "idle"}}
	}
	remove := func(f VaultPledgeRemoveForm) *GetData {
		if f.ResourceID == "" {
			f.ResourceID = intentHash
		}
		f.FreezePeriod = freezePeriod
		return &GetData{VaultPledgeRemoveForm: &f}
	}
	id := func(id string) func(*VaultPledgeAddForm) { return func(f *VaultPledgeAddForm) { f.ResourceID = id } }
	private := func(f *VaultPledgeAddForm) { f.Private = true }
	vaulted := func(f *VaultPledgeAddForm) { f.Vaulted = true }
	upload, link := id(pledgeUpload), id("a71016d624820123456789abcdef0123456789ab")
	return []windowFace{
		{"try", freeViewer, add(freeForm(vault.ReasonTry, reward.StateAvailable, 11.2))},
		{"try, private", freeViewer, add(freeForm(vault.ReasonTry, reward.StateAvailable, 11.2), private)},
		{"too big", freeViewer, add(freeForm(vault.ReasonTooBig, reward.StateAvailable, 34))},
		{"used", freeViewer, add(freeForm(vault.ReasonUsed, reward.StateUsed, 11.2))},
		{"used, had the trial", formerViewer, add(freeForm(vault.ReasonUsed, reward.StateUsed, 11.2))},
		{"plan", freeViewer, add(freeForm(vault.ReasonPlan, reward.StateNone, 300))},
		{"cached", freeViewer, add(freeForm(vault.ReasonPlan, reward.StateAvailable, 2), vaulted)},
		{"cached, no trial", freeViewer, add(freeForm(vault.ReasonPlan, reward.StateNone, 2), vaulted)},
		{"cached, no size in the terms", freeViewer, add(freeForm(vault.ReasonPlan, reward.StateAvailable, 2), vaulted, func(f *VaultPledgeAddForm) { f.Reward.MaxGB = 0 })},
		{"cached link", freeViewer, add(freeForm(vault.ReasonPlan, reward.StateAvailable, 2), vaulted, link)},
		{"cached upload", freeViewer, add(freeForm(vault.ReasonPlan, reward.StateAvailable, 2), vaulted, upload)},
		{"room", memberViewer, add(memberForm(181, 250, 34))},
		{"room, private", memberViewer, add(memberForm(181, 250, 34), private)},
		{"no room", memberViewer, add(memberForm(12, 250, 34))},
		{"no room anywhere", memberViewer, add(memberForm(12, 250, 1100))},
		{"room on a larger plan alone", memberViewer, add(memberForm(12, 250, 300))},
		{"no room, the largest plan", memberViewer, add(memberForm(12, 1000, 34))},
		{"unlimited", memberViewer, add(withSpace(addForm(nil)))},
		{"an upload", memberViewer, add(memberForm(181, 250, 34), upload, func(f *VaultPledgeAddForm) { f.UploadIncomplete = true })},
		{"an upload, no room", memberViewer, add(memberForm(12, 250, 34), upload)},
		{"a link", memberViewer, add(memberForm(181, 250, 34), link)},
		{"an empty upload", memberViewer, add(memberForm(181, 250, 0), upload, func(f *VaultPledgeAddForm) { f.UploadEmpty = true })},
		{"saved now", memberViewer, add(savedForm(nil), func(f *VaultPledgeAddForm) { f.Status, f.FrozenFor = "success", frozenLeft })},
		{"saved", memberViewer, add(savedForm(nil), func(f *VaultPledgeAddForm) { f.Vaulted = true })},
		{"an upload, saved", memberViewer, add(savedForm(nil), upload)},
		{"own, on its way", freeViewer, add(savedForm(&reward.Status{State: reward.StatePending, Reward: &models.Reward{}}))},
		{"own, in", freeViewer, add(savedForm(&reward.Status{State: reward.StateActive, Reward: &models.Reward{EndsAt: &ends}}))},
		{"own, on a plan", memberViewer, add(savedForm(&reward.Status{State: reward.StateActive, Reward: &models.Reward{EndsAt: &ends}}))},
		{"refused", memberViewer, add(memberForm(181, 250, 34), func(f *VaultPledgeAddForm) { f.Status, f.ErrKey = "error", "vault.noPoints" })},
		{"refused, private", memberViewer, add(memberForm(181, 250, 34), private, func(f *VaultPledgeAddForm) { f.Status, f.ErrKey = "error", "error.vault_private_no_record" })},
		{"remove", memberViewer, remove(VaultPledgeRemoveForm{})},
		{"remove, frozen", memberViewer, remove(VaultPledgeRemoveForm{FrozenFor: frozenLeft})},
		{"remove, an upload", memberViewer, remove(VaultPledgeRemoveForm{ResourceID: pledgeUpload})},
		{"removed", memberViewer, remove(VaultPledgeRemoveForm{Status: "success"})},
		{"not removed", memberViewer, remove(VaultPledgeRemoveForm{Status: "error", ErrKey: "error.not_found"})},
	}
}

// face is the treatment's window of a state, in the language.
func face(t *testing.T, tpl *template.Template, lang, name string) string {
	t.Helper()
	for _, f := range windowFaces() {
		if f.name == name {
			return renderWindow(t, tpl, lang, nextstep.ArmTreatment, f.c, f.d)
		}
	}
	t.Fatalf("no window %q", name)
	return ""
}

func checkFace(t *testing.T, name, out string, has, hasNot []string) {
	t.Helper()
	for _, s := range has {
		if !strings.Contains(out, s) {
			t.Errorf("%s: no %q:\n%s", name, s, out)
		}
	}
	for _, s := range hasNot {
		if strings.Contains(out, s) {
			t.Errorf("%s: %q is there:\n%s", name, s, out)
		}
	}
}

// Every state of the treatment's window is one card of the offer's frame, in
// cyan, with nothing of the old box; the control group's has none of the frame.
// The words are there in every language.
func TestVaultWindowFrame(t *testing.T) {
	tpl, words := rewardModal(t), i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	old := []string{"<table", "bg-w-card", `btn-soft"`, `btn-soft `, "w-pink", "modal-action"}
	for _, f := range windowFaces() {
		for _, lang := range allLangs {
			out := renderWindow(t, tpl, lang, nextstep.ArmTreatment, f.c, f.d)
			name := lang + ", " + f.name
			for _, one := range []string{`class="offer-card modal-box `, `class="offer-card-in"`, `class="offer-card-foot"`, "<h3>", `<dialog class="modal" open>`} {
				if n := strings.Count(out, one); n != 1 {
					t.Errorf("%s: %d of %q, want one", name, n, one)
				}
			}
			if in := out[strings.Index(out, "offer-card-in"):]; strings.Index(in, "<svg") > strings.Index(in, "<h3>") {
				t.Errorf("%s: no icon before the title", name)
			}
			// One word closes any of them, the no-seeders card's own, but for the
			// question whether to remove.
			closes := "action.noPeers.gotIt"
			if f.name == "remove" {
				closes = "vault.cancel"
			}
			if foot := out[strings.Index(out, `<form method="dialog">`):]; !strings.Contains(foot[:strings.Index(foot, "</form>")], ">"+template.HTMLEscapeString(words.T(lang, closes))+"</button>") {
				t.Errorf("%s: closed by another word than %s:\n%s", name, closes, foot)
			}
			checkFace(t, name, out, nil, append([]string{"<no value>", "{{", ">vault.", ">action.", ">error.", ".."}, old...))
		}
		checkFace(t, f.name+", control", renderModal(t, tpl, "en", f.d), []string{"modal-action", "bg-w-card"}, []string{"offer-card", "btn-soft-cyan"})
	}

	// A torrent's window speaks of the Vault, not of pledges; what a refusal
	// and a removal that gave points back say is shared with the other window.
	for _, name := range []string{"try", "room", "saved now", "saved", "own, on its way", "own, in", "remove", "remove, frozen"} {
		checkFace(t, name, face(t, tpl, "en", name), nil, []string{"Pledge", "pledge ", "pledge."})
	}

	// After a removal, on the page a guest came back to, both forms are here.
	both := &GetData{VaultPledgeAddForm: memberForm(181, 250, 34), VaultPledgeRemoveForm: &VaultPledgeRemoveForm{ResourceID: intentHash}}
	checkFace(t, "both", renderWindow(t, tpl, "en", nextstep.ArmTreatment, memberViewer, both), []string{removeForm}, []string{storeForm})
}

const (
	windowAct = `<button type="button" class="btn btn-soft-cyan" disabled><span>Загрузить в фоне и оповестить&nbsp;<svg `
	planFill  = `<a class="btn btn-soft-cyan btn-glint offer-card-plan" href="`
	planLine  = `<a class="btn btn-soft-cyan btn-glint btn-line offer-card-plan" href="`
	planEvent = `data-umami-event="donate-vault" data-umami-event-surface="vault-window" data-umami-event-target="`
)

// A viewer without a plan is offered the trial copy, or told what stands in its
// way with the numbers of the terms, and the plan button is first in the lower
// row: an outline beside an action that works, filled beside one that does not.
func TestVaultModalSaysWhy(t *testing.T) {
	const (
		trialURL = `/ru/trial?from=vault-window"`
		trial    = "250" + nb + "ГБ в Vault" + nb + "— 7" + nb + "дней" + nb + "бесплатно"
		need     = "Для загрузки в Vault (наше облачное хранилище) нужна подписка."
		more     = "Для дальнейшей загрузки в Vault (наше облачное хранилище) нужна подписка."
		lead     = "Загрузим торрент в Vault (наше облачное хранилище) и пришлём письмо. Файлы будут открываться сразу, даже если сиды пропадут. Пробная загрузка — до 20" + nb + "ГБ, хранится 7" + nb + "дней."
	)
	tpl := rewardModal(t)
	for name, c := range map[string]struct{ has, hasNot []string }{
		"try": {[]string{lead, storeForm[:8] + `/ru/vault/add"`, `name="reward" value="1"`, `name="surface" value="modal"`, `name="_csrf" value="tok"`,
			`name="resource_id" value="` + intentHash + `"`, planLine + trialURL, trial, planEvent + `trial"`,
			// The script counts what its parent and all below it declare: it stands
			// in the block that carries the impression.
			"</div>\n    " + modalScript + "\n    " + `<form class="offer-card-act"`,
			`data-umami-impression="reward-offered" data-umami-impression-kind="vault" data-umami-impression-surface="modal" data-impression-scope="visit"`,
			`<button type="submit" class="btn btn-soft-cyan" data-umami-event="reward-offer-click" data-umami-event-kind="vault" data-umami-event-surface="modal"><span>Загрузить в фоне и оповестить&nbsp;<svg `},
			[]string{" disabled", planFill, need, freezeNote, "Карта не нужна", "трекера"}},
		"try, private": {[]string{lead, `name="reward"`, "При сохранении весь торрент"}, nil},
		"too big":      {[]string{"Пробная загрузка — до 20" + nb + "ГБ, а в этом торренте 34" + nb + "ГБ. " + need, planFill + trialURL, trial}, nil},
		"used":         {[]string{more, planFill + trialURL, trial}, []string{need}},
		"used, had the trial": {[]string{more, planFill + `/ru/donate"`, "250" + nb + "ГБ в Vault" + nb + "— $5" + nb + "в" + nb + "месяц", planEvent + `donate"`},
			[]string{"/trial", "бесплатно"}},
		"plan": {[]string{need, planFill + `/ru/donate"`, ">Оформить подписку</a>"}, []string{"/trial", "250"}},
		"cached": {[]string{"Этот торрент уже в кэше и открывается сразу. Пробная загрузка пригодится для другого, а чтобы хранить этот, нужна подписка.",
			planFill + trialURL, trial}, []string{need}},
		"cached, no trial":             {[]string{need}, []string{"в кэше"}},
		"cached, no size in the terms": {[]string{need}, []string{"в кэше"}},
		"own, on its way":              {[]string{">Сохраняем копию в Vault</h3>", "Vault уже пробует скачать этот торрент. Когда получится, мы пришлём письмо.", "Пробная копия · срок пойдёт", planLine + trialURL, modalScript, removeAsk}, []string{storeForm[8:]}},
		"own, in":                      {[]string{">Сохранено в Vault</h3>", `Пробная копия · до <time datetime="2026-12-27T15:04:00Z" data-localize-date="date"`, planLine + trialURL}, []string{"останется доступным"}},
	} {
		out := face(t, tpl, "ru", name)
		off := !strings.HasPrefix(name, "try") && !strings.HasPrefix(name, "own")
		if off {
			c.has = append(c.has, windowAct)
			c.hasNot = append(c.hasNot, `name="reward"`, "/vault/add", "reward-offered", "btn-line")
		}
		checkFace(t, name, out, c.has, append(c.hasNot, "Vault Points", "vault-upgrade-clicked"))
		if n := strings.Count(out, "btn-glint"); n != 1 {
			t.Errorf("%s: %d glints, want one", name, n)
		}
		if !strings.HasPrefix(strings.TrimSpace(out[strings.Index(out, `class="offer-card-foot">`)+len(`class="offer-card-foot">`):]), "<a class=") {
			t.Errorf("%s: the plan button is not the first of the lower row", name)
		}
	}
	// No trial takes a link or an upload, on this one or on another.
	for _, name := range []string{"cached link", "cached upload"} {
		checkFace(t, name, face(t, tpl, "ru", name), []string{need}, []string{"в кэше", "Пробная"})
	}
	// A member's own trial copy, when the points do not keep it: nothing to sell.
	checkFace(t, "own, on a plan", face(t, tpl, "ru", "own, on a plan"), []string{"Пробная копия · до "}, []string{"donate-vault", "btn-glint"})

	// Nothing on sale: the same words without the button.
	bare := modalWith(t, nil)
	checkFace(t, "try, nothing on sale", face(t, bare, "ru", "try"), []string{lead, `name="reward"`}, []string{"donate-vault", "btn-glint"})
	checkFace(t, "plan, nothing on sale", face(t, bare, "ru", "plan"), []string{need, windowAct}, []string{"donate-vault", "btn-glint"})
}

// A member sees how much of the Vault the torrent takes: a button where it
// fits, else what to do about it.
func TestVaultModalForAMember(t *testing.T) {
	const (
		remove = `<a href='/ru/vault' class='underline'>Уберите что-нибудь из Vault</a>`
		larger = "озьмите тариф побольше: на нём помещается 1000" + nb + "ГБ."
		keeps  = "Хранится, пока действует подписка."
		freeze = "Убрать можно через 24" + nb + "ч, место освободится."
		start  = `<span>Загрузить в фоне и оповестить&nbsp;<svg `
		stored = `class="btn btn-soft-cyan" data-umami-event="vault-store-confirmed" data-umami-event-stored="0">Сохранить в Vault</button>`
	)
	bar := func(used, takes string) string {
		return `<span class="bg-w-muted" style="width:` + used + `%"></span><span class="bg-w-cyan" style="width:` + takes + `%"></span>`
	}
	compare := `<a class="btn btn-ghost border border-w-line offer-card-plan" href="/ru/donate" data-async-target="main" data-umami-event="vault-upgrade-clicked">Сравнить тарифы</a>`
	tpl := rewardModal(t)
	for name, c := range map[string]struct{ has, hasNot []string }{
		"room": {[]string{">Сохранить в Vault</h3>", "Загрузим торрент в Vault и сообщим, когда он будет готов. Файлы", "Займёт 34" + nb + "ГБ", "свободно 181 из 250" + nb + "ГБ", bar("27", "13"), keeps + " " + freeze, `/ru/vault/add"`, start,
			`<button type="submit" class="btn btn-soft-cyan" data-umami-event="vault-store-confirmed" data-umami-event-stored="0">`},
			[]string{" disabled", "Vault Points", "Сравнить", `name="reward"`, "трекера"}},
		"room, private": {[]string{"При сохранении весь торрент", `/ru/vault/add"`}, nil},
		"no room": {[]string{"Не хватает места: торрент займёт 34" + nb + "ГБ, а в Vault свободно 12" + nb + "из" + nb + "250" + nb + "ГБ.", bar("95", "0"), remove + " или в" + larger, compare, windowAct},
			[]string{"/vault/add", "Займёт", keeps, freeze, "Vault Points"}},
		"room on a larger plan alone": {[]string{"В" + larger, compare, windowAct}, []string{"Уберите"}},
		"no room, the largest plan":   {[]string{remove + ", чтобы освободить место.", windowAct}, []string{"Сравнить", "побольше"}},
		"no room anywhere":            {[]string{"торрент займёт 1100" + nb + "ГБ", windowAct}, []string{"Сравнить", "побольше", "Уберите"}},
		"unlimited":                   {[]string{"Займёт 103" + nb + "ГБ", `/ru/vault/add"`, keeps}, []string{"свободно", "bg-w-muted", " disabled"}},
		"an upload":                   {[]string{"Не все файлы загрузились до конца.", "свободно 181 из 250" + nb + "ГБ", bar("27", "13"), "После сохранения добавлять", stored}, []string{"Загрузим торрент", freeze, start}},
		"an upload, no room":          {[]string{"недостаточно Vault Points", "Займёт 34" + nb + "ГБ", bar("95", "0"), remove, `disabled>Сохранить в Vault</button>`}, []string{"Не хватает места", start}},
		"a link":                      {[]string{"Копия в Vault: ", "Займёт 34" + nb + "ГБ", freeze, stored}, []string{"Загрузим торрент", start}},
		"an empty upload":             {[]string{"сохранять нечего"}, []string{"/vault/add", "btn-soft-cyan"}},
		"saved now":                   {[]string{">Сохраняем копию в Vault</h3>", "Vault уже пробует скачать этот торрент. Когда получится, мы сообщим.", "Через 13" + nb + "ч" + nb + "20" + nb + "мин копию можно будет убрать из Vault.", "vault-pledge-confirmed", `querySelector("#pledge-button").reload()`}, []string{removeAsk, freezeNote, "Вклад"}},
		"saved":                       {[]string{">Сохранено в Vault</h3>", "Это уже в Vault", removeAsk, "vault-pledge-confirmed"}, []string{freezeNote}},
		"an upload, saved":            {[]string{">Сохраняем копию в Vault</h3>", "Файлы отправлены в Vault", "data-upload-delete", "После сохранения добавлять"}, []string{removeAsk}},
		"refused":                     {[]string{"не удалось сохранить в Vault из-за ошибки", "недостаточно Vault Points", "vault-pledge-error-confirmed"}, []string{"/vault/add", "vault-private-refused-shown"}},
		"refused, private":            {[]string{`data-umami-impression="vault-private-refused-shown" data-umami-impression-code="private_torrent" data-umami-impression-reason="no_record"`, modalScript}, nil},
		"remove":                      {[]string{"Вы уверены", `/ru/vault/remove"`, "vault-pledge-remove-confirmed", "vault-pledge-remove-cancelled"}, []string{"/vault/add"}},
		"remove, frozen":              {[]string{"Через 13" + nb + "ч" + nb + "20" + nb + "мин копию можно будет убрать из Vault.", "vault-pledge-frozen-acknowledged"}, []string{"/vault/remove"}},
		"remove, an upload":           {[]string{"После сохранения добавлять"}, []string{"/vault/remove", "vault-pledge-"}},
		"removed":                     {[]string{"Торрент убран из Vault", "vault-pledge-remove-success-confirmed", `querySelector("#pledge-button").reload()`}, []string{"/vault/remove"}},
		"not removed":                 {[]string{"не удалось убрать из Vault из-за ошибки", "vault-pledge-remove-error-confirmed"}, []string{"/vault/remove", ".reload()"}},
	} {
		out := face(t, tpl, "ru", name)
		// No letter is promised: an instance may have no mail to send it by.
		checkFace(t, name, out, c.has, append(c.hasNot, "btn-glint", "donate-vault", "/trial", "письмо"))
	}
	// Points without a plan keep it all the same.
	checkFace(t, "room, no plan", renderWindow(t, tpl, "ru", nextstep.ArmTreatment, freeViewer, &GetData{VaultPledgeAddForm: memberForm(181, 250, 34)}), []string{freeze, `/ru/vault/add"`}, []string{keeps, " disabled"})
	// A deployment that sells nothing: no subscription to speak of.
	checkFace(t, "unlimited, nothing on sale", face(t, modalWith(t, nil), "ru", "unlimited"), []string{freeze}, []string{keeps, "свободно", "bg-w-muted"})
}

// What it takes is always more than what is free where it does not fit, and
// never more where it does.
func TestNewVaultSpace(t *testing.T) {
	above := windowOffers().VaultAbove
	for name, c := range map[string]struct {
		available, total *float64
		required         float64
		want             VaultSpace
	}{
		"fits":                    {f64(181.4), f64(250), 34.6, VaultSpace{Size: "34", Free: "181", Total: "250", Used: 27, Takes: 13, Fits: true, Removable: true}},
		"fits exactly":            {f64(34.6), f64(250), 34.6, VaultSpace{Size: "34", Free: "34", Total: "250", Used: 86, Takes: 13, Fits: true, Removable: true}},
		"a little short":          {f64(12.4), f64(250), 12.5, VaultSpace{Size: "13", Free: "12", Total: "250", Used: 95, Removable: true, Larger: 1000}},
		"the smallest that holds": {f64(10), f64(50), 210, VaultSpace{Size: "210", Free: "10", Total: "50", Used: 80, Larger: 250}},
		"not beside the rest":     {f64(9), f64(50), 210, VaultSpace{Size: "210", Free: "9", Total: "50", Used: 82, Larger: 1000}},
		"larger than any":         {f64(0), f64(250), 1001, VaultSpace{Size: "1001", Free: "0", Total: "250", Used: 100}},
		"a speck":                 {f64(250), f64(250), 0.01, VaultSpace{Size: "0.1", Free: "250", Total: "250", Takes: 1, Fits: true, Removable: true}},
		"a plan without a Vault":  {f64(0), f64(0), 2, VaultSpace{Size: "2", Free: "0", Total: "0", Larger: 50}},
		"unlimited":               {nil, nil, 34.6, VaultSpace{Size: "34", Fits: true}},
	} {
		if got := newVaultSpace(c.available, c.total, c.required, above); *got != c.want {
			t.Errorf("%s: %+v, want %+v", name, *got, c.want)
		}
	}
}

// The control group's saved view says the same of a trial copy, in its own box.
func TestVaultModalSaysTheRewardState(t *testing.T) {
	tpl := rewardModal(t)
	ends := time.Date(2026, 12, 27, 15, 4, 0, 0, time.UTC)
	date := `<time datetime="2026-12-27T15:04:00Z" data-localize-date="date"`
	at := func(s reward.State, e *time.Time) *reward.Status {
		return &reward.Status{State: s, Reward: &models.Reward{EndsAt: e}}
	}
	saved := func(st *reward.Status) *GetData {
		f := savedForm(st)
		f.Vaulted = st.State != reward.StatePending
		return &GetData{VaultPledgeAddForm: f}
	}
	const trying = "Vault is already trying to fetch this torrent."
	paid := []string{"will be saved in the Vault soon", "will be kept available"}
	checkModal(t, tpl, []modalCase{
		{"pending", saved(at(reward.StatePending, nil)), []string{"Trial copy · the days start once we have it"}, append(paid, "<time"), [2]string{trying, "Trial copy"}},
		{"active", saved(at(reward.StateActive, &ends)), []string{"Trial copy · until " + date, modalScript}, append(paid, trying), [2]string{}},
		{"over, not deleted yet", saved(at(reward.StateUsed, &ends)), []string{"Trial copy · until " + date}, append(paid, trying), [2]string{}},
	})
}

// The control group's modal, in every state it had before the trial copy, byte
// for byte, and so it is when the account could have one. The golden was
// recorded then: it is not recorded again.
func TestVaultModalWithoutRewardIsUnchanged(t *testing.T) {
	tpl := vaultModal(t)
	private, link, incomplete := addForm(f64(250)), addForm(f64(250)), uploadAddForm(f64(250))
	private.Private, incomplete.UploadIncomplete = true, true
	link.ResourceID = "a71016d624820123456789abcdef0123456789ab"
	empty := uploadAddForm(f64(250))
	empty.UploadEmpty = true
	var b, can strings.Builder
	for _, c := range []struct {
		name string
		f    *VaultPledgeAddForm
	}{
		{"enough points", addForm(f64(250))},
		{"not enough points", addForm(f64(0))},
		{"unlimited points", addForm(nil)},
		{"private", private},
		{"a link", link},
		{"an upload", incomplete},
		{"an empty upload", empty},
		{"saved", &VaultPledgeAddForm{Status: "success", Funded: true, FrozenFor: frozenLeft, FreezePeriod: freezePeriod, ResourceID: intentHash}},
		{"stored", &VaultPledgeAddForm{Funded: true, Vaulted: true, FreezePeriod: freezePeriod, ResourceID: intentHash}},
		{"an upload, stored", &VaultPledgeAddForm{Funded: true, Vaulted: true, FreezePeriod: freezePeriod, ResourceID: pledgeUpload}},
		{"refused", &VaultPledgeAddForm{Status: "error", ErrKey: "vault.noPoints", ResourceID: intentHash}},
	} {
		d := &GetData{VaultPledgeAddForm: c.f, TorrentStatus: &TorrentStatus{State: "idle", vaultRow: "idle"}}
		b.WriteString("=== " + c.name + "\n" + renderModal(t, tpl, "en", d))
		c.f.Reward = &reward.Status{Kind: reward.KindVault, State: reward.StateAvailable, Resources: 1, Days: 3, MaxGB: 20}
		can.WriteString("=== " + c.name + "\n" + renderModal(t, tpl, "en", d))
	}
	const golden = "testdata/vault_modal.golden.html"
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	for who, got := range map[string]string{"an account": b.String(), "one that can have a trial copy": can.String()} {
		if got != string(want) {
			t.Errorf("%s: the modal changed from %s:\n%s", who, golden, got)
		}
	}
}

// The window after a removal says what the removal said (handlers/vault), in the
// page's language. Any words but the two without points are the points' return,
// as they were before.
func TestRemovalOfATrialCopySaysNoPoints(t *testing.T) {
	tpl, svc := vaultModal(t), i18n.New(os.DirFS("../../locales"))
	words := i18n.NewHelper(svc)
	keys := []string{"vault.reward.removed", "vault.removed", "vault.removeSuccess"}
	for said, want := range map[string]string{
		"vault.reward.removed":   "vault.reward.removed",
		"vault.removed":          "vault.removed",
		"toast.removedFromVault": "vault.removeSuccess",
		"":                       "vault.removeSuccess",
	} {
		for _, lang := range i18n.SupportedLangs {
			q := url.Values{"from": {"/vault/remove"}, "status": {"success"}}
			if said != "" {
				q.Set("message", words.T(lang, said))
			}
			gc, _ := gin.CreateTestContext(httptest.NewRecorder())
			gc.Request = httptest.NewRequest(http.MethodGet, "/"+intentHash+"?"+q.Encode(), nil)
			gc.Request.Header.Set(i18n.LangHeader, lang)
			i18n.GinMiddleware(svc)(gc)
			f, err := (&Handler{vault: &vault.Vault{}}).prepareVaultPledgeRemoveForm(gc, &GetArgs{ID: intentHash})
			if err != nil {
				t.Fatal(err)
			}
			for _, arm := range []string{nextstep.ArmTreatment, nextstep.ArmControl} {
				out := renderWindow(t, tpl, lang, arm, claimstest.Free(), &GetData{VaultPledgeRemoveForm: f})
				got := ""
				// The longest first: vault.removed begins vault.reward.removed.
				for _, k := range keys {
					if strings.Contains(out, template.HTMLEscapeString(words.T(lang, k))) {
						got = k
						break
					}
				}
				if got != want {
					t.Errorf("%q, %s, %s: says %q, want %q:\n%s", said, lang, arm, got, want, out)
				}
			}
		}
	}
}

// The same for the control group's removal, in its five states.
func TestVaultRemovalIsUnchanged(t *testing.T) {
	tpl := vaultModal(t)
	var b strings.Builder
	for _, c := range []struct {
		name string
		f    *VaultPledgeRemoveForm
	}{
		{"asked", &VaultPledgeRemoveForm{ResourceID: intentHash, FreezePeriod: freezePeriod}},
		{"frozen", &VaultPledgeRemoveForm{ResourceID: intentHash, FrozenFor: frozenLeft, FreezePeriod: freezePeriod}},
		{"an upload", &VaultPledgeRemoveForm{ResourceID: pledgeUpload, FreezePeriod: freezePeriod}},
		{"removed", &VaultPledgeRemoveForm{Status: "success", ResourceID: intentHash, FreezePeriod: freezePeriod}},
		{"refused", &VaultPledgeRemoveForm{Status: "error", ErrKey: "vault.noPoints", ResourceID: intentHash, FreezePeriod: freezePeriod}},
	} {
		b.WriteString("=== " + c.name + "\n" + renderModal(t, tpl, "en", &GetData{VaultPledgeRemoveForm: c.f}))
	}
	const golden = "testdata/vault_removal.golden.html"
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if b.String() != string(want) {
		t.Errorf("the removal changed from %s:\n%s", golden, b.String())
	}
}
