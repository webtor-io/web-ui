package vault

import (
	"net/http"
	"testing"

	"github.com/pkg/errors"

	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

// A refused pledge says why in the modal: no record of the user's own, a
// server that does not serve private torrents, or too few points.
func TestPledgeErrKeys(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{errors.Wrap(vault.ErrPrivateNoRecord, "pledge refused"), "error.vault_private_no_record"},
		{errors.Wrap(vault.ErrInsufficientVP, "pledge refused"), "vault.noPoints"},
		{&api.PrivateError{Status: http.StatusForbidden, Code: api.CodePrivateUnavailable}, "error.private.unavailable"},
		{errors.Wrap(vault.ErrLinkNoVault, "pledge"), "link.vaultOff"},
		{errors.Wrap(vault.ErrLinkInsecure, "pledge"), "link.vaultInsecure"},
		{errors.Wrap(reward.ErrUnavailable, "pledge"), "vault.reward.unavailable"},
		// Said as any other refusal: the finished copy is somebody else's.
		{errors.Wrap(vault.ErrRewardStored, "pledge"), "vault.reward.unavailable"},
		{errors.Wrap(vault.ErrRewardTooBig, "pledge"), "vault.reward.tooBig"},
	} {
		if got := web.ClassifyError(pledgeErr(c.err)); got != c.want {
			t.Errorf("ClassifyError(pledgeErr(%v)) = %q, want %q", c.err, got, c.want)
		}
	}
}
