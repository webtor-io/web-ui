package notification

import (
	"context"
	"time"

	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/services/offer"
)

// RewardEndingLetter is what the letter before a trial copy is deleted says
// (docs/rewards.md, «Letters»). Plan and Room are the ways to keep the copy: at
// most one of them is set, and none when there is nothing to offer.
type RewardEndingLetter struct {
	ResourceID string
	Name       string
	EndsAt     time.Time
	// Plan is what an account without a plan is offered.
	Plan *offer.VaultCTA
	// OwnEmail: the letter goes to the account's own address, the one a
	// subscription is found by, not to a separate one for notifications.
	OwnEmail bool
	// Room: the account's plan would hold the copy, but its points are taken.
	Room bool
}

// SendRewardEnding tells an account, a day or two ahead, that its trial copy is
// about to be deleted.
func (s *Service) SendRewardEnding(to string, userID uuid.UUID, l RewardEndingLetter) error {
	const campaign = "reward-ending"
	lang := s.store.AccountLang(context.Background(), userID)
	data := map[string]any{
		"Name":     l.Name,
		"URL":      s.resourceURL(l.ResourceID),
		"Date":     giftUntil(&l.EndsAt),
		"Plan":     l.Plan,
		"OwnEmail": l.OwnEmail,
	}
	if l.Plan != nil {
		data["PlanURL"] = withUTM(s.domain+l.Plan.URL, campaign)
	}
	if l.Room {
		data["VaultURL"] = withUTM(s.domain+"/vault", campaign)
	}
	return s.Send(SendOptions{
		To:       to,
		UserID:   userID,
		Lang:     lang,
		Key:      "reward-ending-" + l.ResourceID,
		Title:    s.T(lang, "email.rewardEnding.subject", "Name", l.Name),
		Template: "reward-ending.html",
		Data:     data,
	})
}
