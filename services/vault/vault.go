package vault

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/torrent-store/links"
	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/uploads"
)

const (
	VaultPledgeFreezePeriodFlag            = "vault-pledge-freeze-period"
	VaultResourceExpirePeriodFlag          = "vault-resource-expire-period"
	VaultResourceAbandonedExpirePeriodFlag = "vault-resource-abandoned-expire-period"
	VaultResourceTransferTimeoutPeriodFlag = "vault-resource-transfer-timeout-period"
)

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f,
		cli.DurationFlag{
			Name:   VaultPledgeFreezePeriodFlag,
			Usage:  "vault pledge freeze period",
			Value:  24 * time.Hour,
			EnvVar: "VAULT_PLEDGE_FREEZE_PERIOD",
		},
		cli.DurationFlag{
			Name:   VaultResourceExpirePeriodFlag,
			Usage:  "period after which unfunded resource with pledges is removed from vault",
			Value:  7 * 24 * time.Hour,
			EnvVar: "VAULT_RESOURCE_EXPIRE_PERIOD",
		},
		cli.DurationFlag{
			Name:   VaultResourceAbandonedExpirePeriodFlag,
			Usage:  "period after which expired resource without any pledges is removed from vault",
			Value:  24 * time.Hour,
			EnvVar: "VAULT_RESOURCE_ABANDONED_EXPIRE_PERIOD",
		},
		cli.DurationFlag{
			Name:   VaultResourceTransferTimeoutPeriodFlag,
			Usage:  "period after which resource is removed and transfer attempts are stopped",
			Value:  7 * 24 * time.Hour,
			EnvVar: "VAULT_RESOURCE_TRANSFER_TIMEOUT_PERIOD",
		},
	)
}

type Vault struct {
	vaultApi              *Api
	claims                *claims.Claims
	client                *http.Client
	pg                    *cs.PG
	api                   *api.Api
	freezePeriod          time.Duration
	expirePeriod          time.Duration
	transferTimeoutPeriod time.Duration
	linkVault             bool // LINK_VAULT: a link may be pledged
}

func New(c *cli.Context, vaultApi *Api, cl *claims.Claims, client *http.Client, pg *cs.PG, restApi *api.Api) *Vault {
	// Said with Vault or without: LINK_VAULT alone changes nothing.
	linkVault := common.LinkVault(c, vaultApi != nil)
	// Return nil if vaultApi is not configured
	if vaultApi == nil {
		return nil
	}

	freezePeriod := c.Duration(VaultPledgeFreezePeriodFlag)
	expirePeriod := c.Duration(VaultResourceExpirePeriodFlag)
	transferTimeoutPeriod := c.Duration(VaultResourceTransferTimeoutPeriodFlag)

	return &Vault{
		vaultApi:              vaultApi,
		claims:                cl,
		client:                client,
		pg:                    pg,
		api:                   restApi,
		freezePeriod:          freezePeriod,
		expirePeriod:          expirePeriod,
		transferTimeoutPeriod: transferTimeoutPeriod,
		linkVault:             linkVault,
	}
}

// GetFreezePeriod returns the pledge freeze period
func (s *Vault) GetFreezePeriod() time.Duration {
	return s.freezePeriod
}

// GetExpirePeriod returns the resource expire period
func (s *Vault) GetExpirePeriod() time.Duration {
	return s.expirePeriod
}

// GetTransferTimeoutPeriod returns the resource transfer timeout period
func (s *Vault) GetTransferTimeoutPeriod() time.Duration {
	return s.transferTimeoutPeriod
}

