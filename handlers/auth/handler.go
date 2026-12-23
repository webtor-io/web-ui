package auth

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-contrib/sessions"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/helpers"
	"github.com/webtor-io/web-ui/services/adminauth"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/web"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/webtor-io/web-ui/services/template"
)

type LoginData struct {
	Instruction string
	// Card is non-nil when Instruction is one of the values that maps to a
	// rich contextual sign-in card (vault/library/discover). The template
	// just renders the keys — all routing logic lives here in the handler.
	Card *LoginCard
	// GuestCount: torrents saved in this browser that signing in moves to the
	// account, for from=library only. 0: no line.
	GuestCount int
}

// LoginCard carries i18n keys for the contextual info card on /login. The
// concrete copy is owned by the locales (e.g. vault.signInCard.intro), the
// handler only decides which set of keys applies to the current `from` value.
type LoginCard struct {
	NoteKey     string
	IntroKey    string
	FeatureKeys []string
}

// loginCardFor returns the card descriptor for a given `from` value or nil if
// the `from` doesn't drive a contextual card. Keep the allowed set explicit so
// typos in the URL don't silently render an empty card. The next-steps control
// group keeps the library and Vault texts it had before the guest library.
func loginCardFor(from, arm string) *LoginCard {
	vaultFeature3, libraryNote := "vault.signInCard.feature3Next", "auth.login.libraryNoteNext"
	if arm == nextstep.ArmControl {
		vaultFeature3, libraryNote = "vault.signInCard.feature3", "auth.login.libraryNote"
	}
	switch from {
	case "vault":
		return &LoginCard{
			NoteKey:  "auth.login.vaultNote",
			IntroKey: "vault.signInCard.intro",
			FeatureKeys: []string{
				"vault.signInCard.feature1",
				"vault.signInCard.feature2",
				vaultFeature3,
				"vault.signInCard.feature4",
			},
		}
	case "library":
		return &LoginCard{
			NoteKey:  libraryNote,
			IntroKey: "library.signInCard.intro",
			FeatureKeys: []string{
				"library.signInCard.feature1",
				"library.signInCard.feature2",
				"library.signInCard.feature3",
				"library.signInCard.feature4",
			},
		}
	case "discover":
		return &LoginCard{
			NoteKey:  "auth.login.discoverNote",
			IntroKey: "discover.signInCard.intro",
			FeatureKeys: []string{
				"discover.signInCard.feature1",
				"discover.signInCard.feature2",
				"discover.signInCard.feature3",
				"discover.signInCard.feature4",
			},
		}
	case "donate":
		return &LoginCard{
			NoteKey:  "auth.login.donateNote",
			IntroKey: "donate.signInCard.intro",
			FeatureKeys: []string{
				"donate.signInCard.feature1",
				"donate.signInCard.feature2",
				"donate.signInCard.feature3",
			},
		}
	case "resource":
		// A resource link under RESOURCE_LINKS_REQUIRE_SIGN_IN
		// (handlers/resource signInFirst).
		return &LoginCard{
			NoteKey:  "auth.login.resourceNote",
			IntroKey: "resource.signInCard.intro",
			FeatureKeys: []string{
				"resource.signInCard.feature1",
				"resource.signInCard.feature2",
				"resource.signInCard.feature3",
			},
		}
	case "magnet":
		// A magnet link under MAGNET_LINKS_REQUIRE_SIGN_IN (the /magnet:?…
		// route and /ext/magnet). What an account brings is the resource
		// card's.
		return &LoginCard{
			NoteKey:  "auth.login.magnetNote",
			IntroKey: "magnet.signInCard.intro",
			FeatureKeys: []string{
				"resource.signInCard.feature1",
				"resource.signInCard.feature2",
				"resource.signInCard.feature3",
			},
		}
	case "gift":
		// The gift page (handlers/gift). Without the gift's tier and term:
		// /login has no link code to ask about.
		return &LoginCard{
			NoteKey:  "auth.login.giftNote",
			IntroKey: "gift.signInCard.intro",
		}
	}
	return nil
}

// LogoutData: Confirm renders the sign-out button instead of signing out.
type LogoutData struct {
	Confirm bool
}

type ProcessAuthData struct {
	ReturnURL string
}

