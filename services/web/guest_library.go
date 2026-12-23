package web

import (
	"sync"

	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/handlers/session"
	at "github.com/webtor-io/web-ui/services/access_token"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/nextstep"
)

const (
	guestLibraryCounterKey = "web.guest_library_counter"
	guestLibraryMergedKey  = "web.guest_library_merged"
	guestLibraryStepKey    = "web.guest_library_step"
)

// GuestLibraryMiddleware serves the guest library to every route registered
// after it. A signed-in request merges what its session saved as a guest into
// the account before any handler runs, so the first page after a sign-in
// already has it; a failed merge leaves the page as it is and the library for
// the next request. A guest's request gets the nav's count, read only if a
// template asks. nil g: nothing.
//
// An identity that came from an access token never merges: the token's account
// is not the session's owner. Another site can make a visitor's browser send a
// request with a token of its own, the visitor's session cookie goes along
// (SameSite=None), and the merge would hand the visitor's library to that
// account. The access-token middleware leaves TokenScope next to every user it
// puts in, which tells the two apart.
//
// ponytail: one round trip per signed-in request with a session id; a session marker would save it if Redis load ever shows it.
func GuestLibraryMiddleware(g *guestlib.Store, pg *cs.PG) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, sid, u := c.Request.Context(), session.ID(c), auth.GetUserFromContext(c)
		switch {
		case !u.HasAuth():
			CountGuestLibrary(c, g)
		case ctx.Value(at.TokenScope{}) != nil: // not the session's own user
		default:
			n, first, err := g.Merge(ctx, pg.Get(), sid, u.ID)
			if err != nil && !clientGone(ctx, err) {
				log.WithError(err).WithField("user_id", u.ID).Warn("guest library merge failed")
			}
			if n > 0 {
				arm := nextstep.FromContext(ctx).Arm
				SetGuestLibraryMerged(c, n, first && arm != nextstep.ArmControl && onboardingOutcome(c, u, arm) == "query")
				log.WithField("user_id", u.ID).WithField("n", n).Info("guest library merged")
			}
		}
		c.Next()
	}
}

// CountGuestLibrary leaves this guest's count for the request's templates and
// returns its reader: one read at most, none until it is asked. A failed read is
// 0, logged unless the visitor left. nil g: 0.
func CountGuestLibrary(c *gin.Context, g *guestlib.Store) func() int {
	ctx, sid := c.Request.Context(), session.ID(c)
	count := sync.OnceValue(func() int {
		n, err := g.Count(ctx, sid)
		if err != nil && !clientGone(ctx, err) {
			log.WithError(err).Warn("failed to count the guest library")
		}
		return n
	})
	SetGuestLibraryCounter(c, count)
	return count
}

// GuestLibraryWrites says whether this request may write to the guest library:
// the store takes writes, there is a session id to keep them under, and the
// visitor is not in the next-steps control group. Reads, removal and the merge
// ask neither: what was saved earlier stays the visitor's.
func GuestLibraryWrites(c *gin.Context, g *guestlib.Store) bool {
	return g.Writes() && session.ID(c) != "" && nextstep.FromContext(c.Request.Context()).Arm != nextstep.ArmControl
}

// SetGuestLibraryCounter leaves count for the request's templates; it runs at
// most once, however many Contexts the handler builds, and not at all if no
// template asks. Exported for render tests.
func SetGuestLibraryCounter(c *gin.Context, count func() int) {
	c.Set(guestLibraryCounterKey, sync.OnceValue(count))
}

// SetGuestLibraryMerged records how many torrents this request's merge moved,
// and whether that finished the library step of the checklist the person sees.
// Exported for render tests.
func SetGuestLibraryMerged(c *gin.Context, n int, step bool) {
	c.Set(guestLibraryMergedKey, n)
	c.Set(guestLibraryStepKey, step)
}

// GuestLibraryCount is the number of torrents this guest saved, for the nav: 0
// for a signed-in request, without the store, and when the read fails. Not for
// templates a job renders after the handler has returned (the action and load
// logs): the gin context may belong to another request by then.
func (c *Context) GuestLibraryCount() int {
	if c.ginCtx == nil {
		return 0
	}
	v, _ := c.ginCtx.Get(guestLibraryCounterKey)
	count, ok := v.(func() int)
	if !ok {
		return 0
	}
	return count()
}

// GuestLibraryMerged is the number of torrents this request's merge moved into
// the account, for the layout's strip; 0 for every other request. Not for
// templates a job renders after the handler has returned, as GuestLibraryCount.
func (c *Context) GuestLibraryMerged() int {
	if c.ginCtx == nil {
		return 0
	}
	return c.ginCtx.GetInt(guestLibraryMergedKey)
}

// GuestLibraryStepDone says the merge finished the checklist's library step: the
// strip comes with confetti, as StepPending's actions do. The merge is every
// request's, so it does not read the checklist: the account had no torrents
// before, and has neither hidden nor finished the checklist.
func (c *Context) GuestLibraryStepDone() bool {
	return c.ginCtx != nil && c.ginCtx.GetBool(guestLibraryStepKey)
}
