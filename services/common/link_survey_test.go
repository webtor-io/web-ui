package common

import (
	"flag"
	"fmt"
	"strings"
	"testing"

	"github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
)

func testSurvey(t *testing.T, secret string) *LinkSurvey {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--" + LinkSurveySecretFlag + "=" + secret}); err != nil {
		t.Fatal(err)
	}
	return NewLinkSurvey(cli.NewContext(cli.NewApp(), fs, nil))
}

func TestLinkSurveySaysAtStart(t *testing.T) {
	hook := test.NewGlobal()
	if testSurvey(t, "") != nil || testSurvey(t, "k") == nil {
		t.Fatal("on/off does not follow LINK_SURVEY_SECRET")
	}
	var got []string
	for _, e := range hook.AllEntries() {
		got = append(got, e.Message)
	}
	if want := "link survey: off, LINK_SURVEY_SECRET is not set|link survey: on"; strings.Join(got, "|") != want {
		t.Errorf("start lines %q, want %q", got, want)
	}
}

func TestLinkSurveyFields(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef01234567"
	hook := test.NewGlobal()
	s := testSurvey(t, "k")
	for _, c := range []struct {
		query, scheme, path string
		hex40               bool
	}{
		{"https://example.org/", "https", "root", false},
		{"https://example.org", "https", "root", false},
		{"https://example.org/t/123-name", "https", "page", false},
		{"https://example.org/view.php?id=1", "https", "page", false},
		{"http://example.org/dl/a.torrent", "http", "torrent_file", false},
		{"HTTPS://example.org/v/clip.MKV?x=1", "https", "media_ext", false},
		{"https://example.org/f/a.zip", "https", "other", false},
		{"example.org/t/123", "none", "page", false},
		{"www.example.org/a.torrent", "none", "torrent_file", false},
		{"https://example.org/dl/" + h + "/a.torrent", "https", "torrent_file", true},
	} {
		hook.Reset()
		if !s.Log("form", " "+c.query+"\n", "a:198.51.100.7", true, false) {
			t.Errorf("%q not surveyed", c.query)
			continue
		}
		e := hook.LastEntry()
		d := e.Data
		if e.Message != "link survey" || d["surface"] != "form" || d["scheme"] != c.scheme || d["path"] != c.path ||
			d["hex40"] != c.hex40 || d["signed_in"] != true || d["accepted"] != false || d["query_len"] != len(c.query)+2 {
			t.Errorf("%q: %s %v", c.query, e.Message, d)
		}
		if m, _ := d["url_mac"].(string); len(m) != 32 {
			t.Errorf("%q: url_mac %q", c.query, m)
		}
	}
	for _, q := range []string{"Big Buck Bunny 2008", "Sintel.mkv", "magnet:?xt=urn:btih:" + h,
		"udp://tracker.invalid:6969/announce", "Sintel https://example.org/t/1"} {
		if s.Log("form", q, "v", false, false) {
			t.Errorf("%q surveyed: not a web link", q)
		}
	}
	var off *LinkSurvey
	if off.Log("form", "https://example.org/t/1", "v", false, false) {
		t.Error("an off survey logged")
	}
}

func TestLinkSurveyMacs(t *testing.T) {
	hook := test.NewGlobal()
	mac := func(s *LinkSurvey, q, v string) (string, string) {
		s.Log("form", q, v, false, false)
		d := hook.LastEntry().Data
		return d["url_mac"].(string), d["visitor_mac"].(string)
	}
	s := testSurvey(t, "k")
	u1, v1 := mac(s, "HTTPS://Example.ORG:443/a#frag", "a:198.51.100.7")
	if u2, v2 := mac(s, "https://example.org/a", "a:198.51.100.7"); u1 != u2 || v1 != v2 {
		t.Error("the same place and visitor hash apart")
	}
	for _, other := range []string{"https://example.org/A", "http://example.org/a", "https://example.org/a?b=1"} {
		if u, _ := mac(s, other, "x"); u == u1 {
			t.Errorf("%q hashes as https://example.org/a", other)
		}
	}
	if _, v := mac(s, "https://example.org/a", "a:198.51.100.8"); v == v1 {
		t.Error("two visitors hash alike")
	}
	if u, _ := mac(testSurvey(t, "k2"), "https://example.org/a", "x"); u == u1 {
		t.Error("the secret does not key the mac")
	}
}

func TestLinkSurveyKeepsNoAddress(t *testing.T) {
	hook := test.NewGlobal()
	testSurvey(t, "k").Log("form", "https://user:pw@tracker.invalid/dl/KEY0123/a.torrent?passkey=SECRET0", "a:198.51.100.7", false, false)
	e := hook.LastEntry()
	out := e.Message + fmt.Sprint(e.Data)
	for _, w := range []string{"tracker.invalid", "KEY0123", "SECRET0", "user", "pw@", "198.51.100.7"} {
		if strings.Contains(out, w) {
			t.Errorf("the line keeps %q: %s", w, out)
		}
	}
}
