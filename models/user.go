package models

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"

	uuid "github.com/satori/go.uuid"
)

type User struct {
	tableName struct{}  `pg:"user"`
	UserID    uuid.UUID `pg:"user_id,pk"`
	// Email is identity, in both deployments -- never a contact preference.
	// On webtor.io it is what services/claims keys the tier lookup on and
	// what GetOrCreateUser matches Patreon accounts by. In self-hosted it is
	// the literal string "admin", and services/adminauth plus
	// services/auth.registerAdminUser look up that row by
	// `email = 'admin'` on every single request (there is no session-
	// carried user id in that path). Changing Email out from under either
	// mechanism breaks it silently -- see NotificationEmail for where a
	// user-supplied address actually belongs.
	Email string
	// Password holds the argon2id hash of the self-hosted administrator's
	// password (services/adminauth). It is empty for every other user and on
	// every SuperTokens-backed deployment.
	Password      string
	PatreonUserID *string `pg:"patreon_user_id"`
	// PatreonLinkedAt (migration 79) is set only by LinkPatreon, i.e. when the
	// user pressed "Link Patreon" in the profile. It separates an account the
	// patron chose from one GetOrCreateUser made out of a Patreon sign-in:
	// both carry patreon_user_id, but only the linked one must keep its own
	// email when Patreon reports another.
	PatreonLinkedAt *time.Time `pg:"patreon_linked_at"`
	CreatedAt       time.Time
	UpdatedAt       time.Time
	Tier            string
	// NotificationEmail (migration 71) is the confirmed address mail
	// actually goes to, kept deliberately separate from Email/identity --
	// see the comment on Email for why the two must never merge into one
	// column. Nil until a pending address is verified (VerifyPendingEmail).
	// services/notification.RecipientEmail is what picks between this and
	// Email for an outgoing send; read that instead of this field directly.
	NotificationEmail *string `pg:"notification_email"`
	// PendingEmail, PendingEmailToken and PendingEmailExpiresAt (migration
	// 71) carry an address awaiting verification -- see SetPendingEmail and
	// VerifyPendingEmail. All three are nil outside that window: entering a
	// new address overwrites any previous pending one rather than
	// accumulating, and a successful or expired verification clears all
	// three.
	PendingEmail          *string    `pg:"pending_email"`
	PendingEmailToken     *string    `pg:"pending_email_token"`
	PendingEmailExpiresAt *time.Time `pg:"pending_email_expires_at"`
	// OnboardingDoneAt (migration 87) is when nothing was left in the
	// onboarding checklist that this account can do. It only spares the
	// progress query. MarkOnboardingDone sets it, UpdateUserTier clears it.
	OnboardingDoneAt *time.Time `pg:"onboarding_done_at"`
}

// SetPendingEmail stores an address awaiting verification for userID, together
// with the single-use token that confirms it and the token's expiry.
// Deliverability is the caller's job (notification.Deliverable) -- this
// function stores whatever it is given, which is why the handler must check
// first. A second call before the first is confirmed replaces the pending
// state outright (old token included), so a stale link a user forgot about
// simply stops working rather than staying live alongside a newer one.
func SetPendingEmail(ctx context.Context, db *pg.DB, userID uuid.UUID, email, token string, expiresAt time.Time) error {
	_, err := db.Model((*User)(nil)).
		Context(ctx).
		Set("pending_email = ?", email).
		Set("pending_email_token = ?", token).
		Set("pending_email_expires_at = ?", expiresAt).
		Where("user_id = ?", userID).
		Update()
	if err != nil {
		return errors.Wrap(err, "failed to store pending email")
	}
	return nil
}

