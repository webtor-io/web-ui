package patreonlink

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"

	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
)

// Variables, not constants, so tests can point them at httptest servers.
var (
	patreonAuthorizeURL = "https://www.patreon.com/oauth2/authorize"
	patreonTokenURL     = "https://www.patreon.com/api/oauth2/token"
)

// Result keys: the profile page renders ?err=<key> as a banner.
const (
	keyLinkedPaid    = "profile.patreon.linkedPaid"
	keyLinkedFree    = "profile.patreon.linkedFree"
	keyLinkedPending = "profile.patreon.linkedPending"
	keyFailed        = "profile.patreon.failed"
)

// patreonTimeout bounds the two Patreon calls together; the shared
// http.Client has no timeout of its own.
const patreonTimeout = 20 * time.Second

type tierSource interface {
	Refresh(*claims.Request) (*claims.Data, error)
}

// vpUpdater is nil when Vault is off.
type vpUpdater interface {
	UpdateUserVPIfExists(context.Context, *auth.User) (*vaultModels.UserVP, error)
}

type linker struct {
	clientID, clientSecret, redirectURI string
	cl                                  *http.Client
	db                                  *pg.DB
	tiers                               tierSource
	vault                               vpUpdater
}

func (l *linker) authorizeURL(state string) string {
	q := url.Values{
		"response_type": {"code"},
		"client_id":     {l.clientID},
		"redirect_uri":  {l.redirectURI},
		"scope":         {"identity"},
		"state":         {state},
	}
	return patreonAuthorizeURL + "?" + q.Encode()
}

// complete turns an authorization code into a link between u and the
// Patreon account that granted it, then syncs the tier the way the Patreon
// event handler does. It always returns the result key to show; a non-nil
// error is for the log. Before the link is saved any failure is keyFailed
// and nothing changes. After it, the key reflects the link: a claims-provider
// that does not answer is keyLinkedPending with its error (the next page asks
// it again), and
// a failed tier or Vault write still reports the tier, since the claims
// middleware and the Vault page both resync on the next request.
//
// ponytail: the userIDs cache in services/auth is not dropped, so for up to
// 10 minutes a Patreon sign-in still lands on the account the link moved away
// from. Only dropping it by that account's SuperTokens user id would fix
// this, and the link flow does not know that id.
func (l *linker) complete(ctx context.Context, u *auth.User, code string) (string, error) {
	pctx, cancel := context.WithTimeout(ctx, patreonTimeout)
	defer cancel()
	token, err := l.exchange(pctx, code)
	if err != nil {
		return keyFailed, err
	}
	p, err := auth.FetchPatreonIdentity(pctx, l.cl, token)
	if err != nil {
		return keyFailed, err
	}
	if err := models.LinkPatreon(ctx, l.db, u.ID, p.ID); err != nil {
		return keyFailed, err
	}

	data, err := l.tiers.Refresh(&claims.Request{Email: u.Email, PatreonUserID: &p.ID})
	if err != nil {
		return keyLinkedPending, errors.Wrap(err, "failed to read claims after linking")
	}
	tier := data.GetContext().GetTier().GetName()
	key := keyLinkedPaid
	if tier == "" || tier == "free" {
		key = keyLinkedFree
	}

	user, err := models.GetUserByID(ctx, l.db, u.ID)
	if err != nil {
		return key, err
	}
	if user == nil {
		return key, errors.Errorf("user %s not found after linking", u.ID)
	}
	if user.Tier != tier {
		user.Tier = tier
		if err := models.UpdateUserTier(ctx, l.db, user); err != nil {
			return key, errors.Wrap(err, "failed to update tier after linking")
		}
	}
	if l.vault != nil {
		if _, err := l.vault.UpdateUserVPIfExists(ctx, &auth.User{
			ID:            user.UserID,
			Email:         user.Email,
			PatreonUserID: user.PatreonUserID,
		}); err != nil {
			return key, errors.Wrap(err, "failed to update vault points after linking")
		}
	}
	return key, nil
}

// exchange trades the authorization code for an access token. Neither the
// code nor the token ever enters an error message.
func (l *linker) exchange(ctx context.Context, code string) (string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {l.clientID},
		"client_secret": {l.clientSecret},
		"redirect_uri":  {l.redirectURI},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, patreonTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.Wrap(err, "patreon token: build request failed")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := l.cl.Do(req)
	if err != nil {
		return "", errors.Wrap(err, "patreon token: http call failed")
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return "", errors.Wrapf(err, "patreon token: read body failed (status %d)", res.StatusCode)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		// A refusal carries no token, and its body names the reason
		// (invalid_grant, a redirect_uri the client does not know).
		return "", errors.Errorf("patreon token: status %d: %.256s", res.StatusCode, body)
	}
	var t struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &t); err != nil || t.AccessToken == "" {
		return "", errors.Errorf("patreon token: no access token in the response (status %d)", res.StatusCode)
	}
	return t.AccessToken, nil
}
