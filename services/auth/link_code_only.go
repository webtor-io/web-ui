package auth

import (
	log "github.com/sirupsen/logrus"
	"github.com/supertokens/supertokens-golang/recipe/passwordless/plessmodels"
	"github.com/supertokens/supertokens-golang/supertokens"
)

// linkCodeOnly makes the passwordless consume endpoint accept only the
// magic link. Our flow is MAGIC_LINK: the mail carries just the link and the
// frontend consumes by linkCode (lib/supertokens.js). Yet the core mints a
// short typed code with every link, and the SDK's endpoint takes it together
// with the deviceId that createCode returns to whoever asked. Anyone could
// then request a link for someone else's address and guess its code online,
// each request mailing the owner. Nothing legitimate sends a typed code.
func linkCodeOnly(apis plessmodels.APIInterface) plessmodels.APIInterface {
	if apis.ConsumeCodePOST == nil {
		return apis
	}
	orig := *apis.ConsumeCodePOST
	guarded := func(userInput *plessmodels.UserInputCodeWithDeviceID, linkCode *string, preAuthSessionID string, tenantID string, opt plessmodels.APIOptions, uc supertokens.UserContext) (plessmodels.ConsumeCodePOSTResponse, error) {
		if linkCode == nil {
			l := log.NewEntry(log.StandardLogger())
			if opt.Req != nil {
				l = l.WithField("forwarded_for", opt.Req.Header.Get("X-Forwarded-For")).WithField("user_agent", opt.Req.UserAgent())
			}
			l.Warn("passwordless sign-in with a typed code instead of the link refused")
			return plessmodels.ConsumeCodePOSTResponse{
				GeneralError: &supertokens.GeneralErrorResponse{Message: "Please sign in through the link in the email"},
			}, nil
		}
		return orig(userInput, linkCode, preAuthSessionID, tenantID, opt, uc)
	}
	apis.ConsumeCodePOST = &guarded
	return apis
}
