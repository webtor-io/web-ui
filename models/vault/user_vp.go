package vault

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/models"
)

type UserVP struct {
	tableName struct{}  `pg:"vault.user_vp"`
	UserID    uuid.UUID `pg:"user_id,pk,type:uuid"`
	Total     *float64  `pg:"total,type:numeric"`
	CreatedAt time.Time `pg:"created_at,notnull,default:now()"`
	UpdatedAt time.Time `pg:"updated_at,notnull,default:now()"`

	User *models.User `pg:"rel:has-one,fk:user_id"`
}

// GetUserVPsWithPledges returns the balances, with their users, of everyone
// who holds at least one pledge, funded or not -- the accounts whose balance
// keeps content in the Vault, and those whose pledges a higher balance would
// fund again.
func GetUserVPsWithPledges(ctx context.Context, db *pg.DB) ([]UserVP, error) {
	var vps []UserVP
	err := db.Model(&vps).
		Context(ctx).
		Relation("User").
		Where("EXISTS (SELECT 1 FROM vault.pledge p WHERE p.user_id = user_vp.user_id)").
		Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get user vault points with pledges")
	}
	return vps, nil
}

// GetUserVP returns user vault points
func GetUserVP(ctx context.Context, db *pg.DB, userID uuid.UUID) (*UserVP, error) {
	vp := &UserVP{}
	err := db.Model(vp).
		Context(ctx).
		Where("user_id = ?", userID).
		Select()
	if err != nil {
		if errors.Is(err, pg.ErrNoRows) {
			return nil, nil
		}
		return nil, errors.Wrap(err, "failed to get user vault points")
	}
	return vp, nil
}

// LockUserVP reads the user's balance and holds its row until the transaction
// ends (on a plain connection the lock ends with the query).
func LockUserVP(ctx context.Context, db pg.DBI, userID uuid.UUID) (*UserVP, error) {
	vp := &UserVP{}
	err := db.ModelContext(ctx, vp).
		Where("user_id = ?", userID).
		For("UPDATE").
		Select()
	if errors.Is(err, pg.ErrNoRows) {
		return nil, errors.New("user vault points not found")
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to lock user vault points")
	}
	return vp, nil
}
