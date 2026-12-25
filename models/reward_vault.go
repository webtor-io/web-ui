package models

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
)

// StampVaultRewardEnds gives the vault rewards without a date theirs, once the
// copy is in the Vault: the reward's own days from the resource's vaulted_at.
// It returns how many it dated.
func StampVaultRewardEnds(ctx context.Context, db pg.DBI) (int, error) {
	res, err := db.ExecContext(ctx, `
		UPDATE public.reward rw SET ends_at = r.vaulted_at + make_interval(days => rw.days)
		FROM vault.resource r
		WHERE rw.kind = ? AND rw.ends_at IS NULL
			AND r.resource_id = rw.resource_id AND r.vaulted`, RewardVault)
	if err != nil {
		return 0, errors.Wrap(err, "failed to stamp vault reward ends")
	}
	return res.RowsAffected(), nil
}

// DeletePendingVaultReward deletes the user's vault reward on a resource, if it
// has no date, and says whether it did: the account can take one again.
func DeletePendingVaultReward(ctx context.Context, db pg.DBI, userID uuid.UUID, resourceID string) (bool, error) {
	res, err := db.ExecContext(ctx, `
		DELETE FROM public.reward
		WHERE user_id = ? AND kind = ? AND resource_id = ? AND ends_at IS NULL`, userID, RewardVault, resourceID)
	if err != nil {
		return false, errors.Wrap(err, "failed to delete pending vault reward")
	}
	return res.RowsAffected() > 0, nil
}

// DeleteVaultRewardsWithoutPledge deletes the vault rewards that have no date
// and no pledge, and returns them. A reward and its pledge are written together,
// so such a one has lost its copy and would wait for it for ever. Their
// ResourceID is set: a ban, which clears it, sets the date.
func DeleteVaultRewardsWithoutPledge(ctx context.Context, db pg.DBI) ([]Reward, error) {
	var rs []Reward
	_, err := db.QueryContext(ctx, &rs, `
		DELETE FROM public.reward rw
		WHERE rw.kind = ? AND rw.ends_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM vault.pledge p WHERE p.user_id = rw.user_id AND p.resource_id = rw.resource_id)
		RETURNING rw.*`, RewardVault)
	return rs, errors.Wrap(err, "failed to delete vault rewards without a pledge")
}

// GetOverfundedVaultRewardUsers returns the users, each once, who have a vault
// reward that is over with its pledge still funded, and whose balance does not
// cover their funded pledges: a recalculation has something to defund. An
// unlimited balance (total NULL) covers everything.
func GetOverfundedVaultRewardUsers(ctx context.Context, db pg.DBI) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	_, err := db.QueryContext(ctx, &ids, `
		SELECT DISTINCT rw.user_id FROM public.reward rw
		JOIN vault.pledge p ON p.user_id = rw.user_id AND p.resource_id = rw.resource_id AND p.funded
		JOIN vault.user_vp vp ON vp.user_id = rw.user_id
		WHERE rw.kind = ? AND rw.ends_at <= now()
			AND vp.total < (SELECT sum(q.amount) FROM vault.pledge q WHERE q.user_id = rw.user_id AND q.funded)`, RewardVault)
	return ids, errors.Wrap(err, "failed to get overfunded vault reward users")
}

// GetVaultRewardsOf returns the vault rewards taken for these resources, the
// finished included, whose pledge is still there.
func GetVaultRewardsOf(ctx context.Context, db pg.DBI, resourceIDs []string) ([]Reward, error) {
	if len(resourceIDs) == 0 {
		return nil, nil
	}
	var rs []Reward
	_, err := db.QueryContext(ctx, &rs, `
		SELECT rw.* FROM public.reward rw
		JOIN vault.pledge p ON p.user_id = rw.user_id AND p.resource_id = rw.resource_id AND p.created_at = rw.started_at
		WHERE rw.kind = ? AND rw.resource_id IN (?)`, RewardVault, pg.In(resourceIDs))
	return rs, errors.Wrap(err, "failed to get vault rewards of resources")
}

// GetVaultRewardsEnding returns the vault rewards whose days end after from and
// not after to, with their pledge and their copy still there. The pledge is
// written with the reward: a later one on the torrent is not the trial's.
func GetVaultRewardsEnding(ctx context.Context, db pg.DBI, from, to time.Time) ([]Reward, error) {
	var rs []Reward
	_, err := db.QueryContext(ctx, &rs, `
		SELECT rw.* FROM public.reward rw
		JOIN vault.pledge p ON p.user_id = rw.user_id AND p.resource_id = rw.resource_id AND p.created_at = rw.started_at
		JOIN vault.resource r ON r.resource_id = rw.resource_id AND r.vaulted
		WHERE rw.kind = ? AND rw.ends_at > ? AND rw.ends_at <= ?`, RewardVault, from, to)
	return rs, errors.Wrap(err, "failed to get ending vault rewards")
}
