package support

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/urfave/cli"
	proto "github.com/webtor-io/abuse-store/proto"
	"github.com/webtor-io/torrent-store/links"

	"github.com/webtor-io/web-ui/services/api"
)

const supportLinkID = "a71016d624820123456789abcdef0123456789ab"

// linkRestAPI is an Api on a stand-in rest-api that answers the link's
// resource with status (with the link field on 200) and counts every request.
func linkRestAPI(t *testing.T, status int) (*api.Api, *int) {
	t.Helper()
	return linkRestAPIBody(t, status, `{"id":"`+supportLinkID+`","name":"b.mp4","size":734003200,"files_count":1,"private":false,`+
		`"link":{"kind":"direct","host":"files.example.org","fp":"`+strings.Repeat("ab", 32)+`","fph":"`+strings.Repeat("cd", 32)+`","secure":true,"strong":true}}`)
}

// linkRestAPIBody is linkRestAPI answering body on 200.
func linkRestAPIBody(t *testing.T, status int, body string) (*api.Api, *int) {
	t.Helper()
	asked := new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked++
		if r.URL.Path != "/resource/"+supportLinkID {
			t.Errorf("unexpected %v %v", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(body))
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--webtor-secret=test", "--rapidapi-host="}); err != nil {
		t.Fatal(err)
	}
	return api.New(cli.NewContext(cli.NewApp(), fs, nil), srv.Client()), asked
}

// A complaint naming a link's ID bans it with its host's fingerprint, never
// the bare one (§5.3). abuse-store keeps a fingerprint on the primary hash
// only, so the link's ID goes first; rest-api failing does not hold the ban.
// Only copyright and intimate image ask for it: abuse-store drops a public
// CSAM report's fingerprint, and the other causes ban nothing.
func TestSupportLinkIDCarriesItsHostFingerprint(t *testing.T) {
	fph, _ := hex.DecodeString(strings.Repeat("cd", 32))
	cause := func(c proto.PushRequest_Cause) string { return strconv.Itoa(int(c)) }
	for _, c := range []struct {
		name, cause, ih string
		rest            int
		primary         string
		extras          []string
		fp              []byte
		asked           int
	}{
		{"torrent first, the link goes first", "0", hashA + " https://webtor.io/" + supportLinkID, 200, supportLinkID, []string{hashA}, fph, 1},
		{"rest-api failing: the ID alone", "0", supportLinkID, 500, supportLinkID, nil, nil, 1},
		{"a torrent: nothing asked", "0", hashA, 200, hashA, nil, nil, 0},
		{"intimate image", cause(proto.PushRequest_INTIMATE_IMAGE), supportLinkID, 200, supportLinkID, nil, fph, 1},
		{"csam: nothing asked", cause(proto.PushRequest_CSAM_REPORT), supportLinkID, 200, supportLinkID, nil, nil, 0},
		{"site error: nothing asked", cause(proto.PushRequest_APP_ERROR), supportLinkID, 200, supportLinkID, nil, nil, 0},
		{"question: nothing asked", cause(proto.PushRequest_QUESTION), supportLinkID, 200, supportLinkID, nil, nil, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, asked := linkRestAPI(t, c.rest)
			as := &fakeAbuseStore{got: make(chan *proto.PushRequest, 1)}
			r := newSupportRouterAPI(t, as, a)
			if w := postSupport(r, withReporter(url.Values{"cause": {c.cause}, "infohash": {c.ih}})); w.Code != 200 {
				t.Fatalf("got %d %q", w.Code, w.Body.String())
			}
			pr := <-as.got
			if pr.GetInfohash() != c.primary || !slices.Equal(pr.GetExtraInfohashes(), c.extras) || !bytes.Equal(pr.GetFingerprint(), c.fp) {
				t.Errorf("pushed %q + %q fp %x, want %q + %q fp %x", pr.GetInfohash(), pr.GetExtraInfohashes(), pr.GetFingerprint(), c.primary, c.extras, c.fp)
			}
			if *asked != c.asked {
				t.Errorf("rest-api asked %d times, want %d", *asked, c.asked)
			}
		})
	}
}

