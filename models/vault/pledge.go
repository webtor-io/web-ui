package vault

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/models"
)

type Pledge struct {
	tableName  struct{}  `pg:"vault.pledge"`
	PledgeID   uuid.UUID `pg:"pledge_id,pk,type:uuid,default:uuid_generate_v4()"`
	ResourceID string    `pg:"resource_id,notnull"`
	UserID     uuid.UUID `pg:"user_id,notnull,type:uuid"`
	Amount     float64   `pg:"amount,notnull,type:numeric"`
	Funded     bool      `pg:"funded,notnull,default:true"`
	FrozenAt   time.Time `pg:"frozen_at,notnull,default:now()"`
	CreatedAt  time.Time `pg:"created_at,notnull,default:now()"`
	UpdatedAt  time.Time `pg:"updated_at,notnull,default:now()"`

	User     *models.User `pg:"rel:has-one,fk:user_id"`
	Resource *Resource    `pg:"rel:has-one,fk:resource_id"`
}

// PledgeState is a pledge as the Vault page's status column draws it
// (views/vault/index.html): the library marks its rows and cards with it.
type PledgeState string

const (
	// PledgeSaved is every funded pledge whose resource is not loading:
	// "Saved", the Vault page's fallthrough.
	PledgeSaved PledgeState = "saved"
	// PledgeLoading is a funded pledge whose resource is on its way in.
	PledgeLoading PledgeState = "loading"
	// PledgeExpiring is a pledge that lost its backing (not funded).
	PledgeExpiring PledgeState = "expiring"
)

// State is the pledge's status, in the Vault page's order: not funded
// first, then a resource still loading, else saved. Resource must be
// loaded (Relation("Resource")); nil reads as not loading.
func (p *Pledge) State() PledgeState {
	switch {
	case !p.Funded:
		return PledgeExpiring
	case p.Resource.Loading():
		return PledgeLoading
	}
	return PledgeSaved
}

// GetUserPledgeStates is the state of each of the user's pledges, by
// resource (a user pledges a resource once: pledge_resource_user_unique).
func GetUserPledgeStates(ctx context.Context, db *pg.DB, userID uuid.UUID) (map[string]PledgeState, error) {
	pledges, err := GetUserPledgesWithResources(ctx, db, userID)
	if err != nil {
		return nil, err
	}
	states := make(map[string]PledgeState, len(pledges))
	for i := range pledges {
		states[pledges[i].ResourceID] = pledges[i].State()
	}
	return states, nil
}

// GetUserPledges returns all pledges for a specific user
func GetUserPledges(ctx context.Context, db *pg.DB, userID uuid.UUID) ([]Pledge, error) {
	var pledges []Pledge
	err := db.Model(&pledges).
		Context(ctx).
		Where("user_id = ?", userID).
		Order("created_at DESC").
		Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get user pledges")
	}
	return pledges, nil
}

// GetUserPledgesWithResources returns all pledges for a specific user with resource information
func GetUserPledgesWithResources(ctx context.Context, db *pg.DB, userID uuid.UUID) ([]Pledge, error) {
	var pledges []Pledge
	err := db.Model(&pledges).
		Context(ctx).
		Relation("Resource").
		Where("pledge.user_id = ?", userID).
		Order("pledge.created_at DESC").
		Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get user pledges with resources")
	}
	return pledges, nil
}

// GetUserPledgesOrderedByCreation returns all pledges for a specific user ordered by creation time ascending
func GetUserPledgesOrderedByCreation(ctx context.Context, db pg.DBI, userID uuid.UUID) ([]Pledge, error) {
	var pledges []Pledge
	err := db.Model(&pledges).
		Context(ctx).
		Where("user_id = ?", userID).
		Order("created_at ASC").
		Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get user pledges ordered by creation")
	}
	return pledges, nil
}

