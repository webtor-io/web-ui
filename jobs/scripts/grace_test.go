package scripts

import (
	"encoding/json"
	"flag"
	"net/http"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/web"
)

// The rule applyGraceRules puts on the viewer's primary claims carries a
// grace token bound to the torrent and to the viewer's session and domain:
// thp limits grace segments per (session, rate) and counts them in the
// viewer's /session-stats (docs/grace_token.md "Session").
func TestApplyGraceRules_TokenCarriesTheSession(t *testing.T) {
	const secret = "grace-test-secret"
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-secret=" + secret}); err != nil {
		t.Fatal(err)
	}
	s := &ActionScript{
		api:   api.New(cli.NewContext(cli.NewApp(), fs, nil), http.DefaultClient),
		grace: GraceSettings{Enabled: true, DurationSec: 1200, Rate: "50M"},
	}
	const hash = "1e1fdcd4cb67e6def1d27f7e199c1a62c2760929"
	exp := jwt.NewNumericDate(time.Now().Add(24 * time.Hour).Truncate(time.Second))
	c := &web.Context{ApiClaims: &api.Claims{SessionID: "8b6dceb4a6aa", Domain: "webtor.io", Rate: "5M",
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: exp}}}
	sc := &StreamContent{}
	s.applyGraceRules(sc, hash, c)

	if len(c.ApiClaims.Rules) != 1 || c.ApiClaims.Hash != hash || sc.GraceDurationSec != 1200 {
		t.Fatalf("rules %+v, hash %q, duration %d", c.ApiClaims.Rules, c.ApiClaims.Hash, sc.GraceDurationSec)
	}
	// The popup's "Continue at 5 Mbps": the viewer's own cap, the tier's
	// number as the claim carries it.
	if sc.GraceFreeRateMbps != 5 {
		t.Errorf("GraceFreeRateMbps = %d, want 5 for a 5M claim", sc.GraceFreeRateMbps)
	}
	p, err := jwt.Parse(c.ApiClaims.Rules[0].Token, func(*jwt.Token) (interface{}, error) { return []byte(secret), nil })
	if err != nil || !p.Valid {
		t.Fatalf("grace token: %v", err)
	}
	g := p.Claims.(jwt.MapClaims)
	want := map[string]string{"sessionID": "8b6dceb4a6aa", "domain": "webtor.io", "hash": hash, "rate": "50M", "kind": "grace", "role": "grace"}
	for k, v := range want {
		if g[k] != v {
			t.Errorf("grace token %s = %v, want %q", k, g[k], v)
		}
	}
	// It expires with the viewer's primary token, not never.
	if ge, err := g.GetExpirationTime(); err != nil || ge == nil || !ge.Equal(exp.Time) {
		t.Errorf("grace token exp = %v (%v), want the primary's %v", ge, err, exp)
	}
}

// A film's try is a window longer than any file. Its length reaches the page and,
// through the token, thp as the same whole number.
func TestGraceRulesWholeFilm(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-secret=x"}); err != nil {
		t.Fatal(err)
	}
	try := &reward.Status{State: reward.StateActive}
	s := &ActionScript{
		api:   api.New(cli.NewContext(cli.NewApp(), fs, nil), http.DefaultClient),
		grace: GraceSettings{Enabled: true, DurationSec: WholeFilmSec, Rate: "40M", Film: try},
	}
	c := &web.Context{ApiClaims: &api.Claims{SessionID: "s"}}
	sc := &StreamContent{}
	s.applyGraceRules(sc, "1e1fdcd4cb67e6def1d27f7e199c1a62c2760929", c)

	b, err := json.Marshal(c.ApiClaims)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Rules []struct {
			DurationSec int `json:"duration_sec"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(b, &got); err != nil || len(got.Rules) != 1 || got.Rules[0].DurationSec != 2147483647 {
		t.Errorf("rules in %s: %+v, %v", b, got, err)
	}
	if sc.GraceDurationSec != 2147483647 || sc.Film != try {
		t.Errorf("the page: %d, %+v", sc.GraceDurationSec, sc.Film)
	}
}

// The popup offers a try only while there is one, and only for a file known to
// need more than the plan's speed: any other would be spent on nothing.
func TestFilmOffer(t *testing.T) {
	const over, fits, unknown = "over the plan", "fits the plan", "not known"
	for _, c := range []struct {
		state reward.State // "": not read
		file  string
		want  bool
	}{
		{reward.StateAvailable, over, true},
		{reward.StateAvailable, fits, false},
		{reward.StateAvailable, unknown, false},
		{reward.StateUsed, over, false},
		{reward.StateNone, over, false},
		{reward.StateActive, over, false},
		{"", over, false},
	} {
		sc := &StreamContent{StatusOverCap: c.file == over, StatusFitsCap: c.file == fits}
		if c.state != "" {
			sc.Film = &reward.Status{State: c.state}
		}
		if got := sc.FilmOffer(); (got != nil) != c.want || got != nil && got != sc.Film {
			t.Errorf("%q, a file that is %s: %+v, want an offer %v", c.state, c.file, got, c.want)
		}
	}
	for sec, want := range map[int]int{1200: 20, 90: 2, 60: 1, 0: 0, WholeFilmSec: 0} {
		if got := (&StreamContent{GraceDurationSec: sec}).GraceMinutes(); got != want {
			t.Errorf("%d s: %d minutes, want %d", sec, got, want)
		}
	}
}

// Only a viewer who gets the free window is told its speed.
func TestBoostMbps(t *testing.T) {
	on := GraceSettings{Enabled: true, DurationSec: 1200, Rate: "50M"}
	for _, c := range []struct {
		name string
		g    GraceSettings
		cl   *api.Claims
		want int
	}{
		{"no claims", on, nil, 50},
		{"anonymous", on, &api.Claims{}, 50},
		{"free", on, &api.Claims{Role: "free"}, 50},
		{"paid", on, &api.Claims{Role: "silver"}, 0},
		{"no window", GraceSettings{Rate: "50M"}, &api.Claims{Role: "free"}, 0},
		{"no rate", GraceSettings{Enabled: true}, &api.Claims{Role: "free"}, 0},
	} {
		if got := c.g.BoostMbps(c.cl); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}
