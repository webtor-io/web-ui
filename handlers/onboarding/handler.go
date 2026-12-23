// Package onboarding lets a person hide the onboarding checklist and bring it
// back: "Hide" on the home card and in its modal, the toggle in the profile.
package onboarding

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	usettings "github.com/webtor-io/web-ui/services/user_settings"
	"github.com/webtor-io/web-ui/services/web"
)

type handler struct {
	settings *usettings.Service
}

func RegisterHandler(r *gin.Engine, settings *usettings.Service) {
	h := &handler{settings: settings}
	r.POST("/onboarding/visibility", auth.HasAuth, h.visibility)
}

// visibility stores show=true|false and sends the form back to its page.
func (h *handler) visibility(c *gin.Context) {
	if nextstep.FromContext(c.Request.Context()).Arm == nextstep.ArmControl {
		// The control arm has no form for this. Nothing is written here, so
		// web.ErrorHandler renders the error page: lib/async.js would put an
		// empty body into the page.
		c.Status(http.StatusNotFound)
		_ = c.Error(web.NewUserError("error.not_found", errors.New("onboarding visibility in the control arm")))
		c.Abort()
		return
	}
	show := c.PostForm("show")
	if show != "true" && show != "false" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	// The modal goes to the home page whatever page it was opened on: its form
	// takes only the modal and the navbar from the answer, any page has both,
	// and the one it was opened on may be slow to render or answer an error. A
	// browser without JS sends no X-Return-Url.
	if c.PostForm("surface") == "modal" || c.GetHeader("X-Return-Url") == "" {
		c.Request.Header.Set("X-Return-Url", i18n.LangPath(i18n.GetLang(c), "/"))
	}
	u := auth.GetUserFromContext(c)
	if err := h.settings.SetOnboardingHidden(c.Request.Context(), u.ID, show == "false"); err != nil {
		web.RedirectWithError(c, err)
		return
	}
	web.RedirectWithSuccess(c)
}
