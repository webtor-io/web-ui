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
		`{"kind":"page","url":"https://example.org/details/one","hash":"` + pageHash + `"},` +
		`{"kind":"file","url":"https://example.org/one.mp4","title":"Example clip","poster":"/pub/demo/file.jpg","id":"` + strings.ToUpper(linkID) + `"},` +
		`{"kind":"post","platform":"example","url":"https://example.org/p/1","play":"/One/one.mp4"}`
	got := ParseDemoExamples(`[` + good + `]`)
	want := []DemoExample{
		{Kind: "torrent", URL: "magnet:?xt=urn:btih:" + v1Hash, Credit: "Example · CC BY 3.0", License: "https://example.net/by/3.0/"},
		{Kind: "page", URL: "https://example.org/details/one", Hash: pageHash},
		{Kind: "file", URL: "https://example.org/one.mp4", Title: "Example clip", Poster: "/pub/demo/file.jpg", ID: strings.ToUpper(linkID)},
		{Kind: "post", URL: "https://example.org/p/1", Platform: "example", Play: "/One/one.mp4"},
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
		{`{"kind":"page","url":"https://example.org/secret/nohash"}`, "hash"},
		{`{"kind":"page","url":"https://example.org/secret/shorthash","hash":"` + pageHash[1:] + `"}`, "hash"},
		{`{"kind":"page","url":"https://example.org/secret/magnet","hash":"magnet:?xt=urn:btih:` + pageHash + `"}`, "hash"},
		{`{"kind":"file","url":"https://example.org/secret/f.mp4","credit":"<b>Example</b>"}`, "credit"},
		{`{"kind":"file","url":"https://example.org/secret/g.mp4","license":"http://example.net/by/3.0/"}`, "license"},
		{`{"kind":"page","url":"https://example.org/secret/nolabel","hash":"` + pageHash + `","credit":"` + strings.Repeat("a", 81) + `"}`, "credit"},
		{`{"kind":"file","url":"https://example.org/secret/t.mp4","title":"<i>Example</i>"}`, "title"},
		{`{"kind":"file","url":"https://example.org/secret/u.mp4","title":"` + strings.Repeat("a", 81) + `"}`, "title"},
		{`{"kind":"file","url":"https://example.org/secret/v.mp4","poster":"https://example.org/secret/p.jpg"}`, "poster"},
		{`{"kind":"file","url":"https://example.org/secret/w.mp4","poster":"/pub/../secret/p.jpg"}`, "poster"},
		{`{"kind":"file","url":"https://example.org/secret/x.mp4","poster":"javascript:alert(1)"}`, "poster"},
		{`{"kind":"file","url":"https://example.org/secret/y.mp4","id":"` + linkID[1:] + `"}`, "id"},
		{`{"kind":"file","url":"https://example.org/secret/z.mp4","play":"One/one.mp4"}`, "play"},
		{`{"kind":"file","url":"https://example.org/secret/za.mp4","play":"/One/\u0007.mp4"}`, "play"},
		{`{"kind":"file","url":"https://example.org/secret/zb.mp4","play":"/` + strings.Repeat("a", 512) + `"}`, "play"},
		{`"https://example.org/secret/str"`, "json"},
	}
	entries := []string{`{"kind":"page","url":"https://example.org/first","hash":"` + strings.ToUpper(pageHash) + `"}`}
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
	for _, c := range []struct{ env, magnet, line string }{
		{"", "magnet:?xt=urn:btih:" + v1Hash, "demo examples: off, DEMO_EXAMPLES is empty: the demo is DEMO_MAGNET"},
		{"", "", "demo examples: off, DEMO_EXAMPLES is empty: DEMO_MAGNET is empty too: no demo button"},
		{`[{"kind":"torrent","url":"` + v1Hash + `"},{"kind":"page","url":"https://example.org/p","hash":"` + pageHash + `"},` +
			`{"kind":"file","url":"https://example.org/f.mp4"},{"kind":"post","platform":"example","url":"https://example.org/x"}]`,
			"", "demo examples: torrent, page, file, post example"},
		{`[{"kind":"page","url":"http://example.org/p"}]`, "magnet:?xt=urn:btih:" + v1Hash, "demo examples: off, no entry of DEMO_EXAMPLES holds: the demo is DEMO_MAGNET"},
		{`[{"kind":"page","url":"http://example.org/p"}]`, "", "demo examples: off, no entry of DEMO_EXAMPLES holds: DEMO_MAGNET is empty too: no demo button"},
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
		if c.magnet != "" {
			args = append(args, "--"+DemoMagnetFlag, c.magnet)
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

// The demo's films are known by resource id, in lower case: DEMO_MAGNET's with
// both values, an example's by its torrent's infohash or its link's id.
func TestDemoFilms(t *testing.T) {
	const film, other = "tt9000641", "tt9000642"
	magnet := "magnet:?xt=urn:btih:" + strings.ToUpper(v1Hash) + "&dn=Demo"
	for _, c := range []struct {
		magnet, id, examples string
		want                 map[string]string
	}{
		{magnet, film, "", map[string]string{v1Hash: film}},
		{magnet, "", "", map[string]string{}},
		{"", film, "", map[string]string{}},
		{magnet, film, `[{"kind":"page","url":"https://example.org/p","hash":"` + strings.ToUpper(pageHash) + `","imdb":"` + other + `"},` +
			`{"kind":"file","url":"https://example.org/f.mp4","id":"` + linkID + `","imdb":"` + other + `"},` +
			`{"kind":"file","url":"https://example.org/g.mp4"}]`, map[string]string{v1Hash: film, pageHash: other, linkID: other}},
		{"", "", `[{"kind":"torrent","url":"` + v1Hash + `","imdb":"9000641"}]`, map[string]string{}},
	} {
		var got map[string]string
		app := cli.NewApp()
		app.Flags = RegisterFlags(nil)
		app.Action = func(ctx *cli.Context) { got = DemoFilms(ctx) }
		if err := app.Run([]string{"web-ui", "--" + DemoMagnetFlag, c.magnet, "--" + DemoIMDBIDFlag, c.id, "--" + DemoExamplesFlag, c.examples}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q, %q, %s: %v, want %v", c.magnet, c.id, c.examples, got, c.want)
		}
	}
}

// pageHash is the torrent behind the page examples here.
const (
	pageHash = "0123456789abcdef0123456789abcdef01234567"
	linkID   = "fedcba9876543210fedcba9876543210fedcba98"
)

// A resource is a demo example's -- no ads on its page, the example's credit,
// title and poster shown -- by its id alone, as the values give it: a torrent
// item's infohash (any case, any magnet form of it), the hash a page item
// carries, or any item's id (a link's resource id). Nothing else: not another
// torrent, not an address, not a hash on a file or a post item.
func TestDemoOf(t *testing.T) {
	const other = "89abcdef0123456789abcdef0123456789abcdef"
	ex := []DemoExample{
		{Kind: "torrent", URL: "magnet:?xt=urn:btih:" + strings.ToUpper(v1Hash) + "&dn=Demo", Credit: "Example · CC BY 3.0"},
		{Kind: "page", URL: "https://example.org/details/one", Hash: strings.ToUpper(pageHash)},
		{Kind: "file", URL: "https://example.org/" + other + ".mp4", Hash: other},
		{Kind: "post", Platform: "example", URL: "https://example.org/p/" + other, Hash: other, ID: strings.ToUpper(linkID)},
	}
	for id, want := range map[string]string{
		v1Hash:                            "torrent",
		strings.ToUpper(v1Hash):           "torrent",
		pageHash:                          "page",
		linkID:                            "post",
		other:                             "",
		"":                                "",
		"https://example.org/details/one": "",
	} {
		got := ""
		if e := DemoOf(ex, id); e != nil {
			got = e.Kind
		}
		if got != want {
			t.Errorf("%q: %q, want %q", id, got, want)
		}
	}
	if e := DemoOf(ex, v1Hash); e == nil || e.Credit != "Example · CC BY 3.0" {
		t.Errorf("the torrent's example %+v, want its credit", e)
	}
}