// UpdateUserVP updates user vault points based on claims
func (s *Vault) UpdateUserVP(ctx context.Context, user *auth.User) (*vaultModels.UserVP, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("database connection is not available")
	}

	// Get current claims
	claimsData, err := s.claims.Get(&claims.Request{
		Email:         user.Email,
		PatreonUserID: user.PatreonUserID,
	})
	if err != nil {
		return nil, errors.Wrap(err, "failed to get claims")
	}

	claimsPoints := PointsFromClaims(claimsData)

	//p := float64(0)
	//claimsPoints = &p

	// Execute in transaction with SELECT FOR UPDATE
	var result *vaultModels.UserVP
	var changed []string // resources whose funding the new total changed
	err = db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		// Lock the row for update
		existingVP := &vaultModels.UserVP{}
		err := tx.Model(existingVP).
			Where("user_id = ?", user.ID).
			For("UPDATE").
			Select()

		if err != nil && !errors.Is(err, pg.ErrNoRows) {
			return errors.Wrap(err, "failed to lock user vault points")
		}

		recordExists := !errors.Is(err, pg.ErrNoRows)

		if !recordExists {
			// Case 1 & 2: No record exists - create new one
			vp := &vaultModels.UserVP{
				UserID: user.ID,
				Total:  claimsPoints,
			}

			_, err := tx.Model(vp).
				Context(ctx).
				Insert()
			if err != nil {
				return errors.Wrap(err, "failed to create user vault points")
			}

			// Create tx_log entry only if points are defined (not unlimited) and not zero (free tier)
			if claimsPoints != nil && *claimsPoints != 0 {
				txLog := &vaultModels.TxLog{
					UserID:     user.ID,
					ResourceID: nil,
					Balance:    *claimsPoints,
					OpType:     vaultModels.OpTypeChangeTier,
				}
				_, err = tx.Model(txLog).Context(ctx).Insert()
				if err != nil {
					return errors.Wrap(err, "failed to create change tier log")
				}
			}

			result = vp
			return nil
		}

		// Record exists - check if update is needed
		// Case 3: Points match - do nothing
		if pointsEqual(existingVP.Total, claimsPoints) {
			result = existingVP
			return nil
		}

		// Claims that could not read the gift pass may lack the gift's
		// points: they may raise the balance, never lower it. Lowering would
		// defund a live gift's pledges on a minute's failure.
		if claims.PassUnknown(claimsData) && PointsLowered(existingVP.Total, claimsPoints) {
			log.WithField("user_id", user.ID).Info("vault balance kept: claims could not read the gift pass")
			result = existingVP
			return nil
		}

		// Case 4: Points differ - update and log the change
		// Calculate the difference (treat NULL as 0 for logging)
		oldValue := float64(0)
		if existingVP.Total != nil {
			oldValue = *existingVP.Total
		}

		newValue := float64(0)
		if claimsPoints != nil {
			newValue = *claimsPoints
		}

		difference := newValue - oldValue

		// Update the total
		_, err = tx.Model(&vaultModels.UserVP{}).
			Context(ctx).
			Set("total = ?", claimsPoints).
			Where("user_id = ?", user.ID).
			Update()
		if err != nil {
			return errors.Wrap(err, "failed to update user vault points")
		}

		// Create tx_log entry for the change only if new value is not zero (free tier)
		if newValue != 0 {
			txLog := &vaultModels.TxLog{
				UserID:     user.ID,
				ResourceID: nil,
				Balance:    difference,
				OpType:     vaultModels.OpTypeChangeTier,
			}
			_, err = tx.Model(txLog).Context(ctx).Insert()
			if err != nil {
				return errors.Wrap(err, "failed to create change tier log")
			}
		}

		// Recalculate pledge funding based on new total
		changed, err = s.recalculatePledgeFunding(ctx, tx, user, existingVP.Total, claimsPoints)
		if err != nil {
			return errors.Wrap(err, "failed to recalculate pledge funding")
		}

		// Fetch updated record
		updatedVP := &vaultModels.UserVP{}
		err = tx.Model(updatedVP).
			Where("user_id = ?", user.ID).
			Select()
		if err != nil {
			return errors.Wrap(err, "failed to fetch updated user vault points")
		}

		result = updatedVP
		return nil
	})

	if err != nil {
		return nil, err
	}
	s.syncPrivateUIDs(ctx, changed...)

	return result, nil
}

// PointsFromClaims is the Vault balance the claims grant; nil means unlimited.
func PointsFromClaims(d *claims.Data) *float64 {
	if d == nil || d.Claims == nil || d.Claims.Vault == nil || d.Claims.Vault.Points == nil {
		return nil
	}
	points := float64(*d.Claims.Vault.Points)
	return &points
}

// PointsLowered says whether a balance going from one total to another is
// lowered. nil is unlimited, so any number is lower than it.
func PointsLowered(from, to *float64) bool {
	if to == nil {
		return false
	}
	return from == nil || *to < *from
}

// UpdateUserVPIfExists updates user vault points only if user already has a record in Vault
func (s *Vault) UpdateUserVPIfExists(ctx context.Context, user *auth.User) (*vaultModels.UserVP, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("database connection is not available")
	}
	vp, err := vaultModels.GetUserVP(ctx, db, user.ID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to check user vault points")
	}
	if vp == nil {
		return nil, nil
	}
	return s.UpdateUserVP(ctx, user)
}

// EnrichedPledge bundles a raw pledge with the freeze-status flag.
// IsPledgeFrozen is mildly expensive and used both for stats counting and
// per-row badge rendering, so we compute it once and pass it on. FrozenFor
// is the time left, from the same computation (the dashboard row says it).
// Reward is the user's Vault reward this is the pledge of, running or over; nil
// without one.
type EnrichedPledge struct {
	Pledge    vaultModels.Pledge
	IsFrozen  bool
	FrozenFor time.Duration
	Reward    *models.Reward
}

// UserStats represents user vault points statistics. The points leave out the
// pledges running Vault rewards pay for; the counts of resources do not.
type UserStats struct {
	Total         *float64 // Total vault points (nil if unlimited)
	Frozen        float64  // Points in frozen and funded pledges
	Funded        float64  // Points in funded pledges
	Available     *float64 // Total minus funded (nil if total is nil)
	Claimable     float64  // Funded but not frozen
	VaultedCount  int      // Resources fully saved in Vault (vaulted=true and not expired)
	LoadingCount  int      // Funded but not yet vaulted (transfer in progress)
	ExpiringCount int      // Resources whose pledges lost backing (expired=true) — counted regardless of vaulted state

	// FundedOwnFiles and FundedTorrents split Funded: uploads, and the rest.
	FundedOwnFiles float64
	FundedTorrents float64
}

