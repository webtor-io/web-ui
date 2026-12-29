package auth

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/adminauth"
	sv "github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/metrics"

	defaultErrors "errors"

	"github.com/gin-contrib/cors"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/supertokens/supertokens-golang/ingredients/emaildelivery"
	"github.com/supertokens/supertokens-golang/recipe/passwordless"
	"github.com/supertokens/supertokens-golang/recipe/passwordless/plessmodels"
	"github.com/supertokens/supertokens-golang/recipe/session"
	"github.com/supertokens/supertokens-golang/recipe/session/errors"
	"github.com/supertokens/supertokens-golang/recipe/session/sessmodels"
	"github.com/supertokens/supertokens-golang/recipe/thirdparty"
	"github.com/supertokens/supertokens-golang/recipe/thirdparty/tpmodels"
	"github.com/supertokens/supertokens-golang/recipe/usermetadata"
	"github.com/supertokens/supertokens-golang/recipe/userroles"
	"github.com/supertokens/supertokens-golang/supertokens"
	"github.com/urfave/cli"
	"github.com/webtor-io/lazymap"
)

const (
	SupertokensHostFlag     = "supertokens-host"
	SupertokensPortFlag     = "supertokens-port"
	supertokensAPIKeyFlag   = "supertokens-api-key"
	googleClientIDFlag      = "google-client-id"
	googleClientSecretFlag  = "google-client-secret"
	PatreonClientIDFlag     = "patreon-client-id"
	PatreonClientSecretFlag = "patreon-client-secret"
	overrideUserEmail       = "override-user-email"
	adminPasswordFlag       = "admin-password"
)

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f,
		cli.StringFlag{
			Name:   SupertokensHostFlag,
			Usage:  "supertokens host",
			Value:  "",
			EnvVar: "SUPERTOKENS_SERVICE_HOST",
		},
		cli.IntFlag{
			Name:   SupertokensPortFlag,
			Usage:  "supertokens port",
			EnvVar: "SUPERTOKENS_SERVICE_PORT",
		},
		cli.StringFlag{
			Name:   supertokensAPIKeyFlag,
			Usage:  "supertokens core api key; empty sends none, for a core without API_KEYS",
			EnvVar: "SUPERTOKENS_API_KEY",
		},
		cli.StringFlag{
			Name:   googleClientIDFlag,
			Usage:  "google oauth client id",
			EnvVar: "GOOGLE_CLIENT_ID",
		},
		cli.StringFlag{
			Name:   googleClientSecretFlag,
			Usage:  "google oauth client secret",
			EnvVar: "GOOGLE_CLIENT_SECRET",
		},
		cli.StringFlag{
			Name:   PatreonClientIDFlag,
			Usage:  "patreon oauth client id",
			EnvVar: "PATREON_CLIENT_ID",
		},
		cli.StringFlag{
			Name:   PatreonClientSecretFlag,
			Usage:  "patreon oauth client secret",
			EnvVar: "PATREON_CLIENT_SECRET",
		},
		cli.StringFlag{
			Name:   overrideUserEmail,
			Usage:  "override user email",
			EnvVar: "OVERRIDE_USER_EMAIL",
		},
		cli.StringFlag{
			Name:   adminPasswordFlag,
			Usage:  "password for the single self-hosted administrator; overrides the stored one and disables changing it from the profile",
			EnvVar: "ADMIN_PASSWORD",
		},
	)
}

type Auth struct {
	url                 string
	apiKey              string
	smtpUser            string
	smtpPass            string
	smtpFrom            string
	smtpSecure          bool
	smtpHost            string
	smtpPort            int
	domain              string
	cl                  *http.Client
	pg                  *cs.PG
	googleClientID      string
	googleClientSecret  string
	patreonClientID     string
	patreonClientSecret string
	hasSupetokens       bool
	overrideUserEmail   string
	adminStore          *adminauth.Store
	// userIDs remembers which web-ui user a SuperTokens user resolved to
	// (resolveUser).
	userIDs *lazymap.LazyMap[uuid.UUID]
}

// userIDsExpire bounds the staleness the userIDs cache adds: a Patreon
// user's email, which GetOrCreateUser rewrites when Patreon reports a new
// one, waits for the entry to expire, and so does a Patreon id a link or
// unlink moved, for a session on another replica (ForgetPatreonSignIn).
const userIDsExpire = 10 * time.Minute

