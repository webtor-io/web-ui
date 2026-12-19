package claims

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/lazymap"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
)

type Claims struct {
	*lazymap.LazyMap[*Data]
	cl *Client
	pg *cs.PG
	// anon is the provider's last answer for a visitor with no identity (Get).
	anon atomic.Pointer[Data]
}

type Data = proto.GetResponse

func New(c *cli.Context, cl *Client, pg *cs.PG) *Claims {
	return &Claims{
		cl: cl,
		pg: pg,
		LazyMap: lazymap.New[*Data](&lazymap.Config{
			Expire:      time.Minute,
			ErrorExpire: 10 * time.Second,
		}),
	}
}

// HasProvider answers "is a tier provider configured": by configuration, not
// reachability, so a provider that is down still counts (CLAUDE.md, gating by
// capability). Without one, Fetch answers made-up free-tier claims, which say
// nothing about anyone's subscription.
func (s *Claims) HasProvider() bool {
	return s != nil && s.cl != nil
}

type Request struct {
	Email         string
	PatreonUserID *string
}

func cacheKey(r *Request) string {
	// prefer cache key by patreonID if available, otherwise by email.
	// The pointer must be dereferenced: formatting *string with %v prints
	// the address, which made the key unique per request for patreon-linked
	// users (their claims were effectively never cached).
	patreonUserID := ""
	if r.PatreonUserID != nil {
		patreonUserID = *r.PatreonUserID
	}
	return fmt.Sprintf("email:%v;patreonid:%v", r.Email, patreonUserID)
}

// Fetch queries the claims provider directly, bypassing both caches: this one
// and the provider's own (fresh). For flows that poll for a tier change (e.g.
// right after a payment) — polling through Refresh would Drop hot cache
// entries and race the per-request middleware.
func (s *Claims) Fetch(r *Request) (*Data, error) {
	return s.fetch(r, true)
}

// fetch asks the provider; fresh makes it skip its own cache (about 60 s) and
// read the database.
func (s *Claims) fetch(r *Request, fresh bool) (*Data, error) {
	// No provider configured — the self-hosted case, where nothing sells
	// tiers. Answer with the same synthetic free-tier, no-ads claims the
	// auto-admin path already hands out, rather than dereferencing a nil
	// client. The ordinary request path never reaches here on such an
	// instance (IsAdmin short-circuits in MakeUserClaimsFromContext), but
	// embed's domain lookup asks for a named owner's claims directly and has
	// no such shortcut: without this guard, registering a domain for
	// embedding panics the request.
	if s.cl == nil {
		return s.makeAdminClaims(), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cl, err := s.cl.Get()
	if err != nil {
		return nil, err
	}
	var patreonUserID string
	if r.PatreonUserID != nil {
		patreonUserID = *r.PatreonUserID
	}
	resp, err := cl.Get(ctx, &proto.GetRequest{Email: r.Email, PatreonUserId: patreonUserID, Fresh: fresh})
	if err != nil {
		return nil, errors.WithMessage(err, "failed to get claims")
	}
	return resp, nil
}

// Refresh drops the cached claims for the request and fetches them anew, past
// the provider's cache too, so subsequent Gets observe the current state
// immediately instead of waiting out either cache. For callers that know the
// membership has just changed: a webhook event, a Patreon link.
func (s *Claims) Refresh(r *Request) (*Data, error) {
	s.LazyMap.Drop(cacheKey(r))
	return s.get(r, true)
}

// Get answers a visitor with no identity from the provider's last answer when
// the provider fails. Every such visitor asks the same question, and the
// provider answers it from Postgres: without this, a database outage took
// every anonymous page down with it (2026-10-05, 503 for five minutes). The
// fallback is the provider's real, stale answer, never the synthetic
// no-provider claims: a provider that failed is not one that is absent. With
// no answer on record yet (a pod started during the outage), the error stands.
func (s *Claims) Get(r *Request) (*Data, error) {
	return s.get(r, false)
}

func (s *Claims) get(r *Request, fresh bool) (*Data, error) {
	d, err := s.LazyMap.Get(cacheKey(r), func() (*Data, error) {
		return s.fetch(r, fresh)
	})
	if r.Email != "" || r.PatreonUserID != nil {
		return d, err
	}
	if err == nil {
		s.anon.Store(d)
		return d, nil
	}
	if last := s.anon.Load(); last != nil {
		log.WithError(err).Warn("claims provider failed, serving its last anonymous answer")
		return last, nil
	}
	return nil, err
}

func (s *Claims) makeAdminClaims() *Data {
	return &Data{Context: &proto.Context{
		Tier: &proto.Tier{
			Id:   1,
			Name: "free",
		},
	},
		Claims: &proto.Claims{
			Connection: &proto.Connection{},
			Embed: &proto.Embed{
				NoAds: true,
			},
			Site: &proto.Site{
				NoAds: true,
			},
		},
	}
}

func (s *Claims) MakeUserClaimsFromContext(c *gin.Context) (*Data, error) {
	u := auth.GetUserFromContext(c)
	if auth.IsAdmin(c) {
		return s.makeAdminClaims(), nil
	}
	r, err := s.Get(&Request{
		Email:         u.Email,
		PatreonUserID: u.PatreonUserID,
	})
	if err != nil {
		// Check the error BEFORE touching r — on failure r is nil, so the
		// test-ads deref below would panic.
		return nil, err
	}
	if _, err := c.Cookie("test-ads"); err == nil {
		r.Claims.Site.NoAds = false
	} else if c.Query("test-ads") != "" {
		r.Claims.Site.NoAds = false
	}
	return r, nil
}

type Context struct{}

type TierUpdatedContext struct{}

func GetFromContext(c *gin.Context) *Data {
	if r := c.Request.Context().Value(Context{}); r != nil {
		return r.(*Data)
	}
	return nil
}

func GetTierUpdateFromContext(c *gin.Context) bool {
	if r := c.Request.Context().Value(TierUpdatedContext{}); r != nil {
		return r.(bool)
	}
	return false
}

func (s *Claims) RegisterHandler(r *gin.Engine) {
	r.Use(func(c *gin.Context) {
		ucl, err := s.MakeUserClaimsFromContext(c)
		if err != nil {
			// Feed the error to the centralized ErrorHandler (services/web)
			// without writing a status, so it can render the friendly page.
			_ = c.Error(err)
			c.Abort()
			return
		}

		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), Context{}, ucl))
		db := s.pg.Get()
		if db == nil {
			return
		}
		uc := c.Request.Context().Value(auth.UserContext{})
		u, ok := uc.(*models.User)
		if !ok {
			return
		}
		updated := false
		// A gift pass is never written to "user".tier (Friends Pass, §6.4).
		if tier := RealTierName(ucl); u.Tier != tier {
			u.Tier = tier
			err = models.UpdateUserTier(c.Request.Context(), db, u)
			if err != nil {
				_ = c.AbortWithError(http.StatusInternalServerError, err)
				return
			}
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), auth.UserContext{}, u))
			updated = true
		}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), TierUpdatedContext{}, updated))
		c.Next()
	})
}

// Paid is web-ui's one answer to "is this viewer paid": a tier above free,
// or no claims to read one from.
func Paid(d *Data) bool {
	return d == nil || d.Context == nil || d.Context.Tier == nil || d.Context.Tier.Id > 0
}

func IsPaid(c *gin.Context) {
	d := GetFromContext(c)
	if d == nil {
		c.Next()
		return
	}
	if d.Context.Tier.Id == 0 {
		c.AbortWithStatus(http.StatusPaymentRequired)
	} else {
		c.Next()
	}
}
