package vault

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/helpers"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
)

// VaultSaved is what a gift recipient has saved in Vault, for the line that
// says what goes once the gift ends (partials/gift/vault_saved.html).
type VaultSaved struct {
	Count       int
	Bytes       int64
	DeleteAfter time.Duration // VAULT_RESOURCE_EXPIRE_PERIOD
}

// Size is Bytes for people: "12 GB", with a no-break space.
func (v *VaultSaved) Size() string { return helpers.Bytes(uint64(v.Bytes)) }

// Days is DeleteAfter in days, rounded up.
func (v *VaultSaved) Days() int {
	const day = 24 * time.Hour
	return int((v.DeleteAfter + day - 1) / day)
}

// SavedOf counts the pledges whose resource goes without them, a point a GiB
// (as required_vp is counted); nil when none does. A resource other members
// fund in full stays (defundPledge expires one only below RequiredVP), before
// the gift's end, while this pledge is funded, and after it, once it is not.
func SavedOf(pledges []vaultModels.Pledge, deleteAfter time.Duration) *VaultSaved {
	s := &VaultSaved{DeleteAfter: deleteAfter}
	var vp float64
	for i := range pledges {
		p := &pledges[i]
		if p.Resource == nil {
			continue
		}
		others := p.Resource.FundedVP
		if p.Funded {
			others -= p.Amount
		}
		if others >= p.Resource.RequiredVP {
			continue
		}
		s.Count++
		vp += p.Amount
	}
	if s.Count == 0 {
		return nil
	}
	s.Bytes = int64(vp * (1 << 30))
	return s
}

// LoadSaved reads the user's pledges and nothing else: unlike GetUserStats it
// does not write the balance first. For the end strip and the letter.
func LoadSaved(ctx context.Context, db *pg.DB, userID uuid.UUID, deleteAfter time.Duration) (*VaultSaved, error) {
	pledges, err := vaultModels.GetUserPledgesWithResources(ctx, db, userID)
	if err != nil {
		return nil, err
	}
	return SavedOf(pledges, deleteAfter), nil
}
