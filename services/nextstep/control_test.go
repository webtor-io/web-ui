package nextstep

import (
	"os"
	"strings"
	"testing"
	"time"

	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/umami"
)

// withContext runs f under a cli context with every flag NewControl,
// NewSwitches and session.RegisterHandler read. Every env it reads is unset first --
// t.Setenv(k, "") to restore it after the test, then os.Unsetenv(k): an empty
// NEXT_STEP_CONTROL_PCT or REDIS_*_PORT does not parse as an int and app.Run
// fails. Then env is set.
func withContext(t *testing.T, env map[string]string, args []string, f func(*cli.Context)) {
	t.Helper()
	for _, k := range []string{
		"NEXT_STEP_CONTROL_PCT", "NEXT_STEP_CONTROL_PCT_AFTER", "NEXT_STEP_CONTROL_SWITCH_AT",
		"USE_UMAMI", "UMAMI_WEBSITE_ID", "UMAMI_HOST_URL",
		"REDIS_MASTER_SERVICE_HOST", "REDIS_SERVICE_HOST", "REDIS_MASTER_SERVICE_PORT", "REDIS_SERVICE_PORT", "REDIS_PASS",
		"NEXT_STEP_DOWNLOAD", "NEXT_STEP_VIDEO_END", "ONE_HINT",
	} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	app := cli.NewApp()
	app.Flags = RegisterFlags(umami.RegisterFlags(session.RegisterFlags([]cli.Flag{
		cli.StringFlag{Name: common.SessionSecretFlag}, cli.StringFlag{Name: common.DomainFlag}})))
	app.Action = func(c *cli.Context) error { f(c); return nil }
	if err := app.Run(append([]string{"x"}, args...)); err != nil {
		t.Fatal(err)
	}
}

