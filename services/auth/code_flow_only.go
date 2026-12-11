package auth

import (
	log "github.com/sirupsen/logrus"
	"github.com/supertokens/supertokens-golang/recipe/thirdparty/tpmodels"
	"github.com/supertokens/supertokens-golang/supertokens"
)

// codeFlowOnly makes third-party sign-in accept only the authorization-code
// flow. The SDK also takes ready provider tokens (oAuthTokens) and then skips
// the code exchange — the only step bound to our client id and secret. A
// token issued to any other site's Google or Patreon client would then sign
// its owner's Webtor account in here. Our frontend always sends the code
// (supertokens-web-js signInAndUp → redirectURIInfo), so nothing legitimate
// is refused.
func codeFlowOnly(apis tpmodels.APIInterface) tpmodels.APIInterface {
	if apis.SignInUpPOST == nil {
		return apis
	}
	orig := *apis.SignInUpPOST
	guarded := func(p *tpmodels.TypeProvider, in tpmodels.TypeSignInUpInput, tenantID string, opt tpmodels.APIOptions, uc supertokens.UserContext) (tpmodels.SignInUpPOSTResponse, error) {
		if in.RedirectURIInfo == nil {
			l := log.WithField("third_party_id", p.ID)
			if opt.Req != nil {
				l = l.WithField("forwarded_for", opt.Req.Header.Get("X-Forwarded-For")).WithField("user_agent", opt.Req.UserAgent())
			}
			l.Warn("third-party sign-in without an authorization code refused")
			return tpmodels.SignInUpPOSTResponse{
				GeneralError: &supertokens.GeneralErrorResponse{Message: "Please sign in through the provider's page"},
			}, nil
		}
		return orig(p, in, tenantID, opt, uc)
	}
	apis.SignInUpPOST = &guarded
	return apis
}
