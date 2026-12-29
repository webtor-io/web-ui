package vault

import (
	"context"
	"flag"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/onboarding"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

type rewardCatalog struct{}

func (rewardCatalog) Catalog(context.Context) (*payments.Catalog, error) {
	rate := int64(50)
	return &payments.Catalog{
		Tiers:  []payments.Tier{{TierID: 2, Name: "silver", DownloadRate: &rate}},
		Prices: []payments.Price{{TierID: 2, TierName: "silver", PeriodDays: 30, IsPromo: true, TrialDays: 7}},
	}, nil
}

// rewardEnv is the pledge form's handler on a real Vault service, reward
// service and Postgres. rest-api answers every resource with 1 GiB; the Vault
// knows none, and puts are the bodies it was sent.
type rewardEnv struct {
	db *pg.DB
	h  *Handler
	r  *gin.Engine

	mu   sync.Mutex
	puts []string
}

// rewardUser is who sends the form, from a browser of the arm.
type rewardUser struct {
	id   uuid.UUID
	tier uint32
	arm  string
}

type rewardUserKey struct{}

func newRewardEnv(t *testing.T) *rewardEnv {
	t.Helper()
	e := &rewardEnv{db: pgtest.Start(t)}
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		_, _ = fmt.Fprintf(w, `{"id":%q,"name":"n","size":1073741824,"files_count":1,"private":false}`, id)
	}))
	vaultAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		b, _ := io.ReadAll(r.Body)
		e.mu.Lock()
		defer e.mu.Unlock()
		e.puts = append(e.puts, string(b))
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(rest.Close)
	t.Cleanup(vaultAPI.Close)
	ru, _ := url.Parse(rest.URL)
	vu, _ := url.Parse(vaultAPI.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range reward.RegisterFlags(claims.RegisterClientFlags(auth.RegisterFlags(vault.RegisterApiFlags(vault.RegisterFlags(api.RegisterFlags(nil)))))) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + ru.Hostname(), "--webtor-rest-api-port=" + ru.Port(),
		"--vault-service-host=" + vu.Hostname(), "--vault-service-port=" + vu.Port(),
		"--rapidapi-host=", "--rapidapi-key=",
		"--rewards", "--claims-provider-host=cp", "--override-user-email="}); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	pgCS := pgtest.CS(t, e.db)
	noPoints := &claimstest.Fake{}
	noPoints.Set(func(*proto.GetRequest) *proto.GetResponse {
		return &proto.GetResponse{Context: &proto.Context{Tier: &proto.Tier{Name: "free"}}, Claims: &proto.Claims{Vault: &proto.Vault{Points: new(uint64)}}}
	})
	offers := offer.New(rewardCatalog{}, func(string, int, bool) string { return "https://checkout.example/" })
	offers.Refresh(context.Background())
	h := &Handler{
		vault:   vault.New(c, vault.NewApi(c, http.DefaultClient), claimstest.Serve(t, noPoints, &cs.PG{}), http.DefaultClient, pgCS, api.New(c, http.DefaultClient)),
		rewards: reward.New(c, pgCS, offers, true),
	}

	e.h = h

	gin.SetMode(gin.TestMode)
	e.r = gin.New()
	e.r.Use(func(c *gin.Context) {
		u := c.Request.Context().Value(rewardUserKey{}).(rewardUser)
		ctx := context.WithValue(c.Request.Context(), auth.UserContext{}, &models.User{UserID: u.id, Email: u.id.String() + "@example.com"})
		ctx = context.WithValue(ctx, api.ClaimsContext{}, &api.Claims{})
		d := claimstest.Free(&proto.Trial{Kind: proto.TrialKind_TRIAL_KIND_VAULT, Resources: 1, Days: 3, MaxGb: new(uint32(20))})
		d.Context.Tier.Id = u.tier
		ctx = context.WithValue(ctx, claims.Context{}, d)
		c.Request = c.Request.WithContext(nextstep.WithAssignment(ctx, nextstep.Assignment{Bucket: 3, Arm: u.arm}))
		web.SetUserSettings(c, &models.UserSettings{UserID: u.id})
	}, web.OnboardingMiddleware(onboarding.New(pgCS, true, nil)))
	e.r.POST("/vault/add", h.addPledge)
	return e
}

