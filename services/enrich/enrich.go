package enrich

import (
	"context"
	"encoding/json"
	"maps"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	services "github.com/webtor-io/common-services"
	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/torrent-store/links"
	"github.com/webtor-io/web-ui/models"
	aem "github.com/webtor-io/web-ui/models/ai_enrich"
	"github.com/webtor-io/web-ui/services/api"
	ptn "github.com/webtor-io/web-ui/services/parse_torrent_name"
)

type Enricher struct {
	pg             *services.PG
	api            *api.Api
	mappers        []MetadataMapper
	episodeMappers []EpisodeMapper
	aiResolver     *AIResolver
	background     sync.WaitGroup // see Wait

	// ProbeLengths: after a weak link is written, ask content-prober for the
	// file's length (probeLinks). The web server's alone: it starts the
	// torrent, and a batch command would start every one it goes through.
	ProbeLengths bool

	// Known are the works the deployment names itself, video id by resource id:
	// the hint of every enrichment of the resource, before a visitor's own, so
	// a refresh keeps the link of a file whose name alone is no film's
	// (hasFilmSigns). Every film row of the resource takes it: the files are
	// versions of the one work.
	Known map[string]string
}

type MetadataMapper interface {
	Map(ctx context.Context, query *models.VideoContent, getType models.ContentType, force bool) (*models.VideoMetadata, error)
	GetName() string
}

type DirectMapper interface {
	MapByID(ctx context.Context, videoID string, ct models.ContentType, force bool) (*models.VideoMetadata, error)
}

type EpisodeMapper interface {
	MapEpisodes(ctx context.Context, videoID string, season int, force bool) ([]*models.EpisodeMetadata, error)
	GetName() string
}

// PopularProvider is an optional capability of a MetadataMapper. Mappers
// that can fetch lists of currently popular / trending films implement
// this interface. Enricher.RefreshPopular iterates all mappers, calls
// RefreshPopular on those that support it, and each implementation
// upserts the results into its own cache tables.
type PopularProvider interface {
	RefreshPopular(ctx context.Context, releaseDateGte string, limit int, force bool) (int, error)
}

// CreditsBackfiller is an optional capability of a MetadataMapper: re-fetch
// cached rows written before the mapper stored credits. Today only TMDB.
type CreditsBackfiller interface {
	BackfillCredits(ctx context.Context, limit int) (int, error)
}

// AiringRefresher is an optional capability of a MetadataMapper: re-fetch
// the cached series it calls airing that may have changed since, up to
// limit. Today only TMDB.
type AiringRefresher interface {
	RefreshAiring(ctx context.Context, limit int) (int, error)
}

// GenresBackfiller is an optional capability of a MetadataMapper: derive
// genres for movie_metadata / series_metadata rows stored without them, from
// the mapper's own cache. Today only TMDB.
type GenresBackfiller interface {
	BackfillGenres(ctx context.Context, limit int) (int, error)
}

// LocalizableMapper is an optional capability of a MetadataMapper. Mappers
// that can return localized title/plot for a given language implement this
// interface. Today only TMDB supports it; OMDB is English-only, Kinopoisk
// could implement it for Russian in the future.
type LocalizableMapper interface {
	Localize(ctx context.Context, videoID string, lang string) (title string, plot string, err error)
}

// Review is a single external user review surfaced through the
// ReviewsProvider capability. Rating is the author's 0-10 score when
// present; CreatedAt is an RFC3339 timestamp string straight from the
// upstream API.
type Review struct {
	Author    string
	Rating    *float64
	Content   string
	URL       string
	CreatedAt string
}

// ReviewsProvider is an optional capability of a MetadataMapper. Mappers
// that can fetch user reviews for a video id implement it. Today only
// TMDB does. Contract mirrors LocalizeByID's three-valued shape: a
// non-nil (possibly empty) slice means "checked, this is what exists";
// nil with nil error means the mapper could not resolve the id locally
// (the Enricher may MapByID and retry); non-nil error means the check
// itself failed and the caller must not cache the miss.
type ReviewsProvider interface {
	Reviews(ctx context.Context, videoID string) ([]Review, error)
}

// OtherTitlesProvider is an optional capability of a MetadataMapper: the
// titles an entry has in other countries, none for an id it does not know.
// Today only TMDB.
type OtherTitlesProvider interface {
	OtherTitles(ctx context.Context, videoID string, ct models.ContentType) ([]string, error)
}

// Credits is the people line under a title: directors, creators (series)
// and the top-billed cast. Names are in the requested language where the
// upstream API has them in it, its English ones otherwise, person by person.
type Credits struct {
	Directors []string     `json:"directors,omitempty"`
	Creators  []string     `json:"creators,omitempty"`
	Cast      []CastMember `json:"cast,omitempty"`
}

// CastMember is one billed actor. Profile is the TMDB image file name of
// their photo ("abc.jpg"), empty when TMDB has none; it is served through
// /lib/person/photo (handlers/library/person_photo.go), never hotlinked.
type CastMember struct {
	Name    string `json:"name"`
	Profile string `json:"profile,omitempty"`
}

// CreditsProvider is an optional capability of a MetadataMapper. Today
// only TMDB implements it, off its local cache. Same three-valued contract
// as ReviewsProvider: a non-nil (possibly empty) Credits means "checked";
// nil with nil error means the id isn't known locally; an error means the
// check failed. lang is our locale code; "" or "en" asks for no
// translation at all.
type CreditsProvider interface {
	Credits(ctx context.Context, videoID string, ct models.ContentType, lang string) (*Credits, error)
}

// AiringChecker is an optional capability of a MetadataMapper. Mappers that
// know "is this series currently producing new episodes" implement it.
// Today only TMDB does — it reads `status` and `in_production` off its
// cached metadata. Adding KPU/anidb support later is one method.
type AiringChecker interface {
	IsAiring(ctx context.Context, videoID string) (bool, error)
}

// SeasonAiringChecker is the season-grained sibling of AiringChecker: "is
// this particular season still producing episodes". A returning series has
// finished seasons behind it, and a banner or a subscription that names one
// of those has nothing to wait for — the series-level answer cannot tell
// them apart (a returning series' S01 read as "still airing" because its S03
// was in production, 2026-09-03). Today only TMDB implements it, off its
// cached metadata.
type SeasonAiringChecker interface {
	IsSeasonAiring(ctx context.Context, videoID string, season int) (bool, error)
}

func (s *Enricher) HasMappers() bool {
	return len(s.mappers) > 0
}

// RefreshPopular asks each metadata mapper that supports the
// PopularProvider interface to fetch and cache popular recent releases.
// Today only TMDB implements it; adding support in OMDB or Kinopoisk
// later requires zero changes here.
func (s *Enricher) RefreshPopular(ctx context.Context, releaseDateGte string, limit int, force bool) error {
	for _, m := range s.mappers {
		pp, ok := m.(PopularProvider)
		if !ok {
			continue
		}
		count, err := pp.RefreshPopular(ctx, releaseDateGte, limit, force)
		if err != nil {
			log.WithError(err).WithField("mapper", m.GetName()).Error("refresh popular failed")
			continue
		}
		log.WithFields(log.Fields{
			"mapper": m.GetName(),
			"count":  count,
			"force":  force,
		}).Info("refreshed popular films")
	}
	return nil
}

// BackfillCredits runs CreditsBackfiller on every mapper that has it, up to
// limit rows each. Errors are logged, not returned, like RefreshPopular.
func (s *Enricher) BackfillCredits(ctx context.Context, limit int) {
	for _, m := range s.mappers {
		cb, ok := m.(CreditsBackfiller)
		if !ok {
			continue
		}
		count, err := cb.BackfillCredits(ctx, limit)
		l := log.WithFields(log.Fields{"mapper": m.GetName(), "count": count})
		if err != nil {
			l.WithError(err).Error("credits backfill failed")
			continue
		}
		l.Info("credits backfilled")
	}
}

// RefreshAiring runs AiringRefresher on every mapper that has it, up to
// limit rows each. Errors are logged, not returned, like BackfillCredits.
func (s *Enricher) RefreshAiring(ctx context.Context, limit int) {
	for _, m := range s.mappers {
		ar, ok := m.(AiringRefresher)
		if !ok {
			continue
		}
		count, err := ar.RefreshAiring(ctx, limit)
		l := log.WithFields(log.Fields{"mapper": m.GetName(), "count": count})
		if err != nil {
			l.WithError(err).Error("airing refresh failed")
			continue
		}
		l.Info("airing series refreshed")
	}
}

// BackfillGenres runs GenresBackfiller on every mapper that has it, up to
// limit rows each. Errors are logged, not returned, like BackfillCredits.
func (s *Enricher) BackfillGenres(ctx context.Context, limit int) {
	for _, m := range s.mappers {
		gb, ok := m.(GenresBackfiller)
		if !ok {
			continue
		}
		count, err := gb.BackfillGenres(ctx, limit)
		l := log.WithFields(log.Fields{"mapper": m.GetName(), "count": count})
		if err != nil {
			l.WithError(err).Error("genres backfill failed")
			continue
		}
		l.Info("genres backfilled")
	}
}

// Localize overlays localized title and plot onto md in-place.
// Skips if lang is "en" or md is nil. Iterates mappers that implement
// LocalizableMapper and uses the first successful result.
// Errors are logged but swallowed — English fallback is always safe.
func (s *Enricher) Localize(ctx context.Context, md *models.VideoMetadata, lang string) {
	if md == nil || lang == "en" || md.VideoID == "" {
		return
	}
	for _, m := range s.mappers {
		lm, ok := m.(LocalizableMapper)
		if !ok {
			continue
		}
		title, plot, err := lm.Localize(ctx, md.VideoID, lang)
		if err != nil {
			log.WithError(err).
				WithField("mapper", m.GetName()).
				WithField("video_id", md.VideoID).
				WithField("lang", lang).
				Debug("localize: mapper failed, trying next")
			continue
		}
		if title != "" {
			md.Title = title
		}
		if plot != "" {
			md.Plot = plot
		}
		return
	}
}

// walkByID implements the shared by-id capability walk used by
// LocalizeByID and ReviewsByID: for each mapper, `try` reports whether
// the mapper supports the capability and whether it produced a result
// (writing the result into variables the caller captures). On a
// resolve-miss (supported, no result, no error) the mapper gets exactly
// one DirectMapper.MapByID call to pull a previously unseen id into its
// local cache, followed by one retry — so already-known ids never pay
// the extra resolution queries.
//
// Returns nil as soon as any try reports found; otherwise returns the
// last error seen (nil when every mapper cleanly missed) — the same
// "checked, nothing exists" vs "could not check" distinction both
// callers expose to their negative-result-caching clients.
func (s *Enricher) walkByID(ctx context.Context, videoID string, ct models.ContentType, op string,
	try func(m MetadataMapper) (supported bool, found bool, err error)) error {
	var lastErr error
	for _, m := range s.mappers {
		supported, found, err := try(m)
		if !supported {
			continue
		}
		if err != nil {
			log.WithError(err).
				WithField("mapper", m.GetName()).
				WithField("video_id", videoID).
				Debugf("%s: mapper failed, trying next", op)
			lastErr = err
			continue
		}
		if found {
			return nil
		}

		dm, ok := m.(DirectMapper)
		if !ok {
			continue
		}
		md, err := dm.MapByID(ctx, videoID, ct, false)
		if err != nil {
			log.WithError(err).
				WithField("mapper", m.GetName()).
				WithField("video_id", videoID).
				Debugf("%s: map by id failed, trying next", op)
			lastErr = err
			continue
		}
		if md == nil {
			continue
		}
		_, found, err = try(m)
		if err != nil {
			lastErr = err
			continue
		}
		if found {
			return nil
		}
	}
	return lastErr
}

// LocalizeByID returns the localized title and plot for a bare video ID
// (IMDB tt* / tmdb*) without a pre-built VideoMetadata — the Discover
// catalog grid only has Stremio ids on hand. Walks the same mapper chain
// as Localize via walkByID: Localize is tried first (cheap:
// cache-backed); only on a resolve-miss does MapByID run once, followed
// by a retry.
//
// The returned error distinguishes "checked, no translation exists"
// (empty strings, nil error) from "could not check" (empty strings,
// non-nil error) — callers that cache negative results must not pin a
// transient failure as a permanent miss.
func (s *Enricher) LocalizeByID(ctx context.Context, videoID string, ct models.ContentType, lang string) (string, string, error) {
	if videoID == "" || lang == "en" {
		return "", "", nil
	}
	var title, plot string
	err := s.walkByID(ctx, videoID, ct, "localize by id", func(m MetadataMapper) (bool, bool, error) {
		lm, ok := m.(LocalizableMapper)
		if !ok {
			return false, false, nil
		}
		t, p, err := lm.Localize(ctx, videoID, lang)
		if err != nil {
			return true, false, err
		}
		if t != "" || p != "" {
			title, plot = t, p
			return true, true, nil
		}
		return true, false, nil
	})
	if title != "" || plot != "" {
		return title, plot, nil
	}
	return "", "", err
}

