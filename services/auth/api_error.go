package auth

import (
	defaultErrors "errors"
	"net/http"
	"regexp"

	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/helpers"
)

// onAPIError is SuperTokens' OnSuperTokensAPIError: the SDK's middleware
// calls it with an error from one of its /auth/* APIs that no recipe turned
// into a response. The SDK's default answers http.Error(res, err.Error(),
// 500) and logs nothing, so those 500s (sign-in among them) left only the
// access log line. This one logs the error and answers exactly what the
// default did.
//
// The error's text goes to the log with the credentials RedactURL knows and
// email addresses hidden: it can quote a URL of a core call with an email in
// its query, or an SMTP server's refusal of the recipient.
func onAPIError(err error, req *http.Request, res http.ResponseWriter) {
	if !defaultErrors.As(err, new(loggedError)) {
		log.WithFields(log.Fields{
			"method": req.Method,
			"path":   helpers.RedactURL(req.URL.Path),
			"error":  emailLike.ReplaceAllString(helpers.RedactURL(err.Error()), "<redacted>"),
		}).Error("supertokens api error")
	}
	http.Error(res, err.Error(), http.StatusInternalServerError)
}

// emailLike is an email address, its "@" as is or percent-encoded.
var emailLike = regexp.MustCompile(`(?i)[a-z0-9._%+-]+(?:@|%40)[a-z0-9-]+(?:\.[a-z0-9-]+)+`)

// loggedError is an error its origin has logged already, with more detail
// than onAPIError has; onAPIError answers it without a second entry. Its
// text is the wrapped error's, so the response stays the same.
type loggedError struct{ error }