func (e *rewardEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func (e *rewardEnv) count(t *testing.T, q string, args ...any) (n int) {
	t.Helper()
	if _, err := e.db.QueryOne(pg.Scan(&n), q, args...); err != nil {
		t.Fatal(err)
	}
	return n
}

// user is a new free account in the arm.
func (e *rewardEnv) user(t *testing.T, arm string) rewardUser {
	t.Helper()
	u := rewardUser{arm: arm}
	if _, err := e.db.QueryOne(pg.Scan(&u.id), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
		t.Fatal(err)
	}
	return u
}

// post sends the free copy's form as u and returns the query of where it leads.
func (e *rewardEnv) post(u rewardUser, id, form string) url.Values {
	return e.send(u, id, "&reward=1"+form)
}

// send is post of any pledge form.
func (e *rewardEnv) send(u rewardUser, id, form string) url.Values {
	req := httptest.NewRequest(http.MethodPost, "/vault/add", strings.NewReader("resource_id="+id+form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Return-Url", "/"+id)
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), rewardUserKey{}, u)))
	loc, _ := url.Parse(w.Header().Get("Location"))
	return loc.Query()
}

// wantOne checks u has one funded pledge and one reward, pending, on id.
func (e *rewardEnv) wantOne(t *testing.T, u rewardUser, id string) {
	t.Helper()
	if n := e.count(t, `SELECT count(*) FROM vault.pledge WHERE user_id = ?`, u.id); n != 1 {
		t.Errorf("%d pledges, want 1", n)
	}
	if n := e.count(t, `SELECT count(*) FROM vault.pledge WHERE user_id = ? AND resource_id = ? AND funded`, u.id, id); n != 1 {
		t.Error("no funded pledge on the torrent")
	}
	if n := e.count(t, `SELECT count(*) FROM reward WHERE user_id = ? AND kind = 1 AND resource_id = ? AND ends_at IS NULL AND nx_bucket = 3`, u.id, id); n != 1 {
		t.Error("no reward on the torrent with the browser's bucket")
	}
}

func rewardLines(hook *logtest.Hook) (lines []*log.Entry) {
	for _, e := range hook.AllEntries() {
		if e.Message == "reward started" {
			lines = append(lines, e)
		}
	}
	return lines
}

// reward=1 starts the free copy without a point: a funded pledge fetched at
// low priority, the reward with its browser's bucket, one line in the log. A
// second click is answered as the first and does nothing again. The form is
// not asked for the arm: a control browser may have come with a link from the
// offer. The step it finished is worth confetti in the treatment only.
func TestRewardPledgeStartsTheReward(t *testing.T) {
	e := newRewardEnv(t)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	for n, c := range []struct{ arm, form, surface, step string }{
		{nextstep.ArmTreatment, "&surface=modal", "modal", "1"},
		{nextstep.ArmControl, "&surface=no-peers", "no-peers", ""},
		{nextstep.ArmTreatment, "&surface=x", "other", "1"},
	} {
		hook.Reset()
		u, id := e.user(t, c.arm), fmt.Sprintf("%040x", 0x4100+n)
		if q := e.post(u, id, c.form); q.Get("status") != "success" || q.Get("step_done") != c.step {
			t.Errorf("%s: %v, want success and step_done %q", c.surface, q, c.step)
		}
		if q := e.post(u, id, c.form); q.Get("status") != "success" {
			t.Errorf("%s, again: %v, want success", c.surface, q)
		}
		e.wantOne(t, u, id)
		lines := rewardLines(hook)
		if len(lines) != 1 {
			t.Fatalf("%s: %d lines, want 1", c.surface, len(lines))
		}
		if d := lines[0].Data; lines[0].Level != log.InfoLevel || len(d) != 3 || d["kind"] != reward.KindVault || d["surface"] != c.surface || d["user_id"] != u.id {
			t.Errorf("%s: logged %v %v", c.surface, lines[0].Level, d)
		}
		if len(e.puts) != n+1 || !strings.Contains(e.puts[n], `"low_priority":true`) {
			t.Errorf("%s: the Vault got %q", c.surface, e.puts)
		}
	}
}

