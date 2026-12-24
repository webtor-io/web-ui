package web

import (
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/handlers/session"
	at "github.com/webtor-io/web-ui/services/access_token"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/guestlib"
)

// GuestLibraryMiddleware moves what the session saved before its visitor had an
// account into the account, before any handler of a signed-in request runs. A
// failed merge leaves the page as it is and what was saved for the next request.
// It goes with the last of the keys, see guestlib.
//
// An identity that came from an access token never merges: the token's account
// is not the session's owner. Another site can make a visitor's browser send a
// request with a token of its own, the visitor's session cookie goes along
// (SameSite=None), and the merge would hand the visitor's library to that
// account. The access-token middleware leaves TokenScope next to every user it
// puts in, which tells the two apart.
//
// One round trip to Redis per signed-in request with a session id.
func GuestLibraryMiddleware(g *guestlib.Store, pg *cs.PG) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, u := c.Request.Context(), auth.GetUserFromContext(c)
		if u.HasAuth() && ctx.Value(at.TokenScope{}) == nil {
			n, err := g.Merge(ctx, pg.Get(), session.ID(c), u.ID)
			if err != nil && !clientGone(ctx, err) {
				log.WithError(err).WithField("user_id", u.ID).Warn("guest library merge failed")
			}
			if n > 0 {
				log.WithField("user_id", u.ID).WithField("n", n).Info("guest library merged")
			}
		}
		c.Next()
	}
}
