package j

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gin-contrib/multitemplate"
	uuid "github.com/satori/go.uuid"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

const copyID = "0123456789abcdef0123456789abcdef01234567"

var errRead = errors.New("read failed")

// fakeRewards answers with st, whoever asks about the Vault reward on copyID or
// the film reward on its file filmID; reads counts the questions.
type fakeRewards struct {
	st    reward.Status
	fail  bool
	reads int
}

func (s *fakeRewards) Status(_ context.Context, _ *auth.User, _ *claims.Data, kind reward.Kind, ref reward.Ref) (*reward.Status, error) {
	s.reads++
	if s.fail {
		return nil, errRead
	}
	asked := map[reward.Kind]reward.Ref{reward.KindVault: {ResourceID: copyID}, reward.KindFilm: {ResourceID: copyID, ContentID: filmID}}
	if want, ok := asked[kind]; !ok || ref != want {
		return nil, fmt.Errorf("asked for %s on %v", kind, ref)
	}
	st := s.st
	return &st, nil
}

// fakeVault is a Vault with one resource, nil for one it does not know; vp is
// the size rest-api tells. fail names the read that fails.
type fakeVault struct {
	res     *vaultModels.Resource
	pledge  *vaultModels.Pledge
	vp      float64
	private bool
	fail    string
	reads   []string
}

func (s *fakeVault) read(name string) error {
	s.reads = append(s.reads, name)
	if s.fail == name {
		return errRead
	}
	return nil
}

func (s *fakeVault) GetResource(_ context.Context, id string) (*vaultModels.Resource, error) {
	if err := s.read("GetResource"); err != nil {
		return nil, err
	}
	if id != copyID {
		return nil, errors.New("asked for another resource: " + id)
	}
	return s.res, nil
}

func (s *fakeVault) GetPledge(context.Context, *auth.User, *vaultModels.Resource) (*vaultModels.Pledge, error) {
	return s.pledge, s.read("GetPledge")
}

func (s *fakeVault) GetRequiredVP(context.Context, *api.Claims, string) (float64, error) {
	return s.vp, s.read("GetRequiredVP")
}

func (s *fakeVault) IsPrivate(context.Context, *api.Claims, string) (bool, error) {
	return s.private, s.read("IsPrivate")
}

