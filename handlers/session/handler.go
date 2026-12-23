package session

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-contrib/sessions/redis"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	csrf "github.com/utrack/gin-csrf"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/tracksession"
)

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f,
		cli.StringFlag{
			Name:   common.SessionRedisHostFlag,
			Usage:  "session redis host",
			EnvVar: "REDIS_MASTER_SERVICE_HOST, REDIS_SERVICE_HOST",
		},
		cli.StringFlag{
			Name:   common.SessionRedisPassFlag,
			Usage:  "session redis pass",
			EnvVar: "REDIS_PASS",
		},
		cli.IntFlag{
			Name:   common.SessionRedisPortFlag,
			Usage:  "session redis port",
			EnvVar: "REDIS_MASTER_SERVICE_PORT, REDIS_SERVICE_PORT",
		},
	)
}

// CSRFTokenHeader carries the session's current CSRF token on a CSRF 400.
const CSRFTokenHeader = "X-CSRF-Token"

// A session lives maxAge from its last save. The save that creates it, with
// nothing in it but the CSRF salt, gives firstMaxAge: most are of clients that
// never send the cookie back. A page asks once for the rest (KeepPath).
const (
	maxAge      = 86400 * 30
	firstMaxAge = 86400 * 3
)

// KeepPath is what the first page of a session fetches (layouts/main.html,
// views/embed): a browser that runs scripts keeps its session, and so its place
// in the statistics, for maxAge even if it opens a single page. The fetch is
// keepalive: it outlives the page, or the store would have the session kept and
// the browser would not have the cookie that says so.
const KeepPath = "/session/keep"

type Session struct {
	ID   string
	CSRF string
	// Keep: the page is to fetch KeepPath, the session was never kept.
	Keep bool
}

func RegisterHandler(c *cli.Context, r *gin.Engine, csrfIgnorePrefixes []string) (err error) {
	var store sessions.Store
	if common.SessionRedisConfigured(c) {
		url := fmt.Sprintf("%v:%v", c.String(common.SessionRedisHostFlag), c.Int(common.SessionRedisPortFlag))
		store, err = redis.NewStore(10, "tcp", url, c.String(common.SessionRedisPassFlag), []byte(c.String(common.SessionSecretFlag)))
		if err != nil {
			return err
		}
		if err = tracksession.Install(store); err != nil {
			return err
		}
		log.Infof("using redis store %v", url)
	} else {
		store = cookie.NewStore([]byte(c.String(common.SessionSecretFlag)))
	}
	// A cross-site iframe (the embed flow) only keeps the session if the
	// cookie is SameSite=None, which browsers accept only with Secure -- and
	// a Secure cookie is stored only on https and localhost. So the mode
	// follows the scheme of the configured public origin: on an http
	// instance opened by LAN address a Secure cookie is dropped, every
	// request starts a new session and every CSRF-checked form answers 400
	// (self-hosted#116). Configuration, not the request: behind a TLS
	// terminator the request reaches us as plain http.
	sameSite, secure := http.SameSiteLaxMode, false
	if domain := c.String(common.DomainFlag); servedOverHTTPS(domain) {
		sameSite, secure = http.SameSiteNoneMode, true
	} else {
		log.Infof("DOMAIN %q is not https: the session cookie is SameSite=Lax and not Secure, so a player embedded on another site cannot keep a session; if this instance is served over https, set DOMAIN=https://...", domain)
	}
	opts := sessions.Options{
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   secure,
		HttpOnly: true,
		SameSite: sameSite,
	}
	store.Options(opts)
	firstOpts := opts
	firstOpts.MaxAge = firstMaxAge
	r.Use(sessions.Sessions("session", store))
	r.Use(func(ctx *gin.Context) {
		id := ctx.GetHeader("X-Session-ID")
		if id == "" {
			id, _ = ctx.GetPostForm("_sessionID")
		}
		if id != "" {
			ctx.Request.AddCookie(&http.Cookie{
				Name:  "session",
				Value: id,
			})
		}

	})
	// Before the CSRF middleware, whose error path creates the session too.
	r.Use(func(c *gin.Context) {
		if s := sessions.Default(c); s.Get(csrfSaltKey) == nil {
			s.Options(firstOpts)
		}
	})
	r.Use(csrf.Middleware(csrf.Options{
		Secret: c.String(common.SessionSecretFlag),
		ErrorFunc: func(c *gin.Context) {
			for _, r := range csrfIgnorePrefixes {
				if strings.HasPrefix(c.Request.URL.Path, r) {
					c.Next()
					return
				}
			}
			// The token is derived from a salt kept in the session, and a page
			// holds the one it was rendered with. A tab left playing for hours
			// (audiobooks, mostly) can outlive that session -- its cookie lasts
			// maxAge from the last write, not the last visit -- and then
			// failed every later position save with this 400 until reloaded:
			// 1133 on 2026-11-07, from three tabs. The current token travels
			// back so script callers can carry on. Nothing new is exposed:
			// this answer leaves before the CORS middleware, so another origin
			// cannot read it, and every page here already embeds the token.
			c.Header(CSRFTokenHeader, csrf.GetToken(c))
			c.String(400, "CSRF token mismatch")
			c.Abort()
		},
	}))
	r.Use(func(c *gin.Context) {
		if c.GetHeader("X-Token") != "" {
			csrf.GetToken(c)
		}
	})
	r.Use(func(c *gin.Context) {
		s, token := sessions.Default(c), csrf.GetToken(c)
		// The session exists by now: a save from here on has something to keep.
		s.Options(opts)
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), Session{}, &Session{
			CSRF: token,
			ID:   s.ID(),
			Keep: s.Get(keepAliveKey) == nil,
		}))
	})
	r.GET(KeepPath, func(c *gin.Context) {
		// Without the cookie this is a session of its own, and nobody's: the
		// browser takes no cookies.
		if _, err := c.Cookie("session"); err == nil {
			KeepAlive(c)
		}
		c.Header("Cache-Control", "no-store")
		c.Status(http.StatusNoContent)
	})
	return
}

// servedOverHTTPS answers whether the instance is configured to be served
// over https -- from DOMAIN, never from a probe or the request scheme.
func servedOverHTTPS(domain string) bool {
	return strings.HasPrefix(strings.ToLower(domain), "https://")
}

func GetFromContext(c *gin.Context) *Session {
	if r := c.Request.Context().Value(Session{}); r != nil {
		return r.(*Session)
	}
	return nil
}

// ID is the session id of the request, "" when there is no session.
func ID(c *gin.Context) string {
	if s := GetFromContext(c); s != nil {
		return s.ID
	}
	return ""
}

// csrfSaltKey is where gin-csrf keeps its salt: the first thing in any session.
const csrfSaltKey = "csrfSalt"

// keepAliveKey holds the UTC day of KeepAlive's last save.
const keepAliveKey = "keep-alive-day"

// KeepAlive saves the session again, at most once a UTC day. Its Redis key and
// its cookie live 30 days from the last save, not from the last visit, and the
// guest library is found by the session's id: without this a guest who keeps
// coming back would lose the library with the cookie. Call it before the answer
// is written and before any slow work of the request: it writes the whole
// session back as read at the start of the request, so what another request
// saved in between (its own adds, the return address after sign-in) is lost. A
// failed save is logged.
func KeepAlive(c *gin.Context) {
	s := sessions.Default(c)
	today := time.Now().UTC().Format(time.DateOnly)
	if s.Get(keepAliveKey) == today {
		return
	}
	s.Set(keepAliveKey, today)
	if err := s.Save(); err != nil {
		log.WithError(err).Warn("failed to keep the session alive")
	}
}
