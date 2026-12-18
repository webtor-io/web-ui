package scripts

import (
	"errors"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
)

// Keys recorded at acf12dea (before the HEVC passthrough declaration
// existed) for the fixtures in job_key_fixture_test.go, with the clock
// pinned to jobKeyAt. A start that declares nothing must keep the job id it
// had: a changed id splits the render cache and the dedup of a visitor's
// repeated starts for nothing.
const (
	goldenActionID = "a95e9c41040c89d71060c5bf48691c676bc86080"
	goldenEmbedKey = "7febc81e2317163fdc90871f25ab39db96056fb1"
)

func pinClock(t *testing.T) {
	t.Helper()
	actionClock = func() time.Time { return jobKeyAt }
	t.Cleanup(func() { actionClock = time.Now })
}

func actionID(vsud *models.VideoStreamUserData, vaultKey string) string {
	_, id := Action(nil, nil, nil, nil, nil, nil, nil, nil, jobKeyContext(), "08ada5a7a6183aae1e09d831df6748d566095a10", "item-1", "stream-video", &models.StreamSettings{}, nil, vsud, WarmupSettings{}, GraceSettings{}, false, false, "", "", nil, vaultKey)
	return id
}

func embedKey(t *testing.T, decl models.DecodeRequest) string {
	t.Helper()
	_, hash, err := Embed(nil, nil, jobKeyContext(), nil, nil, nil, jobKeyEmbedSettings(), "", nil, WarmupSettings{}, decl)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestActionIDWithoutDeclarationIsUnchanged(t *testing.T) {
	pinClock(t)
	if got := actionID(jobKeyVSUD(), ""); got != goldenActionID {
		t.Errorf("job id %s, want %s (acf12dea)", got, goldenActionID)
	}
}

func TestEmbedKeyWithoutDeclarationIsUnchanged(t *testing.T) {
	pinClock(t)
	if got := embedKey(t, models.DecodeRequest{}); got != goldenEmbedKey {
		t.Errorf("embed key %s, want %s (acf12dea)", got, goldenEmbedKey)
	}
}

// Two browsers of one visitor that declare differently never share a
// render, and a restart after a failed passthrough is a start of its own.
// A declaration of audio tokens only is one too: its session's audio may be
// 5.1 or Dolby, which a browser that declared nothing must not be served.
func TestJobKeysFollowTheDeclaration(t *testing.T) {
	pinClock(t)
	reqs := []models.DecodeRequest{
		{},
		{Decode: "hevc8,hevc10"},
		{Decode: "hevc8,hevc10,hevc8-2160,hevc10-2160,hdr-pq"},
		{Decode: "unknown"},
		{FallbackReason: "decode_error", FallbackClass: "hevc10"},
		{FallbackReason: "user", FallbackClass: "unknown"},
		{Decode: "aac51"},
		{Decode: "aac51,ac3,ec3"},
		{Decode: "hevc8,hevc10,aac51"},
	}
	actions, embeds := map[string]int{}, map[string]int{}
	for i, r := range reqs {
		v := jobKeyVSUD()
		v.DecodeRequest = r
		id := actionID(v, "")
		if j, ok := actions[id]; ok {
			t.Errorf("action: requests %d and %d share the id %s", j, i, id)
		}
		actions[id] = i
		k := embedKey(t, r)
		if j, ok := embeds[k]; ok {
			t.Errorf("embed: requests %d and %d share the key %s", j, i, k)
		}
		embeds[k] = i
	}
}

// A click after saving to Vault is not served the render from before the
// save (owner 14.12): rest-api exports the copy's ~v URLs from then on. Not
// in Vault keeps the id it had; a failed read is an id of its own, neither
// stored nor not; the first hour and 5 s after the save (rest-api's "no copy"
// answer lives an hour, vaultCopiesNegTTL) is never replayed.
func TestActionIDFollowsVault(t *testing.T) {
	pinClock(t)
	v := jobKeyVSUD()
	key := func(res *vaultModels.Resource, err error) string { return actionID(v, VaultKey(res, err, jobKeyAt)) }
	at := func(d time.Duration) *time.Time { x := jobKeyAt.Add(-d); return &x }

	none := key(nil, nil)
	if none != goldenActionID {
		t.Errorf("not in Vault: id %s, want %s (acf12dea)", none, goldenActionID)
	}
	if got := key(&vaultModels.Resource{Funded: true}, nil); got != none {
		t.Errorf("funded, not stored yet: id %s, want the one without Vault", got)
	}
	stored := key(&vaultModels.Resource{Funded: true, Vaulted: true, VaultedAt: at(24 * time.Hour)}, nil)
	if stored == none {
		t.Error("stored and not stored share an id")
	}
	if got := key(&vaultModels.Resource{Vaulted: true}, nil); got != stored {
		t.Errorf("stored without a date: id %s, want the stored one", got)
	}
	failed := key(nil, errors.New("read failed"))
	if failed == "" || failed == stored || failed == none {
		t.Errorf("failed read: id %q, want one of its own (stored %s, none %s)", failed, stored, none)
	}
	// Literal terms, not vaultSettle: the window is rest-api's, and a change to
	// the constant must fail here. 36 s is past the 30 s answer's window.
	for _, d := range []time.Duration{time.Second, 36 * time.Second, 3604 * time.Second} {
		fresh := &vaultModels.Resource{Vaulted: true, VaultedAt: at(d)}
		a, b := key(fresh, nil), key(fresh, nil)
		if a == b || a == stored || a == none {
			t.Errorf("stored %s ago: ids %s, %s, want two of their own (stored %s)", d, a, b, stored)
		}
	}
	if got := key(&vaultModels.Resource{Vaulted: true, VaultedAt: at(3605 * time.Second)}, nil); got != stored {
		t.Errorf("stored 3605s ago: id %s, want the stored one", got)
	}
}