type Handler struct {
	tb         template.Builder[*web.Context]
	adminStore *adminauth.Store
	// passwordFormActive is auth.Auth.AdminPasswordActive, bound as a func
	// value so it's the one place login and passwordLogin decide whether the
	// password branch governs the request (see that method's doc for why
	// AdminStore().IsConfigured() alone isn't enough), while still letting
	// tests inject the decision directly without constructing a full
	// *auth.Auth (its fields are unexported outside services/auth).
	passwordFormActive func(*gin.Context) bool
	loginLimiter       *libapi.RateLimiter
	// identityManagedExternally is the capability the SuperTokens-only
	// surfaces hang on: whether an external identity provider owns identity
	// here at all.
	identityManagedExternally bool
	// guest is read for counts only, never merged here (see serve.go). nil
	// without the Redis session store.
	guest *guestlib.Store
}

// PasswordLoginData drives templates/views/auth/password.html. Err carries an
// i18n key rather than a message so the copy stays in the locales.
type PasswordLoginData struct {
	Err string
}

func RegisterHandler(r *gin.Engine, tm *template.Manager[*web.Context], a *auth.Auth, rdb redis.UniversalClient, guest *guestlib.Store) {
	h := &Handler{
		tb: tm.MustRegisterViews("auth/*").WithLayout("main"),
		// Five attempts at once, then one per five seconds. Enough that a
		// mistyped password is never noticed, little enough that guessing is
		// pointless.
		loginLimiter:       libapi.NewRateLimiterWith(0.2, 5).WithRedis(rdb, "rl:login"),
		adminStore:         a.AdminStore(),
		passwordFormActive: a.AdminPasswordActive,

		identityManagedExternally: a.IdentityManagedExternally(),
		guest:                     guest,
	}

	// /login and /logout exist in both worlds: the first serves the local
	// password form, the second deletes the local admin session. Everything
	// else below belongs to the external identity provider and has no
	// meaning without one -- the views behind them load the SuperTokens
	// client, which then talks to an endpoint that is not there.
	//
	// Registering them anyway was not merely untidy. Each answered 200 and
	// shipped that client to the browser, so a request to /refresh,
	// /auth/verify or /auth/callback/google on an instance with no
	// SuperTokens ended in a failed fetch against the configured DOMAIN --
	// a different host entirely when the instance is served from another
	// address. Gate on the capability and the surface simply is not there.
	r.GET("/login", h.login)
	r.POST("/login", h.passwordLogin)
	r.GET("/logout", h.logoutPage)
	r.POST("/logout", h.logout)

	if !a.IdentityManagedExternally() {
		return
	}

	// Sign-in pages start a new session and never read the old one, so they
	// are registered above the expiry middleware: behind it, a magic link
	// opened in a browser still holding an expired token went through the
	// interstitial, and with a dead refresh token on to /login -- with the
	// link's #linkCode gone.
	r.GET("/auth/verify", h.verify)
	r.GET("/auth/callback/google", h.callback)
	r.GET("/auth/callback/patreon", h.callback)
	// Nothing links here. It used to render the interstitial, which with a
	// valid session refreshed and reloaded itself forever.
	r.GET("/refresh", func(c *gin.Context) { c.Redirect(http.StatusFound, "/") })

	// Session expiry is a SuperTokens notion: Expired is set only from its
	// TryRefreshTokenError, and the view this renders exists to hand the
	// refresh back to its client. Both are meaningless -- and unreachable --
	// without the provider, so the middleware is registered with the routes
	// it belongs to rather than always.
	r.Use(func(c *gin.Context) {
		u := auth.GetUserFromContext(c)
		if u != nil && u.Expired {
			h.refresh(c)
			c.Abort()
			return
		}
	})
}

// refresh renders the interstitial a page load gets when its access token
// has expired: auth.js refreshes the session and reloads (templates/views/
// auth/refresh.html). no-store, because a stored copy would answer that
// reload and loop it.
func (s *Handler) refresh(c *gin.Context) {
	// Through the magnet: handler the path is the whole magnet, trackers
	// and their passkeys included.
	f := log.Fields{"path": helpers.RedactURL(c.Request.URL.Path)}
	if d, ok := expiredFor(c.Request); ok {
		f["expired_s"] = int64(d.Seconds())
	}
	log.WithFields(f).Info("session refresh interstitial")
	c.Header("Cache-Control", "no-store")
	ctx := web.NewContext(c)
	ctx.SessionRefresh = true
	s.tb.Build("auth/refresh").HTML(http.StatusOK, ctx)
}

