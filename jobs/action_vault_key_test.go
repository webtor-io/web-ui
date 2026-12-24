package j

import (
	"context"
	"testing"

	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/web"
)

// storedRun answers every start with an empty stored log: the job replays it
// and the script, whose services are nil here, never runs.
type storedRun struct{ job.NilStorage }

func (*storedRun) Sub(context.Context, string, string) (chan job.LogItem, error) {
	c := make(chan job.LogItem)
	close(c)
	return c, nil
}

// A start's job id carries what Vault says of the resource (vaultKey): stored
// is an id of its own, a failed read VaultKey's "unknown", and an instance
// without Vault, like a resource Vault does not keep, the id it had. The ids
// are taken a moment apart on the real clock: a ten-minute bucket rolling
// between two of them would fail the test once.
func TestActionIDFollowsVaultRead(t *testing.T) {
	const h = copyID // the one fakeVault answers for
	c := &web.Context{Lang: "en", ApiClaims: &api.Claims{SessionID: "sess-1"}}
	vsud := models.NewVideoStreamUserData(h, "item-1", &models.StreamSettings{})
	start := func(v vaultReads) string {
		s := &Jobs{q: job.NewQueues(&storedRun{}), i18n: &i18n.Service{}, vault: v}
		j, err := s.Action(c, h, "item-1", "stream-video", &models.StreamSettings{}, false, vsud, false, "", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	want := func(vaultKey string) string {
		_, id := scripts.Action(nil, nil, nil, nil, nil, nil, nil, nil, c, h, "item-1", "stream-video", &models.StreamSettings{}, nil, vsud, scripts.WarmupSettings{}, scripts.GraceSettings{}, false, false, "", "", nil, vaultKey)
		return id
	}

	none := start(nil)
	if none != want("") {
		t.Errorf("without Vault: id %s, want %s (no Vault part)", none, want(""))
	}
	if got := start(&fakeVault{}); got != none {
		t.Errorf("not in Vault: id %s, want the one without Vault %s", got, none)
	}
	stored := start(&fakeVault{res: &vaultModels.Resource{Vaulted: true}})
	if stored == none || stored != want("/vault/") {
		t.Errorf("stored: id %s, want %s (/vault/), not the one without Vault %s", stored, want("/vault/"), none)
	}
	if got := start(&fakeVault{fail: "GetResource"}); got != want("/vault-unknown/") {
		t.Errorf("failed read: id %s, want %s (/vault-unknown/)", got, want("/vault-unknown/"))
	}
}