// ReviewsByID returns user reviews for a bare video ID (IMDB tt* /
// tmdb*). Same walkByID semantics as LocalizeByID: the cheap cached
// Reviews call goes first; only when the mapper can't resolve the id at
// all (nil, nil) does MapByID run once, followed by a retry. A resolved
// id with zero reviews comes back as an empty non-nil slice and is a
// definitive answer — no extra resolution work is spent on it.
//
// Same error contract as LocalizeByID: (nil, non-nil) means "could not
// check" and callers must not cache it as a permanent miss.
func (s *Enricher) ReviewsByID(ctx context.Context, videoID string, ct models.ContentType) ([]Review, error) {
	if videoID == "" {
		return nil, nil
	}
	var out []Review
	err := s.walkByID(ctx, videoID, ct, "reviews by id", func(m MetadataMapper) (bool, bool, error) {
		rp, ok := m.(ReviewsProvider)
		if !ok {
			return false, false, nil
		}
		revs, err := rp.Reviews(ctx, videoID)
		if err != nil {
			return true, false, err
		}
		if revs != nil {
			out = revs
			return true, true, nil
		}
		return true, false, nil
	})
	if out != nil {
		return out, nil
	}
	return nil, err
}

// CreditsByID returns directors / creators / cast for a bare video ID
// (IMDB tt* / tmdb*), names in lang where known, with the same walkByID
// semantics and error contract as ReviewsByID.
func (s *Enricher) CreditsByID(ctx context.Context, videoID string, ct models.ContentType, lang string) (*Credits, error) {
	if videoID == "" {
		return nil, nil
	}
	var out *Credits
	err := s.walkByID(ctx, videoID, ct, "credits by id", func(m MetadataMapper) (bool, bool, error) {
		cp, ok := m.(CreditsProvider)
		if !ok {
			return false, false, nil
		}
		c, err := cp.Credits(ctx, videoID, ct, lang)
		if err != nil {
			return true, false, err
		}
		if c != nil {
			out = c
			return true, true, nil
		}
		return true, false, nil
	})
	if out != nil {
		return out, nil
	}
	return nil, err
}

// CachedCredits is CreditsByID without the MapByID fallback: locally cached
// rows only, never an upstream call -- for the torrent page, whose render
// must not wait on TMDB (names not yet stored in lang are fetched in the
// background, see TMDB.creditNames). Unknown ids and errors read as no
// credits.
func (s *Enricher) CachedCredits(ctx context.Context, videoID string, ct models.ContentType, lang string) *Credits {
	for _, m := range s.mappers {
		cp, ok := m.(CreditsProvider)
		if !ok {
			continue
		}
		if c, err := cp.Credits(ctx, videoID, ct, lang); err == nil && c != nil {
			return c
		}
	}
	return nil
}

// IsAiringSeries asks any mapper that supports AiringChecker whether the
// series identified by videoID is currently airing. Returns true on the
// first positive hit; mapper errors are logged and swallowed (a wrong
// "false" just hides the release-subscribe banner, which is the safe
// default for the experiment).
func (s *Enricher) IsAiringSeries(ctx context.Context, videoID string) bool {
	if videoID == "" {
		return false
	}
	for _, m := range s.mappers {
		ac, ok := m.(AiringChecker)
		if !ok {
			continue
		}
		airing, err := ac.IsAiring(ctx, videoID)
		if err != nil {
			log.WithError(err).
				WithField("mapper", m.GetName()).
				WithField("video_id", videoID).
				Debug("airing check: mapper failed, trying next")
			continue
		}
		if airing {
			return true
		}
	}
	return false
}

// IsAiringSeriesChecked is IsAiringSeries for callers whose "no" is
// terminal. The plain variant folds "a mapper said no" and "no mapper could
// answer" into one false, which is the right default for hiding a banner
// and the wrong one for closing a subscription forever. Here false comes
// with the guarantee that at least one mapper actually answered; when none
// could — no mapper implements the capability, or every one errored — the
// error says so and the caller keeps its state.
func (s *Enricher) IsAiringSeriesChecked(ctx context.Context, videoID string) (bool, error) {
	if videoID == "" {
		return false, errors.New("airing check: empty video id")
	}
	answered := false
	var lastErr error
	for _, m := range s.mappers {
		ac, ok := m.(AiringChecker)
		if !ok {
			continue
		}
		airing, err := ac.IsAiring(ctx, videoID)
		if err != nil {
			log.WithError(err).
				WithField("mapper", m.GetName()).
				WithField("video_id", videoID).
				Debug("airing check: mapper failed, trying next")
			lastErr = err
			continue
		}
		answered = true
		if airing {
			return true, nil
		}
	}
	if !answered {
		if lastErr != nil {
			return false, errors.Wrap(lastErr, "airing check: every mapper failed")
		}
		return false, errors.New("airing check: no mapper supports it")
	}
	return false, nil
}

// IsAiringSeason is IsAiringSeries at season grain: does season `season` of
// the series still have episodes to come. Same contract — first positive
// mapper wins, mapper errors are logged and skipped, no answer reads as
// false (hides the banner, the safe default).
func (s *Enricher) IsAiringSeason(ctx context.Context, videoID string, season int) bool {
	airing, _ := s.askSeason(ctx, videoID, season)
	return airing
}

// IsAiringSeasonChecked is IsAiringSeason for callers whose "no" is
// terminal: false comes with the guarantee that a mapper actually answered.
func (s *Enricher) IsAiringSeasonChecked(ctx context.Context, videoID string, season int) (bool, error) {
	if videoID == "" {
		return false, errors.New("season airing check: empty video id")
	}
	if season <= 0 {
		return false, errors.New("season airing check: no season")
	}
	return s.askSeason(ctx, videoID, season)
}

func (s *Enricher) askSeason(ctx context.Context, videoID string, season int) (bool, error) {
	if videoID == "" || season <= 0 {
		return false, errors.New("season airing check: nothing to ask about")
	}
	answered := false
	var lastErr error
	for _, m := range s.mappers {
		sc, ok := m.(SeasonAiringChecker)
		if !ok {
			continue
		}
		airing, err := sc.IsSeasonAiring(ctx, videoID, season)
		if err != nil {
			log.WithError(err).
				WithField("mapper", m.GetName()).
				WithField("video_id", videoID).
				WithField("season", season).
				Debug("season airing check: mapper failed, trying next")
			lastErr = err
			continue
		}
		answered = true
		if airing {
			return true, nil
		}
	}
	if !answered {
		if lastErr != nil {
			return false, errors.Wrap(lastErr, "season airing check: every mapper failed")
		}
		return false, errors.New("season airing check: no mapper supports it")
	}
	return false, nil
}

func NewEnricher(pg *services.PG, api *api.Api, mappers []MetadataMapper, episodeMappers []EpisodeMapper, aiResolver *AIResolver) *Enricher {
	return &Enricher{
		pg:             pg,
		api:            api,
		mappers:        mappers,
		episodeMappers: episodeMappers,
		aiResolver:     aiResolver,
	}
}

func StructToMap(s interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}

	data, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return result, nil
}

type TorrentInfo struct {
	*ptn.TorrentInfo
	*ra.ListItem
	// FileIdx is the torrent file index (rest-api ListItem.Index — the
	// file's position in the torrent's natural file order). Stremio's
	// Library stream service persists it (Episode.FileIdx / Movie.FileIdx)
	// so it never re-derives the index from the list at /stream time. It is
	// the value consumed by /export/<idx>.
	FileIdx int
	// episodeFolder is the path prefix, through the trailing "/", of the
	// folder the Episode came from; empty when the file has its own.
	// dropSharedFolderEpisodes reads it.
	episodeFolder string
	// boxedFilm is a disc whose folder has a year and a number, its place in
	// the box: "/<Box>/02. <Film> (1986)".
	boxedFilm bool
}

func MakeTorrentInfo(item *ra.ListItem) (*TorrentInfo, error) {
	ti, episodeFolder, err := parseItem(item)
	if err != nil {
		return nil, err
	}
	boxedFilm := false
	if dir, ok := discFolder(item.PathStr); ok {
		file := ti
		ti, episodeFolder, err = parseItem(&ra.ListItem{PathStr: gluedYearRe.ReplaceAllString(dir, "$1 BD")})
		if err != nil {
			return nil, err
		}
		// What the torrent is may stand in the names cut off.
		ti.Adult, ti.Sport, ti.Course, ti.Sample = file.Adult, file.Sport, file.Course, file.Sample
		own, err := ptn.Parse(&ptn.TorrentInfo{}, path.Base(dir))
		if err != nil {
			return nil, err
		}
		if own.Episode != 0 {
			episodeFolder = dir + "/"
			boxedFilm = own.Year != 0 && ti.Season == 0
		}
		if boxedFilm {
			ti.Title, episodeFolder = own.Title, ""
		}
		ti.Title = discTitle(ti.Title)
		for i, t := range ti.PathTitles {
			ti.PathTitles[i] = discTitle(t)
		}
	}

	return &TorrentInfo{
		TorrentInfo:   ti,
		ListItem:      item,
		episodeFolder: episodeFolder,
		boxedFilm:     boxedFilm,
	}, nil
}

// dropCreditlessOnEpisodes clears the episode of a creditless opening or
// ending ("<Show> - NCED 03 [CRC].mkv") that a real episode of the pack
// also has: under an "S01" folder the extra took S01E03 from it. An
// extra with a pair of its own keeps it. It runs after getMediaType, so
// the extras still count towards the pack being a series.
func dropCreditlessOnEpisodes(infos []*TorrentInfo) {
	isNC := func(ti *TorrentInfo) bool {
		return strings.EqualFold(ti.Kind, "NCOP") || strings.EqualFold(ti.Kind, "NCED")
	}
	type pair struct{ s, e int }
	real := map[pair]bool{}
	for _, ti := range infos {
		if ti.Episode != 0 && !isNC(ti) {
			real[pair{ti.Season, ti.Episode}] = true
		}
	}
	for _, ti := range infos {
		if isNC(ti) && real[pair{ti.Season, ti.Episode}] {
			ti.Episode = 0
		}
	}
}

// numberSiblings reads the episode of a pack named "<Show> NN <episode
// title>.mkv", which carries no marker the parser can tell from a
// film's number: at least 10 files of one folder, more than half of
// the pack, whose Title is the same words and then a number, the
// numbers distinct and at most a tenth of 1..max missing. Each takes
// the number as its Episode and the words as its Title. On the replay
// corpora (2026-12-21) it reads 3 packs, all series: a linked 101-file
// pack that main kept a series only through a "21 E" seam (round 1 of
// the season-word branch made it 100 movie rows), and two of 26 and 31
// files stored as films. Each condition, dropped alone, adds: 5 files
// instead of 10, 7 packs (bonus discs, "Scene N", a DVD's VTS files);
// repeated numbers, 4 (VTS files, a site rip); half of the pack, 9
// (extras, courses, race rounds, and numbered extras "Extra/SC 01.mkv"
// that would give a linked series their title); a tenth missing, 1 (a
// clip pack).
func numberSiblings(infos []*TorrentInfo) {
	type group struct {
		infos []*TorrentInfo
		title string
		nums  map[int]bool
	}
	groups := map[[2]string]*group{}
	for _, ti := range infos {
		m := siblingNumberRe.FindStringSubmatch(ti.Title)
		if ti.Episode != 0 || ti.Season != 0 || m == nil {
			continue
		}
		k := [2]string{path.Dir(ti.PathStr), strings.ToLower(m[1])}
		g := groups[k]
		if g == nil {
			g = &group{title: m[1], nums: map[int]bool{}}
			groups[k] = g
		}
		n, _ := strconv.Atoi(m[2])
		g.infos = append(g.infos, ti)
		g.nums[n] = true
	}
	for _, g := range groups {
		n := len(g.infos)
		if n < 10 || len(g.nums) != n || 2*n <= len(infos) ||
			10*n < 9*slices.Max(slices.Collect(maps.Keys(g.nums))) {
			continue
		}
		for _, ti := range g.infos {
			ti.Episode, _ = strconv.Atoi(siblingNumberRe.FindStringSubmatch(ti.Title)[2])
			ti.Title = g.title
		}
	}
}

var siblingNumberRe = regexp.MustCompile(`^(.*?\S)\s+([0-9]{1,3})(?:\s|$)`)

// dropSharedFolderEpisodes clears an Episode a file took from a folder
// that holds another of the resource's video files too. Such a folder is
// not one episode, and its number is a count or noise that every file
// under it would share: "UK - 2015 - <Title> - Series 1 - 6 (1280x720)
// Episodes/" gave each of its files episode 6, "strange10/" gave episode
// 10 to a folder of differently named clips and so kept them out of
// sectionFolders. A folder over one video ("<Title> - Episode 5/
// <Title>.mkv") keeps it. The folder is the nearest one with an episode
// (parseItem), and a folder above it holds at least as many files, so no
// farther folder's episode could pass either.
//
// On 1/256 of prod (2026-12-21) 12,247 rows in 20 resources took their
// episode from a folder over other videos, 82 rows in 20 from a folder
// over one (mostly numbered lesson folders).
//
// Known miss, accepted: "<Title>.S02E05.1080p/" over an obfuscated main
// file and a Promo.mp4 loses episode 5 on both, and the pack becomes a
// compilation, searched by its season. On that sample no shared folder carrying both a
// season and an episode passed its episode to a file at all (0 of 3,193
// resources); keeping it there would give every generic file of a range
// folder ("<Title>.S01E01-10/video1.mkv", ...) episode 1 again. See
// docs/ai_enrichment.md.
func dropSharedFolderEpisodes(infos []*TorrentInfo) {
	videos := map[string]int{}
	titles, _ := discFiles(infos)
	for _, ti := range titles {
		parts := strings.Split(ti.PathStr, "/")
		for j := 1; j < len(parts); j++ {
			videos[strings.Join(parts[:j], "/")+"/"]++
		}
	}
	for _, ti := range infos {
		if ti.episodeFolder != "" && videos[ti.episodeFolder] > 1 {
			ti.Episode = 0
		}
	}
}