func New(c *cli.Context, cl *http.Client, pg *cs.PG) *Auth {
	return &Auth{
		url:                 "http://" + c.String(SupertokensHostFlag) + ":" + c.String(SupertokensPortFlag),
		hasSupetokens:       c.String(SupertokensHostFlag) != "" && c.String(SupertokensPortFlag) != "",
		apiKey:              c.String(supertokensAPIKeyFlag),
		smtpUser:            c.String(sv.SMTPUserFlag),
		smtpPass:            c.String(sv.SMTPPassFlag),
		smtpFrom:            c.String(sv.SMTPFromFlag),
		smtpHost:            c.String(sv.SMTPHostFlag),
		smtpSecure:          c.BoolT(sv.SMTPSecureFlag),
		smtpPort:            c.Int(sv.SMTPPortFlag),
		domain:              c.String(sv.DomainFlag),
		cl:                  cl,
		pg:                  pg,
		googleClientID:      c.String(googleClientIDFlag),
		googleClientSecret:  c.String(googleClientSecretFlag),
		patreonClientID:     c.String(PatreonClientIDFlag),
		patreonClientSecret: c.String(PatreonClientSecretFlag),
		overrideUserEmail:   c.String(overrideUserEmail),
		adminStore:          adminauth.NewStore(c.String(adminPasswordFlag), adminauth.NewPGRepo(pg)),
		userIDs: lazymap.New[uuid.UUID](&lazymap.Config{
			Expire:      userIDsExpire,
			Capacity:    10000,
			Concurrency: 256,
		}),
	}
}

func (s *Auth) Init() error {
	if !s.hasSupetokens {
		return nil
	}
	fromEmail := s.smtpFrom
	if fromEmail == "" {
		fromEmail = s.smtpUser
	}
	smtpSettings := emaildelivery.SMTPSettings{
		Host: s.smtpHost,
		From: emaildelivery.SMTPFrom{
			Name:  "Webtor",
			Email: fromEmail,
		},
		Username: &s.smtpUser,
		Port:     s.smtpPort,
		Password: s.smtpPass,
		Secure:   s.smtpSecure,
		TLSConfig: &tls.Config{
			ServerName: s.smtpHost,
		},
	}
	apiBasePath := "/auth"
	websiteBasePath := "/auth"
	return supertokens.Init(supertokens.TypeInput{
		// Debug: true,
		OnSuperTokensAPIError: onAPIError,
		Supertokens: &supertokens.ConnectionInfo{
			// https://try.supertokens.com is for demo purposes. Replace this with the address of your core instance (sign up on supertokens.com), or self host a core.
			ConnectionURI: s.url,
			// Sent as the api-key header on every core call; the SDK omits
			// the header when this is empty.
			APIKey: s.apiKey,
		},
		AppInfo: supertokens.AppInfo{
			AppName:         "webtor",
			APIDomain:       s.domain,
			WebsiteDomain:   s.domain,
			APIBasePath:     &apiBasePath,
			WebsiteBasePath: &websiteBasePath,
		},
		RecipeList: []supertokens.Recipe{
			passwordless.Init(plessmodels.TypeInput{
				FlowType: "MAGIC_LINK",
				ContactMethodEmail: plessmodels.ContactMethodEmailConfig{
					Enabled: true,
				},
				Override: &plessmodels.OverrideStruct{APIs: linkCodeOnly},
				EmailDelivery: &emaildelivery.TypeInput{
					Service: passwordless.MakeSMTPService(emaildelivery.SMTPServiceConfig{
						Settings: smtpSettings,
						Override: func(originalImplementation emaildelivery.SMTPInterface) emaildelivery.SMTPInterface {
							*originalImplementation.GetContent = func(input emaildelivery.EmailType, userContext supertokens.UserContext) (emaildelivery.EmailContent, error) {

								email := input.PasswordlessLogin.Email

								// magic link
								urlWithLinkCode := *input.PasswordlessLogin.UrlWithLinkCode
								body := fmt.Sprintf("<a href=\"%v\">Login to your account!</a>", urlWithLinkCode)

								// send some custom email content
								return emaildelivery.EmailContent{
									Body:    body,
									IsHtml:  true,
									Subject: "Login to your account!",
									ToEmail: email,
								}, nil

							}

							return originalImplementation
						},
					}),
				},
			}),
			thirdparty.Init(&tpmodels.TypeInput{
				SignInAndUpFeature: tpmodels.TypeInputSignInAndUp{
					Providers: []tpmodels.ProviderInput{
						{
							Config: tpmodels.ProviderConfig{
								ThirdPartyId: "google",
								Clients: []tpmodels.ProviderClientConfig{
									{
										ClientID:     s.googleClientID,
										ClientSecret: s.googleClientSecret,
									},
								},
							},
							Override: verifiedEmailOnly,
						},
						{
							Config: tpmodels.ProviderConfig{
								ThirdPartyId:          "patreon",
								AuthorizationEndpoint: "https://www.patreon.com/oauth2/authorize",
								TokenEndpoint:         "https://www.patreon.com/api/oauth2/token",
								TokenEndpointBodyParams: map[string]interface{}{
									"grant_type":    "authorization_code",
									"client_id":     s.patreonClientID,
									"client_secret": s.patreonClientSecret,
								},
								Clients: []tpmodels.ProviderClientConfig{
									{
										ClientID:     s.patreonClientID,
										ClientSecret: s.patreonClientSecret,
										Scope:        []string{"identity", "identity[email]"},
									},
								},
							},
							Override: func(originalImplementation *tpmodels.TypeProvider) *tpmodels.TypeProvider {
								originalImplementation.GetUserInfo = func(oAuthTokens map[string]interface{}, userContext *map[string]interface{}) (tpmodels.TypeUserInfo, error) {
									accessToken, _ := oAuthTokens["access_token"].(string)
									user, err := FetchPatreonIdentity(context.Background(), s.cl, accessToken)
									if err != nil {
										var ie *PatreonIdentityError
										if defaultErrors.As(err, &ie) && ie.Status >= 200 && ie.Status < 300 {
											log.WithError(err).WithField("body", ie.Body).Error("patreon identity: invalid response")
										} else if ie != nil {
											log.WithField("status", ie.Status).WithField("body", ie.Body).Error("patreon identity: non-2xx response")
										} else {
											log.WithError(err).Error("patreon identity: fetch failed")
										}
										return tpmodels.TypeUserInfo{}, loggedError{err}
									}
									// Sign-in needs an email; linking (FetchPatreonIdentity) does not.
									if user.Attributes.Email == "" {
										log.WithField("has_id", true).WithField("has_email", false).Error("patreon identity: empty email")
										return tpmodels.TypeUserInfo{}, loggedError{defaultErrors.New("patreon identity: missing email")}
									}
									return tpmodels.TypeUserInfo{
										ThirdPartyUserId: user.ID,
										Email: &tpmodels.EmailStruct{
											ID:         user.Attributes.Email,
											IsVerified: true,
										},
										RawUserInfoFromProvider: tpmodels.TypeRawUserInfoFromProvider{
											FromUserInfoAPI: map[string]interface{}{},
										},
									}, nil
								}
								return originalImplementation
							},
						},
					},
				},
				Override: &tpmodels.OverrideStruct{APIs: func(a tpmodels.APIInterface) tpmodels.APIInterface {
					return s.forgetOnSignIn(codeFlowOnly(a))
				}},
			}),
			session.Init(nil), // initializes session features
			// No dashboard recipe: it served user management at
			// /auth/dashboard to anyone holding a dashboard login, and such a
			// login can be created on the core by any pod that reaches it.
			// Nobody used it.
			usermetadata.Init(nil),
			userroles.Init(nil),
		},
	})
}