// A fingerprint abuse-store would drop (not 32 bytes) or none at all is not
// pushed: the ban goes by the ID alone.
func TestLinkFingerprintIsThirtyTwoBytes(t *testing.T) {
	head := `{"id":"` + supportLinkID + `","name":"b.mp4","size":1,"files_count":1`
	for name, body := range map[string]string{
		"no link field": head + `}`,
		"short fph":     head + `,"link":{"kind":"direct","host":"files.example.org","fph":"` + strings.Repeat("cd", 16) + `"}}`,
		// 32 bytes decode before the error.
		"fph not hex": head + `,"link":{"kind":"direct","host":"files.example.org","fph":"` + strings.Repeat("cd", 32) + `zz"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			a, _ := linkRestAPIBody(t, http.StatusOK, body)
			if fp := (&Handler{api: a}).linkFingerprint(context.Background(), supportLinkID); fp != nil {
				t.Errorf("fingerprint %x, want none", fp)
			}
		})
	}
}

// A complaint by a source address bans nothing: it goes to support as a
// letter with the address's source key, for the operator to find its
// versions (W2-7), and the address itself never leaves web-ui (§11). The
// letter keeps the cause the reporter chose and what the form collected for
// it. An address with a 40-hex token in it is a complaint by that hash, as
// before.
func TestSupportComplaintBySourceAddress(t *testing.T) {
	sk := links.SourceKey("https://files.example.org/a/b.mp4")
	// §3.1. A mismatch is a seam with the links-store plan: do not fix the
	// formula here.
	if want := fmt.Sprintf("%x", sha1.Sum([]byte("u1\x00https://files.example.org/a/b.mp4"))); sk != want {
		t.Fatalf("source key %s, want %s", sk, want)
	}
	statements := "\nReporter: Example Studio\nGood faith: true\nAuthorized: true"
	// The reporter's text goes last, under its own header: a "Source key:"
	// typed into it cannot stand before the real one.
	described := "\n\nDescription (from the reporter):\nmine"
	for _, c := range []struct {
		name, cause, ih string
		wantCause       proto.PushRequest_Cause
		desc            string
	}{
		{"copyright", "0", "https://FILES.example.org/a/b.mp4", proto.PushRequest_QUESTION,
			"Source key: " + sk + "\nCause: ILLEGAL_CONTENT" + statements + described},
		{"intimate image: the name, no statements", strconv.Itoa(int(proto.PushRequest_INTIMATE_IMAGE)), "https://files.example.org/a/b.mp4", proto.PushRequest_QUESTION,
			"Source key: " + sk + "\nCause: INTIMATE_IMAGE\nReporter: Example Studio" + described},
		{"csam", strconv.Itoa(int(proto.PushRequest_CSAM_REPORT)), "https://files.example.org/a/b.mp4", proto.PushRequest_CSAM_REPORT,
			"Source key: " + sk + "\nCause: CSAM_REPORT" + described},
		{"a signed address: no source key", "0", "https://files.example.org/a/b.mp4?X-Amz-Signature=SECRET0", proto.PushRequest_QUESTION,
			"Cause: ILLEGAL_CONTENT" + statements + described},
	} {
		t.Run(c.name, func(t *testing.T) {
			as := &fakeAbuseStore{got: make(chan *proto.PushRequest, 1)}
			r := newSupportRouter(t, as)
			w := postSupport(r, withReporter(url.Values{"cause": {c.cause}, "infohash": {c.ih}, "description": {"mine"}}))
			if w.Code != http.StatusOK || w.Body.String() != "[success][link]" {
				t.Fatalf("got %d %q, want 200 [success][link]", w.Code, w.Body.String())
			}
			pr := <-as.got
			if pr.GetCause() != c.wantCause || pr.GetDescription() != c.desc {
				t.Errorf("pushed cause %v description %q, want %v %q", pr.GetCause(), pr.GetDescription(), c.wantCause, c.desc)
			}
			if pr.GetInfohash() != "" || len(pr.GetExtraInfohashes()) != 0 || len(pr.GetFingerprint()) != 0 {
				t.Errorf("pushed %q + %q fp %x, want no hash and no fingerprint", pr.GetInfohash(), pr.GetExtraInfohashes(), pr.GetFingerprint())
			}
			for _, f := range []string{pr.GetSubject(), pr.GetWork(), pr.GetFilename(), pr.GetDescription(), pr.GetReporterName(), pr.GetEmail()} {
				if l := strings.ToLower(f); strings.Contains(l, "files.example.org") || strings.Contains(l, "secret0") {
					t.Errorf("pushed the address: %q", f)
				}
			}
		})
	}
	// A question or a site error that names an address is no complaint: the
	// success page keeps its usual text.
	for _, c := range []proto.PushRequest_Cause{proto.PushRequest_QUESTION, proto.PushRequest_APP_ERROR, proto.PushRequest_MALWARE} {
		t.Run(c.String()+": the usual success text", func(t *testing.T) {
			as := &fakeAbuseStore{got: make(chan *proto.PushRequest, 1)}
			r := newSupportRouter(t, as)
			w := postSupport(r, withReporter(url.Values{"cause": {strconv.Itoa(int(c))}, "infohash": {"https://files.example.org/a/b.mp4"}}))
			if w.Code != http.StatusOK || w.Body.String() != "[success]" {
				t.Fatalf("got %d %q, want 200 [success]", w.Code, w.Body.String())
			}
			<-as.got
		})
	}
	t.Run("an address with a hash in it", func(t *testing.T) {
		as := &fakeAbuseStore{got: make(chan *proto.PushRequest, 1)}
		r := newSupportRouter(t, as)
		w := postSupport(r, withReporter(url.Values{"cause": {"0"}, "infohash": {"https://cdn.example.org/" + hashA + "/a.mkv"}}))
		if w.Code != http.StatusOK || w.Body.String() != "[success]" {
			t.Fatalf("got %d %q, want 200 [success]", w.Code, w.Body.String())
		}
		if pr := <-as.got; pr.GetInfohash() != hashA {
			t.Errorf("pushed %q, want %q", pr.GetInfohash(), hashA)
		}
	})
	t.Run("words after an address: no address, the hash is asked for", func(t *testing.T) {
		as := &fakeAbuseStore{got: make(chan *proto.PushRequest, 1)}
		r := newSupportRouter(t, as)
		w := postSupport(r, withReporter(url.Values{"cause": {"0"}, "infohash": {"https://files.example.org/a/b.mp4 and more"}}))
		if w.Code != http.StatusBadRequest || w.Body.String() != "[form][err=error.support_infohash_required]" || len(as.got) != 0 {
			t.Fatalf("got %d %q, %d pushed; want 400, the hash asked for, nothing pushed", w.Code, w.Body.String(), len(as.got))
		}
	})
}

// The browser checks the infohash field against its pattern before the
// server sees it: an address must pass as well as a hash or a magnet.
func TestSupportFieldPatternTakesAnAddress(t *testing.T) {
	b, err := os.ReadFile("../../templates/views/support/form.html")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`pattern="([^"]*)"`).FindSubmatch(b)
	if m == nil {
		t.Fatal("no pattern in the form")
	}
	// An HTML pattern matches the whole value.
	re := regexp.MustCompile(`^(?:` + string(m[1]) + `)$`)
	for in, want := range map[string]bool{
		hashA:                               true,
		"magnet:?xt=urn:btih:" + hashA:      true,
		"https://files.example.org/a/b.mp4": true,
		"see description":                   false,
	} {
		if got := re.MatchString(in); got != want {
			t.Errorf("pattern takes %q: %v, want %v", in, got, want)
		}
	}
}