// GetUserStats returns vault points statistics and enriched pledges for a user.
// The enriched pledges come pre-tagged with IsFrozen so callers that need both
// stats and per-pledge rendering (the My Vault dashboard) can reuse them
// without re-running GetUserPledgesWithResources or IsPledgeFrozen.
// Callers that only need stats can ignore the second return value.
func (s *Vault) GetUserStats(ctx context.Context, user *auth.User) (*UserStats, []EnrichedPledge, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, nil, errors.New("database connection is not available")
	}

	// Update user VP first
	userVP, err := s.UpdateUserVP(ctx, user)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to update user vault points")
	}

	// Fetch all pledges for user with their resources in one query
	pledges, err := vaultModels.GetUserPledgesWithResources(ctx, db, user.ID)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to get user pledges")
	}
	rewards, err := vaultRewards(ctx, db, user.ID)
	if err != nil {
		return nil, nil, err
	}

	// Calculate statistics in application
	stats := &UserStats{
		Total:     userVP.Total,
		Frozen:    0,
		Funded:    0,
		Available: nil,
		Claimable: 0,
	}
	enriched := make([]EnrichedPledge, 0, len(pledges))

	// Process pledges
	for _, pledge := range pledges {
		frozenFor := s.FrozenFor(&pledge)
		isFrozen := frozenFor > 0

		var trial *models.Reward
		if r := rewardOf(rewards, &pledge); r != nil && pledge.Funded {
			stays, err := RewardStays(ctx, db, r)
			if err != nil {
				return nil, nil, err
			}
			if !stays {
				trial = r
			}
		}

		enriched = append(enriched, EnrichedPledge{
			Pledge: pledge, IsFrozen: isFrozen, FrozenFor: frozenFor, Reward: trial})

		// The balance pays for this one: not for a trial copy, nor for one past
		// its days that is about to go.
		paid := pledge.Funded && !onTrial(rewards, &pledge) && trial == nil

		// Frozen: sum of paid pledges that are frozen
		if isFrozen && paid {
			stats.Frozen += pledge.Amount
		}

		// Funded: sum of all paid pledges
		if paid {
			stats.Funded += pledge.Amount
			if uploads.HomeHosted(pledge.ResourceID) {
				stats.FundedOwnFiles += pledge.Amount
			} else {
				stats.FundedTorrents += pledge.Amount
			}
		}

		// Claimable: paid but not frozen
		if paid && !isFrozen {
			stats.Claimable += pledge.Amount
		}

		// Content state counters (per-resource).
		// Expired is checked first because a resource can be Vaulted=true && Expired=true
		// (MarkResourceExpiredAndUnfunded does not clear vaulted) — and from the user's
		// perspective such a resource is "expiring" and the table badge reads "Expiring",
		// so the dashboard counter must agree.
		if pledge.Resource != nil {
			switch {
			case pledge.Resource.Expired:
				stats.ExpiringCount++
			case pledge.Resource.Vaulted:
				stats.VaultedCount++
			case pledge.Resource.Funded:
				stats.LoadingCount++
			}
		}
	}

	// Ensure Funded is never negative
	if stats.Funded < 0 {
		stats.Funded = 0
	}

	// Available: total minus funded (nil if total is nil)
	if userVP.Total != nil {
		available := *userVP.Total - stats.Funded
		// Ensure Available is never negative
		if available < 0 {
			available = 0
		}
		stats.Available = &available
	}

	return stats, enriched, nil
}

// CreatePledge creates a new pledge for a resource, in place of the user's own
// that lost its points: a user has one per resource.
func (s *Vault) CreatePledge(ctx context.Context, user *auth.User, resource *vaultModels.Resource) (*vaultModels.Pledge, error) {
	return s.pledge(ctx, user, resource, false, func(tx *pg.Tx) error {
		if err := requireVP(ctx, tx, user.ID, resource.RequiredVP); err != nil {
			return err
		}
		// The resource before the pledge, as RemovePledge locks them: the other
		// way round the two would block each other.
		if _, err := vaultModels.LockResource(ctx, tx, resource.ResourceID); err != nil {
			return err
		}
		return vaultModels.DeleteUnfundedPledge(ctx, tx, user.ID, resource.ResourceID)
	})
}

// pledge writes the user's funded pledge and sees that the Vault has the
// resource or is fetching it, at low priority for a pledge nobody pays for.
// check runs first in the transaction, holds the user's points row until the
// commit and refuses the pledge with its error.
func (s *Vault) pledge(ctx context.Context, user *auth.User, resource *vaultModels.Resource, low bool, check func(tx *pg.Tx) error) (*vaultModels.Pledge, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("database connection is not available")
	}

	// Execute in transaction
	var result *vaultModels.Pledge
	var started bool // this pledge started the transfer: see takeBackTransfer
	err := db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		if err := check(tx); err != nil {
			return err
		}

		// Create pledge with Funded=true, FrozenAt=now()
		now := time.Now()
		pledge := &vaultModels.Pledge{
			UserID:     user.ID,
			ResourceID: resource.ResourceID,
			Amount:     resource.RequiredVP,
			Funded:     true,
			FrozenAt:   now,
		}

		_, err := tx.Model(pledge).
			Context(ctx).
			Insert()
		if err != nil {
			return errors.Wrap(err, "failed to create pledge")
		}

		// Create tx_log entry with OpTypeFund (negative balance)
		// OpTypeFund is always negative according to documentation
		txLog := &vaultModels.TxLog{
			UserID:     user.ID,
			ResourceID: &resource.ResourceID,
			Balance:    -resource.RequiredVP,
			OpType:     vaultModels.OpTypeFund,
		}
		_, err = tx.Model(txLog).Context(ctx).Insert()
		if err != nil {
			return errors.Wrap(err, "failed to create fund log")
		}

		_, covered, err := vaultModels.RecountResourceFundedVP(ctx, tx, resource.ResourceID)
		if err != nil {
			return err
		}

		// If funded_vp >= required_vp, mark resource as funded and unexpired
		if covered {
			// This starts the transfer timeout anew. A free pledge that joins a
			// transfer does not: one after another they would keep a dead one
			// from ever timing out.
			if !low || !resource.Loading() {
				err = vaultModels.MarkResourceUnexpiredAndFunded(ctx, tx, resource.ResourceID)
				if err != nil {
					return errors.Wrap(err, "failed to mark resource as unexpired and funded")
				}
			}

			// Put to Vault API when resource transitions to Funded state
			var vaulted bool
			vaulted, started, err = s.putResourceToVaultAPI(ctx, tx, resource, low)
			if err != nil {
				return errors.Wrap(err, "failed to sync resource with vault api")
			}
			if vaulted {
				err := vaultModels.UpdateResourceVaulted(ctx, tx, resource.ResourceID)
				if err != nil {
					return errors.Wrap(err, "failed to set resource vaulted")
				}
			}
			if started {
				// The row may remember a copy that is gone: it would say "saved",
				// and the transfer timeout would never give the points back.
				if err := vaultModels.MarkResourceNotVaulted(ctx, tx, resource.ResourceID); err != nil {
					return err
				}
			}
		}

		result = pledge
		return nil
	})

	if err != nil {
		if started {
			s.takeBackTransfer(ctx, db, resource.ResourceID)
		}
		return nil, err
	}
	s.syncPrivateUIDs(ctx, resource.ResourceID)

	return result, nil
}