type User struct {
	ID            uuid.UUID
	Email         string
	Expired       bool
	PatreonUserID *string
	IsNew         bool
	Tier          string
	// PatreonLinkedAt mirrors models.User.PatreonLinkedAt: set when the
	// Patreon id was linked with the profile button, nil when a Patreon
	// sign-in attached it or there is none.
	PatreonLinkedAt *time.Time
	// CreatedAt is the account's registration time, surfaced so handlers can
	// answer "how old is this account" without a query. Populated on every
	// path that yields a user: GetOrCreateUser selects the full row on lookup
	// and go-pg adds RETURNING for the defaulted column on insert. Callers
	// should still treat a zero value as "don't know" rather than "very old",
	// since it only occurs when there is no user row at all.
	CreatedAt time.Time
	// OnboardingDoneAt mirrors models.User.OnboardingDoneAt, so that a page
	// can skip the checklist without a query.
	OnboardingDoneAt *time.Time
	// NotificationEmail mirrors models.User.NotificationEmail -- the
	// confirmed address a self-hosted operator verified, kept separate from
	// Email (identity) for the reasons on that field's doc comment. Nil on
	// every webtor.io account. Callers picking a mail recipient should go
	// through notification.RecipientEmail(u.Email, u.NotificationEmail)
	// rather than reading either field directly.
	NotificationEmail *string
}

func (s *User) HasAuth() bool {
	return s.ID != uuid.Nil
}

func makeUserFromContext(c *gin.Context) *User {
	u := &User{}
	uc := c.Request.Context().Value(UserContext{})
	su, ok := uc.(*models.User)
	// A type assertion on an interface holding a typed nil (*models.User)(nil)
	// still succeeds -- ok is true even though su is nil -- so nilness must
	// be checked explicitly here rather than folded into `if ok`, or any
	// future path that puts a nil *models.User into the context turns into a
	// dereference below.
	if ok && su != nil {
		u.ID = su.UserID
		u.Email = su.Email
		u.PatreonUserID = su.PatreonUserID
		u.PatreonLinkedAt = su.PatreonLinkedAt
		u.Tier = su.Tier
		u.CreatedAt = su.CreatedAt
		u.OnboardingDoneAt = su.OnboardingDoneAt
		u.NotificationEmail = su.NotificationEmail
	}
	inc := c.Request.Context().Value(IsNewContext{})
	isNew, ok := inc.(bool)
	if ok {
		u.IsNew = isNew
	}
	return u
}

func GetUserFromContext(c *gin.Context) *User {
	if IsAdmin(c) {
		return makeUserFromContext(c)
	}
	// A token-derived identity is whatever services/access_token actually
	// put in the request context, not the mere presence of a query
	// parameter. Trusting the parameter meant any route treated a token as
	// proof of identity even where nothing had resolved or scope-checked it.
	if su, ok := c.Request.Context().Value(UserContext{}).(*models.User); ok && su != nil {
		return makeUserFromContext(c)
	}
	if sessionContainer := session.GetSessionFromRequestContext(c.Request.Context()); sessionContainer != nil {
		return makeUserFromContext(c)
	}
	u := &User{}
	if err := c.Request.Context().Value(ErrorContext{}); err != nil {
		if defaultErrors.As(err.(error), &errors.TryRefreshTokenError{}) {
			u.Expired = true
		}
	}
	return u
}

