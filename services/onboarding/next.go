package onboarding

import (
	"context"
	"slices"

	"github.com/pkg/errors"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
)

// Surface is a place that shows steps.
type Surface string

const (
	SurfaceChecklist Surface = "checklist"
	// The other two also name the surface in next-step-* events: the card after
	// a download sends all of them, the one at the end of a video
	// next-step-done only.
	SurfaceDownload Surface = "download"
	SurfaceVideoEnd Surface = "video-end"
)

// StepSave saves this torrent: an action on the page's object, not a checklist
// row and not the library step; also a step value of next-step-* events. For a
// guest it is a link to the sign-in.
const StepSave StepKey = "save"

// Def places a step on surfaces.
type Def struct {
	Key      StepKey
	Surfaces []Surface
}

// Registry is every step there is; its order is the priority in Next.
var Registry = []Def{
	{Key: StepAccount, Surfaces: []Surface{SurfaceChecklist}},
	{Key: StepLibrary, Surfaces: []Surface{SurfaceChecklist, SurfaceDownload, SurfaceVideoEnd}},
	{Key: StepStremio, Surfaces: []Surface{SurfaceChecklist, SurfaceDownload}},
	{Key: StepDiscover, Surfaces: []Surface{SurfaceChecklist}},
	{Key: StepVault, Surfaces: []Surface{SurfaceChecklist}},
}

// NextSteps is what a card offers.
type NextSteps struct {
	Main  *Step  // nil: no card
	Quiet []Step // at most two
}

// Has says whether key is among the steps on offer.
func (n NextSteps) Has(key StepKey) bool {
	return n.Main != nil && n.Main.Key == key ||
		slices.ContainsFunc(n.Quiet, func(s Step) bool { return s.Key == key })
}

// Next says what to offer this visitor next on a surface. u is never nil (a
// guest has a zero ID); saveHere says the page's torrent can be saved and is
// not in the visitor's library yet. The save step carries a Key only: its
// wording belongs to the card. On error the result is empty, and the caller
// renders no card.
func (s *Service) Next(ctx context.Context, u *auth.User, d *claims.Data, surface Surface, saveHere bool) (NextSteps, error) {
	if !u.HasAuth() {
		if !saveHere {
			return NextSteps{}, nil
		}
		return NextSteps{Main: &Step{Key: StepSave}}, nil
	}

	var found []Step
	for _, def := range Registry {
		if !slices.Contains(def.Surfaces, surface) {
			continue
		}
		switch def.Key {
		case StepLibrary:
			// Offered even once the library step is done: it is about the
			// torrent on this page.
			if saveHere {
				found = append(found, Step{Key: StepSave})
			}
		case StepStremio:
			if !PaidTier(d) {
				continue
			}
			// The only read, and only once the loop gets here.
			db := s.pg.Get()
			if db == nil {
				continue
			}
			token, err := models.GetAccessTokenByName(ctx, db, u.ID, "stremio")
			if err != nil {
				return NextSteps{}, errors.Wrap(err, "failed to get stremio token")
			}
			if token == nil {
				found = append(found, stremioRow())
			}
		}
	}
	if len(found) == 0 {
		return NextSteps{}, nil
	}
	return NextSteps{Main: &found[0], Quiet: found[1:min(len(found), 3)]}, nil
}
