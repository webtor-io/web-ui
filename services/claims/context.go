package claims

import (
	"time"

	proto "github.com/webtor-io/claims-provider/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The friends pass part of a claims answer is read only through these
// accessors, never through the proto getters, so the shape of the answer
// changes in one file. An answer without a pass (a provider older than
// friends passes, makeAdminClaims) reads as "no passes": PaidTierID is
// Tier.Id, PassExpiresAt/PassEndedAt are nil, PassUnknown is false.
// The proto getters are nil-safe, so neither d nor its Context is checked.

// PaidTierID is the tier the user really pays for (not a pass, a manual
// tier or a trial). No pass or no paid_tier_id → Tier.Id; a pass won and
// the paid tier is unknown → 0. No Context → 0.
func PaidTierID(d *Data) uint32 {
	c := d.GetContext()
	p := c.GetPass()
	switch {
	case p != nil && p.PaidTierId != nil:
		return *p.PaidTierId
	case p.GetExpiresAt() != nil:
		return 0
	}
	return c.GetTier().GetId()
}

// RealTierName is the tier name without the pass: what is written to
// "user".tier.
func RealTierName(d *Data) string {
	c := d.GetContext()
	if p := c.GetPass(); p.GetExpiresAt() != nil && p.GetRealTier() != nil {
		return p.GetRealTier().GetName()
	}
	return c.GetTier().GetName()
}

// PassExpiresAt is when the pass that gave this answer's tier ends.
// nil = no such field or no pass.
func PassExpiresAt(d *Data) *time.Time { return asTime(d.GetContext().GetPass().GetExpiresAt()) }

// PassEndedAt is when a recently ended pass ended. nil = no such field or no pass.
func PassEndedAt(d *Data) *time.Time { return asTime(d.GetContext().GetPass().GetEndedAt()) }

// PassUnknown: the pass could not be read, so nothing is lowered on this
// answer (Vault). No pass → false.
func PassUnknown(d *Data) bool { return d.GetContext().GetPass().GetUnknown() }

// asTime never calls AsTime on a nil Timestamp: that gives 1970.
func asTime(ts *timestamppb.Timestamp) *time.Time {
	if ts == nil {
		return nil
	}
	t := ts.AsTime()
	return &t
}

// HadTrial: the account already had the membership's free trial once, so it
// cannot start another. It means something only on a free answer (!Paid(d)).
// false on a paid one, without an answer or a provider, and from a provider
// that could not read it or is older than the field.
func HadTrial(d *Data) bool { return d.GetContext().GetHadTrial() }

// TrialTerms is what the tier of this answer lets its account try free of the
// kind; nil when nothing: no such row, a provider that is absent, older than
// the field or could not read it.
func TrialTerms(d *Data, kind proto.TrialKind) *proto.Trial {
	for _, t := range d.GetClaims().GetTrials() {
		if t.GetKind() == kind {
			return t
		}
	}
	return nil
}