// EndSession ends the request's session in either auth mode, so the next
// request arrives signed out: it revokes the SuperTokens session and clears
// its cookies, and deletes the password login's mark (EndAdminSession) --
// GET /logout, where account deletion lands, no longer deletes it. A no-op
// without either.
func EndSession(c *gin.Context) error {
	if sess := session.GetSessionFromRequestContext(c.Request.Context()); sess != nil {
		if err := sess.RevokeSession(); err != nil {
			return err
		}
	}
	return EndAdminSession(c)
}

type ErrorContext struct{}

type UserContext struct{}
type IsNewContext struct{}

func (s *Auth) myVerifySession(c *gin.Context, options *sessmodels.VerifySessionOptions, otherHandler http.HandlerFunc) {
	w, r := c.Writer, c.Request
	sess, err := session.GetSession(r, w, options)
	metrics.MarkAt(c, "st-session")
	if err != nil {
		ctx := context.WithValue(r.Context(), ErrorContext{}, err)
		r := r.WithContext(ctx)
		if defaultErrors.As(err, &errors.TryRefreshTokenError{}) {
			// session exists but the access token expired
			if !fromScript(r) {
				otherHandler(w, r)
				return
			}
			// A script gets SuperTokens' 401 "try refresh token" below, which
			// the SDK on every page (layouts/main.html → auth.js) answers by
			// refreshing and retrying. Pages get handlers/auth's interstitial.
		} else if defaultErrors.As(err, &errors.UnauthorizedError{}) {
			otherHandler(w, r)
			return
			// session does not exist anymore — proceed as anonymous
		} else if defaultErrors.As(err, &errors.InvalidClaimError{}) {
			otherHandler(w, r)
			return
			// user is missing some required claim
		}

		// Any remaining error means SuperTokens couldn't handle it — its
		// core is unreachable (auth-DB blip). Hand it to the centralized
		// ErrorHandler (services/web) to render the friendly page, instead
		// of a bare 500. The error is still logged there.
		err = supertokens.ErrorHandler(err, r, w)
		if err != nil {
			_ = c.Error(err)
			c.Abort()
		}
		return
	}
	if sess != nil {
		ctx := context.WithValue(r.Context(), sessmodels.SessionContext, sess)
		u, isNew, err := s.resolveUser(r.Context(), sess, func(name string) { metrics.MarkAt(c, name) })
		if err != nil {
			// App DB unreachable while materializing the user — same class.
			_ = c.Error(err)
			c.Abort()
			return
		}
		ctx = context.WithValue(ctx, UserContext{}, u)
		ctx = context.WithValue(ctx, IsNewContext{}, isNew)
		otherHandler(w, r.WithContext(ctx))
	} else {
		otherHandler(w, r)
	}
}

// resolveUser is createUser with the SuperTokens user -> web-ui user pair
// remembered. The pair does not change (Email is identity, see models.User),
// so a hit skips both SuperTokens core lookups and the get-or-create and
// reads the row by primary key: the user is as fresh as before. Those were
// three calls in a row on every signed-in request, each into Postgres in the
// end (the core keeps its users there); on 2026-10-03 they were most of a
// signed-in page's time before its handler, 1.6 s at worst.
func (s *Auth) resolveUser(ctx context.Context, sess sessmodels.SessionContainer, mark func(string)) (*models.User, bool, error) {
	db := s.pg.Get()
	if db == nil {
		return s.createUser(ctx, sess, mark)
	}
	// A miss is shared by every request of this user waiting on it, so it
	// must not fail them all when the first one's client goes away.
	shared := context.WithoutCancel(ctx)
	return resolveCached(s.userIDs, sess.GetUserID(),
		func() (*models.User, bool, error) { return s.createUser(shared, sess, mark) },
		func(id uuid.UUID) (*models.User, error) {
			defer mark("pg-user")
			return models.GetUserByID(ctx, db, id)
		})
}

// ForgetPatreonSignIn drops this process's remembered web-ui user of
// whoever signs in with the Patreon account patreonUserID, so their next
// request here resolves it through GetOrCreateUser again. The link flow calls
// it after it moves that id. Without SuperTokens there is no Patreon sign-in
// to forget.
//
// ponytail: userIDs is per process, so only the replica that served the link
// or unlink forgets. A session of that sign-in pinned to another replica
// (another browser; ingress cookie affinity) keeps the old account for up to
// userIDsExpire. A new sign-in does not (forgetOnSignIn). Upgrade: broadcast
// the drop to every replica (NATS), or a shorter userIDsExpire.
func (s *Auth) ForgetPatreonSignIn(patreonUserID string) error {
	if !s.hasSupetokens {
		return nil
	}
	u, err := thirdparty.GetUserByThirdPartyInfo(supertokens.DefaultTenantId, "patreon", patreonUserID)
	if err != nil {
		// A transport failure is a *url.Error, whose text is the core URL
		// with the Patreon user id in its query.
		var ue *url.Error
		if defaultErrors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("supertokens: patreon sign-in lookup: %w", err)
	}
	// nil: nobody has signed in with this Patreon account.
	if u != nil {
		s.userIDs.Drop(u.ID)
	}
	return nil
}

