package auth

import (
	log "github.com/sirupsen/logrus"
	"github.com/supertokens/supertokens-golang/recipe/thirdparty/tpmodels"
	"github.com/supertokens/supertokens-golang/supertokens"
)

// verifiedEmailOnly refuses a sign-in whose address the provider has not
// verified. Accounts are matched by email (createUser → GetOrCreateUser), so
// an unverified address would sign its claimant into the account of whoever
// owns it. Without the email the SDK answers NO_EMAIL_GIVEN_BY_PROVIDER
// before asking the core to sign anyone in (thirdparty/api signInUpPOST), and
// processAuth.js tells the viewer why.
func verifiedEmailOnly(p *tpmodels.TypeProvider) *tpmodels.TypeProvider {
	orig := p.GetUserInfo
	p.GetUserInfo = func(tokens tpmodels.TypeOAuthTokens, uc supertokens.UserContext) (tpmodels.TypeUserInfo, error) {
		info, err := orig(tokens, uc)
		if err == nil && info.Email != nil && !info.Email.IsVerified {
			log.WithField("third_party_id", p.ID).Warn("third-party sign-in with an unverified email refused")
			info.Email = nil
		}
		return info, err
	}
	return p
}
