package common

import (
	"reflect"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
)

// DEMO_EXAMPLES is read once at start: every entry that holds is an item of
// the "Try the demo" menu, in order; one that does not is skipped with a
// warning naming its index and field, never its value (the addresses live in
// the deployment values only).
func TestParseDemoExamples(t *testing.T) {
	hook := logtest.NewGlobal()
	good := `{"kind":"torrent","url":"magnet:?xt=urn:btih:` + v1Hash + `","credit":"Example · CC BY 3.0","license":"https://example.net/by/3.0/"},` +
		`{"kind":"page","url":"https://example.org/details/one"},` +
		`{"kind":"file","url":"https://example.org/one.mp4"},` +
		`{"kind":"post","platform":"example","url":"https://example.org/p/1"}`
	got := ParseDemoExamples(`[` + good + `]`)
	want := []DemoExample{
		{Kind: "torrent", URL: "magnet:?xt=urn:btih:" + v1Hash, Credit: "Example · CC BY 3.0", License: "https://example.net/by/3.0/"},
		{Kind: "page", URL: "https://example.org/details/one"},
		{Kind: "file", URL: "https://example.org/one.mp4"},
		{Kind: "post", URL: "https://example.org/p/1", Platform: "example"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("good list:\n got %+v\nwant %+v", got, want)
	}
	if n := len(hook.AllEntries()); n != 0 {
		t.Fatalf("good list: %d log lines", n)
	}

	bad := []struct{ entry, field string }{
		{`{"kind":"video","url":"https://example.org/secret/v"}`, "kind"},
		{`{"kind":"torrent","url":"magnet:?xt=urn:btih:zz"}`, "url"},
		{`{"kind":"page","url":"http://example.org/p"}`, "url"},
		{`{"kind":"file","url":"https://u:p@example.org/f.mp4"}`, "url"},
		{`{"kind":"post","url":"https://example.org/secret/post"}`, "platform"},
		{`{"kind":"file","url":"https://example.org/secret/f.mp4","credit":"<b>Example</b>"}`, "credit"},
		{`{"kind":"file","url":"https://example.org/secret/g.mp4","license":"http://example.net/by/3.0/"}`, "license"},
		{`{"kind":"page","url":"https://example.org/secret/nolabel","credit":"` + strings.Repeat("a", 81) + `"}`, "credit"},
		{`"https://example.org/secret/str"`, "json"},
	}
	entries := []string{`{"kind":"page","url":"https://example.org/first"}`}
	for _, b := range bad {
		entries = append(entries, b.entry)
	}
	entries = append(entries, `{"kind":"file","url":"https://example.org/last.mp4"}`)
	hook.Reset()
	got = ParseDemoExamples("[" + strings.Join(entries, ",") + "]")
	if len(got) != 2 || got[0].URL != "https://example.org/first" || got[1].URL != "https://example.org/last.mp4" {
		t.Fatalf("bad entries kept: %+v", got)
	}
	warns := hook.AllEntries()
	if len(warns) != len(bad) {
		t.Fatalf("%d warnings for %d bad entries", len(warns), len(bad))
	}
	for i, e := range warns {
		if e.Level != log.WarnLevel || e.Message != "demo example skipped" || e.Data["index"] != i+1 || e.Data["field"] != bad[i].field {
			t.Errorf("entry %d: %s %q %v, want field %s", i+1, e.Level, e.Message, e.Data, bad[i].field)
		}
		if s, _ := e.String(); strings.Contains(s, "example.org/secret") || strings.Contains(s, "<b>") {
			t.Errorf("entry %d: logged example.org/secret: %s", i+1, s)
		}
	}

	for _, s := range []string{"{", `{"kind":"page"}`} {
		hook.Reset()
		if got := ParseDemoExamples(s); got != nil {
			t.Fatalf("%s: %+v", s, got)
		}
		if e := hook.LastEntry(); e == nil || e.Level != log.WarnLevel || e.Message != "DEMO_EXAMPLES is not a JSON list" {
			t.Fatalf("%s: no warning", s)
		}
	}
}

// At start DEMO_EXAMPLES says in one line what the menu holds: the kinds
// and the platforms' names, never an address.
func TestDemoExamplesStartLine(t *testing.T) {
	for _, c := range []struct{ env, line string }{
		{"", "demo examples: off, DEMO_EXAMPLES is empty: the demo is DEMO_MAGNET"},
		{`[{"kind":"torrent","url":"` + v1Hash + `"},{"kind":"page","url":"https://example.org/p"},` +
			`{"kind":"file","url":"https://example.org/f.mp4"},{"kind":"post","platform":"example","url":"https://example.org/x"}]`,
			"demo examples: torrent, page, file, post example"},
		{`[{"kind":"page","url":"http://example.org/p"}]`, "demo examples: off, no entry of DEMO_EXAMPLES holds: the demo is DEMO_MAGNET"},
	} {
		hook := logtest.NewGlobal()
		var got []DemoExample
		app := cli.NewApp()
		app.Flags = RegisterFlags(nil)
		app.Action = func(ctx *cli.Context) { got = DemoExamples(ctx) }
		args := []string{"web-ui"}
		if c.env != "" {
			args = append(args, "--"+DemoExamplesFlag, c.env)
		}
		if err := app.Run(args); err != nil {
			t.Fatal(err)
		}
		var infos []string
		for _, e := range hook.AllEntries() {
			if e.Level == log.InfoLevel {
				infos = append(infos, e.Message)
			}
		}
		if len(infos) != 1 || infos[0] != c.line {
			t.Errorf("%q: info %q, want %q", c.env, infos, c.line)
		}
		if strings.Contains(strings.Join(infos, "\n"), "example.org") {
			t.Errorf("%q: the start line has an address", c.env)
		}
		if c.line == "demo examples: torrent, page, file, post example" && len(got) != 4 {
			t.Errorf("%q: %d examples", c.env, len(got))
		}
	}
}

// A demo example's key is a short hash of its address: the same address the
// same key, another address another, and never the address itself.
func TestDemoExampleKey(t *testing.T) {
	a := DemoExample{Kind: "page", URL: "https://example.org/details/one"}
	k := a.Key()
	if len(k) != 16 || strings.Trim(k, "0123456789abcdef") != "" || strings.Contains(k, "example") {
		t.Errorf("key %q: want 16 hex", k)
	}
	if (DemoExample{Kind: "file", URL: a.URL}).Key() != k {
		t.Error("the key depends on more than the address")
	}
	if (DemoExample{Kind: "page", URL: a.URL + "x"}).Key() == k {
		t.Error("two addresses, one key")
	}
}

// The form's query is a demo example only when it is that example's address,
// as the menu posts it: spaces around trimmed, nothing else forgiven.
func TestDemoByURL(t *testing.T) {
	ex := []DemoExample{
		{Kind: "torrent", URL: "magnet:?xt=urn:btih:" + v1Hash},
		{Kind: "page", URL: "https://example.org/details/one"},
	}
	for q, want := range map[string]string{
		"https://example.org/details/one":        "page",
		" https://example.org/details/one\n":     "page",
		"https://example.org/details/one/":       "",
		"https://example.org/details/one?x=1":    "",
		"https://example.org/details/one#x":      "",
		"https://EXAMPLE.org/details/one":        "",
		"https://example.org/details/":           "",
		"https://example.org/details/one/other":  "",
		"magnet:?xt=urn:btih:" + v1Hash:          "torrent",
		"magnet:?xt=urn:btih:" + v1Hash + "&x=1": "",
		"":                                       "",
	} {
		got := ""
		if e := DemoByURL(ex, q); e != nil {
			got = e.Kind
		}
		if got != want {
			t.Errorf("%q: %q, want %q", q, got, want)
		}
	}
}

// A resource is a demo example's -- no ads on its page, the example's credit
// shown -- when it is a torrent example's infohash (any case, any magnet
// form of it), or when its load signed it for this session with the
// example's key. Nothing else: not a key of no example, not a page's
// address taken for a hash.
func TestDemoOf(t *testing.T) {
	const other = "0123456789abcdef0123456789abcdef01234567"
	ex := []DemoExample{
		{Kind: "torrent", URL: "magnet:?xt=urn:btih:" + strings.ToUpper(v1Hash) + "&dn=Demo", Credit: "Example · CC BY 3.0"},
		{Kind: "page", URL: "https://example.org/details/one"},
		{Kind: "post", Platform: "example", URL: "https://example.org/p/1", Credit: "Example"},
	}
	page, post := ex[1].Key(), ex[2].Key()
	for name, tc := range map[string]struct {
		id   string
		keys []string
		want string
	}{
		"the torrent by hash":            {v1Hash, nil, "torrent"},
		"the torrent, upper case":        {strings.ToUpper(v1Hash), nil, "torrent"},
		"another torrent":                {other, nil, ""},
		"the page's resource, its key":   {other, []string{page}, "page"},
		"the post's resource, its key":   {other, []string{"0000000000000000", post}, "post"},
		"a key of no example":            {other, []string{"0000000000000000"}, ""},
		"no keys, not a torrent example": {other, []string{}, ""},
	} {
		got := ""
		if e := DemoOf(ex, tc.id, tc.keys); e != nil {
			got = e.Kind
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	if e := DemoOf(ex, v1Hash, nil); e == nil || e.Credit != "Example · CC BY 3.0" {
		t.Errorf("the torrent's example %+v, want its credit", e)
	}
}
