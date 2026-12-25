package models

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
)

// Reward is a paid feature an account uses free for a few days, on one content.
// It keeps the terms it was started on.
type Reward struct {
	tableName struct{} `pg:"reward"`

	RewardID   uuid.UUID  `pg:"reward_id,pk,type:uuid,default:uuid_generate_v4()"`
	UserID     uuid.UUID  `pg:"user_id,type:uuid"`
	Kind       string     `pg:"kind"`
	ResourceID *string    `pg:"resource_id"`
	ContentID  *string    `pg:"content_id"` // the file or the title it is on; nil when the torrent says it all
	StartedAt  time.Time  `pg:"started_at,default:now()"`
	EndsAt     *time.Time `pg:"ends_at"` // nil: started, its days do not run yet
	Days       int        `pg:"days"`
	Rate       *uint64    `pg:"rate"` // Mbit/s; nil: the kind does not change the speed
	EmailNorm  string     `pg:"email_norm"`
	NxBucket   *int       `pg:"nx_bucket"` // nil: the browser had no next-steps bucket
}

// CreateReward writes r and fills its RewardID and, when zero, StartedAt. Days
// has to be set: a zero goes as DEFAULT, and the database refuses it.
func CreateReward(ctx context.Context, db pg.DBI, r *Reward) error {
	_, err := db.ModelContext(ctx, r).Insert()
	return errors.Wrap(err, "failed to create reward")
}

// GetUserRewards returns the user's rewards, the finished included, by kind,
// oldest first.
func GetUserRewards(ctx context.Context, db pg.DBI, userID uuid.UUID) ([]Reward, error) {
	var rs []Reward
	err := db.ModelContext(ctx, &rs).Where("user_id = ?", userID).Order("kind", "started_at").Select()
	return rs, errors.Wrap(err, "failed to get user rewards")
}

// GetKindRewards returns the rewards of the kind this account took, and any
// account with this normalized address: one that is both is there once.
func GetKindRewards(ctx context.Context, db pg.DBI, userID uuid.UUID, emailNorm, kind string) ([]Reward, error) {
	var rs []Reward
	err := db.ModelContext(ctx, &rs).
		Where("kind = ?", kind).
		Where("user_id = ? OR email_norm = ?", userID, emailNorm).
		Order("started_at").
		Select()
	return rs, errors.Wrap(err, "failed to get rewards of a kind")
}
