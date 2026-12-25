package resource

import (
	"context"
	"flag"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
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
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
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
}

func newRewardFormEnv(t *testing.T, args ...string) *rewardFormEnv {
	t.Helper()
	db := pgtest.Start(t)
	pg := pgtest.CS(t, db)
	_, v := pledgeVault(t, pg, args...)
	return &rewardFormEnv{
		h:  &Handler{vault: v, rewards: openRewards(t, pg)},
		pg: pg,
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
	d := claimstest.Free(&proto.Trial{Kind: "vault", Resources: 1, Days: 3, MaxGb: new(uint32(20))})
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
	takeReward = `INSERT INTO reward (user_id, kind, resource_id, email_norm, days, ends_at) VALUES (?0, 'vault', ?1, ?0::text, 3, ?2)`
	noPeers    = "&surface=no-peers"
	refused    = "vault.reward.unavailable"
)

// The free copy is offered in the treatment only; a control browser gets the
// form it always had. One already taken is on its torrent's form in both.
func TestPledgeFormHidesTheRewardFromControl(t *testing.T) {
	e := newRewardFormEnv(t)
	u, id, other := e.user(), fmt.Sprintf("%040x", 0x6100), fmt.Sprintf("%040x", 0x6101)
	check := func(arm, id string, want reward.State) {
		t.Helper()
		f := e.form(t, u, id, "", arm, 0)
		var got reward.State
		if f.Reward != nil {
			got = f.Reward.State
		}
		if got != want || f.RewardRefused != "" || f.RewardSurface != "modal" || f.KeepDays != 7 {
			t.Errorf("%s: reward %q, refused %q, surface %q, kept %d days; want reward %q", arm, got, f.RewardRefused, f.RewardSurface, f.KeepDays, want)
		}
	}
	check(nextstep.ArmTreatment, id, reward.StateAvailable)
	check(nextstep.ArmControl, id, "")
	e.exec(takeReward, u, id, nil)
	e.exec(`INSERT INTO vault.resource (resource_id, required_vp, name) VALUES (?, 2, 'n')`, id)
	e.exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 2, true)`, id, u)
	check(nextstep.ArmTreatment, id, reward.StatePending)
	check(nextstep.ArmControl, id, reward.StatePending)
	check(nextstep.ArmTreatment, other, "")
}

// How long the copy stays is said in whole days, and never as less than it is.
func TestPledgeFormRoundsTheDaysUp(t *testing.T) {
	e := newRewardFormEnv(t, "--vault-resource-expire-period=36h")
	if f := e.form(t, e.user(), fmt.Sprintf("%040x", 0x6110), "", nextstep.ArmTreatment, 0); f.KeepDays != 2 {
		t.Errorf("kept for 36 h: %d days, want 2", f.KeepDays)
	}
}

// surface=no-peers is written only by an offer of the free copy, and the arm is
// a browser's: such a link opened in another browser still gets the offer, or
// is told why there is none. An account on a plan gets its ordinary form.
func TestTheCardsPromiseSurvivesAnotherBrowser(t *testing.T) {
	e := newRewardFormEnv(t)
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
		state       reward.State
		refused     string
		surface     string
	}{
		{name: "offered", query: noPeers, state: reward.StateAvailable, surface: "no-peers"},
		{name: "no surface", surface: "modal"},
		{name: "an unknown surface", query: "&surface=x", surface: "other"},
		{name: "spent", query: noPeers, set: spent, refused: refused, surface: "no-peers"},
		{name: "spent, no surface", set: spent, surface: "modal"},
		{name: "over here", query: noPeers, set: func(u uuid.UUID, id string) { e.exec(takeReward, u, id, time.Now().Add(-time.Hour)) },
			refused: refused, surface: "no-peers"},
		// The pledge removed while the days run: nothing is kept until their end.
		{name: "removed here", query: noPeers, set: removed, refused: refused, surface: "no-peers"},
		{name: "removed here, no surface", set: removed, surface: "modal"},
		{name: "too big", query: noPeers, set: big, refused: "vault.reward.tooBig", surface: "no-peers"},
		{name: "too big, and spent", query: noPeers, set: func(u uuid.UUID, id string) { spent(u, id); big(u, id) }, refused: refused, surface: "no-peers"},
		{name: "somebody else's copy", query: noPeers, set: func(_ uuid.UUID, id string) {
			e.exec(`INSERT INTO vault.resource (resource_id, required_vp, vaulted, name) VALUES (?, 2, true, 'n')`, id)
		}, refused: refused, surface: "no-peers"},
		{name: "a pledge of one's own", query: noPeers, set: func(u uuid.UUID, id string) {
			e.exec(`INSERT INTO vault.resource (resource_id, required_vp, name) VALUES (?, 2, 'n')`, id)
			e.exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 2, false)`, id, u)
		}, refused: refused, surface: "no-peers"},
		{name: "on a plan", query: noPeers, tier: 2, surface: "no-peers"},
		// Last: the read fails from here on, and the form is the ordinary one.
		{name: "not read", set: func(uuid.UUID, string) {
			gone := pgtest.CS(t, e.pg.Get()) // the reward service's own pool
			if err := gone.Get().Close(); err != nil {
				t.Fatal(err)
			}
			e.h.rewards = openRewards(t, gone)
		}, surface: "modal"},
		{name: "not read, promised", query: noPeers, refused: refused, surface: "no-peers"},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, id := e.user(), fmt.Sprintf("%040x", 0x6200+n)
			if c.set != nil {
				c.set(u, id)
			}
			f := e.form(t, u, id, c.query, nextstep.ArmControl, c.tier)
			var state reward.State
			if f.Reward != nil {
				state = f.Reward.State
			}
			if state != c.state || f.RewardRefused != c.refused || f.RewardSurface != c.surface {
				t.Errorf("reward %q, refused %q, surface %q; want %q, %q, %q", state, f.RewardRefused, f.RewardSurface, c.state, c.refused, c.surface)
			}
		})
	}
}

