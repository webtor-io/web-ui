// Package patreonlink lets a signed-in user bind the Patreon account they pay
// from to the account they use. See docs/patreon_link.md.
package patreonlink

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

// stateKey holds the OAuth state between /link and /callback, stateUserKey
// the id of the account that started it, usedStateKey the state the last
// callback took.
const (
	stateKey     = "patreon-link-state"
	stateUserKey = "patreon-link-user"
	usedStateKey = "patreon-link-used"
)

type Handler struct {
	l  *linker
	tb template.Builder[*web.Context]
}

func newHandler(tm *template.Manager[*web.Context], l *linker) *Handler {
	return &Handler{l: l, tb: tm.MustRegisterViews("patreonlink/*").WithLayout("main")}
}

// Enabled answers "can a user link Patreon on this instance": the routes are
// mounted exactly when it is true, so a button must gate on it, not on the
// Patreon flags alone.
func Enabled(c *cli.Context, pg *cs.PG, cl *claims.Claims) bool {
	return len(missing(c, pg, cl)) == 0
}

// missing names the dependencies the flow lacks here, by configuration.
func missing(c *cli.Context, pg *cs.PG, cl *claims.Claims) []string {
	var m []string
	if !auth.PatreonLinkConfigured(c) {
		m = append(m, "Patreon OAuth client")
	}
	if !cl.HasProvider() {
		m = append(m, "claims provider")
	}
	if pg.Get() == nil {
		m = append(m, "Postgres")
	}
	return m
}

// RegisterHandler mounts the flow only where it can run: a Patreon OAuth
// client to authorize against, a tier provider to read the tier from, and
// Postgres to save the link in. Without a provider claims answer a made-up
// "free", which the banner would present as "no membership on Patreon".
//
// A closed gate is said once at startup, naming what is missing: the profile
// button, the /donate hint and the welcome hint vanish without a word
// otherwise.
func RegisterHandler(c *cli.Context, r *gin.Engine, tm *template.Manager[*web.Context], pg *cs.PG, cl *claims.Claims, v *vault.Vault, a *auth.Auth, httpClient *http.Client) {
	if m := missing(c, pg, cl); len(m) > 0 {
		log.WithField("missing", strings.Join(m, ", ")).Info("patreon link is off: profile button, /donate hint and welcome hint hidden")
		return
	}
	register(c, r, tm, pg.Get(), cl, v, a, httpClient)
}

// register is RegisterHandler past its gate; tests reach it with a fake
// tierSource and signInCache.
func register(c *cli.Context, r *gin.Engine, tm *template.Manager[*web.Context], db *pg.DB, tiers tierSource, v *vault.Vault, signIns signInCache, httpClient *http.Client) {
	l := &linker{
		clientID:     c.String(auth.PatreonClientIDFlag),
		clientSecret: c.String(auth.PatreonClientSecretFlag),
		redirectURI:  strings.TrimRight(c.String(common.DomainFlag), "/") + "/profile/patreon/callback",
		cl:           httpClient,
		db:           db,
		tiers:        tiers,
		signIns:      signIns,
	}
	// Only a non-nil Vault goes into the interface: a nil *vault.Vault there
	// is not == nil, and complete would call it.
	if v != nil {
		l.vault = v
	}
	newHandler(tm, l).routes(r)
}

func (h *Handler) routes(r *gin.Engine) {
	g := r.Group("/profile/patreon")
	g.Use(auth.HasAuth)
	g.GET("/link", h.confirm)
	g.POST("/link", h.link)
	g.GET("/callback", h.callback)
	g.GET("/unlink", h.confirmUnlink)
	g.POST("/unlink", h.unlink)
}

// confirm answers the GET that the /donate hint, the letters and the return
// from /login lead to. It only asks, naming the account the membership will
// land on: another site can make a browser open this URL, and a GET that went
// straight to Patreon would bind whatever Patreon account that browser is
// signed in to. The flow starts with the POST from this page, which carries
// the CSRF token.
func (h *Handler) confirm(c *gin.Context) {
	h.tb.Build("patreonlink/confirm").HTML(http.StatusOK, web.NewContext(c))
}