// A click on a copy that is in already, from a page opened before: it is running
// here, so it is no refusal, and nothing is started again.
func TestRewardPledgeOnACopyThatIsIn(t *testing.T) {
	e := newRewardEnv(t)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	u, id := e.user(t, nextstep.ArmTreatment), fmt.Sprintf("%040x", 0x4180)
	e.exec(t, `INSERT INTO reward (user_id, kind, resource_id, days, ends_at) VALUES (?0, 1, ?1, 3, now() + interval '1 day')`, u.id, id)
	if q := e.post(u, id, "&surface=modal"); q.Get("status") != "success" {
		t.Errorf("%v, want success", q)
	}
	if n := len(rewardLines(hook)); n != 0 || len(e.puts) != 0 {
		t.Errorf("%d lines, %d PUTs; want none", n, len(e.puts))
	}
}

// What a removal says. The points are back only where they were taken: a trial
// copy took none, whatever its owner has bought since and though its days may be
// over. A torrent that was on trial once and is held on points now is an ordinary
// one.
func TestRemovalSaysWhetherThePointsAreBack(t *testing.T) {
	e := newRewardEnv(t)
	ahead, behind := time.Now().Add(24*time.Hour), time.Now().Add(-time.Minute)
	for n, c := range []struct {
		name   string
		paid   bool
		trial  bool // the pledge is the trial's
		had    bool // a trial on this torrent before the pledge
		stored bool
		ends   *time.Time
		want   string
	}{
		{name: "on points", stored: true, want: removedOnPoints},
		{name: "on points, a plan", paid: true, stored: true, want: removedOnPoints},
		{name: "a trial copy", trial: true, stored: true, ends: &ahead, want: removedTrial},
		{name: "a trial copy, a plan since", paid: true, trial: true, stored: true, ends: &ahead, want: removedNoPoints},
		{name: "on its way", trial: true, want: removedNoPoints},
		{name: "on its way, a plan since", paid: true, trial: true, want: removedNoPoints},
		{name: "its days are over", trial: true, stored: true, ends: &behind, want: removedTrial},
		{name: "saved again on points", paid: true, had: true, stored: true, ends: &ahead, want: removedOnPoints},
	} {
		u, id := e.user(t, nextstep.ArmTreatment), fmt.Sprintf("%040x", 0x4150+n)
		e.exec(t, `INSERT INTO vault.user_vp (user_id, total) VALUES (?, 0)`, u.id)
		e.exec(t, `INSERT INTO vault.resource (resource_id, required_vp, funded_vp, funded, vaulted, name) VALUES (?, 1, 1, true, ?, 'n')`, id, c.stored)
		e.exec(t, `INSERT INTO vault.pledge (resource_id, user_id, amount, funded, frozen_at) VALUES (?, ?, 1, true, now() - interval '2 days')`, id, u.id)
		if c.trial || c.had {
			before := 0
			if c.had {
				before = 1
			}
			e.exec(t, `INSERT INTO reward (user_id, kind, resource_id, days, ends_at, started_at)
				SELECT user_id, 1, resource_id, 3, ?, created_at - ? * interval '1 hour' FROM vault.pledge WHERE user_id = ?`, c.ends, before, u.id)
		}
		said, err := e.h.deletePledges(context.Background(), []string{id}, &auth.User{ID: u.id}, c.paid)
		if err != nil || said != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, said, err, c.want)
		}
		if n := e.count(t, `SELECT count(*) FROM vault.pledge WHERE user_id = ?`, u.id); n != 0 {
			t.Errorf("%s: the pledge is there", c.name)
		}
	}
}

