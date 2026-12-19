package gift

import (
	"context"
	"html/template"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/redis/go-redis/v9"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/web"
)

// GiftGiver is the giver block of the profile (partials/profile/gift.html).
type GiftGiver struct {
	State         string // active | paused | below | trial | unavailable
	Tier          string // DisplayTierName of the catalog's pass tier
	Unit          string // PassTerm of the catalog's days
	N             int
	Left, Limit   int
	NextMonthHTML template.HTML // 1st of the next UTC month, with time
	LinkID        string        // uuid.NewV4 for the create form, new on every render
	Links         []GiftLink
}

// GiftLink is one of the giver's links.
type GiftLink struct {
	State  string        // active | redeemed | expired | revoked
	URL    string        // g.domain + "/gift/" + code, active only, and not while paused
	AtHTML template.HTML // active/expired: expires_at; redeemed: redeemed_at; revoked: ""
}

// Giver is the giver block for u, nil for none. The gift on offer is the
// catalog's; a catalog not loaded yet is "unavailable" without asking the
// webhook, a catalog without friends_pass is no block.
func (g *Gifts) Giver(ctx context.Context, u *auth.User, d *claims.Data) *GiftGiver {
	if !g.Giving() {
		return nil
	}
	cat, fp := g.catalog()
	if cat == nil {
		return &GiftGiver{State: "unavailable"}
	}
	if fp == nil {
		return nil
	}
	gv := &GiftGiver{Tier: offer.DisplayTierName(fp.TierName)}
	gv.Unit, gv.N = offer.PassTerm(fp.Days)
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	r, err := g.pass.Giver(ctx, passUser(u))
	if err != nil {
		log.WithError(err).WithField("user_id", u.ID.String()).Warn("gift: failed to read the giver")
		return &GiftGiver{State: "unavailable"}
	}
	switch r.State {
	case "active":
		gv.State = "active"
		gv.Limit = r.Limit
		gv.Left = max(r.Limit-r.Used, 0)
		now := g.now().UTC()
		gv.NextMonthHTML = web.LocalTimeHTML(time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC), true)
		gv.LinkID = uuid.NewV4().String()
		for _, l := range r.Links {
			gv.Links = append(gv.Links, g.link(l))
		}
	case "paused":
		gv.State = "paused"
		// The links sent stay listed. A waiting one gets no address to copy:
		// it cannot be activated until the membership resumes.
		for _, l := range r.Links {
			gl := g.link(l)
			gl.URL = ""
			gv.Links = append(gv.Links, gl)
		}
	case "none":
		switch {
		case r.TierID > 0:
			gv.State = "below"
		// A tier the webhook does not count for giving: a Patreon trial, not a
		// gift.
		case d.GetContext().GetTier().GetId() > 0 && claims.PassExpiresAt(d) == nil:
			gv.State = "trial"
		default:
			return nil
		}
	default:
		log.WithField("state", r.State).Warn("gift: unknown giver state")
		return &GiftGiver{State: "unavailable"}
	}
	return gv
}

// linkURL is a link's address as the giver copies it, in the giver block
// and on their own link's refusal page.
func (g *Gifts) linkURL(code string) string { return g.domain + "/gift/" + code }

func (g *Gifts) link(l payments.PassLink) GiftLink {
	gl := GiftLink{State: l.State}
	switch l.State {
	case "active":
		gl.URL = g.linkURL(l.Code)
		gl.AtHTML = web.LocalTimeHTML(l.ExpiresAt, false)
	case "expired":
		gl.AtHTML = web.LocalTimeHTML(l.ExpiresAt, false)
	case "redeemed":
		if l.RedeemedAt != nil {
			gl.AtHTML = web.LocalTimeHTML(*l.RedeemedAt, false)
		}
	}
	return gl
}

// passUser is u for /pass/giver and /pass/link. The email verbatim: the
// webhook looks it up as claims-provider is asked with it (services/claims).
func passUser(u *auth.User) payments.PassUser {
	p := payments.PassUser{UserID: u.ID.String(), Email: u.Email}
	if u.PatreonUserID != nil {
		p.PatreonUserID = *u.PatreonUserID
	}
	return p
}

// linkLimiter: 5 links in a row, then one per 10 s per account. A double
// click costs nothing anyway (link_id); this stops a loop.
func linkLimiter(rdb redis.UniversalClient) *libapi.RateLimiter {
	return libapi.NewRateLimiterWith(1.0/10.0, 5).WithRedis(rdb, "rl:gift-link")
}

// createLink is the giver block's form. link_id is minted when the form is
// rendered and the webhook is idempotent on it, so a double click spends one
// slot. The async form then renders #gift again.
func (h *Handler) createLink(c *gin.Context) {
	if !h.g.Giving() {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	id, err := uuid.FromString(c.PostForm("link_id"))
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	u := auth.GetUserFromContext(c)
	if _, ok := h.limit.Take(u.ID.String()); !ok {
		web.RedirectWithError(c, web.NewUserError("profile.gift.tooOften", errors.New("gift link rate limit")))
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), writeTimeout)
	defer cancel()
	r, err := h.g.pass.CreateLink(ctx, id.String(), passUser(u))
	if err != nil {
		log.WithError(err).WithField("user_id", u.ID.String()).Error("gift: failed to create a link")
		web.RedirectWithError(c, web.NewUserError("profile.gift.unavailable", err))
		return
	}
	if !r.OK {
		key := "profile.gift.unavailable"
		switch r.Reason {
		case "limit":
			key = "profile.gift.refused.limit"
		case "not_paying":
			key = "profile.gift.refused.notPaying"
		default:
			log.WithField("reason", r.Reason).Warn("gift: a link refusal without a text, shown as unavailable")
		}
		web.RedirectWithError(c, web.NewUserError(key, errors.Errorf("gift link refused: %s", r.Reason)))
		return
	}
	web.RedirectWithSuccess(c)
}
