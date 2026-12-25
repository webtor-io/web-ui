package j

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gin-contrib/multitemplate"
	uuid "github.com/satori/go.uuid"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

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

// fakeRewards answers with st, a visitor without an account with none, as
// reward.Service does. fail names the read that fails.
type fakeRewards struct {
	st      reward.Status
	offered bool
	fail    string
}

func (s *fakeRewards) Status(_ context.Context, u *auth.User, _ *claims.Data, kind reward.Kind) (*reward.Status, error) {
	if s.fail == "Status" {
		return nil, errRead
	}
	st := s.st
	st.Kind = kind
	if !u.HasAuth() {
		st.State = reward.StateNone
	}
	return &st, nil
}

func (s *fakeRewards) Offered(context.Context, reward.Kind) (bool, error) {
	if s.fail == "Offered" {
		return false, errRead
	}
	return s.offered, nil
}

// fakeVault is a Vault with one resource, nil for one it does not know; vp is
// the size rest-api tells. fail names the read that fails.
type fakeVault struct {
	res    *vaultModels.Resource
	pledge *vaultModels.Pledge
	vp     float64
	fail   string
	reads  []string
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

func started(id string, endsIn time.Duration) *models.Reward {
	r := &models.Reward{ResourceID: &id}
	if endsIn != 0 {
		at := time.Now().Add(endsIn)
		r.EndsAt = &at
	}
	return r
}

// What the no-seeders card is given: the free copy that can be taken here, the
// one on its way or in for this torrent, else nothing. The Vault is not read
// for an account that has neither. Offered is a guest's question: an account
// with nothing to take is not offered a second copy.
func TestFreeCopyReads(t *testing.T) {
	account, guest := &auth.User{ID: uuid.NewV4()}, &auth.User{}
	available := reward.Status{State: reward.StateAvailable, Days: 3, MaxGB: 20}
	status := func(s reward.State, id string) fakeRewards {
		return fakeRewards{st: reward.Status{State: s, Days: 3, MaxGB: 20, Reward: started(id, 0)}}
	}
	row := func(vp float64, funded, vaulted bool) *vaultModels.Resource {
		return &vaultModels.Resource{ResourceID: copyID, RequiredVP: vp, Funded: funded, Vaulted: vaulted}
	}
	const other = "fedcba9876543210fedcba9876543210fedcba98"
	none, noRow, byRow := []string(nil), []string{"GetResource", "GetRequiredVP"}, []string{"GetResource", "GetPledge"}
	taken := func(s reward.State, id string) fakeRewards {
		r := status(s, id)
		r.offered = true
		return r
	}
	mine := &vaultModels.Pledge{}
	for _, c := range []struct {
		name    string
		u       *auth.User
		rewards fakeRewards
		vault   fakeVault
		want    reward.State // "" is no free copy
		reads   []string
		warns   int
	}{
		{"nothing for this account", account, fakeRewards{st: reward.Status{State: reward.StateNone}, offered: true}, fakeVault{vp: 1}, "", none, 0},
		{"over, here", account, taken(reward.StateEnded, copyID), fakeVault{res: row(1, true, true), pledge: mine}, "", none, 0},
		{"on its way for another torrent", account, taken(reward.StatePending, other), fakeVault{vp: 1}, "", []string{"GetResource"}, 0},
		{"in, for another torrent", account, taken(reward.StateActive, other), fakeVault{res: row(1, true, true), pledge: mine}, "", byRow, 0},
		{"on its way", account, taken(reward.StatePending, copyID), fakeVault{res: row(1, true, false), pledge: mine}, reward.StatePending, byRow, 0},
		{"in", account, taken(reward.StateActive, copyID), fakeVault{res: row(1, true, true), pledge: mine}, reward.StateActive, byRow, 0},
		{"in, its pledge removed", account, taken(reward.StateActive, copyID), fakeVault{res: row(1, false, true)}, "", byRow, 0},
		{"in, its pledge and the copy gone", account, taken(reward.StateActive, copyID), fakeVault{}, "", []string{"GetResource"}, 0},

		{"1 GiB", account, fakeRewards{st: available}, fakeVault{vp: 1}, reward.StateAvailable, noRow, 0},
		{"the largest", account, fakeRewards{st: available}, fakeVault{vp: 20}, reward.StateAvailable, noRow, 0},
		{"too large", account, fakeRewards{st: available}, fakeVault{vp: 20.01}, "", noRow, 0},
		{"too large by its row", account, fakeRewards{st: available}, fakeVault{res: row(21, false, false), vp: 1}, "", byRow, 0},
		{"pledged by the viewer", account, fakeRewards{st: available}, fakeVault{res: row(1, false, false), pledge: mine}, "", byRow, 0},
		{"a finished copy", account, fakeRewards{st: available}, fakeVault{res: row(1, true, true)}, "", byRow, 0},
		{"somebody else's transfer", account, fakeRewards{st: available}, fakeVault{res: row(1, true, false)}, reward.StateAvailable, byRow, 0},

		{"a guest", guest, fakeRewards{st: available, offered: true}, fakeVault{vp: 1}, reward.StateAvailable, noRow, 0},
		{"a guest, somebody's transfer", guest, fakeRewards{st: available, offered: true}, fakeVault{res: row(1, true, false)}, reward.StateAvailable, []string{"GetResource"}, 0},
		{"a guest, not offered", guest, fakeRewards{st: available}, fakeVault{vp: 1}, "", none, 0},

		{"Status fails", account, fakeRewards{fail: "Status"}, fakeVault{vp: 1}, "", none, 1},
		{"Offered fails", guest, fakeRewards{fail: "Offered"}, fakeVault{vp: 1}, "", none, 1},
		{"GetResource fails", account, fakeRewards{st: available}, fakeVault{vp: 1, fail: "GetResource"}, "", []string{"GetResource"}, 1},
		{"GetPledge fails", account, fakeRewards{st: available}, fakeVault{res: row(1, true, false), fail: "GetPledge"}, "", byRow, 1},
		{"GetRequiredVP fails", account, fakeRewards{st: available}, fakeVault{vp: 1, fail: "GetRequiredVP"}, "", noRow, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			hook := test.NewGlobal()
			defer hook.Reset()
			s := &Jobs{rewards: &c.rewards, vault: &c.vault}
			f := s.freeCopy(&web.Context{Arm: nextstep.ArmTreatment, User: c.u}, copyID)
			st := f(context.Background())
			if st == nil {
				st = &reward.Status{Days: 3, MaxGB: 20}
			}
			if st.State != c.want || st.Days != 3 || st.MaxGB != 20 {
				t.Errorf("got %+v, want state %q", st, c.want)
			}
			if !slices.Equal(c.vault.reads, c.reads) {
				t.Errorf("Vault reads %v, want %v", c.vault.reads, c.reads)
			}
			warns := 0
			for _, e := range hook.AllEntries() {
				if e.Message == "failed to read the free vault copy" && e.Level.String() == "warning" {
					warns++
				}
			}
			if warns != c.warns {
				t.Errorf("%d warnings, want %d", warns, c.warns)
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
	if err := os.WriteFile(p, []byte(`{{ define "main" }}copy={{ with .Data.FreeCopy }}{{ .State }}{{ end }}{{ end }}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 1)}
	s := &Jobs{
		q:       job.NewQueues(st),
		tb:      template.NewManager[*web.Context](multitemplate.NewRenderer()).MustRegisterViews("action/**/*"),
		i18n:    i18n.New(os.DirFS(locales)),
		rewards: &fakeRewards{offered: true, st: reward.Status{Days: 3, MaxGB: 20}},
		vault:   &fakeVault{vp: 1},
		warmup:  scripts.WarmupSettings{VaultTryDays: 7},
	}
	c := &web.Context{Lang: "en", Arm: nextstep.ArmTreatment, User: &auth.User{}, ApiClaims: &api.Claims{SessionID: "s"}}
	if _, err := s.Action(c, copyID, "i1", "stream-video", &models.StreamSettings{}, false,
		models.NewVideoStreamUserData(copyID, "i1", &models.StreamSettings{}), false, "no_peers", "", nil); err != nil {
		t.Fatal(err)
	}
	if log := st.log(st.waitClosed(t, "the start")); !hasItem(log, func(i job.LogItem) bool { return i.Level == job.Custom && i.Body == "copy=available" }) {
		t.Errorf("no free copy on the start's own card: %+v", log)
	}
	if s.warmup.FreeCopy != nil {
		t.Error("the free copy of one start is in the shared settings")
	}
}
