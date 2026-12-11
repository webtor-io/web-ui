package vault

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

	"github.com/pkg/errors"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/common"
)

// One rule for a link's Vault copy (url-import Э3): https first, then a
// clip's strong validator; the site's key of each refusal.
func TestLinkRefusal(t *testing.T) {
	for _, c := range []struct {
		name string
		l    *api.ResourceLink
		want error
		key  string
	}{
		{"no link field", nil, ErrLinkNoVault, "link.vaultOff"},
		{"https file", &api.ResourceLink{Kind: "direct", Secure: true}, nil, ""},
		{"http file", &api.ResourceLink{Kind: "direct", Strong: true}, ErrLinkInsecure, "link.vaultInsecure"},
		{"strong clip", &api.ResourceLink{Kind: api.LinkKindClip, Secure: true, Strong: true}, nil, ""},
		{"clip without a strong validator", &api.ResourceLink{Kind: api.LinkKindClip, Secure: true}, ErrLinkClipNoCopy, "link.vaultClipNoCopy"},
		{"http clip without a strong validator", &api.ResourceLink{Kind: api.LinkKindClip}, ErrLinkInsecure, "link.vaultInsecure"},
	} {
		err := LinkRefusal(c.l)
		if err != c.want || LinkRefusalKey(errors.Wrap(err, "pledge")) != c.key {
			t.Errorf("%s: %v (key %q), want %v (key %q)", c.name, err, LinkRefusalKey(err), c.want, c.key)
		}
	}
}

// The link rule of a pledge, before Vault's database (pg is nil here):
// LINK_VAULT, the ID's case, rest-api's answer and its link field.
func TestGetOrCreateResourceRefusesLinks(t *testing.T) {
	const (
		plain   = "a71016d62482fedcba9876543210fedcba987654" // read over http
		clip    = "a71016d62482a5939f139a2e6119b74b34ee2998" // a clip without a strong validator
		bare    = "a71016d624820000000000000000000000000000" // rest-api without the link field
		unknown = "a71016d624820123456789abcdef0123456789ab" // rest-api 404
	)
	answers := map[string]string{
		plain: `{"id":"` + plain + `","name":"b.mp4","size":2147483648,"link":{"kind":"direct","host":"files.example.org","secure":false,"strong":true}}`,
		clip:  `{"id":"` + clip + `","name":"c.mp4","size":1048576,"link":{"kind":"clip","host":"posts.example.org","secure":true,"strong":false}}`,
		bare:  `{"id":"` + bare + `","name":"d.mp4","size":1048576}`,
	}
	for _, c := range []struct {
		name  string
		on    bool
		id    string
		want  error
		calls int32
	}{
		{"LINK_VAULT off", false, plain, ErrLinkNoVault, 0},
		{"upper case", true, strings.ToUpper(plain), ErrResourceNotFound, 0},
		{"rest-api 404", true, unknown, ErrResourceNotFound, 1},
		{"no link field", true, bare, ErrLinkNoVault, 1},
		{"http", true, plain, ErrLinkInsecure, 1},
		{"clip without a strong validator", true, clip, ErrLinkClipNoCopy, 1},
	} {
		calls := &atomic.Int32{}
		_, err := linkRuleVault(t, c.on, answers, calls).GetOrCreateResource(context.Background(), nil, &api.Claims{}, c.id)
		if !errors.Is(err, c.want) || calls.Load() != c.calls {
			t.Errorf("%s: %v after %d rest-api calls, want %v after %d", c.name, err, calls.Load(), c.want, c.calls)
		}
	}
}

// LINK_VAULT without Vault: New is nil, and says at start that the flag
// changes nothing.
func TestNewSaysLinkVaultWithoutVault(t *testing.T) {
	hook := test.NewGlobal()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range RegisterFlags(RegisterApiFlags([]cli.Flag{cli.BoolFlag{Name: common.LinkVaultFlag}})) {
		f.Apply(fs)
	}
	_ = fs.Parse([]string{"--" + common.LinkVaultFlag})
	c := cli.NewContext(cli.NewApp(), fs, nil)
	if v := New(c, NewApi(c, http.DefaultClient), nil, http.DefaultClient, nil, nil); v != nil {
		t.Fatal("Vault without VAULT_SERVICE_HOST")
	}
	if e := hook.LastEntry(); e == nil || e.Message != "link vault: off, LINK_VAULT is set but Vault is not configured" {
		t.Errorf("start line %v", e)
	}
}

// linkRuleVault is Vault as New makes it, LINK_VAULT on or off, against a
// rest-api that answers the IDs of answers and 404 to any other. Vault's own
// API is never called before the link rule.
func linkRuleVault(t *testing.T, on bool, answers map[string]string, calls *atomic.Int32) *Vault {
	t.Helper()
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, ok := answers[strings.TrimPrefix(r.URL.Path, "/resource/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(rest.Close)
	ru, _ := url.Parse(rest.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range append(RegisterFlags(RegisterApiFlags(api.RegisterFlags(nil))), cli.BoolFlag{Name: common.LinkVaultFlag}) {
		f.Apply(fs)
	}
	args := []string{"--webtor-rest-api-host=" + ru.Hostname(), "--webtor-rest-api-port=" + ru.Port(),
		"--use-internal-torrent-http-proxy=false", "--webtor-secret=test", "--webtor-key=k",
		"--rapidapi-host=", "--rapidapi-key=", "--vault-service-host=127.0.0.1", "--vault-service-port=1"}
	if on {
		args = append(args, "--"+common.LinkVaultFlag)
	}
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	return New(c, NewApi(c, http.DefaultClient), nil, http.DefaultClient, nil, api.New(c, http.DefaultClient))
}
