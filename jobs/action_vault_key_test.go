package j

import (
	"context"
	"errors"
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
	const h = "0123456789abcdef0123456789abcdef01234567"
	c := &web.Context{Lang: "en", ApiClaims: &api.Claims{SessionID: "sess-1"}}
	vsud := models.NewVideoStreamUserData(h, "item-1", &models.StreamSettings{})
	start := func(read func(context.Context, string) (*vaultModels.Resource, error)) string {
		s := &Jobs{q: job.NewQueues(&storedRun{}), i18n: &i18n.Service{}, vaultRead: read}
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
	answer := func(res *vaultModels.Resource, err error) func(context.Context, string) (*vaultModels.Resource, error) {
		return func(_ context.Context, id string) (*vaultModels.Resource, error) {
			if id != h {
				t.Errorf("Vault read for %q, want the resource %q", id, h)
			}
			return res, err
		}
	}

	none := start(nil)
	if none != want("") {
		t.Errorf("without Vault: id %s, want %s (no Vault part)", none, want(""))
	}
	if got := start(answer(nil, nil)); got != none {
		t.Errorf("not in Vault: id %s, want the one without Vault %s", got, none)
	}
	stored := start(answer(&vaultModels.Resource{Vaulted: true}, nil))
	if stored == none || stored != want("/vault/") {
		t.Errorf("stored: id %s, want %s (/vault/), not the one without Vault %s", stored, want("/vault/"), none)
	}
	if got := start(answer(nil, errors.New("read failed"))); got != want("/vault-unknown/") {
		t.Errorf("failed read: id %s, want %s (/vault-unknown/)", got, want("/vault-unknown/"))
	}
}
