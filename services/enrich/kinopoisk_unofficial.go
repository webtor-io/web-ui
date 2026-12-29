package enrich

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/models"
	km "github.com/webtor-io/web-ui/models/kinopoisk_unofficial"
	ku "github.com/webtor-io/web-ui/services/kinopoisk_unofficial"
)

type KinopoiskUnofficial struct {
	pg  *cs.PG
	api *ku.Api
}

// kpuName is the Kinopoisk mapper's name; the precision rules read it.
const kpuName = "Kinopoisk Unofficial"

func (s *KinopoiskUnofficial) GetName() string {
	return kpuName
}

// NewKinopoiskUnofficial returns nil when there is no API to talk to, the
// same as every other mapper here -- common.go appends a mapper only when the
// constructor hands one back, so this is what keeps an unconfigured provider
// out of the chain.
//
// Without it the mapper was appended regardless, and Map dereferenced the nil
// client on the first title search: an instance with no KINOPOISK key -- every
// self-hosted one -- panicked inside the enrichment job, so content metadata
// never arrived. The panic was caught by the job runner and logged, which is
// why it looked like enrichment merely failing.
func NewKinopoiskUnofficial(pg *cs.PG, api *ku.Api) *KinopoiskUnofficial {
	if api == nil {
		return nil
	}
	return &KinopoiskUnofficial{
		pg:  pg,
		api: api,
	}
}

func (s *KinopoiskUnofficial) makeVideoMetadata(mi *km.Info) *models.VideoMetadata {
	description, _ := mi.Metadata["description"].(string)
	posterURL, _ := mi.Metadata["posterUrl"].(string)
	original, _ := mi.Metadata["nameOriginal"].(string)
	var rating *float64
	ratingFloat, ok := mi.Metadata["ratingImdb"].(float64)
	if !ok {
		ratingFloat, _ = mi.Metadata["ratingKinopoisk"].(float64)
	}
	if ratingFloat != 0 {
		rating = &ratingFloat
	}
	// videoID prefers KPU's claimed imdbId so the orchestrator can attempt
	// a higher-priority upgrade (TMDB find by imdb_id) before persisting.
	// KPU's imdbId is unreliable on its own — they sometimes attach the id
	// of a same-titled short film (e.g. a sitcom's kp record → the tt id
	// of a 2007 short with the same title, not the series). The upgrade
	// chain absorbs this:
	// TMDB find returns nothing for the bad id, OMDB type-filter rejects
	// the cross-type record, and we fall through to kp{kp_id} OR keep the
	// imdbId-flagged record with KPU metadata as a graceful fallback.
	videoID := fmt.Sprintf("kp%v", mi.KpID)
	if mi.ImdbID != nil && *mi.ImdbID != "" {
		videoID = *mi.ImdbID
	}
	return &models.VideoMetadata{
		VideoID:   videoID,
		Title:     mi.Title,
		Year:      mi.Year,
		Plot:      description,
		PosterURL: posterURL,
		Rating:    rating,

		OriginalTitle: original,
	}
}

// quotaMiss turns a spent KPU quota into a miss with a Warn (2026-12-20). As
// an error it would mark in media_info.error every title no mapper has on a day
// the quota is out. The resource is enriched again on its first visit a day or
// more later, which finds KPU answering only if that day's quota is not spent
// yet. It returns before any cache write: the title went unanswered, it was not
// found absent, and a NULL kp_id row in kinopoisk_unofficial.query would keep
// it from being searched again until --force.
func quotaMiss(err error, l *log.Entry) bool {
	if !errors.Is(err, ku.ErrQuota) {
		return false
	}
	l.WithError(err).Warn("kinopoisk unofficial quota exhausted, counted as a miss")
	return true
}

func (s *KinopoiskUnofficial) Map(ctx context.Context, m *models.VideoContent, ct models.ContentType, force bool) (*models.VideoMetadata, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("db is nil")
	}
	q, err := km.GetQuery(ctx, db, m.Title, m.Year)
	if err != nil {
		return nil, err
	}
	if q != nil && !force {
		if q.KpID == nil {
			return nil, nil
		}
		mi, err := km.GetInfoByID(ctx, db, *q.KpID)
		if err != nil {
			return nil, err
		}
		if mi == nil {
			return nil, nil
		}

		return s.makeVideoMetadata(mi), nil
	}
	ql := log.WithField("title", m.Title)
	if m.Year != nil {
		ql = ql.WithField("year", *m.Year)
	}
	res, err := s.api.SearchByTitleAndYear(ctx, m.Title, m.Year)
	if quotaMiss(err, ql) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(res.Films) == 0 {
		log.Infof("no kinopoisk movie found for title %v and year %v", m.Title, m.Year)
		_, err = km.InsertQueryIgnoreConflict(ctx, db, m.Title, m.Year, nil)
		if err != nil {
			return nil, err
		}
		return nil, nil
	}
	data, err := s.api.GetByKpID(ctx, res.Films[0].FilmID)
	if quotaMiss(err, ql.WithField("kp_id", res.Films[0].FilmID)) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_, err = km.InsertQueryIgnoreConflict(ctx, db, m.Title, m.Year, &data.KinopoiskID)
	mi, err := km.UpsertInfo(ctx, db, data.KinopoiskID, data.Raw)
	if err != nil {
		return nil, err
	}
	return s.makeVideoMetadata(mi), nil
}

func (s *KinopoiskUnofficial) MapByID(ctx context.Context, videoID string, ct models.ContentType, force bool) (*models.VideoMetadata, error) {
	if !strings.HasPrefix(videoID, "kp") {
		return nil, nil
	}
	kpID, err := strconv.Atoi(strings.TrimPrefix(videoID, "kp"))
	if err != nil {
		return nil, nil
	}

	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("db is nil")
	}

	if !force {
		mi, err := km.GetInfoByID(ctx, db, kpID)
		if err != nil {
			return nil, err
		}
		if mi != nil {
			return s.makeVideoMetadata(mi), nil
		}
	}

	data, err := s.api.GetByKpID(ctx, kpID)
	if quotaMiss(err, log.WithField("kp_id", kpID)) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	mi, err := km.UpsertInfo(ctx, db, data.KinopoiskID, data.Raw)
	if err != nil {
		return nil, err
	}

	return s.makeVideoMetadata(mi), nil
}

var _ MetadataMapper = (*KinopoiskUnofficial)(nil)
var _ DirectMapper = (*KinopoiskUnofficial)(nil)