// What the no-seeders card is given for a free viewer: the reason
// (vault.RewardReason, with its own table), the account's terms and the size,
// read whatever the reward says. A torrent whose trial can start here is asked
// whether it is private too; an answer that did not come counts as yes. What
// else cannot be read is no copy at all.
func TestFreeCopyReads(t *testing.T) {
	account, guest := &auth.User{ID: uuid.NewV4()}, &auth.User{}
	available := reward.Status{State: reward.StateAvailable, Resources: 1, Days: 3, MaxGB: 20}
	st := func(s reward.State) reward.Status { return reward.Status{State: s, Resources: 1, Days: 3, MaxGB: 20} }
	row := func(vp float64, vaulted bool) *vaultModels.Resource {
		return &vaultModels.Resource{ResourceID: copyID, RequiredVP: vp, Funded: true, Vaulted: vaulted}
	}
	const res, pledge, vp, private = "GetResource", "GetPledge", "GetRequiredVP", "IsPrivate"
	mine := &vaultModels.Pledge{}
	for _, c := range []struct {
		name    string
		u       *auth.User
		rewards fakeRewards
		vault   fakeVault
		want    vault.Copy // its Status is the reward's; no Reason: no copy
		reads   []string
		warn    string
	}{
		{"try", account, fakeRewards{st: available}, fakeVault{vp: 1}, vault.Copy{Reason: vault.ReasonTry, Required: 1}, []string{res, vp, private}, ""},
		{"try, a private torrent", account, fakeRewards{st: available}, fakeVault{vp: 1, private: true}, vault.Copy{Reason: vault.ReasonTry, Required: 1, Private: true}, []string{res, vp, private}, ""},
		{"try, somebody else's transfer", account, fakeRewards{st: available}, fakeVault{res: row(2, false), vp: 1}, vault.Copy{Reason: vault.ReasonTry, Required: 2}, []string{res, pledge, private}, ""},
		{"a guest", guest, fakeRewards{st: available}, fakeVault{vp: 1}, vault.Copy{Reason: vault.ReasonTry, Required: 1}, []string{res, vp, private}, ""},
		{"a guest, somebody's transfer", guest, fakeRewards{st: available}, fakeVault{res: row(2, false)}, vault.Copy{Reason: vault.ReasonTry, Required: 2}, []string{res, private}, ""},
		{"too large", account, fakeRewards{st: available}, fakeVault{vp: 20.01}, vault.Copy{Reason: vault.ReasonTooBig, Required: 20.01}, []string{res, vp}, ""},
		{"too large by its row", account, fakeRewards{st: available}, fakeVault{res: row(21, false), vp: 1}, vault.Copy{Reason: vault.ReasonTooBig, Required: 21}, []string{res, pledge}, ""},
		{"pledged by the viewer", account, fakeRewards{st: available}, fakeVault{res: row(1, false), pledge: mine}, vault.Copy{Reason: vault.ReasonPlan, Required: 1}, []string{res, pledge}, ""},
		{"on its way", account, fakeRewards{st: st(reward.StatePending)}, fakeVault{res: row(1, false), pledge: mine}, vault.Copy{Reason: vault.ReasonOwn, Required: 1}, []string{res, pledge}, ""},
		{"in", account, fakeRewards{st: st(reward.StateActive)}, fakeVault{res: row(1, true), pledge: mine}, vault.Copy{Reason: vault.ReasonOwn, Required: 1}, []string{res, pledge}, ""},
		{"in, its pledge removed", account, fakeRewards{st: st(reward.StateActive)}, fakeVault{vp: 1}, vault.Copy{Reason: vault.ReasonUsed, Required: 1}, []string{res, vp}, ""},
		{"spent", account, fakeRewards{st: st(reward.StateUsed)}, fakeVault{vp: 60}, vault.Copy{Reason: vault.ReasonUsed, Required: 60}, []string{res, vp}, ""},
		{"no trial for this account", account, fakeRewards{st: st(reward.StateNone)}, fakeVault{vp: 60}, vault.Copy{Reason: vault.ReasonPlan, Required: 60}, []string{res, vp}, ""},

		{"IsPrivate fails", account, fakeRewards{st: available}, fakeVault{vp: 1, fail: private}, vault.Copy{Reason: vault.ReasonTry, Required: 1, Private: true}, []string{res, vp, private}, "failed to read whether the torrent is private"},
		{"Status fails", account, fakeRewards{fail: true}, fakeVault{vp: 1}, vault.Copy{}, nil, "failed to read the vault copy"},
		{"GetResource fails", account, fakeRewards{st: available}, fakeVault{vp: 1, fail: res}, vault.Copy{}, []string{res}, "failed to read the vault copy"},
		{"GetPledge fails", account, fakeRewards{st: available}, fakeVault{res: row(1, false), fail: pledge}, vault.Copy{}, []string{res, pledge}, "failed to read the vault copy"},
		{"GetRequiredVP fails", account, fakeRewards{st: available}, fakeVault{vp: 1, fail: vp}, vault.Copy{}, []string{res, vp}, "failed to read the vault copy"},
	} {
		t.Run(c.name, func(t *testing.T) {
			hook := test.NewGlobal()
			defer hook.Reset()
			s := &Jobs{rewards: &c.rewards, vault: &c.vault}
			got := s.freeCopy(&web.Context{Arm: nextstep.ArmTreatment, User: c.u}, copyID)(context.Background())
			if (got != nil) != (c.want.Reason != "") {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
			if got != nil {
				if got.Status == nil || *got.Status != c.rewards.st {
					t.Errorf("status %+v, want the reward's %+v", got.Status, c.rewards.st)
				}
				got.Status = nil
				if *got != c.want {
					t.Errorf("got %+v, want %+v", *got, c.want)
				}
			}
			if !slices.Equal(c.vault.reads, c.reads) {
				t.Errorf("Vault reads %v, want %v", c.vault.reads, c.reads)
			}
			warns := ""
			for _, e := range hook.AllEntries() {
				warns += e.Message
			}
			if warns != c.warn {
				t.Errorf("logged %q, want %q", warns, c.warn)
			}
		})
	}

	for _, c := range []struct {
		name string
		s    *Jobs
		arm  string
	}{
		{"control", &Jobs{rewards: &fakeRewards{}, vault: &fakeVault{}}, nextstep.ArmControl},
		{"no Vault", &Jobs{rewards: &fakeRewards{}}, nextstep.ArmTreatment},
	} {
		if c.s.freeCopy(&web.Context{Arm: c.arm, User: account}, copyID) != nil {
			t.Errorf("%s: a free copy is asked for", c.name)
		}
	}
}

// On a plan the card is given where the viewer's own pledge on the torrent is.
// Without one, or with one that lost its points while nobody fetches the
// torrent, it is offered to save it, whatever the size and whoever else keeps
// it. The rewards, which fail here, are not asked.
func TestPlanCopyReads(t *testing.T) {
	account := &auth.User{ID: uuid.NewV4()}
	mine := &vaultModels.Pledge{}
	row := func(funded, vaulted bool) *vaultModels.Resource {
		return &vaultModels.Resource{ResourceID: copyID, RequiredVP: 1000, Funded: funded, Vaulted: vaulted}
	}
	expired := row(true, false)
	expired.Expired = true
	byRow := []string{"GetResource", "GetPledge"}
	for _, c := range []struct {
		name  string
		u     *auth.User
		id    string
		vault fakeVault
		want  vault.Reason // "" is the card without a button
		state reward.State // where the copy is
		reads []string
		warns int
	}{
		{"not in the Vault", account, copyID, fakeVault{}, vault.ReasonTry, "", byRow[:1], 0},
		{"somebody else's transfer", account, copyID, fakeVault{res: row(true, false)}, vault.ReasonTry, "", byRow, 0},
		{"somebody else's copy", account, copyID, fakeVault{res: row(true, true)}, vault.ReasonTry, "", byRow, 0},
		{"on its way", account, copyID, fakeVault{res: row(true, false), pledge: mine}, vault.ReasonOwn, reward.StatePending, byRow, 0},
		{"in", account, copyID, fakeVault{res: row(true, true), pledge: mine}, vault.ReasonOwn, reward.StateActive, byRow, 0},
		{"in, its points lost", account, copyID, fakeVault{res: row(false, true), pledge: mine}, vault.ReasonOwn, reward.StateActive, byRow, 0},
		{"not in, its points lost", account, copyID, fakeVault{res: row(false, false), pledge: mine}, vault.ReasonTry, "", byRow, 0},
		{"not in, expired", account, copyID, fakeVault{res: expired, pledge: mine}, vault.ReasonTry, "", byRow, 0},
		{"a link", account, "a71016d62482fedcba9876543210fedcba987654", fakeVault{}, "", "", nil, 0},
		{"no account", &auth.User{}, copyID, fakeVault{}, "", "", nil, 0},
		{"GetResource fails", account, copyID, fakeVault{fail: "GetResource"}, "", "", byRow[:1], 1},
		{"GetPledge fails", account, copyID, fakeVault{res: row(true, false), fail: "GetPledge"}, "", "", byRow, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			hook := test.NewGlobal()
			defer hook.Reset()
			s := &Jobs{rewards: &fakeRewards{fail: true}, vault: &c.vault}
			cp := s.freeCopy(&web.Context{Arm: nextstep.ArmTreatment, User: c.u, Claims: onTier(2, "silver")}, c.id)(context.Background())
			if cp == nil {
				cp = &vault.Copy{}
			}
			if cp.Status == nil {
				cp.Status = &reward.Status{}
			}
			if cp.Reason != c.want || cp.Status.State != c.state {
				t.Errorf("%q, state %q, want %q, state %q", cp.Reason, cp.Status.State, c.want, c.state)
			}
			if !slices.Equal(c.vault.reads, c.reads) {
				t.Errorf("Vault reads %v, want %v", c.vault.reads, c.reads)
			}
			if n := len(hook.AllEntries()); n != c.warns {
				t.Errorf("%d log lines, want %d", n, c.warns)
			}
		})
	}

	// The claims made up without a claims provider are named "free": the card
	// is the free viewer's, and so are the reads.
	s := &Jobs{rewards: &fakeRewards{st: reward.Status{State: reward.StateNone}}, vault: &fakeVault{vp: 1}}
	if cp := s.freeCopy(&web.Context{Arm: nextstep.ArmTreatment, User: account, Claims: onTier(1, "free")}, copyID)(context.Background()); cp == nil || cp.Reason != vault.ReasonPlan {
		t.Errorf("no claims provider: %+v, want the free viewer's", cp)
	}
}