// forgetOnSignIn makes a third-party sign-in resolve its web-ui user afresh
// on the replica it lands on, which also serves the session's next requests
// (cookie affinity): a link or unlink served by another replica may have
// moved its Patreon id after this one remembered where it led.
func (s *Auth) forgetOnSignIn(apis tpmodels.APIInterface) tpmodels.APIInterface {
	if apis.SignInUpPOST == nil {
		return apis
	}
	orig := *apis.SignInUpPOST
	f := func(p *tpmodels.TypeProvider, in tpmodels.TypeSignInUpInput, tenantID string, opt tpmodels.APIOptions, uc supertokens.UserContext) (tpmodels.SignInUpPOSTResponse, error) {
		res, err := orig(p, in, tenantID, opt, uc)
		if err == nil && res.OK != nil {
			s.userIDs.Drop(res.OK.User.ID)
		}
		return res, err
	}
	apis.SignInUpPOST = &f
	return apis
}

// errNoUser is create's (nil, nil): createUser's "no user" when no
// database is configured. Passed through as it was, and not kept.
var errNoUser = defaultErrors.New("no user")

// resolveCached is resolveUser's logic: create resolves the user the long
// way (and is all a miss runs), load reads a user by primary key.
func resolveCached(ids *lazymap.LazyMap[uuid.UUID], key string, create func() (*models.User, bool, error), load func(uuid.UUID) (*models.User, error)) (*models.User, bool, error) {
	var u *models.User
	var isNew bool
	resolve := func() (id uuid.UUID, err error) {
		// lazymap does not recover: a panic here would leave the entry
		// loading for good and every later request of this user waiting.
		defer func() {
			if r := recover(); r != nil {
				u, err = nil, fmt.Errorf("resolveUser: panic: %v", r)
			}
		}()
		u, isNew, err = create()
		if err == nil && u == nil {
			err = errNoUser
		}
		if err != nil {
			return uuid.Nil, err
		}
		return u.UserID, nil
	}
	for attempt := 0; ; attempt++ {
		id, err := ids.Get(key, resolve)
		if defaultErrors.Is(err, errNoUser) {
			return nil, false, nil
		}
		if err != nil || u != nil {
			// A miss resolved here, or failed (errors are not kept).
			return u, isNew, err
		}
		got, err := load(id)
		if err != nil || got != nil {
			return got, false, err
		}
		// The row is gone (the account was deleted): resolve afresh through
		// the cache, once, so the new pair is kept.
		ids.Drop(key)
		if attempt == 1 {
			return nil, false, fmt.Errorf("resolveUser: user %s not found after resolving supertokens user %s again", id, key)
		}
	}
}

// mark notes each step for the home page's Server-Timing (metrics.MarkAt).
func (s *Auth) createUser(ctx context.Context, sess sessmodels.SessionContainer, mark func(string)) (u *models.User, isNew bool, err error) {
	db := s.pg.Get()
	if db == nil {
		// No Postgres configured (cs.PG.Get is nil only without a host), so
		// there is no user row to give. Not an outage: a database that is
		// configured and does not answer fails below, and the request with
		// it (myVerifySession) -- it never turns a signed-in user anonymous.
		// The nil user is safe because makeUserFromContext checks for it.
		return
	}
	userID := sess.GetUserID()

	if s.overrideUserEmail != "" {
		return models.GetOrCreateUser(ctx, db, s.overrideUserEmail, nil)
	}

	// Try to get user from passwordless first
	userInfo, err := passwordless.GetUserByID(userID)
	mark("st-passwordless")
	if err == nil && userInfo != nil && userInfo.Email != nil {
		defer mark("pg-user")
		return models.GetOrCreateUser(ctx, db, *userInfo.Email, nil)
	}

	// If not found in passwordless, try third-party
	tpUserInfo, err := thirdparty.GetUserByID(userID)
	mark("st-thirdparty")
	if err == nil && tpUserInfo != nil && tpUserInfo.Email != "" {
		var patreonUserID *string = nil
		if tpUserInfo.ThirdParty.ID == "patreon" {
			patreonUserID = &tpUserInfo.ThirdParty.UserID
		}
		defer mark("pg-user")
		return models.GetOrCreateUser(ctx, db, tpUserInfo.Email, patreonUserID)
	}
	// Every branch above either returned or carried its own error. Getting
	// here with err == nil means supertokens resolved the session but never
	// yielded an email (unreachable today: Google always returns one, and
	// the Patreon override in Init rejects a sign-in without one) -- return
	// an explicit error instead of falling through with u still nil. A bare
	// return here would hand myVerifySession a nil error alongside a nil
	// *models.User, which it would then store in the request context as a
	// typed nil that satisfies makeUserFromContext's type assertion and gets
	// dereferenced.
	if err == nil {
		err = fmt.Errorf("createUser: no email resolved for supertokens user %s", userID)
	}
	return
}

