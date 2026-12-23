package web

import (
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/onboarding"
)

// OnboardingMiddleware makes the activation checklist available to the navbar
// on every page, not only on the home page where the full card lives.
//
// It registers a resolver and does no work itself. That is deliberate: this is
// mounted globally, so it also runs for poster images, Stremio addon polls,
// WebDAV and every other non-HTML route. Querying here would mean one
// checklist lookup per thumbnail on a library page. The query happens only if
// something renders Context.Onboarding, which in practice means a page with a
// navbar.
//
// It lives here rather than in services/onboarding so that package keeps no
// dependency on the web layer: it stays importable (and testable) on its own,
// and services/web is already the home of Context and its middlewares.
//
// Must be mounted AFTER the auth, claims and user settings middlewares — the
// resolver reads the user row, the tier to decide which steps are locked, and
// whether the person hid the checklist. Mounted before the settings, it would
// leave the routes registered between the two without them, and in treatment the
// checklist would be missing there without an error.
func OnboardingMiddleware(svc *onboarding.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		SetOnboardingResolver(c, func() *models.OnboardingChecklist {
			return loadOnboarding(svc, c)
		})
		c.Next()
	}
}

func loadOnboarding(svc *onboarding.Service, c *gin.Context) *models.OnboardingChecklist {
	arm := nextstep.FromContext(c.Request.Context()).Arm
	// Dev-only review mode: render the checklist as a fresh account of the
	// requested tier would see it. It sits above every real gate on purpose —
	// a developer's own account has all steps done, so the genuine resolver can
	// only ever answer nil for them. Gated on gin.Mode() exactly like the
	// streaming-error debug modals; under GIN_MODE=release the query param is
	// inert. &arm=control shows the control group's checklist whatever arm this
	// request is in, and does nothing without the preview.
	if gin.Mode() != gin.ReleaseMode {
		previewArm := arm
		if c.Query("arm") == nextstep.ArmControl {
			previewArm = nextstep.ArmControl
		}
		switch c.Query("onboarding") {
		case "free":
			return svc.Preview(false, previewArm, time.Now())
		case "paid":
			return svc.Preview(true, previewArm, time.Now())
		}
	}
	u := auth.GetUserFromContext(c)
	if u == nil || !u.HasAuth() {
		return nil
	}
	outcome := onboardingOutcome(c, u, arm)
	metrics.OnboardingChecklist(arm, outcome)
	if outcome != "query" {
		return nil
	}
	cl, err := svc.Get(c.Request.Context(), u, claims.GetFromContext(c), arm, time.Now())
	if err != nil {
		// Debug, not Warn: this runs per page render for a slice of users, and
		// a persistent failure would otherwise flood the logs and drown the
		// real error counts.
		log.WithError(err).Debug("failed to build onboarding checklist")
		return nil
	}
	return cl
}

// onboardingOutcome is why u's checklist needs no query, or "query". It is asked
// on every page of a signed-in user, so whoever has nothing to see must not cost
// one. In control that is an account past the activation window. In treatment it
// is one with a mark: done comes with the user row, hidden with the settings
// row, and the request has read both already. Control ignores the marks.
func onboardingOutcome(c *gin.Context, u *auth.User, arm string) string {
	if arm == nextstep.ArmControl {
		// A zero CreatedAt means "unknown" rather than "ancient", so it falls
		// through to the query.
		if !u.CreatedAt.IsZero() && time.Since(u.CreatedAt) >= onboarding.ActivationWindow {
			return "window"
		}
		return "query"
	}
	us := GetUserSettings(c)
	switch {
	case u.OnboardingDoneAt != nil:
		return "done"
	case us == nil:
		// The settings could not be read. The person may have hidden the
		// checklist, and a database that fails needs no query on top.
		return "nosettings"
	case us.OnboardingHiddenAt != nil:
		return "hidden"
	}
	return "query"
}

// StepPending says whether key is an open step of the checklist this person
// sees, so that finishing it is worth confetti (RedirectWithStepDone,
// lib/celebrate.js). Ask before the action: the checklist is read once per
// request. False for the next-steps control group, a visitor without an account
// and whoever hid or finished the checklist.
func StepPending(c *gin.Context, key onboarding.StepKey) bool {
	if nextstep.FromContext(c.Request.Context()).Arm == nextstep.ArmControl {
		return false
	}
	cl := (&Context{ginCtx: c}).Onboarding()
	return cl != nil && slices.ContainsFunc(cl.Steps, func(s onboarding.Step) bool { return s.Key == key && !s.Done })
}