func onTier(id uint32, name string) *claims.Data {
	return &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: id, Name: name}}}
}

// What New is given reaches a start: with a Vault the treatment's card asks for
// the free copy, and a deployment without one has nothing that reads it.
func TestNewWiresTheFreeCopy(t *testing.T) {
	t.Chdir(t.TempDir()) // no views
	app := cli.NewApp()
	app.Flags = RegisterFlags(nil)
	app.Action = func(c *cli.Context) error {
		for _, on := range []bool{false, true} {
			var v *vault.Vault
			if on {
				v = &vault.Vault{}
			}
			s := New(c, nil, template.NewManager[*web.Context](multitemplate.NewRenderer()), nil, nil, nil, nil, nil, nil, nil, nil, v, &reward.Service{})
			if (s.vault != nil) != on || s.rewards == nil {
				t.Errorf("Vault %v: jobs read the Vault %v, the rewards %v", on, s.vault != nil, s.rewards != nil)
			}
			if f := s.freeCopy(&web.Context{Arm: nextstep.ArmTreatment, User: &auth.User{}}, copyID); (f != nil) != on {
				t.Errorf("Vault %v: the free copy is asked for %v", on, f != nil)
			}
			if !on {
				if key := s.vaultKey(copyID); key != "" {
					t.Errorf("no Vault: its part of the key is %q", key)
				}
			}
		}
		return nil
	}
	if err := app.Run([]string{"x"}); err != nil {
		t.Fatal(err)
	}
}

