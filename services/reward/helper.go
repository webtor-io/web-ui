package reward

import (
	"context"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
)

// titleTimeout is what a page waits for what it says of a title to try.
const titleTimeout = 3 * time.Second

// Helper exposes rewards to templates: stremioTitle.
type Helper struct{ s *Service }

func NewHelper(s *Service) *Helper { return &Helper{s} }

// StremioTitle is what the site says of a title to try in Stremio: Title of none
// in particular. nil for the next-steps control group, for which nothing is
// read, where there is nothing to say, and when the read failed: the page is
// then what it is without a trial. Template usage:
//
//	{{ with stremioTitle $.User $.Claims $.Arm }}…{{ end }}
func (h *Helper) StremioTitle(u *auth.User, d *claims.Data, arm string) *Title {
	if arm == nextstep.ArmControl {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), titleTimeout)
	defer cancel()
	t, err := h.s.Title(ctx, u, d, "")
	if err != nil {
		log.WithError(err).Warn("failed to read the title to try in Stremio")
		return nil
	}
	if t.State == StateNone {
		return nil
	}
	return t
}