// GetFundedPledgerIDs returns the users of a resource's funded pledges,
// earliest pledge first.
func GetFundedPledgerIDs(ctx context.Context, db pg.DBI, resourceID string) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := db.Model((*Pledge)(nil)).
		Context(ctx).
		Column("user_id").
		Where("resource_id = ? AND funded = true", resourceID).
		Order("created_at ASC").
		Select(&ids)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get funded pledgers")
	}
	return ids, nil
}

// GetPledgerIDs returns the users of all of a resource's pledges, funded or
// not, earliest pledge first.
func GetPledgerIDs(ctx context.Context, db pg.DBI, resourceID string) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := db.Model((*Pledge)(nil)).
		Context(ctx).
		Column("user_id").
		Where("resource_id = ?", resourceID).
		Order("created_at ASC").
		Select(&ids)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get pledgers")
	}
	return ids, nil
}

// GetResourcePledges returns all pledges for a specific resource
func GetResourcePledges(ctx context.Context, db *pg.DB, resourceID string) ([]Pledge, error) {
	var pledges []Pledge
	err := db.Model(&pledges).
		Context(ctx).
		Where("resource_id = ?", resourceID).
		Order("created_at DESC").
		Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get resource pledges")
	}
	return pledges, nil
}

// GetResourcePledgesWithUsers returns all pledges for a specific resource with user information
func GetResourcePledgesWithUsers(ctx context.Context, db *pg.DB, resourceID string) ([]Pledge, error) {
	var pledges []Pledge
	err := db.Model(&pledges).
		Context(ctx).
		Relation("User").
		Where("pledge.resource_id = ?", resourceID).
		Order("pledge.created_at DESC").
		Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get resource pledges with users")
	}
	return pledges, nil
}

// GetUserResourcePledge returns a pledge for a specific user and resource
func GetUserResourcePledge(ctx context.Context, db *pg.DB, userID uuid.UUID, resourceID string) (*Pledge, error) {
	pledge := &Pledge{}
	err := db.Model(pledge).
		Context(ctx).
		Where("user_id = ? AND resource_id = ?", userID, resourceID).
		Select()
	if err != nil {
		if errors.Is(err, pg.ErrNoRows) {
			return nil, nil
		}
		return nil, errors.Wrap(err, "failed to get user resource pledge")
	}
	return pledge, nil
}

// UpdatePledgeFunded updates the funded status of a pledge
func UpdatePledgeFunded(ctx context.Context, db pg.DBI, pledgeID uuid.UUID, funded bool) error {
	_, err := db.Model(&Pledge{}).
		Context(ctx).
		Set("funded = ?", funded).
		Where("pledge_id = ?", pledgeID).
		Update()
	if err != nil {
		return errors.Wrap(err, "failed to update pledge funded status")
	}
	return nil
}

// DeletePledge deletes a pledge and says whether there was one.
func DeletePledge(ctx context.Context, db pg.DBI, pledgeID uuid.UUID) (bool, error) {
	res, err := db.Model(&Pledge{}).
		Context(ctx).
		Where("pledge_id = ?", pledgeID).
		Delete()
	if err != nil {
		return false, errors.Wrap(err, "failed to delete pledge")
	}
	return res.RowsAffected() > 0, nil
}

// DeleteUnfundedPledge deletes the user's pledge on a resource if it has lost
// its points, and logs their return as the removal of a pledge does. A funded
// one stays.
func DeleteUnfundedPledge(ctx context.Context, tx *pg.Tx, userID uuid.UUID, resourceID string) error {
	_, err := tx.ExecContext(ctx, `
		WITH gone AS (
			DELETE FROM vault.pledge WHERE user_id = ? AND resource_id = ? AND NOT funded
			RETURNING user_id, resource_id, amount)
		INSERT INTO vault.tx_log (user_id, resource_id, balance, op_type)
		SELECT user_id, resource_id, amount, ? FROM gone`, userID, resourceID, OpTypeClaim)
	return errors.Wrap(err, "failed to delete unfunded pledge")
}