// The start's own card gets the free copy; the settings the embed's starts
// share do not.
func TestActionGivesTheCopyToItsOwnStartOnly(t *testing.T) {
	locales, err := filepath.Abs("../locales")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "templates/views/action/errors/no_peers.html")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{{ define "main" }}copy={{ with .Data.FreeCopy }}{{ .Reason }}{{ end }}{{ end }}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 1)}
	s := &Jobs{
		q:       job.NewQueues(st),
		tb:      template.NewManager[*web.Context](multitemplate.NewRenderer()).MustRegisterViews("action/**/*"),
		i18n:    i18n.New(os.DirFS(locales)),
		rewards: &fakeRewards{st: reward.Status{State: reward.StateAvailable, Resources: 1, Days: 3, MaxGB: 20}},
		vault:   &fakeVault{vp: 1},
		warmup:  scripts.WarmupSettings{VaultTryDays: 7},
	}
	c := &web.Context{Lang: "en", Arm: nextstep.ArmTreatment, User: &auth.User{}, ApiClaims: &api.Claims{SessionID: "s"}}
	if _, err := s.Action(c, copyID, "i1", "stream-video", &models.StreamSettings{}, false,
		models.NewVideoStreamUserData(copyID, "i1", &models.StreamSettings{}), false, "no_peers", "", nil); err != nil {
		t.Fatal(err)
	}
	if log := st.log(st.waitClosed(t, "the start")); !hasItem(log, func(i job.LogItem) bool { return i.Level == job.Custom && i.Body == "copy=try" }) {
		t.Errorf("no free copy on the start's own card: %+v", log)
	}
	if s.warmup.FreeCopy != nil {
		t.Error("the free copy of one start is in the shared settings")
	}
}
