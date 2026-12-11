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
	log "github.com/sirupsen/logrus"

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
	keyUnlinked      = "profile.patreon.unlinked"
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

// signInCache is services/auth's memory of which account a sign-in resolved
// to.
type signInCache interface {
	ForgetPatreonSignIn(patreonUserID string) error
}

type linker struct {
	clientID, clientSecret, redirectURI string
	cl                                  *http.Client
	db                                  *pg.DB
	tiers                               tierSource
	vault                               vpUpdater
	signIns                             signInCache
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
// Patreon account that granted it, then syncs the tier (resync). It always
// returns the result key to show; a non-nil error is for the log. Before the
// link is saved any failure is keyFailed and nothing changes. After it, the
// key reflects the link: a claims-provider that does not answer is
// keyLinkedPending with its error (the next page asks it again).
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
	tier, read, err := l.resync(ctx, u, &p.ID)
	// A Patreon sign-in with the new id must now open u, and one with the id
	// u held before (attached by a Patreon sign-in, or an earlier link) must
	// stop opening it.
	l.forgetSignIn(p.ID)
	if prev := u.PatreonUserID; prev != nil && *prev != p.ID {
		l.forgetSignIn(*prev)
	}
	switch {
	case !read:
		return keyLinkedPending, err
	case tier == "" || tier == "free":
		return keyLinkedFree, err
	default:
		return keyLinkedPaid, err
	}
}

// unlink undoes a link made with the button on u, then syncs the tier, now
// read by email alone. It returns keyUnlinked, or "" with a nil error when u
// was not linked (a second press), or "" with the error when the database
// failed. After the unlink, an error is a failed tier sync, for the log.
func (l *linker) unlink(ctx context.Context, u *auth.User) (string, error) {
	id, err := models.UnlinkPatreon(ctx, l.db, u.ID)
	if err != nil || id == "" {
		return "", err
	}
	_, _, err = l.resync(ctx, u, nil)
	l.forgetSignIn(id)
	return keyUnlinked, err
}

// forgetSignIn drops services/auth's memory of where a Patreon sign-in with
// id lands, on this replica only (see auth.ForgetPatreonSignIn for the
// others). Failing that only delays the move by up to 10 minutes, so it is
// logged and the flow goes on. It runs after resync: the SuperTokens client
// has no timeout, and a core that hangs must not hold back the tier write.
func (l *linker) forgetSignIn(id string) {
	if err := l.signIns.ForgetPatreonSignIn(id); err != nil {
		log.WithError(err).Warn("patreon link: sign-in cache not dropped, a Patreon sign-in may land on the old account for up to 10 minutes")
	}
}

// resync reads u's tier again now that its Patreon id is patreonID (nil once
// unlinked), writes it and recalculates Vault points, as the Patreon event
// handler does. Writing the tier here means the next Patreon event does not
// see a free -> paid step and send the tier welcome a second time. read is
// false when claims-provider did not answer; nothing is written then. A
// failed write after the read is returned with the tier: the claims
// middleware and the Vault page both resync on the next request.
func (l *linker) resync(ctx context.Context, u *auth.User, patreonID *string) (tier string, read bool, err error) {
	data, err := l.tiers.Refresh(&claims.Request{Email: u.Email, PatreonUserID: patreonID})
	if err != nil {
		return "", false, errors.Wrap(err, "failed to read claims")
	}
	tier = data.GetContext().GetTier().GetName()
	user, err := models.GetUserByID(ctx, l.db, u.ID)
	if err != nil {
		return tier, true, err
	}
	if user == nil {
		return tier, true, errors.Errorf("user %s not found", u.ID)
	}
	if user.Tier != tier {
		user.Tier = tier
		if err := models.UpdateUserTier(ctx, l.db, user); err != nil {
			return tier, true, errors.Wrap(err, "failed to update tier")
		}
	}
	if l.vault != nil {
		if _, err := l.vault.UpdateUserVPIfExists(ctx, &auth.User{
			ID:            user.UserID,
			Email:         user.Email,
			PatreonUserID: user.PatreonUserID,
		}); err != nil {
			return tier, true, errors.Wrap(err, "failed to update vault points")
		}
	}
	return tier, true, nil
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