func with(base map[string]string, kv ...string) map[string]string {
	m := map[string]string{}
	for k, v := range base {
		m[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func without(base map[string]string, keys ...string) map[string]string {
	m := with(base)
	for _, k := range keys {
		delete(m, k)
	}
	return m
}

var gate = map[string]string{"USE_UMAMI": "true", "UMAMI_WEBSITE_ID": "w", "UMAMI_HOST_URL": "https://u.example",
	"REDIS_MASTER_SERVICE_HOST": "r", "REDIS_MASTER_SERVICE_PORT": "6379"}

// The bucket is the salted md5 of the browser's session id, mod 100; no id, no bucket.
func TestBucket(t *testing.T) {
	for sid, want := range map[string]int{"abc": 60, "X3KQ7Z": 7, "": -1} {
		if got := Bucket(sid); got != want {
			t.Errorf("Bucket(%q) = %d, want %d", sid, got, want)
		}
	}
}

// The share drops at SWITCH_AT to the dot.
func TestArm(t *testing.T) {
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	var k *Control
	var err error
	withContext(t, with(gate, "NEXT_STEP_CONTROL_PCT", "40", "NEXT_STEP_CONTROL_PCT_AFTER", "15",
		"NEXT_STEP_CONTROL_SWITCH_AT", at.Format(time.RFC3339)), nil, func(c *cli.Context) { k, err = NewControl(c) })
	if err != nil || k == nil {
		t.Fatalf("NewControl: %v, %v", k, err)
	}
	before := at.Add(-time.Nanosecond)
	for _, c := range []struct {
		bucket int
		now    time.Time
		want   string
	}{
		{0, before, ArmControl}, {39, before, ArmControl}, {40, before, ArmTreatment}, {99, before, ArmTreatment},
		{14, at, ArmControl}, {15, at, ArmTreatment}, {30, at, ArmTreatment}, {-1, before, ArmTreatment},
	} {
		if got := k.Arm(c.bucket, c.now); got != c.want {
			t.Errorf("Arm(%d, %v) = %s, want %s", c.bucket, c.now, got, c.want)
		}
	}
	if got := (*Control)(nil).Arm(0, before); got != ArmTreatment {
		t.Errorf("no control: %s", got)
	}

	// Without SWITCH_AT the share is PCT always, however far ahead now is.
	withContext(t, with(gate, "NEXT_STEP_CONTROL_PCT", "40"), nil, func(c *cli.Context) { k, err = NewControl(c) })
	if err != nil || k == nil {
		t.Fatalf("NewControl: %v, %v", k, err)
	}
	far := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := k.Arm(39, far); got != ArmControl {
		t.Errorf("no switch: bucket 39 = %s, want control", got)
	}
	if got := k.Arm(40, far); got != ArmTreatment {
		t.Errorf("no switch: bucket 40 = %s, want treatment", got)
	}
}

// A wrong value refuses to start, on any instance, naming the variable.
func TestNewControlRefusesABadConfig(t *testing.T) {
	sw := "2030-01-01T00:00:00Z"
	for _, c := range []struct {
		env  []string
		name string // "" -- accepted
	}{
		{[]string{"NEXT_STEP_CONTROL_PCT", "101"}, "NEXT_STEP_CONTROL_PCT"},
		{[]string{"NEXT_STEP_CONTROL_PCT", "-1"}, "NEXT_STEP_CONTROL_PCT"},
		{[]string{"NEXT_STEP_CONTROL_PCT", "40", "NEXT_STEP_CONTROL_SWITCH_AT", "2030-01-01"}, "NEXT_STEP_CONTROL_SWITCH_AT"},
		{[]string{"NEXT_STEP_CONTROL_PCT", "40", "NEXT_STEP_CONTROL_PCT_AFTER", "41", "NEXT_STEP_CONTROL_SWITCH_AT", sw}, "NEXT_STEP_CONTROL_PCT_AFTER"},
		{[]string{"NEXT_STEP_CONTROL_PCT", "40", "NEXT_STEP_CONTROL_PCT_AFTER", "-1", "NEXT_STEP_CONTROL_SWITCH_AT", sw}, "NEXT_STEP_CONTROL_PCT_AFTER"},
		{[]string{"NEXT_STEP_CONTROL_PCT", "40", "NEXT_STEP_CONTROL_PCT_AFTER", "41"}, ""},
		// The stop with a switch set: everyone in control before and after it.
		{[]string{"NEXT_STEP_CONTROL_PCT", "100", "NEXT_STEP_CONTROL_PCT_AFTER", "100", "NEXT_STEP_CONTROL_SWITCH_AT", sw}, ""},
		{[]string{"NEXT_STEP_CONTROL_PCT", "100"}, ""},
		{[]string{"NEXT_STEP_CONTROL_PCT", "0"}, ""},
	} {
		var err error
		withContext(t, with(nil, c.env...), nil, func(cc *cli.Context) { _, err = NewControl(cc) })
		if c.name == "" {
			if err != nil {
				t.Errorf("%v: unexpected error %v", c.env, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.name) {
			t.Errorf("%v: err = %v, want one naming %s", c.env, err, c.name)
		}
	}
}

// One start line says whether the split is on and, when off, why.
func TestNewControlSaysWhyAtStart(t *testing.T) {
	umamiMiss := "umami (USE_UMAMI, UMAMI_WEBSITE_ID, UMAMI_HOST_URL)"
	redisMiss := "redis session store (REDIS_MASTER_SERVICE_HOST)"
	sw := "2030-01-01T00:00:00Z"
	for _, c := range []struct {
		name    string
		env     map[string]string
		on      bool
		msg     string
		missing string
		fields  map[string]any
		absent  []string
	}{
		{"on", with(gate, "NEXT_STEP_CONTROL_PCT", "40"), true, "next steps control", "",
			map[string]any{"pct": 40}, []string{"pct_after", "switch_at"}},
		{"on with switch", with(gate, "NEXT_STEP_CONTROL_PCT", "40", "NEXT_STEP_CONTROL_PCT_AFTER", "15", "NEXT_STEP_CONTROL_SWITCH_AT", sw), true, "next steps control", "",
			map[string]any{"pct": 40, "pct_after": 15, "switch_at": sw}, nil},
		{"no pct", gate, false, "next steps control is off", "NEXT_STEP_CONTROL_PCT", nil, nil},
		{"no umami id", without(with(gate, "NEXT_STEP_CONTROL_PCT", "40"), "UMAMI_WEBSITE_ID"), false, "next steps control is off", umamiMiss, map[string]any{"pct": 40}, nil},
		{"no redis", without(with(gate, "NEXT_STEP_CONTROL_PCT", "40"), "REDIS_MASTER_SERVICE_HOST", "REDIS_MASTER_SERVICE_PORT"), false, "next steps control is off", redisMiss, map[string]any{"pct": 40}, nil},
		{"off with switch", without(with(gate, "NEXT_STEP_CONTROL_PCT", "40", "NEXT_STEP_CONTROL_PCT_AFTER", "15", "NEXT_STEP_CONTROL_SWITCH_AT", sw), "REDIS_MASTER_SERVICE_HOST", "REDIS_MASTER_SERVICE_PORT"), false, "next steps control is off", redisMiss,
			map[string]any{"pct": 40, "pct_after": 15, "switch_at": sw}, nil},
		{"nothing", nil, false, "next steps control is off", "NEXT_STEP_CONTROL_PCT, " + umamiMiss + ", " + redisMiss, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			hook := logtest.NewGlobal()
			var k *Control
			var err error
			withContext(t, c.env, nil, func(cc *cli.Context) { k, err = NewControl(cc) })
			if err != nil {
				t.Fatal(err)
			}
			if (k != nil) != c.on {
				t.Fatalf("control on = %v, want %v", k != nil, c.on)
			}
			if k == nil && k.Arm(0, time.Now()) != ArmTreatment {
				t.Error("nil control must be treatment")
			}
			es := hook.AllEntries()
			if len(es) != 1 {
				t.Fatalf("%d log entries, want 1", len(es))
			}
			e := es[0]
			if e.Level.String() != "info" || e.Message != c.msg {
				t.Errorf("got %s %q, want info %q", e.Level, e.Message, c.msg)
			}
			if !c.on && e.Data["missing"] != c.missing {
				t.Errorf("missing = %v, want %q", e.Data["missing"], c.missing)
			}
			for k, v := range c.fields {
				if e.Data[k] != v {
					t.Errorf("field %s = %v, want %v", k, e.Data[k], v)
				}
			}
			for _, k := range c.absent {
				if _, ok := e.Data[k]; ok {
					t.Errorf("field %s must be absent", k)
				}
			}
		})
	}
}