// takeBackTransfer deletes from the Vault the transfer a rolled back pledge
// started. Not one somebody has pledged for since: they found it queued and
// started none of their own. The resource's row is held until the DELETE is
// answered: a pledge on its way is either counted here, or asks the Vault after
// it and queues the transfer again. The request may be over, that is one way to
// roll back, so its context's end does not count here.
func (s *Vault) takeBackTransfer(ctx context.Context, db *pg.DB, resourceID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	l := log.WithField("resource_id", resourceID)
	deleted := false
	err := db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		if _, err := vaultModels.LockResource(ctx, tx, resourceID); err != nil {
			return err
		}
		pledgers, err := vaultModels.GetFundedPledgerIDs(ctx, tx, resourceID)
		if err != nil || len(pledgers) > 0 {
			return err
		}
		deleted = true
		_, err = s.vaultApi.DeleteResource(ctx, resourceID)
		return err
	})
	if err != nil {
		l.WithError(err).Error("failed to delete orphaned resource from vault after tx rollback")
	} else if deleted {
		l.Warn("deleted orphaned resource from vault after tx rollback")
	}
}

// ErrInsufficientVP refuses a pledge the user's available points do not
// cover.
var ErrInsufficientVP = errors.New("insufficient vault points")

// requireVP refuses with ErrInsufficientVP when the user's available points
// -- the total less the funded pledges, without those a running reward pays
// for and the finished trial copies the total does not hold -- are under required; unlimited points (total NULL) cover anything. The
// one place they are counted for a pledge: createUpload asks before the seal,
// CreatePledge in its transaction, where FOR UPDATE holds the user's row until
// the commit (on a plain connection the lock ends with the query).
func requireVP(ctx context.Context, db pg.DBI, userID uuid.UUID, required float64) error {
	userVP, err := vaultModels.LockUserVP(ctx, db, userID)
	if err != nil {
		return err
	}
	if userVP.Total == nil {
		return nil
	}
	pledges, err := vaultModels.GetUserPledgesOrderedByCreation(ctx, db, userID)
	if err != nil {
		return err
	}
	rewards, err := vaultRewards(ctx, db, userID)
	if err != nil {
		return err
	}
	funded := float64(0)
	pledges = freeLast(pledges, rewards)
	for i, held := range heldBy(pledges, userVP.Total, rewards) {
		p := &pledges[i]
		if p.Funded && !onTrial(rewards, p) && (held || rewardOf(rewards, p) == nil) {
			funded += p.Amount
		}
	}
	if *userVP.Total-funded < required {
		return ErrInsufficientVP
	}
	return nil
}

// ErrPrivateNoRecord refuses a pledge rest-api answered with private_torrent:
// a private torrent the pledger has no tracker record for.
var ErrPrivateNoRecord = errors.New("private torrent: no tracker record for this user")

// ErrUploadEmpty refuses the pledge of an upload with no finished file:
// there is nothing to save, and the pledge's seal would end the upload.
var ErrUploadEmpty = errors.New("upload has no finished files")

// ErrLinkNoVault refuses the pledge of a link where this server makes no
// copies of links (LINK_VAULT off), or where rest-api sent no link field to
// judge it by.
var ErrLinkNoVault = errors.New("links cannot be saved to Vault yet")

// ErrLinkInsecure refuses the pledge of a link read over http: anyone on the
// way could have swapped the file the copy would keep.
var ErrLinkInsecure = errors.New("a Vault copy of a link is made only from https")

// LinkRefusal is the one rule for a link's Vault copy (url-import Э3), on the
// link field rest-api sent: none at all, then https. nil: the link may be
// pledged. A clip without a strong validator is pledged too (owner,
// 2026-12-11): Vault copies it in one go and starts over on a break, never
// resuming a tail that could come from another encode (vault c4bb6d2,
// image sha-76fc9b3), and link-seeder checks the version at every locator
// it reads the clip from (link-seeder 881e3090, image sha-881e309).
func LinkRefusal(l *api.ResourceLink) error {
	switch {
	case l == nil:
		return ErrLinkNoVault
	case !l.Secure:
		return ErrLinkInsecure
	}
	return nil
}