func (s *Auth) verifySession(options *sessmodels.VerifySessionOptions) gin.HandlerFunc {
	return func(c *gin.Context) {
		s.myVerifySession(c, options, func(rw http.ResponseWriter, r *http.Request) {
			c.Request = c.Request.WithContext(r.Context())
			c.Next()
		})
		// we call Abort so that the next handler in the chain is not called, unless we call Next explicitly
		c.Abort()
	}
}

// corsOrigins lists the hosts allowed to make credentialed cross-origin
// requests. Only this site qualifies: the SuperTokens APIDomain and
// WebsiteDomain are the same host, so there is no second origin that needs to
// send cookies here.
//
// An unset domain yields an empty list, which denies every cross-origin
// credentialed request. That is the direction a misconfiguration should fall.
func (s *Auth) corsOrigins() []string {
	d := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(s.domain, "https://"), "http://"), "/")
	if d == "" {
		return nil
	}
	return []string{d}
}

// RegisterHandler wires SuperTokens session handling and its CORS policy.
//
// corsExemptPrefixes are path prefixes the SuperTokens CORS middleware must
// leave alone — the JSON API under /api/v1 owns its own CORS (wildcard,
// bearer-auth, PATCH included), and this global one would otherwise answer
// its preflights first with an origin-echo + credentials policy that both
// lacks PATCH and is wrong for a cookie-less API.
func (s *Auth) RegisterHandler(r *gin.Engine, corsExemptPrefixes ...string) {
	if !s.hasSupetokens {
		r.Use(func(c *gin.Context) {
			// Three states, in order of precedence:
			//   no password configured → open instance, auto-admin (legacy
			//     behaviour) plus a flag the banner renders from;
			//   password configured and the session carries the login mark →
			//     auto-admin;
			//   password configured and no mark → stay anonymous, which lands
			//     the request on HasAuth and from there on /login.
			configured, err := s.adminStore.Configured(c.Request.Context())
			if err != nil && !defaultErrors.Is(err, adminauth.ErrNoDB) {
				// Postgres is configured and does not answer: whether this
				// instance has a password is unknown. Nobody becomes
				// administrator, and nobody is served anonymous either -- on an
				// open instance that is the administrator, bounced to a login
				// form for a password that does not exist. 503 (services/web).
				_ = c.Error(fmt.Errorf("failed to create user: reading the admin password: %w", err))
				c.Abort()
				return
			}
			admin := true
			if !configured {
				ctx := context.WithValue(c.Request.Context(), IsOpenInstanceContext{}, true)
				c.Request = c.Request.WithContext(ctx)
			} else {
				admin = adminSessionActive(c)
			}
			if admin {
				if err := s.registerAdminUser(c); err != nil {
					// The administrator is signed in; a database that does not
					// answer must not serve them the anonymous site. To the
					// error page (services/web), 503.
					_ = c.Error(err)
					c.Abort()
					return
				}
			}
			c.Next()
		})
		return
	}
	// CORS
	//
	// AllowOriginFunc used to return true unconditionally. Combined with
	// AllowCredentials that is the reflected-origin misconfiguration:
	// gin-contrib/cors leaves allowAllOrigins false whenever an origin func
	// is set, so it echoes the caller's Origin into
	// Access-Control-Allow-Origin and always emits
	// Access-Control-Allow-Credentials: true. Since the gin session cookie
	// is deliberately SameSite=None on an https DOMAIN (see handlers/session,
	// the embed flow needs it), that cookie rides a cross-site fetch — so any
	// website could read the body of a page served under it, window._CSRF
	// included.
	//
	// The site is its own only legitimate credentialed origin: APIDomain and
	// WebsiteDomain are the same host here, and nothing cross-origin needs
	// to send credentials. Everything genuinely public (the poster routes,
	// the /s alias, /api/v1) declares its own wildcard CORS *without*
	// credentials, which is the safe combination and is unaffected by this.
	allowedOrigins := map[string]bool{}
	for _, h := range s.corsOrigins() {
		allowedOrigins["https://"+h] = true
		allowedOrigins["http://"+h] = true
	}
	corsHandler := cors.New(cors.Config{
		AllowOriginFunc: func(origin string) bool {
			return allowedOrigins[origin]
		},
		AllowMethods:     []string{"GET", "POST", "DELETE", "PUT", "OPTIONS"},
		AllowHeaders:     append([]string{"content-type"}, supertokens.GetAllCORSHeaders()...),
		MaxAge:           1 * time.Minute,
		AllowCredentials: true,
	})
	r.Use(corsWithExemptions(corsHandler, corsExemptPrefixes))

	r.Use(func(c *gin.Context) {
		supertokens.Middleware(http.HandlerFunc(
			func(rw http.ResponseWriter, r *http.Request) {
				c.Next()
			})).ServeHTTP(c.Writer, c.Request)
		// we call Abort so that the next handler in the chain is not called, unless we call Next explicitly
		c.Abort()
	})
	sessionRequired := false
	r.Use(s.verifySession(&sessmodels.VerifySessionOptions{
		SessionRequired: &sessionRequired,
	}))
}