// link starts the OAuth flow. The state is bound to the account that pressed
// the button: the callback fails if another account is signed in by then.
func (h *Handler) link(c *gin.Context) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		log.WithError(err).Error("patreon link: failed to make a state")
		h.done(c, keyFailed)
		return
	}
	state := hex.EncodeToString(b)
	s := sessions.Default(c)
	s.Set(stateKey, state)
	s.Set(stateUserKey, auth.GetUserFromContext(c).ID.String())
	if err := s.Save(); err != nil {
		log.WithError(err).Error("patreon link: failed to keep the state")
		h.done(c, keyFailed)
		return
	}
	c.Redirect(http.StatusFound, h.l.authorizeURL(state))
}

func (h *Handler) callback(c *gin.Context) {
	// Single use: the state leaves the session before anything is checked.
	s := sessions.Default(c)
	want, _ := s.Get(stateKey).(string)
	owner, _ := s.Get(stateUserKey).(string)
	used, _ := s.Get(usedStateKey).(string)
	s.Delete(stateKey)
	s.Delete(stateUserKey)
	if want != "" {
		s.Set(usedStateKey, want)
	}
	if err := s.Save(); err != nil {
		log.WithError(err).Error("patreon link: failed to drop the state")
		h.done(c, keyFailed)
		return
	}
	u := auth.GetUserFromContext(c)
	if e := c.Query("error"); e != "" {
		// The user said no on Patreon's screen: nothing to report.
		if e == "access_denied" {
			h.done(c, "")
			return
		}
		log.WithField("user_id", u.ID).WithField("error", e).Warn("patreon link: authorization refused")
		h.done(c, keyFailed)
		return
	}
	got := c.Query("state")
	// Browsers often open the callback twice within a second. The first
	// request takes the state and reports the result; the repeat must not
	// say "failed" over a link that went through. It reaches neither Patreon
	// nor the database, and a state this browser never used still fails.
	if want == "" && used != "" && subtle.ConstantTimeCompare([]byte(got), []byte(used)) == 1 {
		log.WithField("user_id", u.ID).Info("patreon link: callback repeated")
		h.done(c, "")
		return
	}
	sameUser := owner == u.ID.String()
	if want == "" || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 || !sameUser {
		log.WithField("user_id", u.ID).WithField("has_state", want != "").WithField("same_user", sameUser).Warn("patreon link: state mismatch")
		h.done(c, keyFailed)
		return
	}
	code := c.Query("code")
	if code == "" {
		log.WithField("user_id", u.ID).Warn("patreon link: callback without a code")
		h.done(c, keyFailed)
		return
	}
	key, err := h.l.complete(c.Request.Context(), u, code)
	if err != nil {
		l := log.WithError(err).WithField("user_id", u.ID).WithField("result", key)
		// Pending: the link is saved and only the tier read failed.
		if key == keyLinkedPending {
			l.Warn("patreon link: linked, tier not read")
		} else {
			l.Error("patreon link: failed")
		}
	}
	h.done(c, key)
}

// confirmUnlink asks, as confirm does for the link: the profile's Unlink
// button leads here, and only the POST from this page unlinks.
func (h *Handler) confirmUnlink(c *gin.Context) {
	h.tb.Build("patreonlink/unlink").HTML(http.StatusOK, web.NewContext(c))
}

// unlink undoes the signed-in user's own link. A database failure is the
// error page: no result key says "could not unlink".
func (h *Handler) unlink(c *gin.Context) {
	u := auth.GetUserFromContext(c)
	key, err := h.l.unlink(c.Request.Context(), u)
	if err != nil && key == "" {
		_ = c.AbortWithError(http.StatusInternalServerError, err)
		return
	}
	if err != nil {
		log.WithError(err).WithField("user_id", u.ID).Warn("patreon unlink: unlinked, tier not synced")
	}
	h.done(c, key)
}

// done returns to the profile, with the result key unless it is empty.
func (h *Handler) done(c *gin.Context, key string) {
	target := i18n.LangPath(i18n.GetLang(c), "/profile")
	if key != "" {
		target += "?err=" + key
	}
	c.Redirect(http.StatusFound, target)
}
