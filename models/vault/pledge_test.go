package vault

import "testing"

// A pledge's state is the Vault page's status column (views/vault/index.html):
// not funded is Expiring whatever its resource; a funded pledge on a resource
// still on its way in is Loading; every other funded pledge is Saved, a
// resource not loaded (nil) included.
func TestPledgeState(t *testing.T) {
	for _, c := range []struct {
		name   string
		funded bool
		res    *Resource
		want   PledgeState
	}{
		{"not funded, resource loading", false, &Resource{Funded: true}, PledgeExpiring},
		{"not funded, resource vaulted", false, &Resource{Funded: true, Vaulted: true}, PledgeExpiring},
		{"not funded, no resource", false, nil, PledgeExpiring},
		{"funded, resource loading", true, &Resource{Funded: true}, PledgeLoading},
		{"funded, resource vaulted", true, &Resource{Funded: true, Vaulted: true}, PledgeSaved},
		{"funded, resource expired", true, &Resource{Funded: true, Expired: true}, PledgeSaved},
		{"funded, resource not funded yet", true, &Resource{}, PledgeSaved},
		{"funded, no resource", true, nil, PledgeSaved},
	} {
		p := &Pledge{Funded: c.funded, Resource: c.res}
		if got := p.State(); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
