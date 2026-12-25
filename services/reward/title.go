package reward

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
)

// TitleChange is how long after its first press a try may move to another
// title.
const TitleChange = 30 * time.Minute

// What ChooseTitle did.
const (
	TitleStarted = "started" // a try was spent on the title
	TitleChanged = "changed" // the latest one moved to it
	TitleOpen    = "open"    // it was the account's already
)

// Title is where an account stands with one Stremio title: a movie or an
// episode.
type Title struct {
	*Status
	// Change is the account's latest try while it may still move to this title.
	Change *models.Reward
}

// Plays: a press of play on this title gets the video.
func (t *Title) Plays() bool {
	return t != nil && (t.State == StateActive || t.State == StateAvailable || t.Change != nil)
}

// Left is how many titles the account may still choose.
func (t *Title) Left() int {
	if t == nil || t.State != StateAvailable {
		return 0
	}
	return t.Resources - t.Used
}

// ChangeMinutes is TitleChange for the texts.
func (t *Title) ChangeMinutes() int { return int(TitleChange.Minutes()) }

// Title is Status of a Stremio title and whether the latest try may still move
// to it. contentID "" asks about none in particular: with no try left the answer
// is then the latest one while it runs, whatever closes the offers.
func (s *Service) Title(ctx context.Context, u *auth.User, d *claims.Data, contentID string) (*Title, error) {
	st, err := s.Status(ctx, u, d, KindStremio, Ref{ContentID: contentID})
	if err != nil {
		return nil, err
	}
	t, r := &Title{Status: st}, st.latest
	// A try that is left goes before what the latest one allows. One that was
	// ended early is over, however young it is.
	if st.State == StateAvailable || st.Reward != nil || r == nil || StateOf(r, time.Now()) != StateActive {
		return t, nil
	}
	if contentID == "" {
		st.keep(r)
	} else if st.State == StateUsed && time.Since(r.StartedAt) < TitleChange {
		t.Change = r
		st.Days, st.Rate = r.Days, deref(r.Rate)
	}
	return t, nil
}

// ChooseTitle spends a try on the title, or moves the latest one to it when none
// is left. ErrUnavailable: the title does not play. A player asks many times for
// one press, and at once: what another request has chosen meanwhile is open.
func (s *Service) ChooseTitle(ctx context.Context, u *auth.User, d *claims.Data, contentID string) (outcome string, err error) {
	db := s.pg.Get()
	if db == nil {
		return "", ErrUnavailable
	}
	// A player keeps no session: the bucket of its request is a random one.
	ctx = nextstep.WithAssignment(ctx, nextstep.Assignment{Bucket: -1, Arm: nextstep.ArmTreatment})
	err = db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		_, err := s.Start(ctx, tx, u, d, KindStremio, Ref{ContentID: contentID})
		return err
	})
	if err == nil {
		return TitleStarted, nil
	}
	if !errors.Is(err, ErrUnavailable) {
		return "", err
	}
	t, err := s.Title(ctx, u, d, contentID)
	if err != nil {
		return "", err
	}
	if t.State == StateActive {
		return TitleOpen, nil
	}
	if t.Change == nil {
		return "", ErrUnavailable
	}
	moved, err := models.MoveReward(ctx, db, t.Change.RewardID, contentID, time.Now().Add(-TitleChange))
	if err != nil {
		return "", err
	}
	if !moved {
		return "", ErrUnavailable
	}
	return TitleChanged, nil
}