// VerifyPendingEmail promotes the pending address owned by token to that
// row's notification_email, provided the token has not expired, and clears
// all three pending columns. Returns (false, nil) for a token that matches
// no row or whose row has expired -- the caller cannot and must not
// distinguish the two: telling an unauthenticated GET which one is true
// would leak whether a guessed token was ever valid.
//
// This writes notification_email, never email, and that is not a detail to
// "clean up" later: email is identity on both deployments (see the doc
// comment on User.Email). Concretely, in self-hosted, the admin row's email
// is the literal string "admin", which services/adminauth and
// services/auth.registerAdminUser look up on every request; overwriting it
// here would make that lookup miss on the very next request, which falls
// through to creating a second, empty-password "admin" row and silently
// orphans the operator's account (this happened -- see
// TestGetOrCreateUserAdminLookupSurvivesEmailVerification's negative
// control). On webtor.io the same column feeds the tier lookup and the
// Patreon match. Two separate columns is the fix, not a workaround.
//
// Matching is by token alone, deliberately not combined with a caller-
// supplied user id: the partial unique index on pending_email_token
// (migration 71, WHERE pending_email_token IS NOT NULL) guarantees at most
// one row can hold a given token at a time, so `WHERE pending_email_token =
// token` already can only ever touch the row that owns it. That is what
// makes this safe to call with nothing but the token -- a token belonging to
// user A can only ever promote user A's row, never user B's pending address,
// regardless of who is asking or what user B's own pending state looks
// like. Do not loosen the WHERE clause (e.g. to just the expiry check) to
// "simplify" this: without the token equality, the UPDATE matches every row
// with an unexpired pending address, promoting all of them at once.
func VerifyPendingEmail(ctx context.Context, db *pg.DB, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	res, err := db.Model((*User)(nil)).
		Context(ctx).
		Set("notification_email = pending_email").
		Set("pending_email = NULL").
		Set("pending_email_token = NULL").
		Set("pending_email_expires_at = NULL").
		Where("pending_email_token = ?", token).
		Where("pending_email_expires_at > now()").
		Update()
	if err != nil {
		return false, errors.Wrap(err, "failed to verify pending email")
	}
	return res.RowsAffected() > 0, nil
}

// GetOrCreateUser finds or creates a user.
// If patreonID is provided (non-nil), it first looks up by patreon_member_id.
//   - If found, it updates the email if different and returns the user -- except
//     for an account linked by LinkPatreon, whose email is its own identity.
//
// If not found (or patreonID is nil), it falls back to lookup by email.
//   - If an email user is found and patreonID is provided but missing on the record, it links it,
//     unless the account was linked by LinkPatreon: that one is returned unchanged.
//   - Otherwise, it creates a new user with provided email (and patreonID if given).
func GetOrCreateUser(ctx context.Context, db *pg.DB, email string, patreonUserID *string) (*User, bool, error) {
	user := &User{}

	// 1) If patreonUserID provided, try to find by patreon_member_id
	if patreonUserID != nil {
		err := db.Model(user).
			Context(ctx).
			Where("patreon_user_id = ?", patreonUserID).
			Limit(1).
			Select()
		if err == nil {
			// Update email if it differs. When the new Patreon address
			// already names another account, keep the old one: failing here
			// fails every request of the session and locks the patron out of
			// the paid account.
			if user.Email != email && email != "" && user.PatreonLinkedAt == nil {
				prev := user.Email
				user.Email = email
				_, uerr := db.Model(user).
					Context(ctx).
					Column("email").
					WherePK().
					Update()
				if isUniqueViolation(uerr) {
					user.Email = prev
				} else if uerr != nil {
					return nil, false, uerr
				}
			}
			return user, false, nil
		}
		if !errors.Is(err, pg.ErrNoRows) {
			return nil, false, err
		}
	}

	// 2) Fallback: find by email
	err := db.Model(user).
		Context(ctx).
		Where("email = ?", email).
		Limit(1).
		Select()
	if err == nil {
		// Link patreonUserID if provided and not already set. An account
		// linked with the button keeps the id its user chose: a sign-in with
		// another Patreon account that carries this email must not replace it.
		if patreonUserID != nil && user.PatreonLinkedAt == nil && (user.PatreonUserID == nil || *user.PatreonUserID != *patreonUserID) {
			user.PatreonUserID = patreonUserID
			if _, uerr := db.Model(user).
				Context(ctx).
				Column("patreon_user_id").
				WherePK().
				Update(); uerr != nil {
				return nil, false, uerr
			}
		}
		return user, false, nil
	}
	if !errors.Is(err, pg.ErrNoRows) {
		return nil, false, err // DB error
	}

	// 3) Create new user. Right after sign-in the browser sends two requests
	// with the fresh session at once, both miss step 2 and both get here; the
	// loser hits user_email_key and must take the winner's row via step 2.
	user.Email = email
	user.PatreonUserID = patreonUserID
	_, err = db.Model(user).
		Context(ctx).
		Insert()
	if isUniqueViolation(err) {
		return GetOrCreateUser(ctx, db, email, patreonUserID)
	}
	if err != nil {
		return nil, false, err
	}
	return user, true, nil
}

