package payments

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/pkg/errors"
	"github.com/urfave/cli"
)

// PassClient calls the webhook's Friends Pass API (/pass/*) over the same
// do() as the invoice API: cluster-internal, no auth header. A refusal by the
// rules is a result with OK false and a Reason; an error is only transport or
// a non-200 answer. The link code travels only in request bodies, never in a
// path, so no error text carries it.
type PassClient struct{ c *Client }

// NewPass returns nil without WEBHOOK_SERVICE_HOST. It does not depend on
// USE_PAYMENTS: giving and redeeming a pass sells nothing.
func NewPass(c *cli.Context) *PassClient {
	u := webhookURL(c)
	if u == "" {
		return nil
	}
	return NewPassWith(u)
}

// NewPassWith is a pass client for the webhook at baseURL. The catalog is
// never read through it, so it has no catalog cache.
func NewPassWith(baseURL string) *PassClient {
	return &PassClient{c: &Client{url: baseURL, cl: &http.Client{Timeout: 30 * time.Second}}}
}

// PassUser is the account a /pass/giver or /pass/link call is made for.
type PassUser struct {
	UserID        string `json:"user_id"`
	Email         string `json:"email"`
	PatreonUserID string `json:"patreon_user_id"` // "" = none
}

// PassLink is one gift link as the giver sees it.
type PassLink struct {
	LinkID     string     `json:"link_id"`
	Code       string     `json:"code,omitempty"` // only while State == "active"
	State      string     `json:"state"`          // active | redeemed | expired | revoked
	TierID     int        `json:"tier_id"`        // the link's own tier, not the current offer's
	TierName   string     `json:"tier_name"`
	Days       int        `json:"days"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"` // the link's own deadline
	RedeemedAt *time.Time `json:"redeemed_at"`
}

// PassGiver is what a member may give and the links they gave.
type PassGiver struct {
	State  string     `json:"state"`   // active | paused | none
	TierID int        `json:"tier_id"` // the giver's paid tier, 0 = not paying
	Limit  int        `json:"limit"`   // links per UTC month, 0 unless active; test accounts get their tier's too
	Used   int        `json:"used"`    // links made this UTC month
	Links  []PassLink `json:"links"`   // newest first
}

// PassLinkResult answers PUT /pass/link: the link, or a refusal
// (not_paying, limit).
type PassLinkResult struct {
	OK     bool      `json:"ok"`
	Reason string    `json:"reason"`
	Link   *PassLink `json:"link"`
}

// PassPeekRequest looks a link up for a visitor. Anonymous: Code alone. The
// webhook answers the visitor's refusal (PassPeek.Refusal) only when UserID,
// Email and AccountFirstSeenAt are all set; the empty ones stay out of the
// body, so an anonymous peek is the code and an empty user_id.
type PassPeekRequest struct {
	Code               string    `json:"code"`
	UserID             string    `json:"user_id"`
	Email              string    `json:"email,omitempty"`
	PatreonUserID      string    `json:"patreon_user_id,omitempty"`
	AccountFirstSeenAt time.Time `json:"account_first_seen_at,omitzero"`
}

// PassPeek is a link looked up by its code. Reason (OK false): not_found.
// Refusal is redeem's answer for this visitor (self, not_new,
// already_received, patreon_history, has_tier), only for an active link;
// advisory, redeem checks again.
type PassPeek struct {
	OK            bool       `json:"ok"`
	Reason        string     `json:"reason"`
	Refusal       string     `json:"refusal"`
	State         string     `json:"state"`
	ExpiresAt     time.Time  `json:"expires_at"` // the link's deadline
	TierID        int        `json:"tier_id"`
	TierName      string     `json:"tier_name"`
	Days          int        `json:"days"`
	Mine          bool       `json:"mine"`            // redeemed by the asking user
	PassExpiresAt *time.Time `json:"pass_expires_at"` // only when Mine
}

// PassRedeem activates a link for a user. AccountFirstSeenAt is required.
type PassRedeem struct {
	Code               string    `json:"code"`
	UserID             string    `json:"user_id"`
	Email              string    `json:"email"`
	PatreonUserID      string    `json:"patreon_user_id"`
	AccountFirstSeenAt time.Time `json:"account_first_seen_at"`
}

// PassRedeemResult is the activated pass, or a refusal by the rules.
type PassRedeemResult struct {
	OK            bool      `json:"ok"`
	Reason        string    `json:"reason"`
	PassExpiresAt time.Time `json:"pass_expires_at"`
	TierID        int       `json:"tier_id"`
	TierName      string    `json:"tier_name"`
	Days          int       `json:"days"`
}

func (p *PassClient) Giver(ctx context.Context, u PassUser) (*PassGiver, error) {
	return passCall[PassGiver](ctx, p, http.MethodPost, "/pass/giver", u, "pass giver")
}

// CreateLink is idempotent per linkID: a repeat returns the stored link.
func (p *PassClient) CreateLink(ctx context.Context, linkID string, u PassUser) (*PassLinkResult, error) {
	return passCall[PassLinkResult](ctx, p, http.MethodPut, "/pass/link/"+url.PathEscape(linkID), u, "pass link")
}

// Peek looks a link up; UserID ("" when anonymous) tells the webhook whether
// the asking user is the one who redeemed it.
func (p *PassClient) Peek(ctx context.Context, r PassPeekRequest) (*PassPeek, error) {
	return passCall[PassPeek](ctx, p, http.MethodPost, "/pass/peek", r, "pass peek")
}

func (p *PassClient) Redeem(ctx context.Context, r PassRedeem) (*PassRedeemResult, error) {
	return passCall[PassRedeemResult](ctx, p, http.MethodPost, "/pass/redeem", r, "pass redeem")
}

// PassEnding is a redeemed, unrevoked pass whose term ends in the asked
// window: the letter before a gift ends is written from it.
type PassEnding struct {
	RecipientUserID string    `json:"recipient_user_id"`
	PassExpiresAt   time.Time `json:"pass_expires_at"`
	TierName        string    `json:"tier_name"` // "" when the webhook has no row for the pass's tier
}

// Ending lists the passes that end in [from, to), ordered by their end.
func (p *PassClient) Ending(ctx context.Context, from, to time.Time) ([]PassEnding, error) {
	req := struct {
		From time.Time `json:"from"`
		To   time.Time `json:"to"`
	}{from.UTC(), to.UTC()}
	res, err := passCall[struct {
		Passes []PassEnding `json:"passes"`
	}](ctx, p, http.MethodPost, "/pass/ending", req, "pass ending")
	if err != nil {
		return nil, err
	}
	return res.Passes, nil
}

func passCall[T any](ctx context.Context, p *PassClient, method, path string, in any, what string) (*T, error) {
	var out T
	if err := p.c.do(ctx, method, path, in, &out); err != nil {
		return nil, errors.Wrap(err, what)
	}
	return &out, nil
}