// LinkRefusalKey is the site's text of a LinkRefusal error, wrapped or not;
// "" for any other error.
func LinkRefusalKey(err error) string {
	switch {
	case errors.Is(err, ErrLinkNoVault):
		return "link.vaultOff"
	case errors.Is(err, ErrLinkInsecure):
		return "link.vaultInsecure"
	}
	return ""
}

// errNoReserved: rest-api answers an upload with what it reserves, always.
// An answer without it is a broken link's, and nothing is sealed on it.
var errNoReserved = errors.New("rest-api gave no reserved for an upload")

// GetOrCreateResource retrieves an existing resource or creates a new one if
// it doesn't exist. Every pledge asks rest-api first, with the pledger's
// claims, before the early return below: every private resource pledged so
// far already has its row. A private torrent without the pledger's record and
// rest-api's failure refuse the pledge. The owner's upload is checked on that
// answer too, before the early return: a row left by a pledge refused for VP
// is not returned for an upload that is gone or has nothing finished. Without
// a row the owner's points are checked, then the upload is sealed
// (createUpload). A link (url-import Э3) is pledged only under LINK_VAULT, by
// its lower-case ID, and only as LinkRefusal allows on rest-api's link field;
// then it goes the torrent's way.
func (s *Vault) GetOrCreateResource(ctx context.Context, user *auth.User, claims *api.Claims, resourceID string) (*vaultModels.Resource, error) {
	// First, before rest-api and the database. The site does not lower the ID.
	lower := strings.ToLower(resourceID)
	link := links.Is(lower)
	if link && !s.linkVault {
		return nil, ErrLinkNoVault
	}
	// The Vault worker would take a link's ID in upper case for a torrent's.
	if link && resourceID != lower {
		return nil, ErrResourceNotFound
	}
	// An upload's ID is lower case. rest-api takes one in any case and would
	// answer its owner, and the ID would go the torrent's way below: no seal,
	// VP by size, a row under an ID nothing else names.
	if uploads.HomeHosted(lower) && !uploads.HomeHosted(resourceID) {
		return nil, ErrResourceNotFound
	}
	r, err := s.api.GetResourceWithLink(ctx, claims, resourceID)
	var pe *api.PrivateError
	if errors.As(err, &pe) && pe.Code == api.CodePrivateTorrent {
		return nil, errors.Wrap(ErrPrivateNoRecord, "pledge refused")
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to check the resource")
	}
	if link {
		if r == nil {
			return nil, ErrResourceNotFound
		}
		if err := LinkRefusal(r.Link); err != nil {
			return nil, err
		}
	}
	owned := uploads.Owned(resourceID)
	if owned {
		switch {
		case r == nil:
			return nil, ErrResourceNotFound
		case r.Reserved == nil:
			return nil, errNoReserved
		case r.FilesCount == 0:
			return nil, ErrUploadEmpty
		}
	}

	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("database connection is not available")
	}

	// Check if resource exists
	resource, err := vaultModels.GetResource(ctx, db, resourceID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get resource")
	}

	// If resource exists, return it
	if resource != nil {
		return resource, nil
	}

	if owned {
		return s.createUpload(ctx, db, user, claims, resourceID, r.Size)
	}

	requiredVP, err := s.GetRequiredVP(ctx, claims, resourceID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get required vault points")
	}

	torrentName, err := s.getTorrentName(ctx, claims, resourceID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get torrent name")
	}

	// Create new resource
	resource, err = vaultModels.CreateResource(ctx, db, resourceID, requiredVP, torrentName)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create resource")
	}

	return resource, nil
}

// createUpload makes the row of the owner's upload. The seal is for good, so
// the owner's points are checked first, against size -- the finished files
// in rest-api's answer before the seal, what the modal asks for -- and short
// of them nothing is sealed (ErrInsufficientVP). Then it seals the upload on
// the seeder -- a saved upload takes no more writes, and a pledge without the
// seal does not happen -- reads rest-api again and takes the VP from what is
// reserved after the seal, the finished files alone: size, unless a file
// finished in between (below).
func (s *Vault) createUpload(ctx context.Context, db *pg.DB, user *auth.User, claims *api.Claims, resourceID string, size int64) (*vaultModels.Resource, error) {
	// ponytail: the check and CreatePledge's are not under one lock. Another
	// pledge spending the points in between, or a file finishing between
	// rest-api's answer and the seal, still gets the pledge refused after
	// the seal: the upload stays sealed with its row, and the next pledge
	// with points takes the row. Take the pledge before the seal if that
	// ever happens.
	if err := requireVP(ctx, db, user.ID, float64(size)/(1<<30)); err != nil {
		return nil, err
	}
	if err := s.api.SealUpload(ctx, resourceID); errors.Is(err, api.ErrUploadGone) {
		return nil, errors.Wrap(ErrResourceNotFound, "upload is gone")
	} else if err != nil {
		return nil, errors.Wrap(err, "failed to seal the upload")
	}
	// Not the minute cache: the pledge modal put the answer from before the
	// seal there.
	r, err := s.api.GetResource(ctx, claims, resourceID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to check the sealed upload")
	}
	if r == nil {
		return nil, ErrResourceNotFound
	}
	if r.Reserved == nil {
		return nil, errNoReserved
	}
	resource, err := vaultModels.CreateResource(ctx, db, resourceID, float64(*r.Reserved)/(1<<30), r.Name)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create resource")
	}
	return resource, nil
}

// ErrResourceNotFound is rest-api's 404 for the resource: a hash it does not
// know. GetResourceCached reports that as a nil response with no error, so
// the readers below check for it rather than dereference nil.
var ErrResourceNotFound = errors.New("resource not found")