func isUniqueViolation(err error) bool {
	var pgErr pg.Error
	return errors.As(err, &pgErr) && pgErr.Field('C') == "23505"
}

// LinkPatreon binds patreonUserID to userID and stamps patreon_linked_at. A
// link held by another account moves: it is cleared first, in the same
// transaction, because the unique index on patreon_user_id (migration 79)
// rejects the second UPDATE otherwise. Repeating the call for the same pair
// is harmless apart from refreshing the timestamp.
func LinkPatreon(ctx context.Context, db *pg.DB, userID uuid.UUID, patreonUserID string) error {
	err := db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		if _, err := tx.Exec(`UPDATE "user" SET patreon_user_id = NULL, patreon_linked_at = NULL
			WHERE patreon_user_id = ? AND user_id <> ?`, patreonUserID, userID); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE "user" SET patreon_user_id = ?, patreon_linked_at = now()
			WHERE user_id = ?`, patreonUserID, userID)
		return err
	})
	return errors.Wrap(err, "failed to link patreon")
}

// UnlinkPatreon undoes LinkPatreon on userID: it clears patreon_user_id and
// patreon_linked_at, and only on an account linked with the button. An id a
// Patreon sign-in attached is left alone: the next sign-in would attach it
// again by email. It returns the id it cleared, "" when nothing was linked.
func UnlinkPatreon(ctx context.Context, db *pg.DB, userID uuid.UUID) (string, error) {
	var id string
	_, err := db.WithContext(ctx).QueryOne(pg.Scan(&id), `WITH old AS (
			SELECT user_id, patreon_user_id FROM "user"
			WHERE user_id = ? AND patreon_linked_at IS NOT NULL FOR UPDATE)
		UPDATE "user" u SET patreon_user_id = NULL, patreon_linked_at = NULL
		FROM old WHERE u.user_id = old.user_id
		RETURNING old.patreon_user_id`, userID)
	if errors.Is(err, pg.ErrNoRows) {
		return "", nil
	}
	return id, errors.Wrap(err, "failed to unlink patreon")
}

// GetUserByLinkedPatreonID returns the account that pressed "Link Patreon"
// for patreonUserID, or (nil, nil) when there is none. An account created by
// Patreon sign-in does not count: it has no patreon_linked_at.
func GetUserByLinkedPatreonID(ctx context.Context, db *pg.DB, patreonUserID string) (*User, error) {
	u := &User{}
	err := db.Model(u).
		Context(ctx).
		Where("patreon_user_id = ? AND patreon_linked_at IS NOT NULL", patreonUserID).
		Limit(1).
		Select()
	if errors.Is(err, pg.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to get user by linked patreon id")
	}
	return u, nil
}

// AccountUnused reports whether userID has no trace of use in any of the
// per-user tables below. It is the same criterion as the 2026-12-11
// measurement in the patreon-link design. GetOnboardingProgress is not
// used for it because it looks at only some of these tables.
func AccountUnused(ctx context.Context, db *pg.DB, userID uuid.UUID) (bool, error) {
	var unused bool
	_, err := db.WithContext(ctx).QueryOne(pg.Scan(&unused), `SELECT NOT (
		EXISTS (SELECT 1 FROM library WHERE user_id = ?0)
		OR EXISTS (SELECT 1 FROM access_token WHERE user_id = ?0)
		OR EXISTS (SELECT 1 FROM stremio_addon_url WHERE user_id = ?0)
		OR EXISTS (SELECT 1 FROM stremio_settings WHERE user_id = ?0)
		OR EXISTS (SELECT 1 FROM user_settings WHERE user_id = ?0)
		OR EXISTS (SELECT 1 FROM watch_history WHERE user_id = ?0)
		OR EXISTS (SELECT 1 FROM movie_watchlist WHERE user_id = ?0)
		OR EXISTS (SELECT 1 FROM series_watchlist WHERE user_id = ?0)
		OR EXISTS (SELECT 1 FROM vault.pledge WHERE user_id = ?0)
	)`, userID)
	if err != nil {
		return false, errors.Wrap(err, "failed to check account usage")
	}
	return unused, nil
}

// GetUserByID loads a user record by primary key. Returns (nil, nil) when no
// row is found so callers can distinguish "missing" from a DB error.
func GetUserByID(ctx context.Context, db *pg.DB, userID uuid.UUID) (*User, error) {
	u := &User{}
	err := db.Model(u).
		Context(ctx).
		Where("user_id = ?", userID).
		Limit(1).
		Select()
	if err != nil {
		if errors.Is(err, pg.ErrNoRows) {
			return nil, nil
		}
		return nil, errors.Wrap(err, "failed to load user by id")
	}
	return u, nil
}

// GetUserByEmail finds the account with exactly this email, as
// GetOrCreateUser's lookup does, and never creates one. Returns (nil, nil)
// when there is none.
func GetUserByEmail(ctx context.Context, db *pg.DB, email string) (*User, error) {
	u := &User{}
	err := db.Model(u).
		Context(ctx).
		Where("email = ?", email).
		Limit(1).
		Select()
	if errors.Is(err, pg.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to load user by email")
	}
	return u, nil
}

func DeleteUser(ctx context.Context, db *pg.DB, userID uuid.UUID) error {
	_, err := db.Model((*User)(nil)).
		Context(ctx).
		Where("user_id = ?", userID).
		Delete()
	if err != nil {
		return errors.Wrap(err, "failed to delete user")
	}
	return nil
}

// MarkOnboardingDone stamps onboarding_done_at on an account that has no mark
// yet. A repeated call, or two renders at once, leave the first mark.
//
// tier is the stored tier the decision was made on, "" for none, and the mark
// holds only for it. If the account has another one by now, nothing is written:
// UpdateUserTier found no mark to clear, so one written after it would stay.
func MarkOnboardingDone(ctx context.Context, db *pg.DB, userID uuid.UUID, tier string) error {
	_, err := db.Model((*User)(nil)).
		Context(ctx).
		Set("onboarding_done_at = now()").
		Where("user_id = ?", userID).
		Where("onboarding_done_at IS NULL").
		Where("coalesce(tier, '') = ?", tier).
		Update()
	return errors.Wrap(err, "failed to mark onboarding done")
}

// UpdateUserTier writes u.Tier. A step from a free tier to a paid one also
// clears onboarding_done_at: the mark only spares the progress query, and a
// paid account has steps left that were locked before. u gets the mark as it
// is after the write, for whoever reads the row later in the request.
// An account deleted meanwhile is not an error.
func UpdateUserTier(ctx context.Context, db *pg.DB, u *User) error {
	paid := u.Tier != "" && u.Tier != "free" // as freeTier in handlers/event
	_, err := db.Model(u).
		Context(ctx).
		WherePK().
		Column("tier", "onboarding_done_at").
		// SET reads the row as it was, so tier here is the one being replaced.
		Value("onboarding_done_at",
			"CASE WHEN ? AND coalesce(tier, '') IN ('', 'free') THEN NULL ELSE onboarding_done_at END", paid).
		Returning("onboarding_done_at").
		Update()
	if errors.Is(err, pg.ErrNoRows) {
		return nil // go-pg's answer to RETURNING without a row
	}
	return err
}
