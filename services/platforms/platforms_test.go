package platforms

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/common"
)

const door = "webtor.example"

// example is a rule the site names at every door; its other fields are
// those the resolver reads, which the site ignores.
const example = `{"name":"example","hosts":["example.org"],"extractors":["examplevideo"],"key":"{id}",` +
	`"doors":[],"enabled":true,"site":{"label":"Example","slug":"example-video-downloader"}}`

const other = `{"name":"other","enabled":true,"site":{"label":"Other","slug":"other-video-downloader"}}`

func list(rules ...string) string {
	return `{"platforms":[` + strings.Join(rules, ",") + `]}`
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// open is a List over text at d with a clock that stands until moved.
func open(t *testing.T, text, d string) (l *List, path string, clock *time.Time) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "platforms.json")
	write(t, path, text)
	c := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	return NewList(path, d, func() time.Time { return c }), path, &c
}

func lines(hook *logtest.Hook) []string {
	var got []string
	for _, e := range hook.AllEntries() {
		s, _ := e.String()
		got = append(got, s)
	}
	return got
}

func TestSitesFollowTheRules(t *testing.T) {
	text := list(
		example,
		`{"name":"off","enabled":false,"site":{"label":"Off","slug":"off-video-downloader"}}`,
		`{"name":"stage","enabled":true,"doors":["stage.example.org"],"site":{"label":"Stage","slug":"stage-video-downloader"}}`,
		`{"name":"upper","enabled":true,"doors":["WEBTOR.example"],"site":{"label":"Upper","slug":"upper-video-downloader"}}`,
		`{"name":"nosite","enabled":true}`,
		`{"name":"markup","enabled":true,"site":{"label":"<b>A</b>","slug":"markup-video-downloader"}}`,
		`{"name":"braces","enabled":true,"site":{"label":"{{.X}}","slug":"braces-video-downloader"}}`,
		`{"name":"login","enabled":true,"site":{"label":"Login","slug":"login"}}`,
		`{"name":"dupslug","enabled":true,"site":{"label":"Dup","slug":"example-video-downloader"}}`,
		`{"name":"example","enabled":true,"site":{"label":"Again","slug":"again-video-downloader"}}`,
		`{"name":"Bad_Name","enabled":true,"site":{"label":"Bad","slug":"bad-video-downloader"}}`,
	)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	l, _, _ := open(t, text, door)
	want := []Site{
		{Name: "example", Label: "Example", Slug: "example-video-downloader", Hosts: []string{"example.org"}},
		{Name: "upper", Label: "Upper", Slug: "upper-video-downloader"},
	}
	if got := l.Sites(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	type skip struct {
		rule  int
		field string
	}
	var skips []skip
	for _, e := range hook.AllEntries() {
		if e.Level == log.WarnLevel && e.Message == "platform site skipped" {
			skips = append(skips, skip{e.Data["rule"].(int), e.Data["field"].(string)})
		}
	}
	wantSkips := []skip{{5, "label"}, {6, "label"}, {7, "slug"}, {8, "slug"}, {9, "name"}, {10, "name"}}
	if !reflect.DeepEqual(skips, wantSkips) {
		t.Fatalf("warnings %v, want %v; log %q", skips, wantSkips, lines(hook))
	}
	for _, s := range lines(hook) {
		for _, v := range []string{"<b>", "{{.X}}", "login"} {
			if strings.Contains(s, v) {
				t.Fatalf("logged %q: %q", v, s)
			}
		}
	}

	l, _, _ = open(t, text, "stage.example.org")
	want = []Site{
		{Name: "example", Label: "Example", Slug: "example-video-downloader", Hosts: []string{"example.org"}},
		{Name: "stage", Label: "Stage", Slug: "stage-video-downloader"},
	}
	if got := l.Sites(); !reflect.DeepEqual(got, want) {
		t.Fatalf("at stage.example.org: got %v, want %v", got, want)
	}
}

// A rule's site may name the noun its posts are (site.noun, e.g. clips): the
// page's copy is then that noun's (handlers/common AddPlatformPages). One
// lower-case word; anything else skips the rule with field=noun and never
// the value: a page whose copy is not the platform's would promise what the
// platform does not give.
func TestSiteNoun(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	l, _, _ := open(t, list(example,
		`{"name":"clip","enabled":true,"site":{"label":"Clip","slug":"clip-clip-downloader","noun":"clips"}}`,
		`{"name":"upper","enabled":true,"site":{"label":"Upper","slug":"upper-clip-downloader","noun":"Clips"}}`,
		`{"name":"braces","enabled":true,"site":{"label":"Braces","slug":"braces-clip-downloader","noun":"{{.X}}"}}`,
		`{"name":"dash","enabled":true,"site":{"label":"Dash","slug":"dash-clip-downloader","noun":"short-clips"}}`,
	), door)
	want := []Site{
		{Name: "example", Label: "Example", Slug: "example-video-downloader", Hosts: []string{"example.org"}},
		{Name: "clip", Label: "Clip", Slug: "clip-clip-downloader", Noun: "clips"},
	}
	if got := l.Sites(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	var skipped []string
	for _, e := range hook.AllEntries() {
		if e.Message == "platform site skipped" {
			skipped = append(skipped, fmt.Sprintf("%v %v", e.Data["rule"], e.Data["field"]))
		}
	}
	if want := []string{"2 noun", "3 noun", "4 noun"}; !reflect.DeepEqual(skipped, want) {
		t.Errorf("skipped %v, want %v", skipped, want)
	}
	for _, s := range lines(hook) {
		for _, v := range []string{"Clips", "{{.X}}", "short-clips"} {
			if strings.Contains(s, v) {
				t.Errorf("logged %q: %q", v, s)
			}
		}
	}
}

// A post's page names its platform by the address's host (the resource's
// link.host): one of the rule's hosts, or a subdomain of one, while the site
// names the platform. A host that only ends like one is not it.
func TestSiteByHost(t *testing.T) {
	l, _, _ := open(t, list(example, other,
		`{"name":"off","enabled":false,"hosts":["off.example"],"site":{"label":"Off","slug":"off-video-downloader"}}`,
	), door)
	for host, want := range map[string]string{
		"example.org": "Example", "www.example.org": "Example", "WWW.Example.ORG.": "Example",
		"notexample.org": "", "example.org.evil.test": "", "off.example": "", "": "",
	} {
		s, ok := l.ByHost(host)
		if ok != (want != "") || s.Label != want {
			t.Errorf("%q: got %q %v, want %q", host, s.Label, ok, want)
		}
	}
	var none *List
	if _, ok := none.ByHost("example.org"); ok {
		t.Error("a nil list names a platform")
	}
}

func TestSitesReload(t *testing.T) {
	l, path, clock := open(t, list(example), door)
	has := func(step string, want bool) {
		t.Helper()
		got := len(l.Sites()) == 1 && l.Sites()[0].Name == "example"
		site, ok := l.Site("example")
		if got != want || ok != want || l.On("example") != want || (ok && site.Label != "Example") {
			t.Fatalf("%s: Sites %v, Site %v %v, On %v; want example %v", step, l.Sites(), site, ok, l.On("example"), want)
		}
		if !want && len(l.Sites()) != 0 {
			t.Fatalf("%s: Sites %v, want none", step, l.Sites())
		}
	}
	hook := logtest.NewGlobal()
	defer hook.Reset()
	last := func(step string, level log.Level, msg string) {
		t.Helper()
		if e := hook.LastEntry(); e == nil || e.Level != level || e.Message != msg {
			t.Fatalf("%s: log %q, want %v %q", step, lines(hook), level, msg)
		}
		hook.Reset()
	}

	has("1", true)
	write(t, path, list())
	has("2: re-read before Reload", true)
	*clock = clock.Add(Reload)
	has("2", false)
	last("2", log.InfoLevel, "platforms on the site: none")

	write(t, path, list(example))
	*clock = clock.Add(Reload)
	has("3", true)
	last("3", log.InfoLevel, "platforms on the site: example")
	*clock = clock.Add(Reload)
	has("3: the same file", true)
	if got := lines(hook); len(got) != 0 {
		t.Fatalf("3: the same file logged %q", got)
	}

	write(t, path, "{")
	*clock = clock.Add(Reload)
	has("4: a broken file", true)
	last("4", log.WarnLevel, "failed to parse link platforms, keeping the list read before")
	*clock = clock.Add(Reload)
	has("4: still broken", true)
	last("4: still broken", log.WarnLevel, "failed to parse link platforms, keeping the list read before")

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(Reload)
	has("5: no file", false)
}

// New says at start, in one line, whether the site names platforms and
// why not.
func TestNewStartLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "platforms.json")
	write(t, path, list(example, other))
	empty := filepath.Join(t.TempDir(), "platforms.json")
	write(t, empty, list())
	for _, c := range []struct {
		args  []string
		nil   bool
		line  string
		sites int
	}{
		{nil, true, "platforms on the site: off, LINKS is not set", 0},
		{[]string{"--" + FileFlag, path}, true, "platforms on the site: off, LINKS is not set", 0},
		{[]string{"--" + common.LinksFlag}, true, "platforms on the site: off, LINK_PLATFORMS_FILE is not set", 0},
		{[]string{"--" + common.LinksFlag, "--" + FileFlag, path, "--" + common.DomainFlag, "https://webtor.example"},
			false, "platforms on the site: example, other (" + path + ", re-read every 30s)", 2},
		{[]string{"--" + common.LinksFlag, "--" + FileFlag, empty, "--" + common.DomainFlag, "https://webtor.example"},
			false, "platforms on the site: none (" + empty + ", re-read every 30s)", 0},
	} {
		hook := logtest.NewGlobal()
		var l *List
		app := cli.NewApp()
		app.Flags = RegisterFlags(nil)
		app.Flags = append(app.Flags,
			cli.BoolFlag{Name: common.LinksFlag},
			cli.StringFlag{Name: common.DomainFlag, Value: "http://localhost:8080"})
		app.Action = func(c *cli.Context) { l = New(c) }
		if err := app.Run(append([]string{"web-ui"}, c.args...)); err != nil {
			t.Fatal(err)
		}
		var infos []string
		for _, e := range hook.AllEntries() {
			if e.Level == log.InfoLevel {
				infos = append(infos, e.Message)
			}
		}
		if len(infos) != 1 || infos[0] != c.line {
			t.Fatalf("%v: info %q, want %q", c.args, infos, c.line)
		}
		if (l == nil) != c.nil || len(l.Sites()) != c.sites {
			t.Fatalf("%v: New %v, Sites %v", c.args, l, l.Sites())
		}
		hook.Reset()
	}
	var l *List
	if l.Sites() != nil || l.On("example") {
		t.Fatal("a nil List names a platform")
	}
	if _, ok := l.Site("example"); ok {
		t.Fatal("a nil List has a site")
	}
}
