package nextstep

import (
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
)

func TestSwitchesAreOffByDefaultAndSaidAtStart(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	var s *Switches
	withContext(t, nil, nil, func(c *cli.Context) { s = NewSwitches(c) })
	if s.NextStepDownload() || s.NextStepVideoEnd() || s.OneHintOn() {
		t.Errorf("off by default: %+v", *s)
	}
	e := hook.AllEntries()
	if len(e) != 1 || e[0].Level != log.InfoLevel || e[0].Message != "next steps" ||
		e[0].Data["download"] != "off" || e[0].Data["video_end"] != "off" || e[0].Data["one_hint"] != "off" {
		t.Errorf("start line: %+v", e)
	}
	var none *Switches
	if none.NextStepDownload() || none.NextStepVideoEnd() || none.OneHintOn() || (&Switches{}).OneHintOn() {
		t.Error("a nil or zero value is off")
	}
}

func TestEachSwitchTurnsOnItsOwnBlock(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	// env for each: the chart sets env, never args, so a typo in an EnvVar
	// turns its case red.
	for _, c := range []struct {
		name string
		args []string
		env  map[string]string
		want [3]bool // download, video_end, one_hint
	}{
		{name: "download env", env: map[string]string{"NEXT_STEP_DOWNLOAD": "true"}, want: [3]bool{true, false, false}},
		{name: "video end env", env: map[string]string{"NEXT_STEP_VIDEO_END": "true"}, want: [3]bool{false, true, false}},
		{name: "one hint env", env: map[string]string{"ONE_HINT": "true"}, want: [3]bool{false, false, true}},
		// The flag names: an unknown one fails app.Run inside withContext.
		{name: "args", args: []string{"--next-step-download", "--next-step-video-end", "--one-hint"}, want: [3]bool{true, true, true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			hook.Reset()
			var s *Switches
			withContext(t, c.env, c.args, func(cc *cli.Context) { s = NewSwitches(cc) })
			if got := [3]bool{s.NextStepDownload(), s.NextStepVideoEnd(), s.OneHintOn()}; got != c.want {
				t.Errorf("switches: %v, want %v", got, c.want)
			}
			e := hook.LastEntry()
			if e == nil {
				t.Fatal("no start line")
			}
			for i, f := range []string{"download", "video_end", "one_hint"} {
				want := "off"
				if c.want[i] {
					want = "on"
				}
				if e.Data[f] != want {
					t.Errorf("start line %s: %v, want %s", f, e.Data[f], want)
				}
			}
		})
	}
}
