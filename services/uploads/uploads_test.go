package uploads

import (
	"context"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/api"
)

func TestPredicates(t *testing.T) {
	const (
		kind0 = "9c5db5752b7c0123456789abcdef0123456789ab"
		kind1 = "9c5db5752b7c1123456789abcdef0123456789ab"
		kindF = "9c5db5752b7cf123456789abcdef0123456789ab"
	)
	for _, c := range []struct {
		id          string
		home, owned bool
	}{
		{kind0, true, true},
		{kind1, true, false},
		{kindF, true, false},
		{strings.ToUpper(kind0), false, false},
		{strings.ToUpper(kind1), false, false},
		{strings.ToUpper(kindF), false, false},
		{"9c5db5752b7cA123456789abcdef0123456789ab", false, false},
		{"9c5db5752b7c/../x", false, false},
		{"9c5db5752b7c0123456789abcdef0123456789a", false, false},
		{"0123456789abcdef0123456789abcdef01234567", false, false},
	} {
		if home, owned := HomeHosted(c.id), Owned(c.id); home != c.home || owned != c.owned {
			t.Errorf("%q: HomeHosted %v, Owned %v; want %v, %v", c.id, home, owned, c.home, c.owned)
		}
	}
}

// rest-api's answer keys the rows of the upload, so Grant takes only an ID
// of kind 0 for a new upload, the asked one for "add", and a token (К8).
func TestGrantChecksTheAnswer(t *testing.T) {
	const (
		x = "9c5db5752b7c0123456789abcdef0123456789ab"
		y = "9c5db5752b7c0fedcba9876543210fedcba98765"
	)
	var answer atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/internal/uploads/token" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, answer.Load().(string))
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	c := cliContext(t, "--upload-url=https://up.example.invalid", "--webtor-secret=test", "--webtor-key=k",
		"--rapidapi-host=", "--rapidapi-key=", "--webtor-rest-api-host=127.0.0.1", "--webtor-rest-api-port="+u.Port())
	s := New(c, nil, api.New(c, srv.Client()))
	for _, tc := range []struct {
		name, id, up, answer string
		ok                   bool
	}{
		{"new", "", "new", `{"id":"` + x + `","token":"t"}`, true},
		{"add", x, "add", `{"id":"` + x + `","token":"t"}`, true},
		{"new, kind 1", "", "new", `{"id":"9c5db5752b7c1123456789abcdef0123456789ab","token":"t"}`, false},
		{"new, an infohash", "", "new", `{"id":"0123456789abcdef0123456789abcdef01234567","token":"t"}`, false},
		{"new, upper case", "", "new", `{"id":"9C5DB5752B7C0123456789ABCDEF0123456789AB","token":"t"}`, false},
		{"add, another upload", x, "add", `{"id":"` + y + `","token":"t"}`, false},
		{"no token", "", "new", `{"id":"` + x + `","token":""}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer.Store(tc.answer)
			g, err := s.Grant(context.Background(), &api.Claims{Uid: strings.Repeat("a", 40)}, tc.id, tc.up, 7, 10, 3, time.Now().Add(TokenTTL))
			if tc.ok {
				want := Grant{ID: x, URL: "https://up.example.invalid/" + x, Token: "t", APIKey: "k", Cap: 10, Used: 3}
				if err != nil || g == nil || *g != want {
					t.Errorf("%+v, %v; want %+v", g, err, want)
				}
				return
			}
			if g != nil || err == nil || err.Error() != "upload token: rest-api answered no usable token" {
				t.Errorf("%+v, %v; want no grant and the error", g, err)
			}
		})
	}
}

func cliContext(t *testing.T, args ...string) *cli.Context {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, fl := range RegisterFlags(api.RegisterFlags(nil)) {
		fl.Apply(fs)
	}
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return cli.NewContext(cli.NewApp(), fs, nil)
}

// Every flag is given, empty ones too: the environment must not decide.
func TestEnabled(t *testing.T) {
	hook := logtest.NewGlobal()
	for _, c := range []struct {
		name string
		args []string
		on   bool
		line string
	}{
		{"configured", []string{"--upload-url=https://up.example.invalid", "--webtor-secret=test", "--webtor-key=k", "--rapidapi-host=", "--rapidapi-key="},
			true, "uploads: on"},
		{"no address", []string{"--upload-url=", "--webtor-secret=test", "--webtor-key=k", "--rapidapi-host=", "--rapidapi-key="},
			false, "uploads: off, UPLOAD_URL is not set"},
		{"no secret", []string{"--upload-url=https://up.example.invalid", "--webtor-secret=", "--webtor-key=k", "--rapidapi-host=", "--rapidapi-key="},
			false, "uploads: off, WEBTOR_API_SECRET is not set"},
		{"RapidAPI", []string{"--upload-url=https://up.example.invalid", "--webtor-secret=test", "--webtor-key=k", "--rapidapi-host=rapid.example.invalid", "--rapidapi-key=r"},
			false, "uploads: off, private resources are not available through RapidAPI"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := cliContext(t, c.args...)
			hook.Reset()
			if got := Enabled(ctx); got != c.on {
				t.Errorf("Enabled %v, want %v", got, c.on)
			}
			if s := New(ctx, nil, nil); (s != nil) != c.on {
				t.Errorf("New %v, want a service %v", s, c.on)
			}
			if len(hook.Entries) != 1 || hook.LastEntry().Message != c.line {
				t.Errorf("log %v, want one line %q", hook.AllEntries(), c.line)
			}
		})
	}
}
