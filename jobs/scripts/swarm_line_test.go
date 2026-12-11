package scripts

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// tpStub renders "key{k=v,...}" so assertions can check which key and which
// numbers the line was built from without a locale bundle.
func tpStub(key string, data map[string]any) string {
	parts := make([]string, 0, len(data))
	for k, v := range data {
		parts = append(parts, fmt.Sprintf("%s=%v", k, v))
	}
	return key + "{" + strings.Join(parts, ",") + "}"
}

// The warm-up line is minimal on purpose: the badge and the piece bar carry
// the swarm and the speed, so the line only says how long until a verdict
// (silent swarm) or how much of the warm-up range has arrived.
func TestFormatWarmupLine(t *testing.T) {
	const mb = 1024 * 1024
	cases := []struct {
		name          string
		bytes, target int64
		left          time.Duration
		want          string
	}{
		{"silent swarm counts down", 0, mb, 42 * time.Second, "job.warmupCountdown{Seconds=42}"},
		{"countdown over, nothing arrived → still looking, no deadline", 0, mb, -3 * time.Second, "job.waitingForPeers{}"},
		{"under a second left reads 1 s, never 0", 0, mb, 400 * time.Millisecond, "job.warmupCountdown{Seconds=1}"},
		{"bytes flowing → percent of the warm-up range", 384 * 1024, mb, 0, "38%"},
		{"bytes flowing ignores a stale countdown", 384 * 1024, mb, 30 * time.Second, "38%"},
		{"never above 99%: the step ends the warm-up", 3 * mb, mb, 0, "99%"},
		{"the whole range arrived, the step still on", mb, mb, 0, "99%"},
		{"99.5% does not round to 100%", 995, 1000, 0, "99%"},
		{"99.4% reads 99%", 994, 1000, 0, "99%"},
		{"no target → nothing honest to say", 512 * 1024, 0, 0, ""},
	}
	for _, c := range cases {
		if got := formatWarmupLine(tpStub, c.bytes, c.target, c.left); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// The magnet wait shows seconds below a minute (its own short key) and m:ss
// above it, rounded up in both, and nothing once the deadline has passed.
func TestMagnetCountdown(t *testing.T) {
	cases := []struct {
		left time.Duration
		want string
	}{
		{43 * time.Second, "job.magnetCountdown{Seconds=43}"},
		{59*time.Second + 400*time.Millisecond, "1:00"},
		{9*time.Minute + 57*time.Second, "9:57"},
		{10 * time.Minute, "10:00"},
		{60 * time.Second, "1:00"},
		{0, ""},
		{-3 * time.Second, ""},
	}
	for _, c := range cases {
		if got := magnetCountdown(tpStub, c.left); got != c.want {
			t.Errorf("left=%s: got %q, want %q", c.left, got, c.want)
		}
	}
}

// A wait on rest-api (a link being checked, a magnet resolving) says no
// number for its first ten seconds: most answer within them, and "57 s" on a
// link that opened at 12 promised a minute. Then the seconds left, as ever.
func TestCountdownLine_QuietStart(t *testing.T) {
	start := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	from, until := start.Add(countdownQuiet), start.Add(MagnetWaitDefault)
	cases := []struct {
		at   time.Duration
		want string
	}{
		{0, ""},
		{3 * time.Second, ""},
		{9*time.Second + 900*time.Millisecond, ""},
		{10 * time.Second, "job.magnetCountdown{Seconds=50}"},
		{43 * time.Second, "job.magnetCountdown{Seconds=17}"},
		{MagnetWaitDefault, ""},
	}
	for _, c := range cases {
		if got := countdownLine(tpStub, start.Add(c.at), from, until); got != c.want {
			t.Errorf("at %s: got %q, want %q", c.at, got, c.want)
		}
	}
	// The ten-minute retry the same way: m:ss once it speaks.
	if got := countdownLine(tpStub, start.Add(countdownQuiet), from, start.Add(MagnetWaitLong)); got != "9:50" {
		t.Errorf("long wait at 10 s: got %q, want 9:50", got)
	}
}
