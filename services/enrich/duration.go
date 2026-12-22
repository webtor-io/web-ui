package enrich

import (
	"context"
	"math"
	"regexp"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/models"
	aem "github.com/webtor-io/web-ui/models/ai_enrich"
	tm "github.com/webtor-io/web-ui/models/tmdb"
)

// The length check: a film whose runtime is not the video file's length is
// not the film in the file. Numbers and limits: docs/ai_enrichment.md, "The
// length check".

// discFolderRe finds a file inside a disc folder: a slice of the film, its
// length says nothing.
var discFolderRe = regexp.MustCompile(`(?i)(^|/)(VIDEO_TS|BDMV)/`)

// durationFits reports whether a file of d minutes can be a film of r: the
// film or a longer cut, one of its two halves, or a short a few minutes off.
// An unknown length (0) refuses nothing.
func durationFits(d, r float64) bool {
	if d <= 0 || r <= 0 {
		return true
	}
	ratio := d / r
	return 0.85 <= ratio && ratio <= 1.4 || 0.45 <= ratio && ratio <= 0.6 || math.Abs(d-r) <= 3
}

// CheckDuration takes a movie file's link away when the file's length does
// not fit the linked film's runtime, for good: see link. In the background:
// the caller is a stream's start.
func (s *Enricher) CheckDuration(resourceID, path string, seconds float64) {
	s.background.Go(func() {
		defer logPanic("enrich: length check")
		if err := s.checkDuration(resourceID, path, seconds); err != nil {
			log.WithError(err).WithField("resource_id", resourceID).Warn("enrich: length check failed")
		}
	})
}

func (s *Enricher) checkDuration(resourceID, path string, seconds float64) error {
	if discFolderRe.MatchString(path) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db := s.pg.Get()
	if db == nil {
		return errors.New("db is nil")
	}
	m, err := models.GetMovieWithMetadataByResourceIDAndPath(ctx, db, resourceID, path)
	if err != nil {
		return errors.Wrap(err, "failed to get the file's movie")
	}
	// Not the lone row the lookup falls back to: a trailer beside the film
	// has the film's row there, and must not cost the film its link.
	if m == nil || m.Path == nil || *m.Path != path || m.GetMetadata() == nil {
		return nil
	}
	videoID := m.GetMetadata().VideoID
	runtime, err := movieRuntime(ctx, db, videoID)
	if err != nil {
		return errors.Wrap(err, "failed to get the film's runtime")
	}
	minutes := seconds / 60
	if durationFits(minutes, runtime) {
		return nil
	}
	// The verdict first: a link removed without one is back with the next
	// enrichment.
	if err := aem.PutVerdict(ctx, db, resourceID, aem.LinkKey{Path: judgedPath(path), VideoID: videoID},
		aem.VerdictWrong, aem.ModelDuration); err != nil {
		return errors.Wrap(err, "failed to store a verdict")
	}
	if err := models.UnlinkMovieFromMetadata(ctx, db, resourceID, path, *m.MovieMetadataID); err != nil {
		return errors.Wrap(err, "failed to unlink")
	}
	log.WithFields(log.Fields{"resource_id": resourceID, "video_id": videoID, "minutes": math.Round(minutes), "runtime": runtime}).
		Info("enrich: unlinked a film the file's length does not fit")
	return nil
}

// movieRuntime is a film's runtime in minutes off the stored TMDB details,
// 0 when unknown.
func movieRuntime(ctx context.Context, db *pg.DB, videoID string) (float64, error) {
	var info *tm.Info
	var err error
	if id, ok := tmdbNumber(videoID); ok {
		info, err = tm.GetInfoByID(ctx, db, id, tm.TmdbTypeMovie)
	} else {
		info, err = tm.GetInfoByIMDBID(ctx, db, videoID)
	}
	if err != nil || info == nil || info.Type != tm.TmdbTypeMovie {
		return 0, err
	}
	runtime, _ := info.Metadata["runtime"].(float64)
	return runtime, nil
}
