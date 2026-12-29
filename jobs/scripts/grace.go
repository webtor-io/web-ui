package scripts

import (
	"math"

	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/statusview"
	"github.com/webtor-io/web-ui/services/web"
)

// WholeFilmSec is a window longer than any file: the try of a film.
const WholeFilmSec = math.MaxInt32

// GraceSettings groups grace-rule tuning knobs so call-sites pass a single
// value rather than three loose flags. Wired from CLI/env in jobs.New() and
// threaded through Action script unchanged.
type GraceSettings struct {
	// Enabled gates the whole feature. When false, no grace rules are issued
	// regardless of tier.
	Enabled bool
	// DurationSec is the movie-time window during which THP serves the grace
	// rate. Surfaced to the player JS so it knows when to show the soft
	// signup CTA after the grace window passes.
	DurationSec int
	// Rate is the privileged rate string (e.g. "50M") embedded in the inner
	// grace JWT. THP swaps to this rate while inside the window.
	Rate string
	// Film is the viewer's try of this very file, for the page. nil: nobody
	// asked, it could not be read, or the control group without a running one.
	Film *reward.Status
	// Key is this window's part of the action job's id (Jobs.graceFor), "" where
	// nothing but the settings decided it. Built and placed as VaultKey's.
	Key string
}

// IsFreeTier returns true for both anonymous and explicitly-free authenticated
// users. ApiClaims.Role mirrors claims-provider tier (or empty for anon), so
// this check is the single source of truth for "should we issue grace?".
func IsFreeTier(c *web.Context) bool {
	return c == nil || isFreeRole(c.ApiClaims)
}

func isFreeRole(cl *api.Claims) bool {
	return cl == nil || cl.Role == "" || cl.Role == "free" || cl.Role == "nobody"
}

// BoostMbps is the speed the viewer of cl starts to watch a torrent at, in the
// free window (applyGraceRules); 0 for a viewer who gets no window.
func (g GraceSettings) BoostMbps(cl *api.Claims) int {
	if !g.Enabled || !isFreeRole(cl) {
		return 0
	}
	return int(statusview.RateMbps(g.Rate))
}

// applyGraceRules signs a hash-bound grace token and attaches it as a manifest
// rule on the outgoing primary claims. rest-api copies the X-Token header
// verbatim into the ?token= query of every signed export URL — so rules reach
// THP without any URL re-signing on our side. Errors are logged but
// non-fatal: the user just falls back to the regular plan rate.
//
// Must be called BEFORE Api.ExportResourceContent so the rules ride along
// inside that request's X-Token header.
//
// The grace token carries the primary's sessionID and domain
// (api.NewGraceClaims): thp limits grace segments per session and counts
// them in the viewer's /session-stats. Needs thp with the (session, rate)
// limiter key and grace-aware stats first (docs/grace_token.md "Session").
func (s *ActionScript) applyGraceRules(sc *StreamContent, hash string, c *web.Context) {
	graceTok, err := s.api.SignClaims(api.NewGraceClaims(c.ApiClaims, hash, s.grace.Rate))
	if err != nil {
		log.WithError(err).Warn("failed to sign grace token")
		return
	}
	c.ApiClaims.Rules = []api.Rule{{
		Kind:        "grace",
		Scope:       "manifest",
		DurationSec: s.grace.DurationSec,
		Token:       graceTok,
	}}
	// Bind the primary token to this infohash too. THP's generic
	// claims["hash"] != src.InfoHash → 403 check then fires on the
	// manifest request itself, not just on the inner grace token at
	// segment time. Closes the "PRIMARY of A reused on torrent B"
	// replay path with no THP changes.
	c.ApiClaims.Hash = hash
	sc.GraceDurationSec = s.grace.DurationSec
	sc.Film = s.grace.Film
	// The tier's number as the claim carries it ("5M" -> 5): the rate the
	// viewer continues at, in the limiter's megabit like every speed the
	// page shows (statusview.RateMbps).
	if m := statusview.RateMbps(c.ApiClaims.Rate); m > 0 {
		sc.GraceFreeRateMbps = int(m)
	}
}