// parseItem walks each non-empty segment of the torrent's file path
// independently, then merges the per-segment TorrentInfo structs.
//
// Strategy:
//
//  1. Take the FILE segment (last non-empty part) as the base — the
//     filename normally carries the most fields (Episode, Codec,
//     Quality, Year, Container, ...).
//  2. Fill gaps from the folders. Season and Episode come from the
//     NEAREST folder that has one ("/<Show> S01-S03/Season 2/…" is
//     season 2), and episodeFolder names the folder the Episode came
//     from, for dropSharedFolderEpisodes. Every other field gets the
//     first non-zero value seen from root → file-1: the root names the
//     work, so Title and Year stay its (on 1/256 of prod, 2026-12-21,
//     a nearest Year would have moved 136 rows of 2 correctly linked
//     series from the show's year to a season's).
//  3. Series-shape override: when the file has an Episode but NO
//     Season, the file's Title is almost certainly an episode
//     subtitle ("Episode 18 - Kites and Kettles"), not the series
//     name. In that case adopt the ROOT segment's Title instead so
//     metadata lookup keys on the series. The ROOT is the first
//     segment after any leading container folders (step 0). The
//     S01E01-style file form, where Season is set, leaves Title
//     alone — the parser already extracted the series name as Title.
//     So does a low-signal root Title whose raw folder name repeats
//     the file's title (rootRepeatsFileTitle): there the file names
//     the series and the root Title is a fragment ("NZ - 2016 - ...").
//  4. PathTitles — every segment's non-empty parsed Title, deduped
//     and root-first. Downstream enrichment can iterate the list as
//     additional TMDB/OMDB/KPU search candidates before falling
//     through to the AI resolver.
//
// Step 0, before all of the above: a FOLDER whose Title is a container
// name ("Videos", "~Videos", "Movies", "Videos 1", an "Extras" without
// its own year or season; see isContainerFolderName) loses its Title,
// so it is never a title through steps 2, 3 or 4. The file segment
// keeps its own Title whatever it is.
//
// Test fixture: services/enrich/parse_item_test.go.
func parseItem(item *ra.ListItem) (ti *ptn.TorrentInfo, episodeFolder string, err error) {
	pathParts := strings.Split(item.PathStr, "/")
	segments := make([]*ptn.TorrentInfo, 0, len(pathParts))
	rawParts := make([]string, 0, len(pathParts)) // rawParts[i] parsed to segments[i]
	ends := make([]int, 0, len(pathParts))        // segments[i] is pathParts[ends[i]-1]
	for j, part := range pathParts {
		if part == "" {
			continue
		}
		seg, err := ptn.Parse(&ptn.TorrentInfo{}, part)
		if err != nil {
			return nil, "", err
		}
		segments = append(segments, seg)
		rawParts = append(rawParts, part)
		ends = append(ends, j+1)
	}
	if len(segments) == 0 {
		return &ptn.TorrentInfo{}, "", nil
	}
	// A folder named for what it holds names no work, yet its Title was
	// a search key: in prod (2026-12-20) 2254 files under "Videos" /
	// "~Videos" folders in 26 resources were matched to one unrelated
	// film with the word in its title. The file segment is exempt: a
	// file's own name can be a real title.
	rootIdx := 0
	for i, seg := range segments[:len(segments)-1] {
		if isContainerFolderName(seg.Title, seg.Year > 0 || seg.Season > 0) {
			seg.Title = ""
			if i == rootIdx {
				rootIdx++
			}
		}
	}
	merged := *segments[len(segments)-1] // copy file segment as base
	// Step 2, Season and Episode: nearest folder first. In "/Saltmarrow
	// S01-S03/Season 2/Episode 5.mkv" the root names the range and the
	// root-first fill below would read it as S01.
	for i := len(segments) - 2; i >= 0; i-- {
		if merged.Season == 0 {
			merged.Season = segments[i].Season
		}
		if merged.Episode == 0 && segments[i].Episode > 0 {
			merged.Episode = segments[i].Episode
			episodeFolder = strings.Join(pathParts[:ends[i]], "/") + "/"
		}
	}
	for i := 0; i < len(segments)-1; i++ {
		mergeKeepFirstNonZero(&merged, segments[i])
	}
	file := segments[len(segments)-1]
	// A special's "S00E01" parses to Season 0, the zero value, so it took
	// the season of a "Season 1" or "<Show>.S01" folder above it and
	// became a second S01E01 (1/16 prod sample 2026-12-21: 192 rows of 17
	// resources, 98 of them on a pair the pack already had).
	if file.Season == 0 && seasonZeroRe.MatchString(rawParts[len(rawParts)-1]) {
		merged.Season = 0
	}
	// The series root is the first segment after the LEADING container
	// folders, so "/Videos/Show Name/Episode 18 - ….mkv" hands the
	// override to "Show Name" instead of switching it off. Only leading
	// containers are skipped: skipping every untitled folder would move
	// "/Season 2/Disc 1/Show Name - 05.mkv" from "Show Name" to "Disc 1".
	// A file with a season of its own names its show; "[Cap.201]" alone does
	// not tell that, it stands behind an episode's name as well.
	root := segments[rootIdx]
	if len(segments) > 1 && file.Episode > 0 && (file.Season == 0 || onlySpanishMark(rawParts[len(rawParts)-1])) &&
		root.Title != "" && root.Title != file.Title &&
		!rootRepeatsFileTitle(root.Title, file.Title, rawParts[rootIdx]) &&
		!rootExtendsFileTitle(root.Title, file.Title, file.Episode) {
		merged.Title = root.Title
	}
	for _, seg := range segments {
		if seg.Title != "" && !slices.Contains(merged.PathTitles, seg.Title) {
			merged.PathTitles = append(merged.PathTitles, seg.Title)
		}
	}
	return &merged, episodeFolder, nil
}

var spanishMarkRe = regexp.MustCompile(`(?i)\[cap\.?[\s_]?[0-9]{3}[^\]]*\]`)

// onlySpanishMark reports a name that has no season but in its "[Cap.201]": no
// "Temporada 2" or "2x01" beside it.
func onlySpanishMark(name string) bool {
	if !spanishMarkRe.MatchString(name) {
		return false
	}
	ti, err := ptn.Parse(&ptn.TorrentInfo{}, spanishMarkRe.ReplaceAllString(name, ""))
	return err == nil && ti.Season == 0
}

