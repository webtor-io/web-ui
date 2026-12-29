package vault

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
)

type Resource struct {
	tableName  struct{}   `pg:"vault.resource"`
	ResourceID string     `pg:"resource_id,pk"`
	RequiredVP float64    `pg:"required_vp,notnull,type:numeric"`
	FundedVP   float64    `pg:"funded_vp,notnull,type:numeric"`
	Funded     bool       `pg:"funded,notnull,default:false"`
	Vaulted    bool       `pg:"vaulted,notnull,default:false"`
	FundedAt   *time.Time `pg:"funded_at"`
	VaultedAt  *time.Time `pg:"vaulted_at"`
	Expired    bool       `pg:"expired,notnull,default:false"`
	ExpiredAt  *time.Time `pg:"expired_at"`
	Name       string     `pg:"name,notnull"`
	CreatedAt  time.Time  `pg:"created_at,notnull,default:now()"`
	UpdatedAt  time.Time  `pg:"updated_at,notnull,default:now()"`
}

// Loading reports whether the resource is funded and on its way into the
// vault: neither vaulted nor expired yet. False for nil. The Vault page's
// live progress (handlers/vault buildPledgeDisplay) and a library row's
// Vault mark (Pledge.State) ask it alike.
func (r *Resource) Loading() bool {
	return r != nil && r.Funded && !r.Vaulted && !r.Expired
}

// GetResource returns a resource by ID
func GetResource(ctx context.Context, db *pg.DB, resourceID string) (*Resource, error) {
	resource := &Resource{}
	err := db.Model(resource).
		Context(ctx).
		Where("resource_id = ?", resourceID).
		Select()
	if err != nil {
		if errors.Is(err, pg.ErrNoRows) {
			return nil, nil
		}
		return nil, errors.Wrap(err, "failed to get resource")
	}
	return resource, nil
}

// LockResource reads the resource and holds its row until the transaction ends.
func LockResource(ctx context.Context, tx *pg.Tx, resourceID string) (*Resource, error) {
	resource := &Resource{}
	err := tx.ModelContext(ctx, resource).Where("resource_id = ?", resourceID).For("UPDATE").Select()
	return resource, errors.Wrap(err, "failed to lock resource")
}

// CreateResource creates a resource, or returns the row somebody else's click,
// or the user's own second one, made meanwhile.
func CreateResource(ctx context.Context, db *pg.DB, resourceID string, requiredVP float64, torrentName string) (*Resource, error) {
	resource := &Resource{
		ResourceID: resourceID,
		RequiredVP: requiredVP,
		FundedVP:   0,
		Funded:     false,
		Vaulted:    false,
		Expired:    false,
		Name:       torrentName,
	}

	res, err := db.Model(resource).
		Context(ctx).
		OnConflict("DO NOTHING").
		Insert()
	if err == nil && res.RowsAffected() == 0 {
		err = db.Model(resource).Context(ctx).WherePK().Select()
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to create resource")
	}
	return resource, nil
}

// RecountResourceFundedVP sets a resource's funded_vp to the sum of its funded
// pledges and says whether that covers required_vp. Every change of a pledge
// calls it, in the same transaction and after the change (an account deletion,
// which takes the pledges along, waits for RepairFunding). It counts and never
// adds or subtracts: a pledge that had lost its points was subtracted again
// when it was removed, and that expired a copy another member paid for.
//
// The row is locked by a statement of its own, so that the count sees what the
// transactions it waited for have committed. NO KEY, as a pledge just inserted
// holds a key-share lock on the row through its foreign key: with a plain FOR
// UPDATE two such transactions would wait for each other.
func RecountResourceFundedVP(ctx context.Context, tx *pg.Tx, resourceID string) (fundedVP float64, covered bool, err error) {
	_, err = tx.ExecOneContext(ctx, `SELECT 1 FROM vault.resource WHERE resource_id = ? FOR NO KEY UPDATE`, resourceID)
	if err != nil {
		return 0, false, errors.Wrap(err, "failed to lock resource")
	}
	_, err = tx.QueryOneContext(ctx, pg.Scan(&fundedVP, &covered), `
		UPDATE vault.resource
		SET funded_vp = (SELECT coalesce(sum(amount), 0) FROM vault.pledge WHERE resource_id = ?0 AND funded)
		WHERE resource_id = ?0
		RETURNING funded_vp, funded_vp >= required_vp`, resourceID)
	if err != nil {
		return 0, false, errors.Wrap(err, "failed to recount resource funded VP")
	}
	return fundedVP, covered, nil
}

