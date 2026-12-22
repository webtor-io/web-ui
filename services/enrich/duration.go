package enrich

import (
	"context"
	"math"
	"regexp"
	"slices"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/helpers"
	"github.com/webtor-io/web-ui/models"
	aem "github.com/webtor-io/web-ui/models/ai_enrich"
	tm "github.com/webtor-io/web-ui/models/tmdb"
	"github.com/webtor-io/web-ui/services/api"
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
		if err := s.checkDuration(resourceID, path, func() (float64, error) { return seconds, nil }); err != nil {
			log.WithError(err).WithField("resource_id", resourceID).Warn("enrich: length check failed")
		}
	})
}

// checkDuration is CheckDuration with the length asked for, in seconds, only
// when there is a runtime to hold it against.
func (s *Enricher) checkDuration(resourceID, path string, length func() (float64, error)) error {
	if discFolderRe.MatchString(path) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout+time.Minute)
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
	if runtime == 0 {
		return nil
	}
	seconds, err := length()
	if err != nil {
		return errors.Wrap(err, "failed to get the file's length")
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

// maxProbes bounds the files probed after one enrichment. A torrent nobody
// opened may have no peers: every probe of it takes its whole time.
const maxProbes = 8

// probeTimeout is a var for the tests.
var probeTimeout = time.Minute

// probeSlots bounds the resources probed at once in the process.
var probeSlots = make(chan struct{}, 4)

// probeLinks checks the length of the files behind the run's weak links
// (matchTrust), which are 5% of the links and half of the false ones left
// after the judge. One file after another, and none after a failed probe: a
// cold swarm fails for all. With every slot taken nothing is probed or
// queued, for a file is checked again when it is played.
func (s *Enricher) probeLinks(hash string, run *resourceRun) {
	if len(run.unprobed) == 0 {
		return
	}
	defer logPanic("enrich: length probe")
	l := log.WithField("resource_id", hash)
	select {
	case probeSlots <- struct{}{}:
		defer func() { <-probeSlots }()
	default:
		l.Info("enrich: no slot to probe a weak link's file")
		return
	}
	probes := 0
	for _, it := range run.items {
		if probes == maxProbes {
			break
		}
		if !slices.Contains(run.unprobed, it.PathStr) {
			continue
		}
		if err := s.checkDuration(hash, it.PathStr, func() (float64, error) {
			probes++
			return s.probeLength(hash, it.ID)
		}); err != nil {
			// An unreadable answer is quoted whole, the file's address in it.
			l = l.WithField("cause", helpers.RedactURL(err.Error()))
			break
		}
	}
	l.WithField("files", probes).Info("enrich: probed the files of weak links")
}

// probeLength asks content-prober for a file's length in seconds.
func (s *Enricher) probeLength(hash, itemID string) (float64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	u, err := s.api.DownloadURL(ctx, api.InternalClaims(), hash, itemID)
	if err != nil {
		return 0, err
	}
	mp, err := s.api.GetMediaProbe(ctx, api.ContentProbeURL(u))
	if err != nil {
		return 0, err
	}
	return mp.DurationSec(), nil
}
