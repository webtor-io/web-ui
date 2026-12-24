package j

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/enrich"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/streamprefs"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/thumbnail"
	"github.com/webtor-io/web-ui/services/uploads"
	us "github.com/webtor-io/web-ui/services/user_subtitle"
	"github.com/webtor-io/web-ui/services/vault"
	"github.com/webtor-io/web-ui/services/web"
)

const (
	warmupTimeoutMinFlag            = "warmup-timeout-min"
	warmupNoPeersTimeoutSecFlag     = "warmup-no-peers-timeout-sec"
	warmupSlowPeersTimeoutSecFlag   = "warmup-slow-peers-timeout-sec"
	warmupSeederProbeTimeoutSecFlag = "warmup-seeder-probe-timeout-sec"
	graceRulesEnabledFlag           = "grace-rules-enabled"
	graceDurationSecFlag            = "grace-duration-sec"
	graceRateFlag                   = "grace-rate"
)

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f,
		cli.IntFlag{
			Name:   warmupTimeoutMinFlag,
			Usage:  "warmup timeout min",
			EnvVar: "WARMUP_TIMEOUT_MIN",
			Value:  3,
		},
		cli.IntFlag{
			Name:   warmupNoPeersTimeoutSecFlag,
			Usage:  "warmup watchdog cutoff (sec): if no bytes and no peers within this window, surface the no_peers CTA early",
			EnvVar: "WARMUP_NO_PEERS_TIMEOUT_SEC",
			Value:  60,
		},
		cli.IntFlag{
			Name:   warmupSlowPeersTimeoutSecFlag,
			Usage:  "warmup watchdog cutoff (sec): if downloaded bytes are still below the early-min threshold within this window, surface the no_peers CTA early",
			EnvVar: "WARMUP_SLOW_PEERS_TIMEOUT_SEC",
			Value:  120,
		},
		cli.IntFlag{
			Name:   warmupSeederProbeTimeoutSecFlag,
			Usage:  "warmup seeder fast-path probe budget (sec): time to wait for the first stats SSE event; if all head/tail pieces are already Complete on the pod, the full torrent warmup is skipped. 0 disables the probe.",
			EnvVar: "WARMUP_SEEDER_PROBE_TIMEOUT_SEC",
			Value:  3,
		},
		cli.BoolFlag{
			Name:   graceRulesEnabledFlag,
			Usage:  "enable grace rules",
			EnvVar: "GRACE_RULES_ENABLED",
		},
		cli.IntFlag{
			Name:   graceDurationSecFlag,
			Usage:  "grace duration",
			EnvVar: "GRACE_DURATION_SEC",
			Value:  1200,
		},
		cli.StringFlag{
			Name:   graceRateFlag,
			Usage:  "grace rate",
			EnvVar: "GRACE_RATE",
			Value:  "50M",
		},
	)
}

type Jobs struct {
	q             *job.Queues
	tb            template.Builder[*web.Context]
	api           *api.Api
	enricher      *enrich.Enricher
	i18n          *i18n.Service
	userSubtitles *us.Service
	thumbnail     *thumbnail.Service
	claims        *claims.Claims
	prefs         *streamprefs.Service
	cacheIndex    scripts.CacheIndexer
	warmup        scripts.WarmupSettings
	grace         scripts.GraceSettings
	// poster makes a resource's picture (thumbnail.Service.Generate): a
	// link's load waits for it (waitPoster). nil without the thumbnail service.
	poster func(context.Context, *api.Claims, string) (*models.Thumbnail, error)
	// vault is what the action key (vaultKey) and the no-seeders card's free
	// copy (freeCopy) read of the Vault, nil without one; rewards is what the
	// latter reads of the account's reward.
	vault   vaultReads
	rewards rewardReads
	// secret is SESSION_SECRET: a link's redirect carries the own add signed
	// with it (session.SignOwnAdd).
	secret string
	// uploadsOn is uploads.Enabled: the own-files advice of a link's card.
	uploadsOn bool
	// uploads are the upload runs in flight, by uploadKey (Load).
	uploadsMu sync.Mutex
	uploads   map[string]*job.Job
	// linkRuns are the link runs this pod holds a slot for (linkJobsPerPod).
	linkRuns atomic.Int32
}

// BoostMbps is the speed the viewer of cl starts to watch a torrent at, 0
// without a free window (scripts.GraceSettings).
func (s *Jobs) BoostMbps(cl *api.Claims) int {
	if s == nil {
		return 0
	}
	return s.grace.BoostMbps(cl)
}

// T translates a message key using the language from web.Context.
func (s *Jobs) T(c *web.Context, key string) string {
	return i18n.TranslateWithLocalizer(s.i18n.Localizer(c.Lang), key)
}

// errorFormatter returns an ErrorFormatter that classifies errors and
// translates them to the user's language.
func (s *Jobs) errorFormatter(c *web.Context) job.ErrorFormatter {
	loc := s.i18n.Localizer(c.Lang)
	return func(err error) string {
		key := web.ClassifyError(err)
		// One structured line per error the user actually saw, so the
		// distribution of keys (and how much lands in error.generic) can be
		// read off Loki: {app="web-ui"} |= "user error shown".
		log.WithError(err).WithField("err_key", key).WithField("surface", "job").Info("user error shown")
		if a := web.ErrArgsOf(err); a != nil {
			return i18n.TranslateWithLocalizerPlural(loc, key, a.Count, map[string]any{"Full": a.Full})
		}
		return i18n.TranslateWithLocalizer(loc, key)
	}
}

func New(c *cli.Context, q *job.Queues, tm *template.Manager[*web.Context], api *api.Api, enricher *enrich.Enricher, i18nSvc *i18n.Service, userSubtitles *us.Service, thumb *thumbnail.Service, uc *claims.Claims, prefs *streamprefs.Service, cacheIndex scripts.CacheIndexer, v *vault.Vault, rw *reward.Service) *Jobs {
	s := &Jobs{
		q: q,
		// Jobs render their own cards (load/errors/*): views are registered
		// per owner, and nobody else claims the load/ tree.
		tb:            tm.MustRegisterViews("load/**/*"),
		api:           api,
		enricher:      enricher,
		i18n:          i18nSvc,
		userSubtitles: userSubtitles,
		thumbnail:     thumb,
		claims:        uc,
		prefs:         prefs,
		cacheIndex:    cacheIndex,
		warmup: scripts.WarmupSettings{
			TimeoutMin:            c.Int(warmupTimeoutMinFlag),
			NoPeersTimeoutSec:     c.Int(warmupNoPeersTimeoutSecFlag),
			SlowPeersTimeoutSec:   c.Int(warmupSlowPeersTimeoutSecFlag),
			SeederProbeTimeoutSec: c.Int(warmupSeederProbeTimeoutSecFlag),
			VaultTryDays:          int(c.Duration(vault.VaultResourceTransferTimeoutPeriodFlag) / (24 * time.Hour)),
		},
		grace: scripts.GraceSettings{
			Enabled:     c.Bool(graceRulesEnabledFlag),
			DurationSec: c.Int(graceDurationSecFlag),
			Rate:        c.String(graceRateFlag),
		},
		secret:    c.String(common.SessionSecretFlag),
		uploadsOn: uploads.Enabled(c),
	}
	if thumb.Enabled() {
		s.poster = thumb.Generate
	}
	// A nil *vault.Vault or *reward.Service in the interface would not be nil.
	if v != nil {
		s.vault = v
	}
	if rw != nil {
		s.rewards = rw
	}
	return s
}
