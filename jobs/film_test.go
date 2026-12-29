package j

import (
	"flag"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/web"
)

const filmID = "89abcdef0123456789abcdef0123456789abcdef"

// The free window of one start: the whole file at the try's speed while the try
// is running on it, the ordinary one otherwise. What the try is reaches the
// page, but in the control group only one that is running. It is read for a
// free viewer's video alone, and never where nothing could come of it.
func TestGraceFor(t *testing.T) {
	account, guest := &auth.User{ID: uuid.NewV4()}, &auth.User{}
	const treatment, control, video = nextstep.ArmTreatment, nextstep.ArmControl, "stream-video"
	on := scripts.GraceSettings{Enabled: true, DurationSec: 1200, Rate: "50M"}
	off := scripts.GraceSettings{DurationSec: 1200, Rate: "50M"}
	const active, available, used, none = reward.StateActive, reward.StateAvailable, reward.StateUsed, reward.StateNone
	for _, c := range []struct {
		name   string
		grace  scripts.GraceSettings
		arm    string
		u      *auth.User
		role   string
		action string
		state  reward.State
		film   reward.State // "": the page is told nothing
		reads  int
	}{
		{"running", on, treatment, account, "free", video, active, active, 1},
		{"a try left", on, treatment, account, "free", video, available, available, 1},
		{"spent", on, treatment, account, "free", video, used, used, 1},
		{"not offered", on, treatment, account, "free", video, none, none, 1},
		{"a guest", on, treatment, guest, "", video, available, available, 1},

		{"control, running", on, control, account, "free", video, active, active, 1},
		{"control, a try left", on, control, account, "free", video, available, "", 1},
		{"control, spent", on, control, account, "free", video, used, "", 1},

		{"control, a guest", on, control, guest, "", video, active, "", 0},
		{"a download", on, treatment, account, "free", "download", active, "", 0},
		{"audio", on, treatment, account, "free", "stream-audio", active, "", 0},
		{"on a plan", on, treatment, account, "silver", video, active, "", 0},
		{"no window", off, treatment, account, "free", video, active, "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			rewards := &fakeRewards{st: reward.Status{Kind: reward.KindFilm, State: c.state, Resources: 1, Days: 3, Rate: 40}}
			s := &Jobs{rewards: rewards, grace: c.grace}
			ctx := &web.Context{Arm: c.arm, User: c.u, ApiClaims: &api.Claims{Role: c.role}}
			got := s.graceFor(ctx, copyID, filmID, c.action)
			state := reward.State("")
			if got.Film != nil {
				state = got.Film.State
			}
			if state != c.film || rewards.reads != c.reads {
				t.Errorf("the page is told %q after %d reads, want %q after %d", state, rewards.reads, c.film, c.reads)
			}
			want := c.grace
			if c.film == active {
				want.DurationSec, want.Rate = math.MaxInt32, "40M"
			}
			want.Film, want.Key = got.Film, got.Key // the key: TestActionIDFollowsTheTry
			if got != want {
				t.Errorf("window %+v, want %+v", got, want)
			}

			// One start's window is not the next one's.
			rewards.st.State = used
			if again := s.graceFor(ctx, copyID, filmID, c.action); s.grace != c.grace || again.DurationSec != 1200 || again.Rate != "50M" {
				t.Errorf("the next start: %+v, the shared settings %+v", again, s.grace)
			}
		})
	}

	// What cannot be read is the ordinary window, and a line in the log.
	hook := test.NewGlobal()
	defer hook.Reset()
	s := &Jobs{rewards: &fakeRewards{fail: true}, grace: on}
	got := s.graceFor(&web.Context{Arm: treatment, User: account, ApiClaims: &api.Claims{Role: "free"}}, copyID, filmID, video)
	want := on
	want.Key = got.Key
	var levels []log.Level
	for _, e := range hook.AllEntries() { // the log is everybody's: jobs of the tests before write there too
		if e.Message == "failed to read the try of a film" {
			levels = append(levels, e.Level)
		}
	}
	if got != want || !slices.Equal(levels, []log.Level{log.WarnLevel}) {
		t.Errorf("a failed read: %+v, logged %v", got, levels)
	}
}

