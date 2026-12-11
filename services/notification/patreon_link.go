package notification

import (
	"context"

	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
)

// PatreonLinkHintKey is the journal key of the one-off letter that tells a
// patron whose Patreon email landed on an unused account to link Patreon to
// the account they actually use.
const PatreonLinkHintKey = "patreon-link-hint"

const patreonLinkHintTemplate = "patreon-link-hint.html"

// SendPatreonLinkHint mails the letter at most once per account, ever: once per
// letter that actually left, not once per journal row.
//
// Not the winback pattern of insert-as-claim (unique index of migration 74):
// that index is specific to the winback key, and a second one for a letter
// sent by hand, sequentially, from one CLI process is not worth a migration.
// Instead an earlier entry that was mailed ends it. An entry that was never
// mailed (SMTP failed after the row was written) is mailed again as it is, so
// a re-run retries without creating a second row.
//
// Returns false, nil when a letter for this account already left.
func (s *Service) SendPatreonLinkHint(ctx context.Context, to string, userID uuid.UUID, tier string) (bool, error) {
	prev, err := s.store.GetLastByKeyAndUser(ctx, PatreonLinkHintKey, userID)
	if err != nil {
		return false, errors.Wrap(err, "failed to check for an earlier patreon link hint")
	}
	lang := s.store.AccountLang(ctx, userID)
	if prev != nil {
		if prev.MailedAt != nil {
			return false, nil
		}
		if err := s.mailEntry(ctx, prev, to, lang); err != nil {
			return false, err
		}
		return true, nil
	}
	if err := s.Send(SendOptions{
		To:       to,
		UserID:   userID,
		Lang:     lang,
		Key:      PatreonLinkHintKey,
		Title:    s.T(lang, "email.patreonLink.subject"),
		Template: patreonLinkHintTemplate,
		Data: map[string]any{
			"Tier":  s.tierTitle(lang, tier),
			"Email": to,
			"URL":   withUTM(s.domain+"/profile/patreon/link", PatreonLinkHintKey),
		},
	}); err != nil {
		return false, err
	}
	return true, nil
}