// getTorrentName extracts torrent name from API response
func (s *Vault) getTorrentName(ctx context.Context, claims *api.Claims, resourceID string) (string, error) {
	r, err := s.api.GetResourceCached(ctx, claims, resourceID)
	if err != nil {
		return "", errors.Wrap(err, "failed to get resource")
	}
	if r == nil {
		return "", ErrResourceNotFound
	}

	return r.Name, nil
}

// GetRequiredVP calculates the required vault points for a resource based on its total size
func (s *Vault) GetRequiredVP(ctx context.Context, claims *api.Claims, resourceID string) (float64, error) {
	// Read the total size straight from the resource response (size) instead
	// of paginating the whole /list just for the total — a heavy scan on
	// torrents with tens of thousands of files.
	r, err := s.api.GetResourceCached(ctx, claims, resourceID)
	if err != nil {
		return 0, errors.Wrap(err, "failed to get resource")
	}
	if r == nil {
		return 0, ErrResourceNotFound
	}

	// Convert bytes to VP (1 VP = 1 GB)
	requiredVP := float64(r.Size) / (1024 * 1024 * 1024)

	return requiredVP, nil
}

// IsPrivate says a torrent is a private tracker's.
func (s *Vault) IsPrivate(ctx context.Context, claims *api.Claims, resourceID string) (bool, error) {
	r, err := s.api.GetResourceCached(ctx, claims, resourceID)
	if err != nil {
		return false, errors.Wrap(err, "failed to get resource")
	}
	if r == nil {
		return false, ErrResourceNotFound
	}
	return r.Private, nil
}

// GetVaultAPIResource retrieves the vault API transfer status for a resource (non-cached, for real-time polling)
func (s *Vault) GetVaultAPIResource(ctx context.Context, resourceID string) (*Resource, error) {
	if s.vaultApi == nil {
		return nil, nil
	}
	return s.vaultApi.GetResource(ctx, resourceID)
}

// GetResource retrieves a resource by ID, returns nil if not found
func (s *Vault) GetResource(ctx context.Context, resourceID string) (*vaultModels.Resource, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("database connection is not available")
	}

	resource, err := vaultModels.GetResource(ctx, db, resourceID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get resource")
	}

	return resource, nil
}

// GetPledge retrieves a pledge for a specific user and resource, returns nil if not found
func (s *Vault) GetPledge(ctx context.Context, user *auth.User, resource *vaultModels.Resource) (*vaultModels.Pledge, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("database connection is not available")
	}

	pledge, err := vaultModels.GetUserResourcePledge(ctx, db, user.ID, resource.ResourceID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get user resource pledge")
	}

	return pledge, nil
}

// IsPledgeFrozen checks if a pledge is currently in the freeze period.
// The freeze runs for the full freezePeriod from FrozenAt, regardless of vault status.
func (s *Vault) IsPledgeFrozen(ctx context.Context, pledge *vaultModels.Pledge) (bool, error) {
	if pledge == nil {
		return false, errors.New("pledge is nil")
	}
	return s.FrozenFor(pledge) > 0, nil
}

// FrozenFor is how much longer the pledge stays frozen, 0 once it is not.
// The one place the freeze is computed: IsPledgeFrozen is FrozenFor > 0, so
// "frozen" and the time left the page shows can never disagree.
func (s *Vault) FrozenFor(pledge *vaultModels.Pledge) time.Duration {
	if left := time.Until(pledge.FrozenAt.Add(s.freezePeriod)); left > 0 {
		return left
	}
	return 0
}

// RemovePledge removes a pledge and updates the resource accordingly. returned:
// the pledge was a Vault reward's and the copy never came, so the account has
// its reward back, in the same transaction. A pledge that is gone already
// changes nothing: it was read earlier, and by now the account may have another
// pledge and reward on the same resource.
func (s *Vault) RemovePledge(ctx context.Context, pledge *vaultModels.Pledge) (returned bool, err error) {
	if pledge == nil {
		return false, errors.New("pledge is nil")
	}

	db := s.pg.Get()
	if db == nil {
		return false, errors.New("database connection is not available")
	}

	// Execute in transaction
	var removed bool
	err = db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		// Lock the resource for update
		resource := &vaultModels.Resource{}
		err := tx.Model(resource).
			Where("resource_id = ?", pledge.ResourceID).
			For("UPDATE").
			Select()
		if err != nil {
			if errors.Is(err, pg.ErrNoRows) {
				return errors.New("resource not found")
			}
			return errors.Wrap(err, "failed to lock resource")
		}

		// Read while the pledge is there.
		endsAt, err := overdue(ctx, tx, pledge)
		if err != nil {
			return err
		}

		// Delete the pledge
		removed, err = vaultModels.DeletePledge(ctx, tx, pledge.PledgeID)
		if err != nil || !removed {
			return err
		}
		if !resource.Vaulted {
			returned, err = models.DeletePendingVaultReward(ctx, tx, pledge.UserID, resource.ResourceID)
			if err != nil {
				return err
			}
		}

		// Create tx_log entry with OpTypeClaim (positive balance - returning points)
		txLog := &vaultModels.TxLog{
			UserID:     pledge.UserID,
			ResourceID: &pledge.ResourceID,
			Balance:    pledge.Amount,
			OpType:     vaultModels.OpTypeClaim,
		}
		_, err = tx.Model(txLog).Context(ctx).Insert()
		if err != nil {
			return errors.Wrap(err, "failed to create claim log")
		}

		_, covered, err := vaultModels.RecountResourceFundedVP(ctx, tx, resource.ResourceID)
		if err != nil {
			return err
		}

		// If funded_vp < required_vp, mark resource as expired and unfunded
		if !covered {
			// Mark as expired
			err = vaultModels.MarkResourceExpiredAndUnfunded(ctx, tx, resource.ResourceID)
			if err != nil {
				return errors.Wrap(err, "failed to mark resource as expired and unfunded")
			}
			if endsAt != nil {
				return vaultModels.EndFreeCopy(ctx, tx, pledge.UserID, resource.ResourceID, *endsAt)
			}
		}

		return nil
	})

	if err != nil || !removed {
		return false, err
	}
	if returned {
		log.WithFields(log.Fields{"user_id": pledge.UserID, "resource_id": pledge.ResourceID}).Info("vault reward returned")
	}
	s.syncPrivateUIDs(ctx, pledge.ResourceID)

	return returned, nil
}