// rewardModal is vaultModal with the catalog's promo plan and the scripts by
// name.
func rewardModal(t *testing.T) *template.Template {
	t.Helper()
	return vaultModal(t).Funcs(template.FuncMap{
		"promoOffer": liveOffers().Promo,
		"asset":      func(name string) template.HTML { return template.HTML(name) },
	})
}

// modalScript counts the offer and localizes the date.
const modalScript = "private_refusal.js"

// freeForm is a free account's: no points, and st as its free copy.
func freeForm(st *reward.Status) *VaultPledgeAddForm {
	return &VaultPledgeAddForm{Available: f64(0), Total: f64(0), Required: 1, TorrentSizeGB: 1, ResourceID: intentHash,
		FreezePeriod: freezePeriod, Reward: st, RewardSurface: "modal", KeepDays: 7}
}

// A free viewer's Vault button opens the free copy's terms and the button that
// starts it, not the "not enough points" upsell. The hidden surface is where
// the viewer came from; the window's own events say modal.
func TestVaultModalOffersTheRewardToFree(t *testing.T) {
	tpl := rewardModal(t)
	f := freeForm(&reward.Status{Kind: reward.KindVault, State: reward.StateAvailable, Days: 3, MaxGB: 20})
	f.RewardSurface = "no-peers"
	out := renderModal(t, tpl, "ru", &GetData{VaultPledgeAddForm: f})
	for _, want := range []string{
		`action="/ru/vault/add"`, `data-async-target="#pledge-modal"`, `name="resource_id" value="` + intentHash + `"`,
		`name="reward" value="1"`, `name="surface" value="no-peers"`, `name="_csrf" value="tok"`,
		`data-umami-impression="reward-offered" data-umami-impression-kind="vault" data-umami-impression-surface="modal" data-impression-scope="visit"`,
		`data-umami-event="reward-offer-click" data-umami-event-kind="vault" data-umami-event-surface="modal"`,
		"3" + nb + "дня · до 20" + nb + "ГБ", "Сохранить копию бесплатно", "Карта не нужна", "хранится ещё 7" + nb + "дней.",
		"Оставить её можно с Silver", "бесплатную копию можно взять снова", freezeNote, "Отмена", modalScript,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"недостаточно Vault Points", "/donate", "vault-store-confirmed", "btn-soft ", "w-pinkL"} {
		if strings.Contains(out, not) {
			t.Errorf("%q is there:\n%s", not, out)
		}
	}
	const warning = "При сохранении весь торрент"
	if strings.Contains(out, warning) {
		t.Error("the private torrent's warning on a public one")
	}
	f.Private, f.FreezePeriod = true, 0
	out = renderModal(t, tpl, "ru", &GetData{VaultPledgeAddForm: f})
	if !strings.Contains(out, warning) || strings.Contains(out, freezeNote) {
		t.Errorf("private, no freeze configured: want the warning and no freeze:\n%s", out)
	}
}