type IsAdminContext struct{}

// registerAdminUser puts the admin user into the request. Without Postgres
// configured there is no user to put; a configured one that fails is an
// error, never an anonymous request.
func (s *Auth) registerAdminUser(c *gin.Context) error {
	db := s.pg.Get()
	if db == nil {
		return nil
	}
	u, isNew, err := models.GetOrCreateUser(c.Request.Context(), db, "admin", nil)
	if err != nil {
		return fmt.Errorf("failed to create user: %w", err)
	}
	ctx := c.Request.Context()
	ctx = context.WithValue(ctx, UserContext{}, u)
	ctx = context.WithValue(ctx, IsNewContext{}, isNew)
	ctx = context.WithValue(ctx, IsAdminContext{}, true)
	c.Request = c.Request.WithContext(ctx)
	return nil
}

// IsOpenInstanceContext marks a request served by an instance that has no
// administrator password at all.
type IsOpenInstanceContext struct{}

// IsOpenInstance reports whether this instance is running without a password.
// Templates use it to render the "set a password" banner.
func IsOpenInstance(c *gin.Context) bool {
	v := c.Request.Context().Value(IsOpenInstanceContext{})
	open, ok := v.(bool)
	return ok && open
}

// AdminSessionKey is the session entry that records a successful password
// login. It lives in the session store already configured in
// handlers/session, so it inherits that cookie's settings: always HttpOnly,
// Secure only when DOMAIN is https.
const AdminSessionKey = "admin-authenticated"

func adminSessionActive(c *gin.Context) bool {
	v := sessions.Default(c).Get(AdminSessionKey)
	active, ok := v.(bool)
	return ok && active
}

// AdminPasswordActive reports whether the password branch governs this
// request. It is false wherever SuperTokens is configured, which is what
// keeps production untouched.
//
// This is the single place that decision gets made. handlers/auth's GET
// /login and POST /login both call it (via the func value RegisterHandler
// hands them) instead of re-deriving "is the password form active" from
// AdminStore().IsConfigured() themselves — IsConfigured alone is not enough:
// it fails closed (returns true) on a repository error, which is correct for
// self-hosted but would otherwise show the password form on webtor.io during
// a transient Postgres blip if hasSupetokens weren't checked too.
func (s *Auth) AdminPasswordActive(c *gin.Context) bool {
	if s.hasSupetokens {
		return false
	}
	if c == nil {
		return s.adminStore != nil
	}
	return s.adminStore.IsConfigured(c.Request.Context())
}

// AdminStore exposes the password store to the login and profile handlers.
func (s *Auth) AdminStore() *adminauth.Store {
	return s.adminStore
}

// IdentityManagedExternally reports whether an external identity provider
// owns this user's identity. The profile page's password section uses this
// — not AdminPasswordActive — to decide whether to show itself:
// AdminPasswordActive also requires a password to already be configured,
// which is exactly the state this section exists to get the instance out of
// (setting the very first password). When SuperTokens is configured, a
// user's email is also what claims.go keys the tier lookup on and what
// models.GetOrCreateUser matches Patreon accounts by — letting a user edit
// it here would silently detach both, which is why the email section
// depends on this same capability. Callers deciding whether an address is
// theirs to change, or whether a local administrator password may exist at
// all, both belong on this method.
func (s *Auth) IdentityManagedExternally() bool {
	return s.hasSupetokens
}

// NewForAdminPasswordTest builds a minimal Auth exposing only the two fields
// AdminPasswordActive reads. It exists so handlers/auth's tests can exercise
// the real gating decision — not a hand-rolled stand-in for it — without
// going through New(), which needs a live *cli.Context, *cs.PG and
// http.Client that a fast handler-logic test has no business standing up.
// Every other field stays zero; nothing but AdminPasswordActive should be
// called on the result.
func NewForAdminPasswordTest(hasSupertokens bool, store *adminauth.Store) *Auth {
	return &Auth{hasSupetokens: hasSupertokens, adminStore: store}
}

// ForgetAdmin drops the admin identity from this request's context.
//
// The auth middleware resolves the user before any handler runs, so a
// handler that ends the session -- logout -- has already been handed a page
// context saying "signed in as admin". Rendering from it produced a sign-out
// page whose navbar still showed the account that had just been signed out,
// correcting itself only on the next navigation.
//
// Clearing IsAdminContext is enough: GetUserFromContext consults it first,
// and with no access-token query and no SuperTokens session the remaining
// paths yield an anonymous user. The UserContext value is deliberately left
// alone rather than overwritten with a nil *models.User -- an interface
// holding a typed nil is not nil, and that trap has been paid for twice in
// this package already.
func ForgetAdmin(c *gin.Context) {
	ctx := context.WithValue(c.Request.Context(), IsAdminContext{}, false)
	c.Request = c.Request.WithContext(ctx)
}