// defundPledge removes funding from a pledge and updates the resource accordingly
func (s *Vault) defundPledge(ctx context.Context, tx *pg.Tx, pledge *vaultModels.Pledge, resource *vaultModels.Resource) error {
	// 1. Set funded = false for the pledge
	err := vaultModels.UpdatePledgeFunded(ctx, tx, pledge.PledgeID, false)
	if err != nil {
		return errors.Wrap(err, "failed to update pledge funded status")
	}

	// 2. Recount the resource's funded_vp without it
	var covered bool
	resource.FundedVP, covered, err = vaultModels.RecountResourceFundedVP(ctx, tx, resource.ResourceID)
	if err != nil {
		return err
	}

	// 3. If funded_vp < required_vp and expired = false, mark as expired
	if !covered && !resource.Expired {
		err = vaultModels.MarkResourceExpiredAndUnfunded(ctx, tx, resource.ResourceID)
		if err != nil {
			return errors.Wrap(err, "failed to mark resource as expired and unfunded")
		}
		resource.Expired = true
		resource.Funded = false
	}

	return nil
}

// putResourceToVaultAPI checks and syncs resource status with Vault API:
// vaulted says the Vault holds the whole copy, started that this call queued
// the transfer. A copy on its way out is no copy: a PUT queues it again. A
// transfer under way at low priority gets a PUT too when this pledge is not
// low: it raises the priority and starts nothing.
func (s *Vault) putResourceToVaultAPI(ctx context.Context, tx *pg.Tx, resource *vaultModels.Resource, low bool) (vaulted, started bool, err error) {
	// Skip if Vault API is not configured
	if s.vaultApi == nil {
		return false, false, nil
	}

	// Get resource status from Vault API
	vaultResource, err := s.vaultApi.GetResource(ctx, resource.ResourceID)
	if err != nil {
		return false, false, errors.Wrap(err, "failed to get resource from vault api")
	}

	// If resource exists in Vault and has StatusCompleted, mark as vaulted
	if vaultResource != nil && vaultResource.Status == StatusCompleted {
		return true, false, nil
	}

	// If resource doesn't exist in Vault, or is being deleted, add it via PUT
	queue := vaultResource == nil || vaultResource.Status >= StatusQueuedForDeletion
	if queue || vaultResource.LowPriority && !low {
		var uids []string
		r, err := s.api.LookupResource(ctx, api.InternalClaims(), resource.ResourceID)
		if err != nil {
			return false, false, errors.Wrap(err, "failed to look up resource")
		}
		if r != nil && r.Private {
			// The tx sees the new pledge: the worker's first run has a uid.
			if uids, err = s.pledgerUIDs(ctx, tx, resource.ResourceID, uuid.Nil); err != nil {
				return false, false, err
			}
		}
		_, err = s.vaultApi.PutResource(ctx, resource.ResourceID, uids, low)
		// started with an error too: a request that failed here may have
		// reached the Vault.
		return false, queue, errors.Wrap(err, "failed to put resource to vault api")
	}

	return false, false, nil
}

// fundPledge adds funding to a pledge and updates the resource accordingly
func (s *Vault) fundPledge(ctx context.Context, tx *pg.Tx, pledge *vaultModels.Pledge, resource *vaultModels.Resource) error {
	// 1. Set funded = true for the pledge
	err := vaultModels.UpdatePledgeFunded(ctx, tx, pledge.PledgeID, true)
	if err != nil {
		return errors.Wrap(err, "failed to update pledge funded status")
	}

	// 2. Recount the resource's funded_vp with it
	var covered bool
	resource.FundedVP, covered, err = vaultModels.RecountResourceFundedVP(ctx, tx, resource.ResourceID)
	if err != nil {
		return err
	}

	// 3. If funded_vp >= required_vp and expired = true, mark as unexpired and funded
	if covered && resource.Expired {
		err = vaultModels.MarkResourceUnexpiredAndFunded(ctx, tx, resource.ResourceID)
		if err != nil {
			return errors.Wrap(err, "failed to mark resource as unexpired")
		}
		resource.Expired = false
		resource.Funded = true
	}

	return nil
}

