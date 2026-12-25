package models

import (
	"context"
	"fmt"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
)

// RewardKind is what is tried free.
//
// Stored as a smallint; this is the dictionary. The numbers are those of the
// terms in the claims (claims-provider, enum TrialKind) and are never reused or
// renumbered.
type RewardKind int16

const (
	RewardVault   RewardKind = 1 // keeps one torrent in the Vault
	RewardFilm    RewardKind = 2 // plays one file of a torrent
	RewardStremio RewardKind = 3 // plays one title in Stremio
)

// String is the kind's name in logs, events and the data export.
func (k RewardKind) String() string {
	switch k {
	case RewardVault:
		return "vault"
	case RewardFilm:
		return "film"
	case RewardStremio:
		return "stremio"
	}
	return fmt.Sprintf("kind(%d)", int16(k))
}

// Reward is a paid feature an account uses free for a few days, on one content.
// It keeps the terms it was started on.
type Reward struct {
	tableName struct{} `pg:"reward"`

	RewardID   uuid.UUID  `pg:"reward_id,pk,type:uuid,default:uuid_generate_v4()"`
	UserID     uuid.UUID  `pg:"user_id,type:uuid"`
	Kind       RewardKind `pg:"kind"`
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
func GetKindRewards(ctx context.Context, db pg.DBI, userID uuid.UUID, emailNorm string, kind RewardKind) ([]Reward, error) {
	var rs []Reward
	err := db.ModelContext(ctx, &rs).
		Where("kind = ?", kind).
		Where("user_id = ? OR email_norm = ?", userID, emailNorm).
		Order("started_at").
		Select()
	return rs, errors.Wrap(err, "failed to get rewards of a kind")
}

// MoveReward puts the reward on another content while it was started after
// since; false when it was not, or is gone. Of two moves at once the last stays.
func MoveReward(ctx context.Context, db pg.DBI, rewardID uuid.UUID, contentID string, since time.Time) (bool, error) {
	res, err := db.ExecContext(ctx, `UPDATE public.reward SET content_id = ? WHERE reward_id = ? AND started_at > ?`, contentID, rewardID, since)
	if err != nil {
		return false, errors.Wrap(err, "failed to move reward")
	}
	return res.RowsAffected() > 0, nil
}
