package j

import (
	"context"
	"fmt"

	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/web"
)

// graceFor is s.grace for this start: the whole file at the try's speed while
// its days run, the ordinary window otherwise. It only reads: a start never
// begins a try. The control group is told of a running one alone: that is the
// account's, whichever browser it is in. What decided is in the job's id
// (GraceSettings.Key): a stored player has the window and the popup of its own
// start.
func (s *Jobs) graceFor(c *web.Context, resourceID, itemID, action string) scripts.GraceSettings {
	g := s.grace // a copy: every start shares s.grace
	if !g.Enabled || action != "stream-video" || !scripts.IsFreeTier(c) {
		return g
	}
	g.Key = "/film/" + c.Arm + "/"
	control := c.Arm == nextstep.ArmControl
	if control && !c.User.HasAuth() {
		return g
	}
	ctx, cancel := context.WithTimeout(context.Background(), vaultKeyTimeout)
	defer cancel()
	st, err := s.rewards.Status(ctx, c.User, c.Claims, reward.KindFilm, reward.Ref{ResourceID: resourceID, ContentID: itemID})
	if err != nil {
		log.WithError(err).WithField("resource_id", resourceID).Warn("failed to read the try of a film")
		g.Key += "unknown/"
		return g
	}
	g.Key += string(st.State) + "/"
	active := st.State == reward.StateActive
	if active {
		g.DurationSec, g.Rate = scripts.WholeFilmSec, fmt.Sprintf("%dM", st.Rate)
	}
	if active || !control {
		g.Film = st
	}
	return g
}