// expiredFor is how long ago the access token expired, read from the "ate"
// (ms) of the SDK's sFrontToken cookie. That cookie is unsigned and written
// by page script, so the value only ever goes to the log above -- it tells
// how long visitors stay away, which is what accessTokenValidity trades
// against -- and never into a decision.
func expiredFor(r *http.Request) (time.Duration, bool) {
	ck, err := r.Cookie("sFrontToken")
	if err != nil {
		return 0, false
	}
	b, err := base64.StdEncoding.DecodeString(ck.Value)
	if err != nil {
		return 0, false
	}
	var ft struct {
		Ate int64 `json:"ate"`
	}
	if json.Unmarshal(b, &ft) != nil || ft.Ate <= 0 {
		return 0, false
	}
	return time.Since(time.UnixMilli(ft.Ate)), true
}

// renderPassword renders auth/password with the given status. It guards
// against a nil tb because Handler values built directly by tests (see
// password_login_test.go) don't wire a template.Builder — that needs the
// full app's multitemplate renderer and i18n helpers, none of which a fast
// handler-logic test should have to stand up. RegisterHandler always sets
// tb, so production never takes the fallback branch.
func (s *Handler) renderPassword(c *gin.Context, code int, data PasswordLoginData) {
	if s.tb == nil {
		c.Status(code)
		return
	}
	s.tb.Build("auth/password").HTML(code, web.NewContext(c).WithData(data))
}

// loginView picks which view GET /login renders and its data. Split out from
// login so a test can check the decision (view name) without needing a
// working template.Builder to render through — see renderPassword's doc for
// why that matters.
func (s *Handler) loginView(c *gin.Context) (view string, data any) {
	// /login is registered before the guest library middleware, and the navbar
	// is drawn anew from this answer: without a count here the guest's library
	// link would disappear. A read, so neither the flag nor the arm is asked.
	saved := func() int { return 0 }
	if !auth.GetUserFromContext(c).HasAuth() {
		saved = web.CountGuestLibrary(c, s.guest)
	}
	if s.passwordFormActive != nil && s.passwordFormActive(c) {
		return "auth/password", PasswordLoginData{}
	}
	// Neither a local password nor an external provider: there is nothing to
	// sign in to, and auth/login below would ship the SuperTokens client to
	// a browser with no server to answer it. An empty view name tells the
	// caller to send the visitor home instead -- which is where an open
	// instance already lets them go.
	if !s.identityManagedExternally {
		return "", nil
	}
	instruction := "default"
	if c.Query("from") != "" {
		instruction = c.Query("from")
	}
	d := LoginData{
		Instruction: instruction,
		Card:        loginCardFor(instruction, nextstep.FromContext(c.Request.Context()).Arm),
	}
	if instruction == "library" {
		d.GuestCount = saved()
	}
	return "auth/login", d
}

func (s *Handler) login(c *gin.Context) {
	// Only a site-relative path is kept: passwordLogin redirects to this
	// value as-is, and processAuth hands it to a link, so anything else made
	// /login?return-url=https://… an open redirect.
	if ru := c.Query("return-url"); ru != "" && auth.IsSafeReturnPath(ru) {
		session := sessions.Default(c)
		session.Set("return-url", ru)
		// A failed save (the session is bounded, see web.maxReturnURL)
		// silently loses the way back after signing in. Not the value: a
		// magnet's trackers may carry a private tracker's key.
		if err := session.Save(); err != nil {
			log.WithError(err).WithField("return_url_len", len(ru)).Warn("failed to keep the return url for after sign-in")
		}
	}
	view, data := s.loginView(c)
	// No view means no way to sign in exists on this instance -- no local
	// password, no external provider. Send the visitor to the page they were
	// heading for instead of rendering a form that cannot authenticate
	// anyone; an instance in this state lets them in anyway.
	if view == "" {
		c.Redirect(http.StatusFound, "/")
		return
	}
	if s.tb == nil {
		c.Status(http.StatusOK)
		return
	}
	s.tb.Build(view).HTML(http.StatusOK, web.NewContext(c).WithData(data))
}