// recalculatePledgeFunding recalculates which pledges should be funded based
// on user's total points and rewards (planFunding) and returns the resources
// whose funding it changed. A trial copy past its days that the balance before
// did not hold either keeps its funding: what a plan never paid for is not kept
// after it, SettleRewards ends it. nil, unlimited, held all that were funded.
func (s *Vault) recalculatePledgeFunding(ctx context.Context, tx *pg.Tx, user *auth.User, before, total *float64) ([]string, error) {
	// Get all user pledges ordered by creation time (ascending)
	pledges, err := vaultModels.GetUserPledgesOrderedByCreation(ctx, tx, user.ID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get user pledges")
	}
	rewards, err := vaultRewards(ctx, tx, user.ID)
	if err != nil {
		return nil, err
	}
	pledges = freeLast(pledges, rewards)
	plan, held := planFunding(pledges, total, rewards), heldBy(pledges, before, rewards)
	var changed []string

	// Process each pledge in order
	for i := range pledges {
		pledge := &pledges[i]

		// Fetch resource
		resource := &vaultModels.Resource{}
		err := tx.Model(resource).
			Where("resource_id = ?", pledge.ResourceID).
			For("UPDATE").
			Select()
		if err != nil {
			if errors.Is(err, pg.ErrNoRows) {
				// Resource doesn't exist, skip this pledge
				continue
			}
			return nil, errors.Wrap(err, "failed to lock resource")
		}

		if plan[i] {
			// This pledge should be funded
			if !pledge.Funded {
				// Fund the pledge
				err = s.fundPledge(ctx, tx, pledge, resource)
				if err != nil {
					return nil, errors.Wrap(err, "failed to fund pledge")
				}
				changed = append(changed, pledge.ResourceID)
			}
		} else {
			// This pledge should NOT be funded
			if pledge.Funded && (held[i] || rewardOf(rewards, pledge) == nil) {
				// Defund the pledge
				err = s.defundPledge(ctx, tx, pledge, resource)
				if err != nil {
					return nil, errors.Wrap(err, "failed to defund pledge")
				}
				changed = append(changed, pledge.ResourceID)
			}
		}
	}

	return changed, nil
}

// pledgerUIDs are the uids of a resource's funded pledgers, earliest pledge
// first, without except's (uuid.Nil: nobody's). Never nil: an empty list
// clears Vault's. An upload's pledger counts unfunded too: the upload's copy
// in Vault is its only one, and its owner keeps reading it while the pledge
// waits for points.
func (s *Vault) pledgerUIDs(ctx context.Context, db pg.DBI, resourceID string, except uuid.UUID) ([]string, error) {
	pledgers := vaultModels.GetFundedPledgerIDs
	if uploads.Owned(resourceID) {
		pledgers = vaultModels.GetPledgerIDs
	}
	ids, err := pledgers(ctx, db, resourceID)
	if err != nil {
		return nil, err
	}
	uids := []string{}
	for _, id := range ids {
		if id != except {
			uids = append(uids, api.GenerateSessionIDFromUser(&auth.User{ID: id}))
		}
	}
	return uids, nil
}

// putPrivateUIDs sends Vault the pledger uids of a private resource, without
// except's; a public resource gets nothing.
func (s *Vault) putPrivateUIDs(ctx context.Context, resourceID string, except uuid.UUID) error {
	r, err := s.api.LookupResource(ctx, api.InternalClaims(), resourceID)
	if err != nil {
		return errors.Wrap(err, "failed to look up resource")
	}
	if r == nil || !r.Private {
		return nil
	}
	uids, err := s.pledgerUIDs(ctx, s.pg.Get(), resourceID, except)
	if err != nil {
		return err
	}
	return s.vaultApi.PutResourceUIDs(ctx, resourceID, uids)
}

// syncPrivateUIDs sends Vault the pledgers of these private resources once a
// pledge change has committed. A failure is only logged: the next change
// sends the list again, and Vault's worker moves on to the next uid itself.
func (s *Vault) syncPrivateUIDs(ctx context.Context, resourceIDs ...string) {
	if s.vaultApi == nil {
		return
	}
	for _, id := range resourceIDs {
		if err := s.putPrivateUIDs(ctx, id, uuid.Nil); err != nil {
			log.WithError(err).WithField("resource_id", id).Warn("failed to send pledger uids to vault")
		}
	}
}

// ForgetUser takes an account being deleted off the pledger list of every
// private resource it pledged to; its pledges still exist and go with the
// account. The first error stops it: the deletion is aborted and retried.
func (s *Vault) ForgetUser(ctx context.Context, userID uuid.UUID) error {
	if s.vaultApi == nil {
		return nil
	}
	db := s.pg.Get()
	if db == nil {
		return errors.New("database connection is not available")
	}
	pledges, err := vaultModels.GetUserPledgesOrderedByCreation(ctx, db, userID)
	if err != nil {
		return err
	}
	for _, p := range pledges {
		if err := s.putPrivateUIDs(ctx, p.ResourceID, userID); err != nil {
			return errors.Wrapf(err, "failed to remove the pledger of %v from vault", p.ResourceID)
		}
	}
	return nil
}

// RemoveResource removes a resource from the database and vault API
func (s *Vault) RemoveResource(ctx context.Context, resourceID string) error {
	db := s.pg.Get()
	if db == nil {
		return errors.New("database connection is not available")
	}

	// The row first: a pledge made meanwhile refuses it (pledge_resource_fk),
	// and then the copy stays too.
	return db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		if err := vaultModels.DeleteResource(ctx, tx, resourceID); err != nil {
			return errors.Wrap(err, "failed to delete resource from database")
		}
		_, err := s.vaultApi.DeleteResource(ctx, resourceID)
		return errors.Wrap(err, "failed to delete resource from vault api")
	})
}

// pointsEqual compares two *float64 values, treating nil as distinct from any number
func pointsEqual(a, b *float64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}