// seasonZeroRe is an explicit season-0 marker: "S00E01", "S0E3", "S00 E01",
// "S00SP01" (the shapes in the samples: 247, 2, 11, 12).
var seasonZeroRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s0+[ ._-]?(?:e|sp)\d`)

// rootRepeatsFileTitle reports whether the file's own title is the
// series name and the root's parsed Title only a stub before it: the
// root Title is low-signal, the file's is not, and the file's title
// words run unbroken through the raw root folder name. Prod shape: in
// "/NZ - 2016 - The Harbour Clerk - Series 1 - 8 (1280x720) Episodes/
// 2016-03-01 - The Harbour Clerk - 01 - Low Tide.mp4" the parser cuts
// the root at the year to "NZ", which matched an unrelated reality
// series ending in that country code. A short real series name in the
// root ("/Ko/Episode 18 - Kites and Kettles.mkv") still wins: the
// episode subtitle is not in the root.
func rootRepeatsFileTitle(rootTitle, fileTitle, rootRaw string) bool {
	if !isLowSignalQuery(rootTitle) || isLowSignalQuery(fileTitle) {
		return false
	}
	words := func(s string) string { return " " + strings.Join(titleTokens(s), " ") + " " }
	return strings.Contains(words(rootRaw), words(fileTitle))
}

// rootExtendsFileTitle reports whether the root Title is the file's
// title with more words after it ("<Show> 1-13 Complete", "<Show> -
// TV + SP", "<Show> BD-BOX"): the file already names the series and the
// rest is the pack's description. Not when the one word more is the
// file's episode number: "/<Word> 17 (2025)/<Word>.17.2025.mkv" is the
// film "<Word> 17", whose number the parser read as an episode.
func rootExtendsFileTitle(rootTitle, fileTitle string, episode int) bool {
	r, f := titleTokens(rootTitle), titleTokens(fileTitle)
	if len(r) == len(f)+1 && r[len(f)] == strconv.Itoa(episode) {
		return false
	}
	return len(f) > 0 && len(r) > len(f) && slices.Equal(r[:len(f)], f)
}

// containerFolderNames are words a folder is named by for what it holds.
// Matched as the folder's whole Title, alone or followed by one digit
// (isContainerFolderName), so a longer title that merely contains one
// of them stays a title.
var containerFolderNames = map[string]bool{
	"video": true, "videos": true, "movie": true, "movies": true,
	"film": true, "films": true, "clip": true, "clips": true,
	"media": true, "download": true, "downloads": true,
}

// extrasFolderNames name a folder of bonus material. Unlike the words
// above they also title real works, so a folder with its own year or
// season is such a work.
var extrasFolderNames = map[string]bool{"extra": true, "extras": true}

// isContainerFolderName reports whether a title names what a folder
// holds, case and punctuation aside ("~Videos" is one too): a container
// word alone or with one digit ("Videos 1"), or an extras word unless
// the folder has its own year or season (yearOrSeason).
//
// Prod 2026-12-20: "Videos 1".."Videos 5" linked 186 files of one
// resource to 10 unrelated films and "Extra" 117 files of another to 3;
// two tokens pass acceptableTMDBMatch. One digit only: "<word> NN" is
// the commoner real-film shape (6 of the 8 numbered cached keys whose
// result bears exactly that title are two-digit), and the prod folders
// were single-digit.
func isContainerFolderName(title string, yearOrSeason bool) bool {
	toks := titleTokens(title)
	if len(toks) == 2 && len(toks[1]) == 1 && toks[1][0] >= '0' && toks[1][0] <= '9' {
		return containerFolderNames[toks[0]]
	}
	return len(toks) == 1 && (containerFolderNames[toks[0]] ||
		extrasFolderNames[toks[0]] && !yearOrSeason)
}

// mergeKeepFirstNonZero copies fields from `src` into `dst` only
// where `dst` is currently a zero value. Slice fields are left alone
// — they're managed explicitly by parseItem (PathTitles) and never
// merged across segments.
func mergeKeepFirstNonZero(dst, src *ptn.TorrentInfo) {
	dstV := reflect.ValueOf(dst).Elem()
	srcV := reflect.ValueOf(src).Elem()
	for i := 0; i < dstV.NumField(); i++ {
		df := dstV.Field(i)
		sf := srcV.Field(i)
		if df.Kind() == reflect.Slice {
			continue
		}
		if df.IsZero() {
			df.Set(sf)
		}
	}
}

// untitledName is the stand-in title of a row whose path parsed to no
// title: the name the file list shows for it, which the library card and
// the Stremio entry show until a match names the row. A movie row is one
// file, so its file name; a series row is the whole torrent, so its root
// folder, or the file in a single-file torrent. A file loses its
// extension, a folder keeps its whole name ("Season.1" has no ".1"). No
// folder title is left to take: the segments it could come from parsed
// to none.
func untitledName(p string, root bool) string {
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '/' })
	if len(parts) == 0 {
		return p
	}
	if root && len(parts) > 1 {
		return parts[0]
	}
	name := parts[len(parts)-1]
	if n := strings.TrimSuffix(name, path.Ext(name)); n != "" {
		return n
	}
	return name
}

// searchedUntitled is what an untitled row is searched as: no title, so
// isWeakSearchTitle skips the mappers and isGarbageTitle the AI (the
// row's path titles are empty too), while a hint video id still applies.
func searchedUntitled(vc *models.VideoContent) *models.VideoContent {
	c := *vc
	c.Title = ""
	return &c
}

// markUntitled records models.MetadataUntitled on a row. A series row has
// no Metadata of its own.
func markUntitled(vc *models.VideoContent) {
	if vc.Metadata == nil {
		vc.Metadata = map[string]any{}
	}
	vc.Metadata[models.MetadataUntitled] = true
}

// torrentRoot returns the first non-empty segment of a torrent file
// path — typically the torrent's root folder name. Used when feeding
// a series path to the AI enrichment fallback: a per-episode filename
// like "01 - first joke.mkv" carries no series title, whereas the
// parent folder ("Show.Name.S13.Complete") usually does. Returns the
// path unchanged when there is no separator.
func torrentRoot(path string) string {
	for _, part := range strings.Split(path, "/") {
		if part != "" {
			return part
		}
	}
	return path
}

// maxUniqueAICalls is the hard upper bound on fresh Claude calls per
// enrichMediaInfo run. Above 5, the cost of N misclassified-as-distinct
// episodes (Thunder Kite pack: 153 movie rows → 153 Claude calls, all
// returning "Thunder Kite") exceeds any plausible benefit on a single
// torrent. Legit multi-work packs (trilogy / box set) where every file
// is a genuinely-distinct title needing AI normalization rarely exceed
// 3–4 entries in practice.
const maxUniqueAICalls = 5

// resourceAIBudget governs the AI fallback within a single
// enrichMediaInfo run. Multi-file packs (MovieMultiple with N distinct
// titles, or a mis-classified episode pack) used to fire one Claude
// call per file — burning N tokens on a torrent that is, in practice,
// uniformly unenrichable OR uniformly enrichable to the same answer
// (Thunder Kite Clássico 001…153 → 153× "Thunder Kite"). Three signals
// shut AI down for the remainder of the run:
//
//  1. failed — any single AI fallback returned no resolvable metadata.
//     Subsequent files skip AI entirely. (Original semantics; kept.)
//  2. locked — two consecutive Claude calls returned the SAME candidate
//     set. Strong evidence that the parser sees N "different" titles
//     for one logical work. Remaining files reuse the locked set
//     through the mapper chain without re-calling Claude. If a locked
//     run fails to resolve a file, that file gets one more fresh
//     Claude attempt (so genuinely-distinct trailing entries in a pack
//     still have a chance).
//  3. uniqueCalls >= maxUniqueAICalls — hard cap. Beyond 5 fresh
//     Claude calls per resource we always skip.
//
// Lives in resourceRun.
type resourceAIBudget struct {
	failed         bool
	uniqueCalls    int
	lastCandidates []TitleCandidate
	locked         []TitleCandidate
}

// available reports whether tryAIFallback is allowed to call Claude
// AGAIN. The locked-candidates path bypasses this check — see
// tryAIFallback for the order of fallbacks.
func (b *resourceAIBudget) available() bool {
	if b.failed {
		return false
	}
	return b.uniqueCalls < maxUniqueAICalls
}

func (b *resourceAIBudget) markFailed() {
	b.failed = true
}

// recordCall is invoked after each fresh Claude call (regardless of
// outcome). It increments the call counter and, when the current
// response is identical to the previous one, locks the budget to that
// candidate set so the remaining files skip Claude.
func (b *resourceAIBudget) recordCall(cands []TitleCandidate) {
	b.uniqueCalls++
	if b.locked != nil {
		return
	}
	if b.lastCandidates != nil && candidatesEqual(b.lastCandidates, cands) {
		b.locked = cands
		return
	}
	b.lastCandidates = cands
}

// candidatesEqual compares two candidate slices by (title, year) — the
// only fields that drive downstream mapper lookups. Language is
// informational and intentionally ignored.
func candidatesEqual(a, b []TitleCandidate) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Title != b[i].Title {
			return false
		}
		ay, by := a[i].Year, b[i].Year
		switch {
		case ay == nil && by == nil:
		case ay == nil || by == nil:
			return false
		case *ay != *by:
			return false
		}
	}
	return true
}

// resourceRun is what the rows of one enrichMediaInfo run share.
type resourceRun struct {
	// noSearch: the torrent as a whole is adult, sport or a course, so no
	// row of it is searched by title. The marker is often in another file.
	noSearch bool
	// noSigns counts the rows hasFilmSigns refused, for one log line.
	noSigns int
	// folders needs every movie of the resource, so it is built once.
	folders sectionFolders
	budget  resourceAIBudget
	// public is asked right before the first AI call or length probe, or for an
	// earlier link (judgeLinks), and looks the resource up at most once. See
	// isPublic.
	public func() bool
	// force: ask the judge again about links with a stored verdict.
	force bool
	// verdicts reads the stored verdicts at most once.
	verdicts func() map[aem.LinkKey]aem.StoredVerdict
	// doubtful are the links left to the judge once every row is mapped,
	// asked those it was asked about.
	doubtful []foundLink
	asked    []aem.LinkKey
	earlier  []earlierLink // for offerEarlier
	// apart is the film the last row's search refused for its year alone.
	apart  *models.VideoMetadata
	items  []ra.ListItem
	movies []*models.Movie // the resource's film rows
	// pack are the pack's files when the AI is to read them as a whole
	// (analysePack), nil otherwise.
	pack []string
	// unprobed are the files of the weak links written, for probeLinks; the
	// judge's calls add to it at the same time.
	mu       sync.Mutex
	unprobed []string
	// searchErr is the first mapper error on a row that ended without a match,
	// for media_info.error.
	searchErr error
}

// unlinked are the movie rows without a link yet.
func (r *resourceRun) unlinked() []*models.Movie {
	return slices.DeleteFunc(slices.Clone(r.movies), func(m *models.Movie) bool { return m.MovieMetadataID != nil })
}

// isPublic reports whether a resource may go to the AI provider and have its
// files probed: an upload and a private torrent never do, and a resource
// rest-api gives no answer for counts as private.
func isPublic(hash string, lookup func() (*api.Resource, error)) bool {
	var reason string
	if strings.HasPrefix(hash, models.UploadPrefix) {
		reason = "upload"
	} else if r, err := lookup(); err != nil {
		reason = "lookup failed: " + err.Error()
	} else if r == nil {
		reason = "not found"
	} else if r.Private {
		reason = "private"
	} else {
		return true
	}
	log.WithFields(log.Fields{"hash": hash, "reason": reason}).Info("enrich: not a public torrent, no AI call and no length probe")
	return false
}

// hasFilmSigns reports whether a file's path looks like a film or series
// release: some segment, parsed on its own, has a year, a season, an
// episode, a release source (BDRip, WEB-DL) or a year to come after a word
// (titleNumberRe), and none has a scene date ("23.08.22", a dated clip). A resolution or a
// codec is no sign: any clip has one. Numbers in docs/ai_enrichment.md, "What
// is searched at all".
func hasFilmSigns(filePath string) bool {
	signs, dated := filmSigns(filePath)
	return signs && !dated
}

func filmSigns(filePath string) (signs, dated bool) {
	// The parser reads the ".ts" of any stream recording as a telesync.
	if ext := path.Ext(filePath); strings.EqualFold(ext, ".ts") {
		filePath = strings.TrimSuffix(filePath, ext)
	}
	for _, part := range strings.Split(filePath, "/") {
		ti, err := ptn.Parse(&ptn.TorrentInfo{}, part)
		if err != nil {
			continue
		}
		dated = dated || ti.Date != ""
		signs = signs || ti.Year != 0 || ti.Season != 0 || ti.Episode != 0 || ti.Quality != "" ||
			titleNumberRe.MatchString(part) && titleNumberRe.MatchString(ti.Title)
	}
	return signs, dated
}

// titleNumberRe is a year after a word. With no year parsed it is one to come,
// "Gullhaven 2049": a film's title, if it is in the name as written and as
// parsed. "IMG_2070" is so only as parsed; a frame size, "2048x1080", and a
// site, "www.2048.cc", as written.
var titleNumberRe = regexp.MustCompile(`\p{L}{2,}[\s.]+20[0-9]{2}\b`)

// newResourceMetadata aggregates the per-item ptn outputs into a
// single classification + snapshot row for the resource. is_adult /
// is_sport win on any-true across all items (including samples) —
// the studio folder triggers even when the leaf file looks innocent
// (parseItem carries a flag of any path segment into the item).
// The representative `metadata` JSONB is the largest video item's
// parsed info, a proxy for "the main feature" in mixed packs.
func newResourceMetadata(hash string, infos, samples []*TorrentInfo, sidecarAdult, sidecarSport bool) *models.ResourceMetadata {
	all := append(append([]*TorrentInfo{}, infos...), samples...)
	var (
		isAdult = sidecarAdult
		isSport = sidecarSport
		rep     *ptn.TorrentInfo
		repSize int64
	)
	for _, ti := range all {
		if ti == nil || ti.TorrentInfo == nil {
			continue
		}
		if ti.Adult {
			isAdult = true
		}
		if ti.Sport {
			isSport = true
		}
		if ti.ListItem != nil && ti.ListItem.Size > repSize {
			rep = ti.TorrentInfo
			repSize = ti.ListItem.Size
		}
	}
	if rep == nil && len(all) > 0 && all[0] != nil {
		rep = all[0].TorrentInfo
	}
	return &models.ResourceMetadata{
		ResourceID: hash,
		IsAdult:    isAdult,
		IsSport:    isSport,
		Metadata:   ptnAsJSON(rep),
	}
}

// ptnAsJSON round-trips a TorrentInfo through encoding/json so the
// stored jsonb mirrors the package's own field names + omitempty
// layout. Cheap (microseconds for a small struct) and keeps the DB
// column shape locked to the public ptn schema rather than re-mapping
// fields by hand.
func ptnAsJSON(ti *ptn.TorrentInfo) map[string]interface{} {
	if ti == nil {
		return nil
	}
	buf, err := json.Marshal(ti)
	if err != nil {
		return nil
	}
	out := map[string]interface{}{}
	if err := json.Unmarshal(buf, &out); err != nil {
		return nil
	}
	return out
}

func (s *Enricher) enrichMediaInfo(ctx context.Context, db *pg.DB, hash string, force bool, hintVideoID string) (*models.MediaInfoMediaType, error) {
	items, err := s.retrieveTorrentItems(ctx, hash)

	if err != nil {
		return nil, err
	}

	//series := map[string]*models.Series{}
	//var movies []*models.Movie
	var torrentInfos []*TorrentInfo
	var samples []*TorrentInfo
	course := false

	// Adult/sport markers often live in a non-video sidecar file (a
	// scene-release "00 -XXX- 00.nfo", an "art-of-zoo.txt") while the
	// actual video file and its parent folder are marker-free — the
	// video-only classification below never sees them. Fold every
	// non-video filename into the resource-level flags so a clean
	// "01.mp4" under a tagged sidecar still trips is_adult.
	sidecarAdult, sidecarSport := scanSidecarFlags(items)

	for _, item := range items {
		if item.MediaFormat != ra.Video {
			continue
		}
		ti, err := MakeTorrentInfo(&item)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to make torrent info for hash %v", hash)
		}
		// item.Index is the file's position in the torrent's natural file
		// order, authoritative from rest-api — the value /export/<idx>
		// expects. Persisted as Episode.FileIdx / Movie.FileIdx so the
		// Stremio Library service never re-derives it at /stream time.
		ti.FileIdx = item.Index
		course = course || ti.Course
		if ti.Sample {
			samples = append(samples, ti)
			continue
		}
		torrentInfos = append(torrentInfos, ti)
	}
	// Drop sample/preview clips when the same torrent already carries the
	// real release. Without this, "Title/title.sample.mkv" + the main
	// "Title.2015...mkv" produce two distinct movie rows and two AI
	// fallback calls. Fall back to processing samples only when nothing
	// else is present (rare — a torrent that is purely a sample).
	if len(torrentInfos) == 0 && len(samples) > 0 {
		log.WithField("hash", hash).Info("only sample files in torrent — processing them as fallback")
		torrentInfos = samples
	} else if len(samples) > 0 {
		log.WithFields(log.Fields{"hash": hash, "dropped": len(samples)}).Info("dropped sample/preview files from enrichment")
	}
	dropSharedFolderEpisodes(torrentInfos)
	numberSiblings(torrentInfos)

	if len(torrentInfos) == 0 {
		log.Infof("no media info acquired for hash %s", hash)
		return nil, nil
	}

	log.Infof("got %v media items", len(torrentInfos))

	// Persist classification + parsed-name snapshot for the whole
	// resource. is_adult / is_sport are OR-aggregated across every
	// video item (including samples) so a clean main file under an
	// adult studio folder still trips the flag at the resource level.
	// Representative metadata is the largest video item — proxies for
	// "the main feature" in mixed packs.
	rm := newResourceMetadata(hash, torrentInfos, samples, sidecarAdult, sidecarSport)
	if err := models.UpsertResourceMetadata(ctx, db, rm); err != nil {
		// Non-fatal — classification is best-effort. Adult/sport blur
		// degrades to the default (no blur) until the next enrichment.
		log.WithError(err).WithField("hash", hash).
			Warn("failed to persist resource_metadata")
	}

	lookup := sync.OnceValues(func() (*api.Resource, error) {
		return s.api.LookupResource(ctx, api.InternalClaims(), hash)
	})

	// A clip's name is its post's title, never a film's: classified above, it
	// goes to no mapper and no AI. Asked after the classification: a failed
	// lookup ends in an Error row, not enriched again without force (a 403 in
	// a Forbidden one, taken again a day later), and must not leave the link
	// unblurred for good.
	if links.Is(hash) {
		r, err := lookup()
		if err != nil {
			return nil, errors.Wrapf(err, "failed to look up link %s", hash)
		}
		if r != nil && r.Link != nil && r.Link.Kind == api.LinkKindClip {
			// What an earlier run matched to it goes.
			if err := models.DeleteMediaByResourceID(ctx, db, hash); err != nil {
				return nil, errors.Wrapf(err, "failed to delete media for clip %s", hash)
			}
			return nil, nil
		}
	}

	// After the classification, which reads every file.
	discTitles, torrentInfos := discFiles(torrentInfos)
	mt := s.getMediaType(torrentInfos)
	if mt != models.MediaInfoMediaTypeMovieSingle && mt != models.MediaInfoMediaTypeMovieMultiple {
		torrentInfos = discTitles
	}
	// After the type: an extra's number still counts towards a series.
	dropCreditlessOnEpisodes(torrentInfos)

	log.Infof("got media type %v for hash %v", mt, hash)

	var series *models.Series
	var movies []*models.Movie

	switch mt {
	case models.MediaInfoMediaTypeMovieSingle:
		movie, err := s.makeMovie(torrentInfos, hash)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to make movie for hash %s", hash)
		}
		if movie != nil {
			movies = append(movies, movie)
		}
	case models.MediaInfoMediaTypeMovieMultiple:
		movies, err = s.makeMovies(torrentInfos, hash)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to make movies for hash %s", hash)
		}
	default:
		series, err = s.makeSeriesWithEpisodes(torrentInfos, hash, mt)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to make series for hash %s", hash)
		}
	}

	// A row whose path parsed to no title gets a stand-in (untitledName).
	// go-pg writes an empty string as NULL into the NOT NULL title column,
	// and that one file failed the whole resource: 1,170 movie and 153
	// series resources sat in Error in prod (2026-12-21, ~6 a day), never
	// retried without --force-error. The row is still searched untitled:
	// the stand-in is a tag, date or season marker ("1080p", "2019-03-01",
	// "S01E01") that a mapper would trust as a confident query. The row is
	// marked (models.MetadataUntitled) so cleanup-matches does not judge a
	// hint link by the stand-in: a short one ("E01", "4K", "S01") is a
	// low-signal query and the link would be detached.
	untitled := map[string]bool{}
	for _, m := range movies {
		if m.Title == "" {
			m.Title = untitledName(*m.Path, false)
			markUntitled(m.VideoContent)
			untitled[*m.Path] = true
		}
	}
	seriesUntitled := series != nil && series.Title == ""
	if seriesUntitled {
		series.Title = untitledName(*series.Episodes[0].Path, true)
		markUntitled(series.VideoContent)
	}

	earlierFilms, earlierSeries, err := models.GetLinkedEntries(ctx, db, hash)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get the earlier links for hash %s", hash)
	}

	err = models.ReplaceMoviesForResource(ctx, db, hash, movies)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to replace movie for hash %s", hash)
	}

	var seriesSlice []*models.Series
	if series != nil {
		seriesSlice = append(seriesSlice, series)
	}
	err = models.ReplaceSeriesForResource(ctx, db, hash, seriesSlice)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to replace series for hash %s", hash)
	}

	movies, err = models.GetMoviesByResourceID(ctx, db, hash)

	if err != nil {
		return nil, errors.Wrapf(err, "failed to get movies for hash %s", hash)
	}

	run := &resourceRun{
		noSearch: rm.IsAdult || rm.IsSport || course,
		folders:  newSectionFolders(movies),
		public:   sync.OnceValue(func() bool { return isPublic(hash, lookup) }),
		force:    force,
		items:    items,
		movies:   movies,
		verdicts: sync.OnceValue(func() map[aem.LinkKey]aem.StoredVerdict {
			v, err := aem.GetVerdicts(ctx, db, hash)
			if err != nil {
				log.WithError(err).WithField("hash", hash).Warn("ai_enrich: verdicts read failed, going on without them")
			}
			return v
		}),
	}
	if mt == models.MediaInfoMediaTypeMovieMultiple && s.aiResolver != nil && !run.noSearch {
		run.pack = filmPack(torrentInfos)
	}
	// Deferred: when a later row's failed write fails the resource, the rows
	// mapped before it are still judged and linked.
	defer s.judgeLinks(ctx, db, hash, run)
	if run.noSearch {
		log.WithFields(log.Fields{"hash": hash, "adult": rm.IsAdult, "sport": rm.IsSport, "course": course}).
			Info("no title search: the torrent is adult, sport or a course")
	}
	// Precision rule H: a hint names one work, the title the user opened
	// (AI Discover), and lookupByHint takes it with no title check, so a
	// pack of films took it for every film. On a 1/64 prod slice 6 packs
	// fanned one id out to 3 or more films: 137 links (~8.8k ×64), 37
	// labelled pairs, all false. Smaller fans in packs: 43 links, 3 false
	// and 3 legit labelled pairs. A single movie takes the hint, a series
	// below too; a pack's films go their own way.
	movieHint := hintVideoID
	if hintVideoID != "" && len(movies) > 1 && s.Known[hash] == "" {
		log.WithFields(log.Fields{"hash": hash, "rule": "H", "hint": hintVideoID, "movies": len(movies)}).
			Info("rejected a hint for a pack of movies")
		movieHint = ""
	}

	for _, m := range movies {
		moviePath := ""
		if m.Path != nil {
			moviePath = *m.Path
		}
		vc := m.VideoContent
		if untitled[moviePath] {
			vc = searchedUntitled(vc)
		}
		md, trust := s.mapMetadata(ctx, vc, m.GetContentType(), force, movieHint, moviePath, run)
		for _, earlier := range earlierOf(earlierFilms, moviePath) {
			run.keepEarlier(vc, s.movieLink(db, run, m, moviePath, earlier, trustWeak), &m.MovieMetadataID)
		}
		// A clip's unreadable or dated name stays away from the AI, as in keepEarlier.
		if run.apart != nil && s.aiResolver != nil && !isGarbageTitle(m.Title) &&
			hasYear(clipDateRe.ReplaceAllString(moviePath, ""), m.Year) {
			l := s.movieLink(db, run, m, moviePath, run.apart, trustWeak)
			l.apart = true
			run.earlier = append(run.earlier, earlierLink{l, &m.MovieMetadataID, true})
		}
		if md == nil {
			log.Warnf("no metadata for %v", m.VideoContent)
			continue
		}
		log.Infof("processing movie metadata %+v", md)
		if err := s.link(ctx, run, s.movieLink(db, run, m, moviePath, md, trust)); err != nil {
			return nil, err
		}
	}

	seriesSlice, err = models.GetSeriesByResourceID(ctx, db, hash)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get series for hash %s", hash)
	}

	searched := mt != models.MediaInfoMediaTypeSeriesSplitScenes &&
		(mt != models.MediaInfoMediaTypeSeriesCompilation || namesSeason(torrentInfos))
	for _, ser := range seriesSlice {
		var md *models.VideoMetadata
		var seriesPath string
		var trust matchTrust
		if searched {
			seriesPath, err = models.GetFirstEpisodePathForSeries(ctx, db, ser.SeriesID)
			if err != nil {
				// Without the path the series would pass for one with no film signs.
				return nil, errors.Wrapf(err, "failed to get episode path of series %v hash %s", ser.SeriesID, hash)
			}
			vc := ser.VideoContent
			// makeCompilationTorrentInfo names a pack by its root, "Movies" too.
			if seriesUntitled || isContainerFolderName(ser.Title, true) {
				vc = searchedUntitled(vc)
			}
			md, trust = s.mapMetadata(ctx, vc, ser.GetContentType(), force, hintVideoID, seriesPath, run)
			run.keepEarlier(vc, s.seriesLink(db, run, ser, seriesPath, earlierSeries, trustWeak), &ser.SeriesMetadataID)
		}
		if md == nil {
			log.Warnf("no metadata for %v", ser.VideoContent)
			continue
		}
		log.Infof("processing series %+v", md)
		if err := s.link(ctx, run, s.seriesLink(db, run, ser, seriesPath, md, trust)); err != nil {
			return nil, err
		}
	}
	if run.noSigns > 0 {
		log.WithFields(log.Fields{"hash": hash, "rows": run.noSigns}).
			Info("no title search: the paths have no sign of a film or series release")
	}
	return &mt, run.searchErr
}

var (
	sceneFileRe = regexp.MustCompile(`(?:^|/)[sS][0-9]{1,2}[\s._-]+(?:[A-DF-Za-df-z]|[eE][^0-9])[^/]*$`)
	sceneSiteRe = regexp.MustCompile(`_s[0-9]{2}_[A-Z]`)
)

// numbersScene reports whether the file's "SNN" is a scene's, a disc's or a
// clip's: "S01 <name>.mp4", and "<Site>_s01_<Name>_1080p.mp4" without a release
// source, the names of one adult network that its parser pattern leaves out.
// The title search would send the names to the AI.
func numbersScene(ti *TorrentInfo) bool {
	return ti.Scene != 0 || sceneFileRe.MatchString(ti.PathStr) || ti.Quality == "" && sceneSiteRe.MatchString(ti.PathStr)
}

// namesSeason reports whether a pack without episode numbers is a series:
// most of its files have a season, their own or a folder's ("<Show>.S02E00",
// "<Show> Season 4/01 <title>"). The rest are courses, clips, discs and film
// collections, some with one odd file that reads as a season.
func namesSeason(infos []*TorrentInfo) bool {
	n := 0
	for _, ti := range infos {
		if ti.Season != 0 && !numbersScene(ti) {
			n++
		}
	}
	return 2*n > len(infos)
}

// movieLink is the link of a movie row to the entry found for it.
func (s *Enricher) movieLink(db *pg.DB, run *resourceRun, m *models.Movie, moviePath string, md *models.VideoMetadata, trust matchTrust) foundLink {
	return foundLink{m.VideoContent, m.GetContentType(), moviePath, md, trust == trustSure, false, func(ctx context.Context) error {
		metadataID, err := models.UpsertMovieMetadata(ctx, db, md)
		if err != nil {
			return errors.Wrapf(err, "failed to upsert metadata for movie %+v hash %s", md, m.ResourceID)
		}
		err = models.LinkMovieToMetadata(ctx, db, m, metadataID)
		if err != nil {
			return errors.Wrapf(err, "failed to link movie %+v with metadata for hash %s", m, m.ResourceID)
		}
		m.MovieMetadataID = &metadataID
		if s.ProbeLengths && trust == trustWeak && run.public() {
			run.mu.Lock()
			defer run.mu.Unlock()
			run.unprobed = append(run.unprobed, moviePath)
		}
		return nil
	}}
}

// seriesLink is movieLink for a series, whose episodes are enriched with it.
func (s *Enricher) seriesLink(db *pg.DB, run *resourceRun, ser *models.Series, seriesPath string, md *models.VideoMetadata, trust matchTrust) foundLink {
	return foundLink{ser.VideoContent, ser.GetContentType(), seriesPath, md, trust == trustSure, false, func(ctx context.Context) error {
		metadataID, err := models.UpsertSeriesMetadata(ctx, db, md)
		if err != nil {
			return errors.Wrapf(err, "failed to upsert series metadata for hash %s", ser.ResourceID)
		}
		err = models.LinkSeriesToMetadata(ctx, db, ser, metadataID)
		if err != nil {
			return errors.Wrapf(err, "failed to link series %+v with metadata for hash %s", ser, ser.ResourceID)
		}
		ser.SeriesMetadataID = &metadataID
		if len(s.episodeMappers) > 0 {
			err = s.enrichEpisodes(ctx, db, ser, md.VideoID, run.force)
			if err != nil {
				log.WithError(err).Warnf("failed to enrich episodes for series %v hash %s", md.VideoID, ser.ResourceID)
			}
		}
		return nil
	}}
}

// LookupByVideoID iterates through mappers that implement DirectMapper and
// returns the first match for the given video ID (typically an IMDB tt* id
// or our internal kp{id}). Used by the poster proxy when a film exists
// in tmdb.info / kpu.info (via AI/discover enrichment) but not yet in
// movie_metadata (which is populated through the torrent enrichment flow).
//
// A mapper-result without a poster URL is treated as a miss and the loop
// continues — otherwise a thin response (e.g. OMDB returning "Poster":"N/A"
// for a marginal id) would short-circuit the chain and prevent another
// mapper from supplying a usable poster.
func (s *Enricher) LookupByVideoID(ctx context.Context, videoID string, ct models.ContentType) (*models.VideoMetadata, error) {
	for _, m := range s.mappers {
		dm, ok := m.(DirectMapper)
		if !ok {
			continue
		}
		md, err := dm.MapByID(ctx, videoID, ct, false)
		if err != nil {
			log.WithError(err).WithField("mapper", m.GetName()).WithField("video_id", videoID).Warn("direct lookup failed")
			continue
		}
		if md != nil && md.PosterURL != "" {
			return md, nil
		}
	}
	return nil, nil
}

// GetEnrichedResource returns the persisted enrichment metadata
// (movie first, then series) for a torrent's resource_id, or nil when
// no enrichment row exists yet. Lightweight read — does not trigger
// mapper calls or the AI fallback. Used by the stream-prep flow to:
//
//   - pick the player-overlay title (prefer enriched movie/series
//     name over the raw file basename)
//   - skip thumbnail generation when an IMDb poster is already in
//     place (no point regenerating a worse-quality preview)
//
// Callers that need richer fields (episodes, year, plot) should keep
// reaching for the model loaders directly; this helper intentionally
// returns only the shared VideoMetadata for cheap, hot-path lookups.
func (s *Enricher) GetEnrichedResource(ctx context.Context, resourceID string) (*models.VideoMetadata, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("no db")
	}
	if movie, err := models.GetMovieWithMetadataByResourceID(ctx, db, resourceID); err == nil && movie != nil {
		if md := movie.GetMetadata(); md != nil {
			return md, nil
		}
	}
	if series, err := models.GetSeriesWithMetadataByResourceID(ctx, db, resourceID); err == nil && series != nil {
		if md := series.GetMetadata(); md != nil {
			return md, nil
		}
	}
	return nil, nil
}

// GetEnrichedResourceForPath is GetEnrichedResource with the content
// type and, for multi-movie and multi-series packs, the row that belongs
// to the given file path. ct is "" when nothing is enriched.
//
// Callers that key behaviour to the kind of content (a series' stored
// tt id is the SHOW's, so it only addresses an episode together with
// season+episode) need the type, and callers that key it to the file
// being played need the path: one resource_id can hold several movie
// rows, and GetEnrichedResource picks an arbitrary one.
func (s *Enricher) GetEnrichedResourceForPath(ctx context.Context, resourceID string, pathStr string) (*models.VideoMetadata, models.ContentType, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, "", errors.New("no db")
	}
	if movie, err := models.GetMovieWithMetadataByResourceIDAndPath(ctx, db, resourceID, pathStr); err == nil && movie != nil {
		if md := movie.GetMetadata(); md != nil {
			return md, models.ContentTypeMovie, nil
		}
	}
	if series, err := models.GetSeriesWithMetadataByResourceIDAndPath(ctx, db, resourceID, pathStr); err == nil && series != nil {
		if md := series.GetMetadata(); md != nil {
			return md, models.ContentTypeSeries, nil
		}
	}
	return nil, "", nil
}

// SiblingEpisodes returns the episode rows of the series the file belongs to,
// within the same resource (models.GetSiblingEpisodes) -- what the player's
// "next episode" is picked from.
func (s *Enricher) SiblingEpisodes(ctx context.Context, resourceID string, pathStr string) ([]*models.Episode, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("no db")
	}
	return models.GetSiblingEpisodes(ctx, db, resourceID, pathStr)
}

// ResolveVideoRef is the persisted answer to "which show/movie, which
// season, which episode is this file": models.ResolveVideoFromResourcePath
// against this enricher's DB. The subtitle hint prefers it to re-parsing
// the file name — it is the same identity watch history uses, and the
// episode row carries the season a filename may not.
func (s *Enricher) ResolveVideoRef(ctx context.Context, resourceID string, pathStr string) (*models.VideoRef, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("no db")
	}
	return models.ResolveVideoFromResourcePath(ctx, db, resourceID, pathStr)
}

// LookupByTitleYear iterates through configured metadata mappers (TMDB, OMDB,
// Kinopoisk, ...) and returns the first matching video metadata for the given
// title and optional year.
//
// Unlike Enrich, this lookup does not persist anything against a torrent
// resource — it is intended for flows that only have text identifiers (e.g.
// AI recommendations, manual search). Individual mappers may still cache
// results in their own tables, which later benefits regular torrent
// enrichment.
//
// AI fallback is NOT triggered here: this path is for non-torrent
// identifiers and has no filename to feed Claude. Nor are the precision
// rules (nil key): they are measured on torrent files, and a recommended
// title is a work's full name, which some of them would refuse ("<Saga>:
// <Part>" against "<Saga>: <Part> Part One").
func (s *Enricher) LookupByTitleYear(ctx context.Context, title string, year *int16, ct models.ContentType) (*models.VideoMetadata, error) {
	md, _, err := s.searchAllMappers(ctx, &models.VideoContent{Title: title, Year: year}, ct, false, nil)
	return md, err
}

// EnsureResourceMetadata runs only the classification + parsed-name
// step of the enrich pipeline — retrieve items, parse names, save
// resource_metadata. Skips the heavy mapper / AI / movie-series
// machinery entirely. Used by `enrich run --metadata-only` to
// backfill the classification table for resources enriched before
// this feature shipped, without re-spending the metadata-lookup
// budget those resources already exhausted.
//
// Safe to call repeatedly: the upsert is idempotent on resource_id.
func (s *Enricher) EnsureResourceMetadata(ctx context.Context, hash string) error {
	db := s.pg.Get()
	if db == nil {
		return errors.New("db is nil")
	}
	items, err := s.retrieveTorrentItems(ctx, hash)
	if err != nil {
		// Permanent-rejection errors → purge. The torrent will never
		// be retrievable again, and leaving the row behind makes every
		// subsequent backfill / lookup re-pay the gRPC round-trip to
		// the same dead-end. Run the same purge the resource.banned
		// NATS handler runs so media_info + cascades + per-user tables
		// all clear in one go.
		//
		//   - "found in stoplist": abuse-store CSAM / infringement rule
		//   - "restricted by the rightholder": rightholder takedown
		//     (DMCA, geoblock, etc.). Treated as permanent — historically
		//     takedowns aren't lifted often enough to keep the rows
		//     around "just in case", and the bookkeeping cost of having
		//     dead media_info hashes is permanent.
		if msg := err.Error(); strings.Contains(msg, "found in stoplist") ||
			strings.Contains(msg, "restricted by the rightholder") {
			if purgeErr := models.PurgeResourceByID(ctx, db, hash); purgeErr != nil {
				return errors.Wrapf(purgeErr, "failed to purge blocked hash %s", hash)
			}
			log.WithField("hash", hash).Info("purged blocked resource during classification")
			return nil
		}
		return errors.Wrapf(err, "failed to retrieve items for hash %s", hash)
	}
	var torrentInfos, samples []*TorrentInfo
	for _, item := range items {
		if item.MediaFormat != ra.Video {
			continue
		}
		ti, err := MakeTorrentInfo(&item)
		if err != nil {
			// Per-item parse failures are non-fatal — log + skip,
			// classification stays best-effort.
			log.WithError(err).WithField("hash", hash).
				WithField("path", item.PathStr).
				Warn("failed to parse torrent item for classification")
			continue
		}
		if ti.Sample {
			samples = append(samples, ti)
			continue
		}
		torrentInfos = append(torrentInfos, ti)
	}
	sidecarAdult, sidecarSport := scanSidecarFlags(items)
	if len(torrentInfos) == 0 && len(samples) == 0 {
		// No video at all — write a row anyway so the backfill query
		// doesn't return this hash on every subsequent run. Sidecar
		// flags still apply: a torrent of only a tagged ".nfo" plus
		// non-video payload is classified, not left blank.
		return models.UpsertResourceMetadata(ctx, db, &models.ResourceMetadata{
			ResourceID: hash,
			IsAdult:    sidecarAdult,
			IsSport:    sidecarSport,
		})
	}
	return models.UpsertResourceMetadata(ctx, db, newResourceMetadata(hash, torrentInfos, samples, sidecarAdult, sidecarSport))
}

// scanSidecarFlags reports whether any NON-video item carries an adult /
// sport marker in its path. Scene releases frequently put the only
// marker in a sidecar file ("00 -XXX- 00.nfo", "art-of-zoo.txt") while
// the video file and its folder stay clean, so the video-only
// classification would otherwise miss them.
func scanSidecarFlags(items []ra.ListItem) (adult, sport bool) {
	for _, item := range items {
		if item.MediaFormat == ra.Video {
			continue
		}
		ti, _, err := parseItem(&item)
		if err != nil {
			continue
		}
		adult = adult || ti.Adult
		sport = sport || ti.Sport
	}
	return
}

func (s *Enricher) Enrich(ctx context.Context, hash string, force bool, hintVideoID string) error {
	log.Infof("enriching media info for hash %s", hash)
	if id := s.Known[hash]; id != "" {
		hintVideoID = id
	}
	if hintVideoID != "" {
		log.Infof("enrichment hint video id: %s", hintVideoID)
	}
	db := s.pg.Get()
	if db == nil {
		return errors.New("db is nil")
	}
	mi, err := models.TryInsertOrLockMediaInfo(ctx, db, hash, 24*time.Hour, force)
	if err != nil {
		return err
	}
	if mi == nil {
		log.Infof("no media info acquired for hash %s", hash)
		// Self-heal: an already-enriched resource (e.g. one just added to a
		// library) may predate the file_idx column, so the full enrich above
		// is skipped and file_idx/file_size stay NULL. Fill them directly from
		// rest-api's ListItem.Index/Size — no expensive re-enrich, gated so it
		// no-ops once the resource is populated.
		if ferr := s.backfillFileIndex(ctx, db, hash); ferr != nil {
			log.WithError(ferr).WithField("hash", hash).Warn("failed to backfill file_idx")
		}
		return nil
	}
	log.Infof("start processing media info %+v", mi)

	mt, err := s.enrichMediaInfo(ctx, db, hash, force, hintVideoID)
	mi.Error = nil // an earlier run's
	if err != nil && !errors.Is(err, api.ErrForbidden) {
		errStr := err.Error()
		mi.Error = &errStr
	}
	switch {
	case mt != nil:
		// The rows are written; an error beside a type is only a mapper's
		// (resourceRun.searchErr).
		mi.Status = int16(models.MediaInfoStatusDone)
		mtInt16 := int16(*mt)
		mi.MediaType = &mtInt16
	case errors.Is(err, api.ErrForbidden):
		// rest-api answers a banned or stoplisted hash with a 403, which the
		// client reads as api.ErrForbidden and drops the body: the
		// "PermissionDenied" text matched here before never arrives with it,
		// and such rows landed as Error (2026-12-20). A ban is a decision, not
		// a failure: Warn, as services/job logs it.
		mi.Status = int16(models.MediaInfoStatusForbidden)
		log.WithError(err).Warn("failed to enrich media info")
	case err != nil:
		mi.Status = int16(models.MediaInfoStatusError)
		log.WithError(err).Error("failed to enrich media info")
	default:
		mi.Status = int16(models.MediaInfoStatusNoMedia)
	}
	err = models.UpdateMediaInfo(ctx, db, mi)
	if err != nil {
		return err
	}

	return nil
}
func (s *Enricher) enrichEpisodes(ctx context.Context, db *pg.DB, ser *models.Series, videoID string, force bool) error {
	// Reload series with episodes
	serWithEps, err := models.GetSeriesWithEpisodes(ctx, db, ser)
	if errors.Is(err, pg.ErrNoRows) {
		// The judge answered late, and a newer enrichment replaced the row.
		return nil
	}
	if err != nil {
		return errors.Wrap(err, "failed to get series with episodes")
	}

	// Collect unique seasons
	seasons := map[int]bool{}
	for _, ep := range serWithEps.Episodes {
		if ep.Season != nil {
			seasons[int(*ep.Season)] = true
		}
	}

	// Fetch episode metadata for each season
	seasonEpisodes := map[int][]*models.EpisodeMetadata{}
	for season := range seasons {
		eps, err := s.mapEpisodeMetadata(ctx, videoID, season, force)
		if err != nil {
			log.WithError(err).Warnf("failed to map episode metadata for season %d", season)
			continue
		}
		if eps != nil {
			seasonEpisodes[season] = eps
		}
	}

	// Link episode metadata to episodes
	for _, ep := range serWithEps.Episodes {
		if ep.Season == nil || ep.Episode == nil {
			continue
		}
		season := int(*ep.Season)
		episodeNum := int(*ep.Episode)

		eps, ok := seasonEpisodes[season]
		if !ok {
			continue
		}

		for _, emd := range eps {
			if int(emd.Season) == season && int(emd.Episode) == episodeNum {
				metadataID, err := models.UpsertEpisodeMetadata(ctx, db, emd)
				if err != nil {
					log.WithError(err).Warnf("failed to upsert episode metadata S%dE%d", season, episodeNum)
					continue
				}
				err = models.LinkEpisodeToMetadata(ctx, db, ep.EpisodeID, metadataID)
				if err != nil {
					log.WithError(err).Warnf("failed to link episode S%dE%d to metadata", season, episodeNum)
				}
				break
			}
		}
	}

	return nil
}

func (s *Enricher) mapEpisodeMetadata(ctx context.Context, videoID string, season int, force bool) ([]*models.EpisodeMetadata, error) {
	for _, m := range s.episodeMappers {
		eps, err := m.MapEpisodes(ctx, videoID, season, force)
		if err != nil {
			return nil, errors.Wrapf(err, "got \"%v\" episode mapper error", m.GetName())
		}
		if eps != nil {
			return eps, nil
		}
	}
	return nil, nil
}

// mapMetadata resolves metadata for a (title, year) pair through the
// configured providers in priority order, with two fallback paths.
//
// filePath is the full path of the row's file, for a series its first
// episode's. A row whose path has no sign of a film or series release
// (hasFilmSigns), or whose torrent is adult, sport or a course, is not
// searched: an ordinary miss. A hint is tried all the same, the visitor
// named the work.
//
// When every provider misses, a row of a pack the AI reads as a whole is
// left to that (analysePack). Any other path goes to the AI resolver — Claude
// normalizes transliterated / mangled release names into candidate
// (title, year) tuples that the same mappers can then resolve. The
// visible metadata still comes from a real provider; Claude only
// supplies search keys. A series sends the torrent ROOT folder: a
// per-episode filename has no series title.
//
// A mapper that failed counts as a miss, searchAllMappers has logged it. As an
// error it left the rows after this one unsearched and the resource in Error,
// which nothing but `enrich run --force-error` takes again: 14,042 resources
// by 2026-12-27, 56 of them from Kinopoisk's 502-504 the day before. As a
// miss the resource ends Done with the failure in media_info.error
// (resourceRun.searchErr): the next load of the torrent a day or more later
// asks again, an upload that was kept excepted, and --force-error takes it too
// when it is in a library.
//
// The matchTrust says what the match still needs. run.apart is the film the
// file's title or a folder's found under another year.
func (s *Enricher) mapMetadata(ctx context.Context, vc *models.VideoContent, t models.ContentType, f bool, hintVideoID string, filePath string, run *resourceRun) (found *models.VideoMetadata, _ matchTrust) {
	run.apart = nil
	if hintVideoID != "" {
		if md := s.lookupByHint(ctx, hintVideoID, t, f); md != nil {
			return md, trustSure
		}
	}
	if run.noSearch {
		return nil, trustWeak
	}
	// A disc's name goes to the mappers without a film sign, not to the AI. One
	// with a date is a concert's.
	signs, dated := filmSigns(filePath)
	if _, disc := discFolder(filePath); dated || !signs && !disc {
		run.noSigns++
		return nil, trustWeak
	}
	own := &fileKey{}
	md, sure, err := s.searchAllMappers(ctx, vc, t, f, own)
	run.apart = own.apart
	defer func() {
		if found == nil && run.searchErr == nil {
			run.searchErr = err
		}
	}()
	if md != nil {
		// A series row is the whole torrent, which its root folder names; a
		// movie is one file, and parseItem gives a numbered or untitled one
		// its folder's title.
		named := t == models.ContentTypeSeries || namedByFile(vc.Title, filePath)
		switch {
		case named && sure:
			return md, trustSure
		case named && vc.Year != nil:
			return md, trustOwn
		}
		return md, trustWeak
	}
	// Path-title candidates: parseItem harvested the Title from every
	// segment of the source torrent path into Metadata["path_titles"].
	// Try each as a search key before resorting to Claude — the
	// existing TMDB.query / KPU.query caches absorb the repeated
	// per-title lookups so this is cheap even when it misses.
	//
	// Minimum 3 characters — single-letter and 2-letter path segments
	// ("D", "HQ", "NF") have too high a TMDB collision rate to be safe
	// candidates.
	for _, pt := range extractPathTitles(vc) {
		if len(pt) < 3 || pt == vc.Title {
			continue
		}
		candVC := &models.VideoContent{
			ResourceID: vc.ResourceID,
			Title:      pt,
			Year:       vc.Year,
		}
		key := borrowedKey(vc)
		cmd, _, _ := s.searchAllMappers(ctx, candVC, t, f, key)
		if run.apart == nil && key.apart != nil && !run.folders.rejects(filePath, pt, key.apart) {
			run.apart = key.apart
		}
		if cmd != nil {
			if run.folders.rejects(filePath, pt, cmd) {
				log.WithFields(log.Fields{
					"candidate":   pt,
					"resolved_id": cmd.VideoID,
				}).Info("rejected a path-title candidate: a section folder of distinct works without the match's year")
				continue
			}
			log.WithFields(log.Fields{
				"candidate":   pt,
				"resolved_id": cmd.VideoID,
			}).Info("metadata resolved via path-title candidate (no AI call)")
			return cmd, trustWeak
		}
	}
	if run.pack != nil && run.public() {
		return nil, trustWeak
	}
	if s.aiResolver != nil && signs {
		pathHint := filePath
		if t == models.ContentTypeSeries {
			pathHint = torrentRoot(filePath)
		}
		if aiMD := s.tryAIFallback(ctx, vc, t, f, pathHint, run); aiMD != nil {
			return aiMD, trustWeak
		}
	}
	return nil, trustWeak
}

// matchTrust is what a found entry still needs.
type matchTrust int

const (
	// trustWeak: the judge, and for a movie the file's length (probeLinks).
	// A folder's title or an AI candidate found the entry, the search had no
	// year, or the row had the entry before or it is of another year
	// (offerEarlier).
	trustWeak matchTrust = iota
	// trustOwn: the judge.
	trustOwn
	// trustSure: nothing. The visitor named the work, or matchCase.sure holds
	// and a movie's title is its file's.
	trustSure
)

// namedByFile reports whether the title is what the file's own name parses
// to, and not a folder's.
func namedByFile(title, filePath string) bool {
	ti, err := ptn.Parse(&ptn.TorrentInfo{}, path.Base(filePath))
	return err == nil && ti.Title == title
}

// extractPathTitles pulls the parser-harvested per-segment Title
// candidates back out of VideoContent.Metadata. The values live in
// the same json blob that StructToMap writes from the underlying
// TorrentInfo (see makeMovie / makeSeriesWithEpisodes), so no extra
// transient field on VideoContent is required — DB persistence is
// a free side effect of the existing metadata round-trip.
func extractPathTitles(vc *models.VideoContent) []string {
	if vc == nil || vc.Metadata == nil {
		return nil
	}
	raw, ok := vc.Metadata["path_titles"]
	if !ok {
		return nil
	}
	arr, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		if s, ok := v.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// lookupByHint walks every DirectMapper for an externally-provided
// videoID hint (e.g. an imdbId carried over from AI Discover). Returns
// the first non-nil match or nil when no mapper recognizes the id.
func (s *Enricher) lookupByHint(ctx context.Context, hintVideoID string, t models.ContentType, f bool) *models.VideoMetadata {
	for _, m := range s.mappers {
		dm, ok := m.(DirectMapper)
		if !ok {
			continue
		}
		md, err := dm.MapByID(ctx, hintVideoID, t, f)
		if err != nil {
			log.WithError(err).Warnf("direct mapper %q failed for hint %v", m.GetName(), hintVideoID)
			continue
		}
		if md != nil {
			log.Infof("direct mapper %q resolved hint %v", m.GetName(), hintVideoID)
			return md
		}
	}
	log.Infof("no mapper handled hint %v, falling back to title+year", hintVideoID)
	return nil
}

// searchAllMappers walks every Map mapper for the given VideoContent.
// On the first hit it runs tryUpgrade and returns the (possibly
// upgraded) metadata with a nil error. On all-miss returns (nil, err)
// where err is the first mapper error encountered, or nil if every
// mapper cleanly missed.
//
// Per-mapper errors are absorbed instead of aborting the chain — a
// single transient failure on a higher-priority mapper (classic case:
// free OMDB key hitting its 1000/day rate limit) would otherwise mask
// every later mapper AND the AI fallback. The first error is for
// LookupByTitleYear; mapMetadata takes it for a miss.
//
// key is the torrent file's search key the precision rules judge
// (precisionRule); nil for a title lookup that is no file's.
//
// sure is matchCase.sure of the match returned, false without a key.
func (s *Enricher) searchAllMappers(ctx context.Context, vc *models.VideoContent, t models.ContentType, f bool, key *fileKey) (*models.VideoMetadata, bool, error) {
	// Part / episode / disc numbers harvested from filenames ("01.mp4"
	// -> "01") are not real titles. They fuzzy-resolve to an arbitrary
	// obscure film per year on TMDB and only pollute the query cache.
	// Skip them before any mapper call. See isWeakSearchTitle.
	if isWeakSearchTitle(vc.Title) {
		log.WithField("title", vc.Title).Info("skipping mapper search for weak/part-number title")
		return nil, false, nil
	}
	var firstErr error
	for i, m := range s.mappers {
		md, err := m.Map(ctx, vc, t, f)
		if err != nil {
			log.WithError(err).WithField("mapper", m.GetName()).Warn("mapper failed, continuing to next")
			if firstErr == nil {
				firstErr = errors.Wrapf(err, "got \"%v\" mapper error", m.GetName())
			}
			continue
		}
		if md == nil {
			continue
		}
		// The title guard holds for every mapper's search, not only
		// TMDB's: OMDB and Kinopoisk take their first result too, so a
		// weak title TMDB refused would come back from them unchecked.
		// See acceptableTMDBMatch for what is weak and what is trusted.
		if IsRejectableMatch(vc.Title, md.Title, md.OriginalTitle) {
			log.WithField("mapper", m.GetName()).WithField("title", vc.Title).Info("rejected a match unrelated to a weak title")
			continue
		}
		sure := false
		if key != nil {
			mc := newMatchCase(vc, md, m.GetName(), t, *key)
			if rule := precisionRule(mc); rule != "" {
				log.WithFields(log.Fields{"mapper": m.GetName(), "title": vc.Title, "rule": rule,
					"resolved_id": md.VideoID}).Info("rejected a match by a precision rule")
				if rule == "Y" && key.apart == nil && !extendsQuery(mc) {
					key.apart = md
				}
				continue
			}
			sure = mc.sure()
		}
		// Try to upgrade through higher-priority mappers using the
		// videoID just resolved. The most common payoff is the
		// Kinopoisk-only-resolvable Russian-titled torrents whose
		// canonical imdbId TMDB knows by external_id even when its
		// Search-by-title misses. KPU (lowest priority) advertises its
		// claimed imdbId as the videoID exactly so this loop can run;
		// OMDB rejects one of another type; TMDB answers with whatever it
		// is, and VideoMetadata.Kind tells the judge.
		if upgraded := s.tryUpgrade(ctx, md, t, i); upgraded != nil {
			return upgraded, false, nil
		}
		return md, sure, nil
	}
	return nil, false, firstErr
}

// tryAIFallback asks Claude for candidate (title, year) tuples and runs
// each through the same mapper chain as the original parsed title.
// Returns the resolved metadata on the first hit, or nil when no
// candidate produces a match. AI errors are best-effort and swallowed
// inside the resolver.
//
// No caching layer — the per-mapper TMDB.query / KPU.query caches
// already absorb repeat searches across resources, and an AI-side
// cache would either survive `--force` (breaking the "user wants
// Claude to retry" semantic) or duplicate the existing
// media_info-status gate. See docs/ai_enrichment.md for the rationale.
func (s *Enricher) tryAIFallback(ctx context.Context, vc *models.VideoContent, t models.ContentType, f bool, pathHint string, run *resourceRun) *models.VideoMetadata {
	budget := &run.budget
	// Hard stop on prior miss — see resourceAIBudget.failed.
	if budget.failed {
		log.WithField("path", pathHint).Info("ai_enrich: budget marked failed for this resource, skipping AI fallback")
		return nil
	}
	// Shape-based garbage filter — pure IDs, hashes, release-group salt
	// ("grpe", "frgo"), random alphanumerics. See garbage.go for the
	// signals. Calibrated over 4578-row corpus.
	//
	// Skip ONLY when both the parsed title AND every path-segment
	// title look like noise — Claude receives both pathHint and the
	// title, and can still extract a real name from a clean parent
	// directory even when the file's own title is a hash. Conversely,
	// if every candidate string is garbage there's nothing for Claude
	// to disambiguate.
	if isGarbageTitle(vc.Title) {
		allGarbage := true
		for _, pt := range extractPathTitles(vc) {
			if !isGarbageTitle(pt) {
				allGarbage = false
				break
			}
		}
		if allGarbage {
			log.WithField("title", vc.Title).Info("ai_enrich: skipping likely-garbage title + path-titles")
			return nil
		}
	}
	// Locked candidates — two consecutive Claude calls returned the
	// SAME set, so the parser is almost certainly seeing N "different"
	// titles for one logical work (Thunder Kite Clássico 001…153 → all
	// resolve to "Thunder Kite"). Reuse without re-calling Claude. If
	// the locked set fails to resolve for THIS file, fall through to a
	// fresh Claude call below (the file may be a legit-different work
	// in a multi-movie pack that only happened to overlap on two files).
	if budget.locked != nil {
		if md := s.runCandidates(ctx, vc, t, f, budget.locked); md != nil {
			log.WithField("path", pathHint).Info("ai_enrich: resolved via locked candidates (no Claude call)")
			return md
		}
		// Locked set didn't match this file — fall through.
	}
	// Cap on fresh Claude calls per resource. Above the cap, no more
	// calls regardless of why (success, miss, or locked-fall-through).
	if !budget.available() {
		log.WithField("path", pathHint).Info("ai_enrich: budget cap reached for this resource, skipping AI fallback")
		return nil
	}
	if !run.public() {
		return nil
	}
	candidates := s.aiResolver.SuggestCandidates(ctx, vc.ResourceID, pathHint, vc.Title, vc.Year, t, f)
	budget.recordCall(candidates)
	if md := s.runCandidates(ctx, vc, t, f, candidates); md != nil {
		return md
	}
	// No candidate produced a metadata hit. Mark the resource budget
	// failed so other files in this same torrent don't repeat the
	// experiment. Successful runs return above and never reach here.
	budget.markFailed()
	return nil
}

// runCandidates walks `cands` through the mapper chain and returns the
// first match. Shared between the locked-candidates fast path and the
// regular post-Claude path so both behave identically downstream.
func (s *Enricher) runCandidates(ctx context.Context, vc *models.VideoContent, t models.ContentType, f bool, cands []TitleCandidate) *models.VideoMetadata {
	for _, cand := range cands {
		// The resolver is told to read the parent folder, so it can hand
		// back a container name parseItem dropped ("Videos"), and its
		// cached answers would replay that on every re-enrich (2026-12-20).
		if isContainerFolderName(cand.Title, cand.Year != nil && *cand.Year > 0) {
			continue
		}
		candVC := &models.VideoContent{
			ResourceID: vc.ResourceID,
			Title:      cand.Title,
			Year:       cand.Year,
		}
		md, _, _ := s.searchAllMappers(ctx, candVC, t, f, borrowedKey(vc))
		if md != nil {
			log.WithFields(log.Fields{
				"candidate":   cand.Title,
				"resolved_id": md.VideoID,
			}).Info("ai_enrich: candidate resolved")
			return md
		}
	}
	return nil
}

// tryUpgrade walks the mappers ABOVE `current` (more authoritative ones)
// and returns the first MapByID hit with a usable poster. It may be of another
// type than t: TMDB's MapByID does not filter, see VideoMetadata.Kind.
func (s *Enricher) tryUpgrade(ctx context.Context, md *models.VideoMetadata, t models.ContentType, current int) *models.VideoMetadata {
	if md == nil || md.VideoID == "" {
		return nil
	}
	for j := 0; j < current; j++ {
		dm, ok := s.mappers[j].(DirectMapper)
		if !ok {
			continue
		}
		up, err := dm.MapByID(ctx, md.VideoID, t, false)
		if err != nil {
			log.WithError(err).WithField("mapper", s.mappers[j].GetName()).WithField("video_id", md.VideoID).Warn("upgrade lookup failed")
			continue
		}
		if up != nil && up.PosterURL != "" {
			log.Infof("upgraded metadata for %v via mapper %q", md.VideoID, s.mappers[j].GetName())
			return up
		}
	}
	return nil
}

// backfillFileIndex fills file_idx/file_size on the resource's already-present
// movie/episode rows from rest-api's authoritative ListItem.Index/Size,
// without re-running the full enrich. Gated by HasNullFileIdx so it issues no
// rest-api call once the resource is populated.
func (s *Enricher) backfillFileIndex(ctx context.Context, db *pg.DB, hash string) error {
	need, err := models.HasNullFileIdx(ctx, db, hash)
	if err != nil || !need {
		return err
	}
	items, err := s.retrieveTorrentItems(ctx, hash)
	if err != nil {
		return err
	}
	entries := make([]models.FileIndexEntry, 0, len(items))
	for _, it := range items {
		if it.Type == ra.ListTypeFile {
			entries = append(entries, models.FileIndexEntry{
				Path:     it.PathStr,
				FileIdx:  it.Index,
				FileSize: it.Size,
			})
		}
	}
	return models.FillFileIndex(ctx, db, hash, entries)
}

// retrieveTorrentItems reads the listing as internal, whoever started the
// enrichment: the media-info row it feeds is shared by every caller.
func (s *Enricher) retrieveTorrentItems(ctx context.Context, hash string) ([]ra.ListItem, error) {
	limit := uint(100)
	offset := uint(0)
	claims := api.InternalClaims()
	var items []ra.ListItem
	for {
		resp, err := s.api.ListResourceContentCached(ctx, claims, hash, &api.ListResourceContentArgs{
			Limit:  limit,
			Offset: offset,
		})
		if err != nil {
			return nil, err
		}
		for _, item := range resp.Items {
			items = append(items, item)
		}
		if api.LastListPage(resp, offset) {
			break
		}
		offset += limit
	}
	return items, nil
}

func (s *Enricher) getMediaType(infos []*TorrentInfo) models.MediaInfoMediaType {
	var hasSeasones, hasDifferentSeasones, hasEpisodes, sameTitle, hasScenes bool
	var boxedFilms, episodes int
	sameTitle = true
	var title string
	var season int
	for _, info := range infos {
		if info.Season != 0 && season != info.Season && season != 0 {
			hasDifferentSeasones = true
		}
		if info.Season != 0 {
			season = info.Season
			hasSeasones = true
		}
		if info.Episode != 0 {
			hasEpisodes = true
			episodes++
		}
		if info.Scene != 0 {
			hasScenes = true
		}
		if info.boxedFilm {
			boxedFilms++
		}
		if title != "" && info.Title != title {
			sameTitle = false
		}
		title = info.Title
	}
	// A film's disc beside a series' episodes makes no films of them.
	if 2*boxedFilms > episodes && !hasSeasones && len(infos) > 1 {
		return models.MediaInfoMediaTypeMovieMultiple
	}
	// MovieSingle on small torrents without ANY structural series markers
	// (no season, no scene). A parser-extracted "episode" alone is not
	// trustworthy — single-digit "Movie - 1.mkv" pack titles, multi-CD
	// movies, and odd codec tags can all leak an episode number out of a
	// movie filename. With <3 files and a consistent title, treating it as
	// a movie recovers far more cases than it breaks.
	if len(infos) < 3 && sameTitle && !hasScenes && !hasSeasones {
		if markedEpisodes(infos) {
			return models.MediaInfoMediaTypeSeriesSingleSeason
		}
		return models.MediaInfoMediaTypeMovieSingle
	}
	if hasSeasones && hasEpisodes && hasDifferentSeasones {
		return models.MediaInfoMediaTypeSeriesMultipleSeasons
	}
	// SeriesSingleSeason fires when EITHER an explicit season tag is
	// present, OR the pack looks like a season-less anime/fansub release
	// (>=3 files with episodes, under one title or mostly so). This
	// blocks Le-Lanternier-style multi-movie compilations (sameTitle=false
	// because each movie has a different title) from being mislabelled as
	// a series and falling through to KPU.
	hasSequentialEpisodes := (sameTitle || episodesMostlyUnderOneTitle(infos)) &&
		len(infos) >= 3 && hasEpisodes && !hasDifferentSeasones
	if (hasSeasones || hasSequentialEpisodes) && hasEpisodes && !hasDifferentSeasones {
		return models.MediaInfoMediaTypeSeriesSingleSeason
	}
	if hasScenes && !hasDifferentSeasones {
		return models.MediaInfoMediaTypeSeriesSplitScenes
	}
	// MovieMultiple — distinct titles across files with no season/scene
	// markers. Typical case: a movie-trilogy or franchise pack (e.g.
	// "Porch Light 1/2/3", "Le Lanternier + its sequels"). Each file is its own
	// movie; downstream we group by parsed title so a duplicated title
	// (multi-disc / multi-audio of the same film) collapses to one row.
	if !sameTitle && !hasSeasones && !hasScenes && !titlesWithoutYears(infos) {
		return models.MediaInfoMediaTypeMovieMultiple
	}
	return models.MediaInfoMediaTypeSeriesCompilation
}

// markedEpisodes reports whether every file is an episode by its own
// name: it has an episode number, and either a fansub CRC32 tag
// ("[9E3EE516]"), the fansub form ("[Grp] <Show> - 76 [1080p].mkv") or an
// episode word ("EP07", "Episode 4"), and no film word in its title. Such a file used to reach SeriesSingle through a
// season misread from the CRC or a "5 EP" seam; without it a single
// "<Show> - 76 (1080p) [CRC].mkv" or "<Show> EP07.mp4" became a film.
// "<Film> Movie - Episode of <X> - 02" stays one.
func markedEpisodes(infos []*TorrentInfo) bool {
	for _, info := range infos {
		if info.Episode == 0 || info.ListItem == nil || filmWordRe.MatchString(info.Title) {
			return false
		}
		if name := path.Base(info.PathStr); !crcTagRe.MatchString(name) && !fansubNameRe.MatchString(name) && !episodeWordRe.MatchString(name) {
			return false
		}
	}
	return true
}

var (
	crcTagRe      = regexp.MustCompile(`[\[(][0-9A-Fa-f]{8}[\])]`)
	fansubNameRe  = regexp.MustCompile(`^\[[^\]]+\].* - [0-9]{2,4}(?:v[0-9])?(?: (?:END|FINAL|RAW))?(?: ?[\[(].*)?\.[^.]+$`)
	episodeWordRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:ep|episode)[\s._-]?[0-9]`)
	filmWordRe    = regexp.MustCompile(`(?i)\b(?:movie|film|gekijouban)\b|劇場版`)
)