// The account's own trial copy says what its days are in the saved view, which
// then says nothing of what a pledge of points gives: no result promised for a
// copy still to be fetched, none that stays for one with a date. A promise that
// cannot be kept is answered above the form.
func TestVaultModalSaysTheRewardState(t *testing.T) {
	tpl := rewardModal(t)
	ends := time.Date(2026, 12, 27, 15, 4, 0, 0, time.UTC)
	date := `<time datetime="2026-12-27T15:04:00Z" data-localize-date="date"`
	at := func(s reward.State, e *time.Time) *reward.Status {
		return &reward.Status{State: s, Reward: &models.Reward{EndsAt: e}}
	}
	saved := func(st *reward.Status) *GetData {
		return &GetData{VaultPledgeAddForm: &VaultPledgeAddForm{Funded: true, Vaulted: st.State != reward.StatePending, ResourceID: intentHash, Reward: st}}
	}
	const trying = "Vault is already trying to fetch this torrent."
	paid := []string{"will be saved in the Vault soon", "will be kept available"}
	no, big := freeForm(nil), freeForm(nil)
	no.RewardRefused, big.RewardRefused = refused, "vault.reward.tooBig"
	checkModal(t, tpl, []modalCase{
		{"pending", saved(at(reward.StatePending, nil)), []string{"Trial copy · the days start once we have it"}, append(paid, "<time"), [2]string{trying, "Trial copy"}},
		{"active", saved(at(reward.StateActive, &ends)), []string{"Trial copy · until " + date, modalScript}, append(paid, trying), [2]string{}},
		{"over, not deleted yet", saved(at(reward.StateUsed, &ends)), []string{"Trial copy · until " + date}, append(paid, trying), [2]string{}},
		{"refused", &GetData{VaultPledgeAddForm: no}, []string{"The free copy isn&#39;t available right now."}, []string{`name="reward"`},
			[2]string{"The free copy", "vault-upgrade-clicked"}},
		{"too big", &GetData{VaultPledgeAddForm: big}, []string{"This torrent is larger than the free copy allows."}, []string{`name="reward"`},
			[2]string{"This torrent is larger", "vault-upgrade-clicked"}},
	})
}

func TestVaultRewardInEveryLocale(t *testing.T) {
	tpl := rewardModal(t)
	ends := time.Now()
	for _, lang := range allLangs {
		for _, f := range []*VaultPledgeAddForm{
			freeForm(&reward.Status{State: reward.StateAvailable, Days: 3, MaxGB: 20}),
			{Funded: true, Reward: &reward.Status{State: reward.StatePending, Reward: &models.Reward{}}},
			{Funded: true, Reward: &reward.Status{State: reward.StateActive, Reward: &models.Reward{EndsAt: &ends}}},
		} {
			out := renderModal(t, tpl, lang, &GetData{VaultPledgeAddForm: f})
			for _, bad := range []string{"no value", "vault.reward", "action.noPeers", "{{"} {
				if strings.Contains(out, bad) {
					t.Errorf("%s, %s: %q in\n%s", lang, f.Reward.State, bad, out)
				}
			}
		}
	}
}

// The modal of a viewer without a free copy, in every state it had before the
// free copy, byte for byte. The golden was recorded then: it is not recorded
// again.
func TestVaultModalWithoutRewardIsUnchanged(t *testing.T) {
	tpl := vaultModal(t)
	private, link, incomplete := addForm(f64(250)), addForm(f64(250)), uploadAddForm(f64(250))
	private.Private, incomplete.UploadIncomplete = true, true
	link.ResourceID = "a71016d624820123456789abcdef0123456789ab"
	empty := uploadAddForm(f64(250))
	empty.UploadEmpty = true
	var b strings.Builder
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
		b.WriteString("=== " + c.name + "\n" + renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: c.f, TorrentStatus: &TorrentStatus{State: "idle", vaultRow: "idle"}}))
	}
	const golden = "testdata/vault_modal.golden.html"
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if b.String() != string(want) {
		t.Errorf("the modal changed from %s:\n%s", golden, b.String())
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
