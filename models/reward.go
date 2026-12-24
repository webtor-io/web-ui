package models

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
)

// RewardKind is what a reward of the kind gives (migration 88). Enabled off
// stops new ones; the started run to their end.
type RewardKind struct {
	tableName struct{} `pg:"reward_kind"`

	Kind    string `pg:"kind,pk"`
	Enabled bool   `pg:"enabled,use_zero"`
	Days    int    `pg:"days"`
	MaxGB   *int   `pg:"max_gb"` // the largest torrent; nil when the kind takes none
}

// Reward is a paid feature an account uses free for a few days, once per
// account and per address.
type Reward struct {
	tableName struct{} `pg:"reward"`

	RewardID   uuid.UUID  `pg:"reward_id,pk,type:uuid,default:uuid_generate_v4()"`
	UserID     uuid.UUID  `pg:"user_id,type:uuid"`
	Kind       string     `pg:"kind"`
	ResourceID *string    `pg:"resource_id"`
	StartedAt  time.Time  `pg:"started_at,default:now()"`
	EndsAt     *time.Time `pg:"ends_at"` // nil: started, its days do not run yet
	EmailNorm  string     `pg:"email_norm"`
	NxBucket   *int       `pg:"nx_bucket"` // nil: the browser had no next-steps bucket
}

// ErrRewardTaken: this account or this address had a reward of the kind.
var ErrRewardTaken = errors.New("reward already taken")

// CreateReward writes r and fills its RewardID and, when zero, StartedAt. In
// a transaction ErrRewardTaken has aborted it, like any failed statement.
func CreateReward(ctx context.Context, db pg.DBI, r *Reward) error {
	_, err := db.ModelContext(ctx, r).Insert()
	if isUniqueViolation(err) {
		return ErrRewardTaken
	}
	return errors.Wrap(err, "failed to create reward")
}

// GetUserRewards returns the user's rewards, the finished included, by kind.
func GetUserRewards(ctx context.Context, db pg.DBI, userID uuid.UUID) ([]Reward, error) {
	var rs []Reward
	err := db.ModelContext(ctx, &rs).Where("user_id = ?", userID).Order("kind").Select()
	return rs, errors.Wrap(err, "failed to get user rewards")
}

// GetRewardKinds returns every kind, by name.
func GetRewardKinds(ctx context.Context, db pg.DBI) ([]RewardKind, error) {
	var ks []RewardKind
	err := db.ModelContext(ctx, &ks).Order("kind").Select()
	return ks, errors.Wrap(err, "failed to get reward kinds")
}

// RewardKindsTakenByEmail returns the kinds any account took with this
// normalized address, by name.
func RewardKindsTakenByEmail(ctx context.Context, db pg.DBI, emailNorm string) ([]string, error) {
	var kinds []string
	err := db.ModelContext(ctx, (*Reward)(nil)).Column("kind").Where("email_norm = ?", emailNorm).Order("kind").Select(&kinds)
	return kinds, errors.Wrap(err, "failed to get reward kinds taken by email")
}