// RepairFunding recounts the resources whose row disagrees with their funded
// pledges, takes the expired mark off those the pledges cover, and returns the
// ids. Two things part them: an account deletion takes its pledges along
// without a recount, and the arithmetic RecountResourceFundedVP replaced, which
// left copies marked for deletion with a member still paying. Resources with no
// funded pledge are not its business: they expire, or are ghosts.
func RepairFunding(ctx context.Context, db *pg.DB) ([]string, error) {
	var ids []string
	_, err := db.QueryContext(ctx, &ids, `
		SELECT r.resource_id
		FROM vault.resource r
		JOIN (SELECT resource_id, sum(amount) AS funded FROM vault.pledge WHERE funded GROUP BY resource_id) p USING (resource_id)
		WHERE r.funded_vp <> p.funded OR (r.expired AND p.funded >= r.required_vp)
		ORDER BY r.resource_id`)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get resources to recount")
	}
	for _, id := range ids {
		err = db.RunInTransaction(ctx, func(tx *pg.Tx) error {
			_, covered, err := RecountResourceFundedVP(ctx, tx, id)
			if err != nil || !covered {
				return err
			}
			// funded_at anew, as when points come back.
			_, err = tx.ExecContext(ctx, `
				UPDATE vault.resource
				SET expired = false, expired_at = NULL, funded = true, funded_at = now()
				WHERE resource_id = ? AND expired`, id)
			return errors.Wrap(err, "failed to take the expired mark off")
		})
		if err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// MarkResourceVaulted marks a resource as vaulted
func MarkResourceVaulted(ctx context.Context, db *pg.DB, resourceID string) error {
	now := time.Now()
	_, err := db.Model(&Resource{}).
		Context(ctx).
		Set("vaulted = true").
		Set("vaulted_at = ?", now).
		Where("resource_id = ?", resourceID).
		Update()
	if err != nil {
		return errors.Wrap(err, "failed to mark resource as vaulted")
	}
	return nil
}

// UpdateResourceVaulted updates the vaulted status and timestamp for a resource
func UpdateResourceVaulted(ctx context.Context, db pg.DBI, resourceID string) error {
	_, err := db.Model(&Resource{}).
		Context(ctx).
		Set("vaulted = ?", true).
		Set("vaulted_at = ?", time.Now()).
		Where("resource_id = ?", resourceID).Update()
	if err != nil {
		return errors.Wrap(err, "failed to update resource vaulted status")
	}
	return nil
}

// MarkResourceNotVaulted takes the mark back: the Vault has no copy any more.
func MarkResourceNotVaulted(ctx context.Context, db pg.DBI, resourceID string) error {
	_, err := db.Model(&Resource{}).
		Context(ctx).
		Set("vaulted = false").
		Set("vaulted_at = NULL").
		Where("resource_id = ?", resourceID).
		Update()
	if err != nil {
		return errors.Wrap(err, "failed to mark resource as not vaulted")
	}
	return nil
}

// MarkResourceUnexpiredAndFunded marks a resource as not expired and funded
func MarkResourceUnexpiredAndFunded(ctx context.Context, db pg.DBI, resourceID string) error {
	now := time.Now()
	_, err := db.Model(&Resource{}).
		Context(ctx).
		Set("expired = false").
		Set("expired_at = NULL").
		Set("funded = true").
		Set("funded_at = ?", now).
		Where("resource_id = ?", resourceID).
		Update()
	if err != nil {
		return errors.Wrap(err, "failed to mark resource as unexpired")
	}
	return nil
}

// MarkResourceExpiredAndUnfunded marks a resource as expired and unfunded
func MarkResourceExpiredAndUnfunded(ctx context.Context, db pg.DBI, resourceID string) error {
	now := time.Now()
	_, err := db.Model(&Resource{}).
		Context(ctx).
		Set("expired = true").
		Set("expired_at = ?", now).
		Set("funded_at = NULL").
		Set("funded = false").
		Where("resource_id = ?", resourceID).
		Update()
	if err != nil {
		return errors.Wrap(err, "failed to mark resource as expired and unfunded")
	}
	return nil
}

// EndFreeCopy deletes the user's pledge on the resource if it has lost its
// funding and, when no pledge is left there, dates the expiry to endsAt: that
// is what GetExpiredResources knows the end of a trial copy by.
func EndFreeCopy(ctx context.Context, tx *pg.Tx, userID uuid.UUID, resourceID string, endsAt time.Time) error {
	if err := DeleteUnfundedPledge(ctx, tx, userID, resourceID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE vault.resource r SET expired_at = ?
		WHERE r.resource_id = ? AND r.expired
			AND NOT EXISTS (SELECT 1 FROM vault.pledge p WHERE p.resource_id = r.resource_id)`, endsAt, resourceID)
	return errors.Wrap(err, "failed to date the end of a free copy")
}

// GetExpiredResources returns resources that should be reaped based on expiration and transfer timeout periods.
// Resources without any pledges (abandoned) expire after abandonedExpirePeriod (1 day by default).
// Resources with unfunded pledges expire after expirePeriod (7 days by default).
// A trial copy nobody pledges for goes at the end of its days.
func GetExpiredResources(ctx context.Context, db *pg.DB, expirePeriod time.Duration, abandonedExpirePeriod time.Duration, transferTimeoutPeriod time.Duration) ([]Resource, error) {
	var resources []Resource
	now := time.Now()
	expireThreshold := now.Add(-expirePeriod)
	abandonedThreshold := now.Add(-abandonedExpirePeriod)
	transferThreshold := now.Add(-transferTimeoutPeriod)

	err := db.Model(&resources).
		Context(ctx).
		WhereGroup(func(q *pg.Query) (*pg.Query, error) {
			// Expired resources with pledges still attached (unfunded) — wait full expire period
			q = q.WhereOr("expired_at IS NOT NULL AND expired_at < ? AND EXISTS (SELECT 1 FROM vault.pledge WHERE pledge.resource_id = resource.resource_id)", expireThreshold).
				// Expired resources with no pledges (abandoned) — expire faster
				WhereOr("expired_at IS NOT NULL AND expired_at < ? AND NOT EXISTS (SELECT 1 FROM vault.pledge WHERE pledge.resource_id = resource.resource_id)", abandonedThreshold).
				// A trial copy whose days are over, its pledge ended with them or
				// removed before: at once, for as long as the row is there. One
				// removed after somebody's trial had ended is an abandoned one.
				WhereOr(`expired_at IS NOT NULL
					AND NOT EXISTS (SELECT 1 FROM vault.pledge WHERE pledge.resource_id = resource.resource_id)
					AND EXISTS (SELECT 1 FROM public.reward rw WHERE rw.kind = ? AND rw.resource_id = resource.resource_id
						AND rw.ends_at <= now() AND rw.ends_at >= resource.expired_at)`, models.RewardVault).
				// Transfer timeout — resource funded but never vaulted
				WhereOr("funded_at IS NOT NULL AND funded_at < ? AND vaulted = false", transferThreshold)
			return q, nil
		}).
		Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get expired resources")
	}
	return resources, nil
}

// GetGhostResources returns resources where funded_vp > 0 but no funded pledges exist.
// This happens when a user account is deleted — CASCADE removes pledges but resource
// retains its funded state.
func GetGhostResources(ctx context.Context, db *pg.DB) ([]Resource, error) {
	var resources []Resource
	err := db.Model(&resources).
		Context(ctx).
		Where("funded_vp > 0").
		Where("NOT EXISTS (SELECT 1 FROM vault.pledge WHERE pledge.resource_id = resource.resource_id AND pledge.funded = true)").
		Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get ghost resources")
	}
	return resources, nil
}

// DeleteResource deletes a resource
func DeleteResource(ctx context.Context, db pg.DBI, resourceID string) error {
	_, err := db.Model(&Resource{}).
		Context(ctx).
		Where("resource_id = ?", resourceID).
		Delete()
	if err != nil {
		return errors.Wrap(err, "failed to delete resource")
	}
	return nil
}

// GetVaultedResourceIDs returns which of the given resources are fully in the
// Vault -- the batch form of GetResource(...).Vaulted.
func GetVaultedResourceIDs(ctx context.Context, db *pg.DB, resourceIDs []string) ([]string, error) {
	var out []string
	if len(resourceIDs) == 0 {
		return out, nil
	}
	err := db.Model((*Resource)(nil)).
		Context(ctx).
		Column("resource_id").
		Where("resource_id IN (?)", pg.In(resourceIDs)).
		Where("vaulted = ?", true).
		Select(&out)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get vaulted resources")
	}
	return out, nil
}