// Any other value of the field is an ordinary pledge: it asks for points.
func TestOnlyRewardOneIsAReward(t *testing.T) {
	e := newRewardEnv(t)
	u := e.user(t, nextstep.ArmTreatment)
	e.exec(t, `INSERT INTO vault.user_vp (user_id, total) VALUES (?, 0)`, u.id)
	for n, form := range []string{"", "&reward=", "&reward=0"} {
		if q := e.send(u, fmt.Sprintf("%040x", 0x4190+n), form); q.Get("status") != "error" || q.Get("err") != "vault.noPoints" {
			t.Errorf("%q: %v, want the points refused", form, q)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM reward`); n != 0 {
		t.Errorf("%d rewards, want none", n)
	}
}

// Clicks at once: each finds the reward available and waits for the balance
// row; one starts it, and the others are told it is running, not refused.
func TestRewardPledgeClicksAtOnce(t *testing.T) {
	e := newRewardEnv(t)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	u, id := e.user(t, nextstep.ArmTreatment), fmt.Sprintf("%040x", 0x4200)
	e.exec(t, `INSERT INTO vault.user_vp (user_id, total) VALUES (?, 0)`, u.id)
	tx, err := e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Close() }()
	if _, err := tx.Exec(`SELECT 1 FROM vault.user_vp WHERE user_id = ? FOR UPDATE`, u.id); err != nil {
		t.Fatal(err)
	}
	const clicks = 3
	got := make(chan url.Values, clicks)
	for range clicks {
		go func() { got <- e.post(u, id, "&surface=modal") }()
	}
	deadline := time.Now().Add(20 * time.Second)
	for e.count(t, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) != clicks {
		if time.Now().After(deadline) {
			t.Fatal("the clicks do not wait for the balance row")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for range clicks {
		if q := <-got; q.Get("status") != "success" {
			t.Errorf("%v, want success", q)
		}
	}
	e.wantOne(t, u, id)
	if n := len(rewardLines(hook)); n != 1 || len(e.puts) != 1 {
		t.Errorf("%d lines, %d PUTs; want one of each", n, len(e.puts))
	}
}

// Every refusal has its text and writes nothing: no pledge, no reward, no
// resource, no transfer. A finished copy reads as any other: it is somebody else's.
func TestRewardPledgeRefused(t *testing.T) {
	const (
		unavailable = "vault.reward.unavailable"
		spent       = `INSERT INTO reward (user_id, kind, resource_id, days, ends_at) VALUES (?0, 1, ?1, 3, now() + interval '1 day')`
		row         = `INSERT INTO vault.resource (resource_id, required_vp, funded_vp, funded, vaulted, name) VALUES (?1, 1, ?2, ?2 = 1, ?2 = 1, 'n')`
	)
	e := newRewardEnv(t)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	other := fmt.Sprintf("%040x", 0x43ff)
	for n, c := range []struct {
		name string
		id   string // "": a torrent of the case's own
		tier uint32
		set  func(u rewardUser, id string)
		want string
	}{
		{name: "an account on a plan", tier: 2, want: unavailable},
		{name: "running on another torrent", set: func(u rewardUser, _ string) { e.exec(t, spent, u.id, other) }, want: unavailable},
		{name: "over on this one", set: func(u rewardUser, id string) {
			e.exec(t, spent, u.id, id)
			e.exec(t, `UPDATE reward SET ends_at = now() - interval '1 hour' WHERE user_id = ?`, u.id)
		}, want: unavailable},
		{name: "an upload", id: removeU, want: unavailable},
		{name: "a link", id: "a71016d624820123456789abcdef0123456789ab", want: unavailable},
		{name: "a pledge of one's own", set: func(u rewardUser, id string) {
			e.exec(t, row, u.id, id, 0)
			e.exec(t, `INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 1, false)`, id, u.id)
		}, want: unavailable},
		{name: "a finished copy", set: func(u rewardUser, id string) { e.exec(t, row, u.id, id, 1) }, want: unavailable},
		{name: "a torrent too big", set: func(_ rewardUser, id string) {
			e.exec(t, `INSERT INTO vault.resource (resource_id, required_vp, name) VALUES (?, 20.1, 'n')`, id)
		}, want: "vault.reward.tooBig"},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, id := e.user(t, nextstep.ArmTreatment), c.id
			u.tier = c.tier
			if id == "" {
				id = fmt.Sprintf("%040x", 0x4300+n)
			}
			if c.set != nil {
				c.set(u, id)
			}
			written := func() [3]int {
				return [3]int{
					e.count(t, `SELECT count(*) FROM vault.pledge WHERE user_id = ?`, u.id),
					e.count(t, `SELECT count(*) FROM reward WHERE user_id = ?`, u.id),
					e.count(t, `SELECT count(*) FROM vault.resource`),
				}
			}
			before := written()
			if q := e.post(u, id, "&surface=modal"); q.Get("status") != "error" || q.Get("err") != c.want {
				t.Errorf("%v, want the error %s", q, c.want)
			}
			if after := written(); after != before {
				t.Errorf("pledges, rewards and resources %v, were %v", after, before)
			}
			if len(e.puts) != 0 || len(rewardLines(hook)) != 0 {
				t.Errorf("the Vault got %q, %d lines", e.puts, len(rewardLines(hook)))
			}
		})
	}
}

// An empty My Vault offers a viewer without a plan the trial copy while they can
// have it, and the plan alone once it is spent. Where neither can be said, on a
// plan and in the control group the page is as it was, and control never reads
// the reward.
func TestEmptyVault(t *testing.T) {
	e := newRewardEnv(t)
	offers := offer.New(catalogOf{&payments.Catalog{
		Tiers:  []payments.Tier{{TierID: 2, Name: "silver", VaultPoints: new(int64(250))}},
		Prices: []payments.Price{{TierID: 2, TierName: "silver", PeriodDays: 30, AmountUSD: 5, IsPromo: true, TrialDays: 7}},
	}}, func(string, int, bool) string { return "https://checkout.example/" })
	offers.Refresh(context.Background())
	tpl := parseVault(t).Funcs(template.FuncMap{"vaultCTA": offer.NewHelper(offers, nil).VaultCTA})
	open, closed := pgtest.CS(t, e.db), pgtest.CS(t, e.db)
	if err := closed.Get().Close(); err != nil {
		t.Fatal(err)
	}
	page := func(lang, arm string, d *claims.Data, u uuid.UUID, db *cs.PG) (string, *PledgeListData) {
		t.Helper()
		e.h.rewards = openRewards(t, db, offers)
		data := &PledgeListData{Stats: &vault.UserStats{}, IsFree: !claims.Paid(d)}
		e.h.addReward(context.Background(), &web.Context{Arm: arm, Claims: d}, &auth.User{ID: u, Email: u.String() + "@example.com"}, data)
		var b strings.Builder
		if err := tpl.ExecuteTemplate(&b, "main", vaultView{Lang: lang, CSRF: "csrf", Claims: d, Data: data}); err != nil {
			t.Fatal(err)
		}
		return b.String(), data
	}
	can := func(edit func(*claims.Data)) *claims.Data {
		d := claimstest.Free(&proto.Trial{Kind: proto.TrialKind_TRIAL_KIND_VAULT, Resources: 1, Days: 3, MaxGb: new(uint32(20))})
		if edit != nil {
			edit(d)
		}
		return d
	}
	had := func(d *claims.Data) { d.Context.HadTrial = true }
	fresh, spent := e.user(t, "").id, e.user(t, "").id
	e.exec(t, `INSERT INTO reward (user_id, kind, resource_id, days, ends_at) VALUES (?0, 1, ?1, 3, now())`, spent, vaultedHash)
	today := map[string]string{}
	for _, tier := range []string{"free", "plan"} {
		d := can(func(d *claims.Data) { d.Context.Tier.Id = map[string]uint32{"free": 0, "plan": 2}[tier] })
		today[tier], _ = page("en", nextstep.ArmControl, d, fresh, open)
	}
	const (
		act  = `<a class="btn btn-soft-cyan" href="/" data-async-target="main" data-umami-event="vault-empty-open-torrent">Open a torrent</a>`
		more = `You need a subscription to fetch more torrents to Vault (our cloud storage).`
		plan = `data-umami-event="donate-vault" data-umami-event-surface="vault-page"`
		nb   = "\u00a0"
	)
	for _, c := range []struct {
		name, arm   string
		d           *claims.Data
		u           uuid.UUID
		db          *cs.PG
		reason      vault.Reason
		has, hasNot []string
	}{
		{"try", nextstep.ArmTreatment, can(nil), fresh, open, vault.ReasonTry, []string{act, plan, "Trial download: up to 20" + nb + "GB, kept for 3" + nb + "days.",
			`btn-glint btn-line offer-card-plan" href="/trial?from=vault-page"`, "250" + nb + "GB in Vault"}, []string{more}},
		{"used", nextstep.ArmTreatment, can(nil), spent, open, vault.ReasonUsed, []string{more, plan, `btn-glint offer-card-plan" href="/trial?from=vault-page"`}, []string{act, "Trial download"}},
		{"used, had the trial", nextstep.ArmTreatment, can(had), spent, open, vault.ReasonUsed, []string{more, plan, `btn-glint offer-card-plan" href="/donate"`, "$5" + nb + "a" + nb + "month"}, []string{act}},
		{"no trials here", nextstep.ArmTreatment, claimstest.Free(), fresh, open, vault.ReasonPlan, []string{today["free"]}, nil},
		{"not read", nextstep.ArmTreatment, can(nil), fresh, closed, vault.ReasonPlan, []string{today["free"]}, nil},
		{"on a plan", nextstep.ArmTreatment, can(func(d *claims.Data) { d.Context.Tier.Id = 2 }), fresh, closed, "", []string{today["plan"]}, nil},
		{"control", nextstep.ArmControl, can(nil), fresh, closed, "", []string{today["free"]}, nil},
	} {
		hook := logtest.NewGlobal()
		out, data := page("en", c.arm, c.d, c.u, c.db)
		warned := slices.ContainsFunc(hook.AllEntries(), func(e *log.Entry) bool { return e.Message == "failed to read the vault reward" })
		if data.Reason != c.reason {
			t.Errorf("%s: reason %q, want %q", c.name, data.Reason, c.reason)
		}
		if warned != (c.name == "not read") {
			t.Errorf("%s: warned %v", c.name, warned)
		}
		for _, s := range c.has {
			if !strings.Contains(out, s) {
				t.Errorf("%s: no %q:\n%s", c.name, s, out)
			}
		}
		for _, s := range append(c.hasNot, "<no value>") {
			if strings.Contains(out, s) {
				t.Errorf("%s: %q is there:\n%s", c.name, s, out)
			}
		}
		if framed := c.reason == vault.ReasonTry || c.reason == vault.ReasonUsed; strings.Count(out, `class="offer-card-in"`) != map[bool]int{true: 1}[framed] || framed && strings.Contains(out, "part of a paid") {
			t.Errorf("%s: in the offer's frame: want %v:\n%s", c.name, framed, out)
		}
	}
	for _, lang := range i18n.SupportedLangs {
		for _, u := range []uuid.UUID{fresh, spent} {
			if out, _ := page(lang, nextstep.ArmTreatment, can(nil), u, open); strings.Contains(out, ">vault.") || strings.Contains(out, "<no value>") || !strings.Contains(out, "offer-card-in") {
				t.Errorf("%s: a text is missing:\n%s", lang, out)
			}
		}
	}
}

type catalogOf struct{ c *payments.Catalog }

func (s catalogOf) Catalog(context.Context) (*payments.Catalog, error) { return s.c, nil }

// openRewards is a reward service with everything it needs configured.
func openRewards(t *testing.T, pg *cs.PG, offers *offer.Service) *reward.Service {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range reward.RegisterFlags(claims.RegisterClientFlags(auth.RegisterFlags(nil))) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--rewards", "--claims-provider-host=cp", "--override-user-email="}); err != nil {
		t.Fatal(err)
	}
	return reward.New(cli.NewContext(cli.NewApp(), fs, nil), pg, offers, true)
}