// titlesWithoutYears reports whether a pack of differently titled files
// is too large and too undated to be a film collection: more than 100
// titles and at most one year among them. A film collection names its
// films' years; a course, a clip dump or a game's asset folder carries
// one year from its root folder or none.
func titlesWithoutYears(infos []*TorrentInfo) bool {
	titles := map[string]bool{}
	years := map[int]bool{}
	for _, info := range infos {
		titles[info.Title] = true
		if info.Year != 0 {
			years[info.Year] = true
		}
	}
	return len(titles) > 100 && len(years) <= 1
}

// episodesMostlyUnderOneTitle reports whether more than half of the files
// carry an episode under one title. A season-less fansub batch names its
// NCOP, its movie or a "057-058" double apart from the episodes, and one
// such file turned sameTitle off and the pack into MovieMultiple, which
// keeps one row per title. In the 1/256 prod sample (2026-12-21) that
// left 7 anime packs, 797 files, with 42 movie rows once their CRCs no
// longer read as seasons; the rule also makes series of 4 course packs
// and a game's asset folder. An even split ("Le Lanternier") stays films.
//
// A file counts under every title of the pack its own begins with, so
// "<Show>" holds "<Show> Complete Series v2" too: in a collection of
// sub-series the files named "<Show> NN" keep their own title and the
// rest take the root's (rootExtendsFileTitle).
func episodesMostlyUnderOneTitle(infos []*TorrentInfo) bool {
	titles := map[string]bool{}
	for _, info := range infos {
		if info.Episode != 0 {
			titles[strings.Join(titleTokens(info.Title), " ")] = true
		}
	}
	n := map[string]int{}
	for _, info := range infos {
		if info.Episode == 0 {
			continue
		}
		toks := titleTokens(info.Title)
		// A title's own prefixes, not the empty one, unless it is empty.
		for i := min(1, len(toks)); i <= len(toks); i++ {
			if p := strings.Join(toks[:i], " "); titles[p] {
				n[p]++
				if 2*n[p] > len(infos) {
					return true
				}
			}
		}
	}
	return false
}