// What was read of the try is in the job's id, so that no start is answered with
// the player of another window or another popup: a failed read is not a try, a
// try that has begun is not the start before it, one arm's popup is not the
// other's. Every other start keeps the id it had. (As in
// TestActionIDFollowsVaultRead, a bucket rolling between two ids fails it once.)
func TestActionIDFollowsTheTry(t *testing.T) {
	account := &auth.User{ID: uuid.NewV4()}
	vsud := models.NewVideoStreamUserData(copyID, filmID, &models.StreamSettings{})
	start := func(arm, role, action string, rewards *fakeRewards) (got, plain string) {
		t.Helper()
		c := &web.Context{Lang: "en", Arm: arm, User: account, ApiClaims: &api.Claims{Role: role, SessionID: "s"}}
		s := &Jobs{q: job.NewQueues(&storedRun{}), i18n: &i18n.Service{}, rewards: rewards, grace: scripts.GraceSettings{Enabled: true, DurationSec: 1200, Rate: "50M"}}
		j, err := s.Action(c, copyID, filmID, action, &models.StreamSettings{}, false, vsud, false, "", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, plain = scripts.Action(nil, nil, nil, nil, nil, nil, nil, nil, c, copyID, filmID, action, &models.StreamSettings{}, nil, vsud, scripts.WarmupSettings{}, scripts.GraceSettings{}, false, false, "", "", nil, "")
		return j.ID, plain
	}
	in := func(state reward.State) *fakeRewards { return &fakeRewards{st: reward.Status{State: state, Rate: 40}} }
	const treatment, control, video = nextstep.ArmTreatment, nextstep.ArmControl, "stream-video"

	seen := map[string]string{}
	for _, c := range []struct {
		name, arm string
		rewards   *fakeRewards
	}{
		{"not read", treatment, &fakeRewards{fail: true}},
		{"a try left", treatment, in(reward.StateAvailable)},
		{"running", treatment, in(reward.StateActive)},
		{"spent", treatment, in(reward.StateUsed)},
		{"control, not read", control, &fakeRewards{fail: true}},
		{"control, a try left", control, in(reward.StateAvailable)},
		{"control, running", control, in(reward.StateActive)},
	} {
		id, _ := start(c.arm, "free", video, c.rewards)
		if other, ok := seen[id]; ok {
			t.Errorf("%q is answered with the player of %q", c.name, other)
		}
		seen[id] = c.name
		if again, _ := start(c.arm, "free", video, c.rewards); again != id {
			t.Errorf("%s: two ids for one start", c.name)
		}
	}
	for _, c := range [][2]string{{"free", "download"}, {"silver", video}} {
		if id, plain := start(treatment, c[0], c[1], in(reward.StateActive)); id != plain {
			t.Errorf("%s, %s: id %s, want the one it had %s", c[0], c[1], id, plain)
		}
	}
}

// A start's own window is what its request to rest-api carries, and from there
// every URL of the stream: the whole file while the try is running, the
// ordinary window at the next start once it is over.
func TestActionSendsTheTryWithTheStream(t *testing.T) {
	const secret = "film-test-secret"
	type window struct {
		sec  float64
		rate any
	}
	windows := make(chan window, 8)
	claimsOf := func(token string) jwt.MapClaims {
		p, err := jwt.Parse(token, func(*jwt.Token) (any, error) { return []byte(secret), nil })
		if err != nil {
			t.Errorf("token: %v", err)
			return jwt.MapClaims{}
		}
		return p.Claims.(jwt.MapClaims)
	}
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rule := map[string]any{}
		if rules, _ := claimsOf(r.Header.Get("X-Token"))["rules"].([]any); len(rules) == 1 {
			rule = rules[0].(map[string]any)
		}
		sec, _ := rule["duration_sec"].(float64)
		token, _ := rule["token"].(string)
		windows <- window{sec, claimsOf(token)["rate"]}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer rest.Close()
	u, _ := url.Parse(rest.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--webtor-secret=" + secret, "--rapidapi-host=", "--rapidapi-key="}); err != nil {
		t.Fatal(err)
	}
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 2)}
	rewards := &fakeRewards{}
	s := &Jobs{q: job.NewQueues(st), api: api.New(cli.NewContext(cli.NewApp(), fs, nil), http.DefaultClient), i18n: i18n.New(os.DirFS("../locales")), rewards: rewards,
		grace: scripts.GraceSettings{Enabled: true, DurationSec: 1200, Rate: "50M"}}
	for _, c := range []struct {
		state reward.State
		want  window
	}{
		{reward.StateActive, window{math.MaxInt32, "40M"}},
		{reward.StateUsed, window{1200, "50M"}},
	} {
		rewards.st = reward.Status{State: c.state, Rate: 40}
		ctx := &web.Context{Lang: "en", Arm: nextstep.ArmTreatment, User: &auth.User{}, ApiClaims: &api.Claims{Role: "free", SessionID: "s", Rate: "5M"}}
		if _, err := s.Action(ctx, copyID, filmID, "stream-video", &models.StreamSettings{}, true,
			models.NewVideoStreamUserData(copyID, filmID, &models.StreamSettings{}), false, "", "", nil); err != nil {
			t.Fatal(err)
		}
		st.waitClosed(t, string(c.state))
		select {
		case got := <-windows:
			if got != c.want {
				t.Errorf("%s: the stream was asked for with %+v, want %+v", c.state, got, c.want)
			}
		default:
			t.Fatalf("%s: the stream was not asked for", c.state)
		}
	}
}
