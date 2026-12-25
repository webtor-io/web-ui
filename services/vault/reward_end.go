package vault

import (
	"context"
	"math"
	"time"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"

	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/reward"
)

// RewardEnd is a user's Vault reward that is over while its copy is still here
// and the promo plan would keep it.
type RewardEnd struct {
	ResourceID string
	Name       string
	KeptUntil  time.Time
}

// LoadRewardEnd is what the end of the user's reward has to offer at now, nil
// for nothing: promo has no trial to start or not the points for this copy, the
// days are not over, the pledge or the copy is gone, or the copy is still paid
// for, by that pledge until the next vault reap or by somebody else's (it has no
// expired_at then).
func LoadRewardEnd(ctx context.Context, db *pg.DB, userID uuid.UUID, promo *offer.Offer, expirePeriod time.Duration, now time.Time) (*RewardEnd, error) {
	if !offer.StartsTrial(promo) {
		return nil, nil
	}
	r, err := vaultReward(ctx, db, userID)
	if err != nil || r == nil || r.ResourceID == nil || reward.StateOf(r, now) != reward.StateEnded {
		return nil, err
	}
	res, err := vaultModels.GetResource(ctx, db, *r.ResourceID)
	if err != nil || res == nil || !res.Vaulted || res.ExpiredAt == nil {
		return nil, err
	}
	until := res.ExpiredAt.Add(expirePeriod)
	if !until.After(now) {
		return nil, nil
	}
	points := float64(promo.VaultPoints)
	if promo.HasVault && points == 0 { // unlimited
		points = math.Inf(1)
	}
	kept, err := RewardKeptByTrial(ctx, db, userID, points)
	if err != nil || !kept {
		return nil, err
	}
	return &RewardEnd{ResourceID: res.ResourceID, Name: res.Name, KeptUntil: until}, nil
}

// Helper exposes the end of a free copy to templates: rewardEndStrip.
type Helper struct {
	on           bool // Vault is configured
	pg           *cs.PG
	offers       *offer.Service
	expirePeriod time.Duration
}

func NewHelper(c *cli.Context, pg *cs.PG, offers *offer.Service) *Helper {
	return &Helper{on: Configured(c), pg: pg, offers: offers, expirePeriod: c.Duration(VaultResourceExpirePeriodFlag)}
}

// RewardEndStrip: {{ with rewardEndStrip $.User $.Claims }}…{{ end }}. Read
// only; nil for an anonymous visitor, on a paid plan, without Vault, or when
// the read fails: the page then goes without the strip.
func (h *Helper) RewardEndStrip(u *auth.User, d *claims.Data) *RewardEnd {
	if !h.on || u == nil || !u.HasAuth() || claims.Paid(d) {
		return nil
	}
	db := h.pg.Get()
	if db == nil {
		return nil
	}
	// A template func has no request context.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	e, err := LoadRewardEnd(ctx, db, u.ID, h.offers.Promo(), h.expirePeriod, time.Now())
	if err != nil {
		log.WithError(err).WithField("user_id", u.ID).Warn("free copy's end strip: read failed")
		return nil
	}
	return e
}