// mainFile picks the file a film's row stands for: the first one at least
// half as large as the largest. A trailer or an extra before the film is not
// it, the first part of a film in two is.
func mainFile(infos []*TorrentInfo) *TorrentInfo {
	var largest int64
	for _, ti := range infos {
		largest = max(largest, ti.ListItem.Size)
	}
	// Whoever makes the torrent declares the sizes: twice one may overflow,
	// and a negative one is none.
	for _, ti := range infos {
		if ti.ListItem.Size >= largest/2 {
			return ti
		}
	}
	return infos[0]
}

func (s *Enricher) makeMovie(infos []*TorrentInfo, hash string) (*models.Movie, error) {
	ti := mainFile(infos)
	movie := &models.Movie{
		VideoContent: &models.VideoContent{
			ResourceID: hash,
		},
	}
	movie.Title = ti.Title
	if ti.Year != 0 {
		year := int16(ti.Year)
		movie.Year = &year
	}
	movie.Path = &ti.PathStr
	fileIdx := ti.FileIdx
	movie.FileIdx = &fileIdx
	fileSize := ti.ListItem.Size
	movie.FileSize = &fileSize
	metadata, err := StructToMap(ti.TorrentInfo)
	if err != nil {
		return nil, err
	}
	movie.Metadata = metadata
	return movie, nil
}

