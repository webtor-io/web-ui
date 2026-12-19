package vault

import (
	"testing"
	"time"

	vaultModels "github.com/webtor-io/web-ui/models/vault"
)

// What a gift recipient has saved: pledges with a resource, their points as
// bytes (1 VP = 1 GiB), the deletion delay in whole days rounded up.
func TestSavedOf(t *testing.T) {
	week := 7 * 24 * time.Hour
	if got := SavedOf(nil, week); got != nil {
		t.Errorf("no pledges: %+v, want nil", got)
	}
	if got := SavedOf([]vaultModels.Pledge{{Amount: 1}}, week); got != nil {
		t.Errorf("no pledge with a resource: %+v, want nil", got)
	}
	got := SavedOf([]vaultModels.Pledge{
		{Amount: 2.5, Resource: &vaultModels.Resource{}},
		{Amount: 9.5, Resource: &vaultModels.Resource{}},
		{Amount: 4},
	}, week)
	if got == nil {
		t.Fatal("nil, want two saved")
	}
	if got.Count != 2 || got.Bytes != 12<<30 || got.DeleteAfter != week {
		t.Errorf("%+v, want 2, 12 GiB, a week", got)
	}
	if s := got.Size(); s != "12 GB" {
		t.Errorf("Size %q, want 12 GB", s)
	}
	if d := got.Days(); d != 7 {
		t.Errorf("Days %d, want 7", d)
	}
	if d := (&VaultSaved{DeleteAfter: 36 * time.Hour}).Days(); d != 2 {
		t.Errorf("36 h: Days %d, want 2", d)
	}
}
