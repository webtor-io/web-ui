package auth

import (
	"net/url"
	"time"

	"github.com/pkg/errors"
	"github.com/supertokens/supertokens-golang/recipe/passwordless"
	"github.com/supertokens/supertokens-golang/recipe/thirdparty"
	"github.com/supertokens/supertokens-golang/supertokens"
	"github.com/urfave/cli"
)

// SharedAccount reports whether every visitor is one account
// (override-user-email is set), so there is no "who" to give anything to.
func SharedAccount(c *cli.Context) bool {
	return c.String(overrideUserEmail) != ""
}

// AccountFirstSeen is when u's email first appeared on the site: the earliest
// of the account row and every SuperTokens user with that email (third-party
// and passwordless). A failed core lookup is an error, never "no other
// users". Without SuperTokens it is the account row's time. A zero time is an
// error: the webhook refuses it.
//
// ponytail: the SDK's HTTP client has no timeout (querier.go:166), so a hung
// core holds the caller as it holds a sign-in. Upgrade:
// supertokens.SetHTTPClient with a timeout in Init.
func (s *Auth) AccountFirstSeen(u *User) (time.Time, error) {
	if u.CreatedAt.IsZero() {
		return time.Time{}, errors.New("account has no creation time")
	}
	first := u.CreatedAt
	if !s.hasSupetokens {
		return first, nil
	}
	earlier := func(ms uint64) {
		if t := time.UnixMilli(int64(ms)); t.Before(first) {
			first = t
		}
	}
	tp, err := thirdparty.GetUsersByEmail(supertokens.DefaultTenantId, u.Email)
	if err != nil {
		return time.Time{}, coreError(err)
	}
	for _, t := range tp {
		earlier(t.TimeJoined)
	}
	pl, err := passwordless.GetUserByEmail(supertokens.DefaultTenantId, u.Email)
	if err != nil {
		return time.Time{}, coreError(err)
	}
	if pl != nil {
		earlier(pl.TimeJoined)
	}
	return first, nil
}

// coreError keeps the email out of a lookup error: a transport failure is a
// *url.Error, whose text is the core URL with the email in its query.
func coreError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return errors.Wrap(err, "supertokens: users by email")
}