// loginLimiterKey keys the login rate limiter on the direct TCP peer
// (RemoteAddr) rather than c.ClientIP(). ClientIP() trusts X-Forwarded-For,
// and nothing in this application calls gin's SetTrustedProxies — so it
// trusts every proxy and returns the leftmost XFF value, which an attacker
// controls outright. The self-hosted nginx makes this worse, not better: its
// upstream directive is $proxy_add_x_forwarded_for, which *appends* to
// whatever the client already sent instead of replacing it, so a script can
// hand itself a fresh bucket on every single request just by varying that
// header. RemoteAddr can't be spoofed that way — it's the actual socket peer,
// which behind nginx is always 127.0.0.1. That collapses every login attempt
// on this instance into one shared bucket, which is the right brake here, not
// a compromise: a self-hosted instance has exactly one administrator, so
// there is no "other tenant" a global cap could unfairly punish. It slows a
// remote attacker to one attempt per five seconds and never locks the real
// administrator out, since there's nothing IP-specific to lock.
//
// Do not change this to ClientIP(), and do not add SetTrustedProxies to make
// ClientIP() safe here — that would change ClientIP() app-wide (the API
// rate limiter) with production consequences well beyond this form.
func loginLimiterKey(c *gin.Context) string {
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		return c.Request.RemoteAddr
	}
	return host
}

// passwordLogin verifies the single administrator password. A failure returns
// 401 with the form re-rendered — never a redirect, so a script cannot tell
// success from failure by following one.
func (s *Handler) passwordLogin(c *gin.Context) {
	if s.adminStore == nil || s.passwordFormActive == nil || !s.passwordFormActive(c) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	if s.loginLimiter != nil {
		if retryAfter, ok := s.loginLimiter.Take(loginLimiterKey(c)); !ok {
			c.Header("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
			s.renderPassword(c, http.StatusTooManyRequests, PasswordLoginData{Err: "auth.password.tooManyAttempts"})
			return
		}
	}
	if !s.adminStore.Verify(c.Request.Context(), c.PostForm("password")) {
		s.renderPassword(c, http.StatusUnauthorized, PasswordLoginData{Err: "auth.password.wrong"})
		return
	}
	session := sessions.Default(c)
	session.Set(auth.AdminSessionKey, true)
	// Task 5 sends unauthenticated navigations to /login?return-url=<path>,
	// and the GET handler above stashes that value in the session. Send a
	// successful login back where the visitor was headed, then clear it —
	// the same lifecycle processAuth uses for the OAuth/magic-link paths.
	returnURL := "/"
	if v, ok := session.Get("return-url").(string); ok && v != "" {
		returnURL = v
		session.Delete("return-url")
	}
	if err := session.Save(); err != nil {
		s.renderPassword(c, http.StatusInternalServerError, PasswordLoginData{Err: "auth.password.sessionFailed"})
		return
	}
	c.Redirect(http.StatusFound, returnURL)
}

// logoutPage signs nobody out: any site can send a browser here, by a link,
// and on a self-hosted https instance (SameSite=None session cookie) by an
// <img>. A visitor with a session to end gets a button that POSTs with the
// page's CSRF token. One without gets the page as the POST renders it:
// account deletion ends the session and redirects here, and the SuperTokens
// client still has its own state to clear.
func (s *Handler) logoutPage(c *gin.Context) {
	u := auth.GetUserFromContext(c)
	confirm := u.HasAuth() || u.Expired || sessions.Default(c).Get(auth.AdminSessionKey) != nil
	s.tb.Build("auth/logout").HTML(http.StatusOK, web.NewContext(c).WithData(LogoutData{Confirm: confirm}))
}

// logout is POST, behind the session's CSRF check.
func (s *Handler) logout(c *gin.Context) {
	// Before building the context, not after: NewContext reads the user the
	// middleware resolved on the way in, which is still the admin whose
	// session this ends (EndAdminSession forgets them). Without that the
	// sign-out page renders its own navbar as signed in.
	_ = auth.EndAdminSession(c)
	s.tb.Build("auth/logout").HTML(http.StatusOK, web.NewContext(c).WithData(LogoutData{}))
}

func (s *Handler) verify(c *gin.Context) {
	s.processAuth(c, "auth/verify")
}

func (s *Handler) callback(c *gin.Context) {
	s.processAuth(c, "auth/callback")
}

func (s *Handler) processAuth(c *gin.Context, t string) {
	session := sessions.Default(c)
	var returnURL string
	if session.Get("return-url") != nil {
		returnURL = session.Get("return-url").(string)
		session.Delete("return-url")
		_ = session.Save()
	}
	s.tb.Build(t).HTML(http.StatusOK, web.NewContext(c).WithData(&ProcessAuthData{
		ReturnURL: returnURL,
	}))
}