// makeMovies builds one Movie per distinct parsed title and episode
// number from a multi-movie torrent pack. Multi-disc / multi-audio
// variants of the same film share both and collapse into a single Movie
// (mainFile's path and metadata). The episode keeps apart files the
// parser left one title for: "<Film> 2010" and "<Film> Chapter 2 2013"
// (the "Chapter 2" is Episode), "<Show> - 02" and "<Show> OVA". The output preserves the input order of
// first occurrences so subsequent enrichment is deterministic.
func (s *Enricher) makeMovies(infos []*TorrentInfo, hash string) ([]*models.Movie, error) {
	type key struct {
		title   string
		episode int
	}
	files := make(map[key][]*TorrentInfo, len(infos))
	var order []key
	for _, ti := range infos {
		k := key{ti.Title, ti.Episode}
		if k.title == "" {
			continue
		}
		if files[k] == nil {
			order = append(order, k)
		}
		files[k] = append(files[k], ti)
	}
	var movies []*models.Movie
	for _, k := range order {
		movie, err := s.makeMovie(files[k], hash)
		if err != nil {
			return nil, err
		}
		movies = append(movies, movie)
	}
	return movies, nil
}

func (s *Enricher) makeSeriesWithEpisodes(infos []*TorrentInfo, hash string, mt models.MediaInfoMediaType) (*models.Series, error) {
	var ti *TorrentInfo
	var err error
	if mt == models.MediaInfoMediaTypeSeriesCompilation || mt == models.MediaInfoMediaTypeSeriesSplitScenes {
		ti, err = s.makeCompilationTorrentInfo(infos)
	} else {
		ti, err = s.makeStandardSeriesTorrentInfo(infos)
	}
	if err != nil {
		return nil, err
	}
	ser := &models.Series{
		VideoContent: &models.VideoContent{
			ResourceID: hash,
		},
		SeriesID: uuid.NewV4(),
	}
	title := ti.Title
	if ti.Title == "" {
		title = ti.Website
	}
	ser.Title = title
	if ti.Year != 0 {
		year := int16(ti.Year)
		ser.Year = &year
	}
	for _, ti = range infos {
		episode := ti.Episode
		if episode == 0 {
			episode = ti.Scene
		}
		var sea *int16
		if ti.Season != 0 {
			seaInt16 := int16(ti.Season)
			sea = &seaInt16
		}
		var ep *int16
		if episode != 0 {
			epInt16 := int16(episode)
			ep = &epInt16
		}
		fileIdx := ti.FileIdx
		fileSize := ti.ListItem.Size
		e := &models.Episode{
			ResourceID: hash,
			SeriesID:   ser.SeriesID,
			Path:       &ti.PathStr,
			FileIdx:    &fileIdx,
			FileSize:   &fileSize,
			Season:     sea,
			Episode:    ep,
		}
		metadata, err := StructToMap(ti.TorrentInfo)
		if err != nil {
			return nil, err
		}
		e.Metadata = metadata
		ser.Episodes = append(ser.Episodes, e)
	}
	return ser, nil
}

func (s *Enricher) makeCompilationTorrentInfo(infos []*TorrentInfo) (*TorrentInfo, error) {
	ti := &ptn.TorrentInfo{}
	pathParts := strings.Split(strings.TrimPrefix(infos[0].PathStr, "/"), "/")
	ti, err := ptn.Parse(ti, pathParts[0])
	if err != nil {
		return nil, err
	}
	// The fragment root of parseItem's step 3 ("UK" of "UK - 2015 -
	// <Title> - Series 1 - 6 (1280x720) Episodes"): such a pack lands here
	// once dropSharedFolderEpisodes takes the folder's 6 off its dated
	// files, and the file's title names the series.
	if rootRepeatsFileTitle(ti.Title, infos[0].Title, pathParts[0]) {
		ti.Title = infos[0].Title
	}
	return &TorrentInfo{
		ListItem:    infos[0].ListItem,
		TorrentInfo: ti,
	}, nil
}

func (s *Enricher) makeStandardSeriesTorrentInfo(infos []*TorrentInfo) (*TorrentInfo, error) {
	for _, info := range infos {
		if info.Episode != 0 {
			return info, nil
		}
	}
	return nil, errors.New("no episode info in torrent list")
}