// EndAdminSession signs the administrator out: POST /logout and account
// deletion (EndSession). It drops the admin from this request and deletes
// the password login's mark from the session. A session without the mark is
// not saved: with SuperTokens it never has one, and a session store that
// does not answer must not stop an account deletion there.
func EndAdminSession(c *gin.Context) error {
	ForgetAdmin(c)
	s := sessions.Default(c)
	if s.Get(AdminSessionKey) == nil {
		return nil
	}
	s.Delete(AdminSessionKey)
	return s.Save()
}

func IsAdmin(c *gin.Context) bool {
	v := c.Request.Context().Value(IsAdminContext{})
	isAdmin, ok := v.(bool)
	if !ok {
		return false
	}
	return isAdmin
}

// HasAuth rejects anonymous requests. It must abort, not merely return:
// gin's handler chain is a loop over a slice, and a middleware that returns
// without aborting hands control straight to the next handler — the 401
// status set here would then be overwritten by whatever that handler wrote,
// and every route behind this middleware would run with an empty user.
//
// A browser navigating to a protected page gets a redirect to the login form;
// everything else keeps the bare 401, because an XHR or an SSE stream cannot
// do anything useful with an HTML page.
func HasAuth(c *gin.Context) {
	u := GetUserFromContext(c)
	if !u.HasAuth() {
		if IsNavigation(c.Request) {
			target := "/login?from=protected"
			if p := c.Request.URL.Path; IsSafeReturnPath(p) {
				target += "&return-url=" + url.QueryEscape(p)
			}
			c.Redirect(http.StatusFound, target)
			c.Abort()
			return
		}
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	c.Next()
}

// fromScript reports whether page script made the request: lib/async.js marks
// its own with X-Requested-With, and fetch, XHR, EventSource and sendBeacon
// carry Sec-Fetch-Dest "empty". Only a script can act on SuperTokens' 401;
// anything else holding an expired token is handed the refresh interstitial.
//
// Telling the script apart by X-Requested-With alone sent every plain fetch
// the interstitial's HTML with a 200: PUT /watch/position reported success
// for saves it never made (~14k a day, 2026-11-06), once an hour of playback
// outlived the access token. Images and media (dest image/video) keep the
// old path, so a subresource never turns into a 401 it did not get before;
// browsers without Fetch Metadata (Safari < 16.4) fall back to the header.
func fromScript(r *http.Request) bool {
	return r.Header.Get("X-Requested-With") == "XMLHttpRequest" || r.Header.Get("Sec-Fetch-Dest") == "empty"
}

// IsNavigation reports whether the request is a browser navigating to a page,
// as opposed to a script fetching data. Sec-Fetch-Mode is authoritative where
// the browser sends it; the Accept check covers the rest.
func IsNavigation(r *http.Request) bool {
	if r.Header.Get("X-Requested-With") == "XMLHttpRequest" {
		return false
	}
	if mode := r.Header.Get("Sec-Fetch-Mode"); mode != "" {
		return mode == "navigate"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// IsSafeReturnPath reports whether p is safe to hand back to /login as
// return-url. The login template renders that value straight into an href
// with no escaping (templates/partials/auth/form.html), so p must be a
// site-relative path that resolves the same way in every browser as it does
// in Go — never something a browser's URL parser rewrites into a
// scheme-relative or off-site reference.
//
// Two escape hatches beyond a literal "//" prefix matter here:
//   - a leading backslash: WHATWG URL parsing normalizes a leading "\" to
//     "/" for special schemes when a browser resolves an href, so
//     "/\evil.com" resolves exactly like "//evil.com" — off-site — even
//     though Go's net/url keeps the backslash verbatim in r.URL.Path and
//     never treats it as a host separator itself.
//   - ASCII control characters (tab, CR, LF, ...): browsers strip these
//     while parsing a URL, so "/\t/evil.com" collapses to "//evil.com" by
//     the time it's dereferenced, even though it looks like an ordinary
//     same-origin path here. Go will decode a percent-encoded control byte
//     (e.g. "%09") straight into r.URL.Path, so this is reachable.
func IsSafeReturnPath(p string) bool {
	if p == "" || p[0] != '/' {
		return false
	}
	if len(p) > 1 && (p[1] == '/' || p[1] == '\\') {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] == 0x7f {
			return false
		}
	}
	return true
}

// corsWithExemptions wraps the credentialed site-origin CORS handler so that
// paths under corsExemptPrefixes never reach it. gin-contrib/cors answers a
// disallowed Origin with 403 before any route runs, so a public surface that
// declares its own wildcard CORS on its route group is unreachable from a
// foreign origin unless its prefix is listed here — the group middleware
// only runs once the request gets past this global one. Exemption means "no
// CORS headers from this handler", not "allow": the surface's own policy is
// what the browser then sees. Incident 2026-09-03: /stremio and the
// /token/<id>/stremio rewrite were missing, so the Stremio web and desktop
// clients (which send Origin) got 403 on every addon call.
func corsWithExemptions(corsHandler gin.HandlerFunc, corsExemptPrefixes []string) gin.HandlerFunc {
	return func(c *gin.Context) {
		for _, p := range corsExemptPrefixes {
			if strings.HasPrefix(c.Request.URL.Path, p) {
				c.Next()
				return
			}
		}
		corsHandler(c)
	}
}
