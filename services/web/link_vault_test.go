package web

import (
	"flag"
	"testing"

	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/vault"
)

// linkVaultEnabled (the link pledge slot, ToS 12.5) needs Vault as well as
// LINK_VAULT: the flag without Vault changes nothing (url-import Э3).
func TestLinkVaultEnabledNeedsVault(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--" + common.LinkVaultFlag}, false},
		{[]string{"--vault-service-host=vault"}, false},
		{[]string{"--" + common.LinkVaultFlag, "--vault-service-host=vault"}, true},
	} {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		for _, f := range vault.RegisterApiFlags(common.RegisterFlags(nil)) {
			f.Apply(fs)
		}
		if err := fs.Parse(c.args); err != nil {
			t.Fatal(err)
		}
		if got := NewHelper(cli.NewContext(cli.NewApp(), fs, nil), nil, nil).LinkVaultEnabled(); got != c.want {
			t.Errorf("%q: linkVaultEnabled %v, want %v", c.args, got, c.want)
		}
	}
}
