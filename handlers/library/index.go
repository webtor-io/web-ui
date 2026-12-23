package library

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/handlers/library/shared"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/genre"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/web"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

type RateFormData struct {
	VideoID       string
	Type          string // "movie" or "series"
	CurrentRating int
}

type IndexData struct {
	Args     *shared.IndexArgs
	Items    []any
	Counts   models.LibraryCounts
	RateForm *RateFormData
	// Genres are the options of the genre filter; empty hides it.
	Genres []GenreOption
	// Quota is My files' use of the account's space; nil shows no line.
	Quota *uploads.Usage
	// Vault is the state of the user's pledges by resource, for the Vault
	// mark of a row or a card; nil where Vault is not configured.
	Vault map[string]vault.PledgeState
	// Collections are the user's collections: the list of Collections, and
	// the names #bulk-collect offers on the other tabs. Collection is the
	// open one (?c=), nil on the list and on the other tabs.
	Collections []*models.Collection
	Collection  *models.Collection
	// RefusedName is the name a refused "new collection" brings back to
	// its field (collections.go keepRefusedName).
	RefusedName string
	// WebDAV: WebDAV is on here; the empty list of collections then says
	// that WebDAV's collections/ is empty until one is made.
	WebDAV bool
	// Guest is set for a visitor without an account (guest.go).
	Guest *GuestData
}

// VaultState is the state of the user's pledge on the resource ("saved",
// "loading", "expiring"), "" for none: the template's mark.
func (d *IndexData) VaultState(resourceID string) string {
	return string(d.Vault[resourceID])
}

// Count is the number in the section's tab: rows, or cards for Movies and
// Series; 0 for an unknown section.
func (d *IndexData) Count(section shared.SectionType) int {
	c := d.Counts
	switch section {
	case shared.SectionTypeAll:
		return c.All
	case shared.SectionTypeTorrents:
		return c.Torrents
	case shared.SectionTypeUploads:
		return c.Uploads
	case shared.SectionTypeLinks:
		return c.Links
	case shared.SectionTypeMovies:
		return c.Movies
	case shared.SectionTypeSeries:
		return c.Series
	case shared.SectionTypeClips:
		return c.Clips
	case shared.SectionTypeOther:
		return c.Other
	case shared.SectionTypeCollections:
		return len(d.Collections)
	}
	return 0
}

// SectionEmpty reports whether the section has nothing at all, as opposed to
// nothing that matches the filters: only then the page shows its empty state
// (EmptyKey) instead of the list.
func (d *IndexData) SectionEmpty() bool {
	// Collections has no filters, and its list no rows to sort or select.
	if d.Args.Section == shared.SectionTypeCollections {
		return len(d.Items) == 0
	}
	return len(d.Items) == 0 && d.Count(d.Args.Section) == 0
}

// EmptyKey is the text of the section's empty state. library.noTorrents
// comes with the page's "add a torrent" and Stremio buttons: an empty
// library, or Torrents. Movies and Series of a library that has rows say
// that nothing in it is recognised yet, not that there are no torrents;
// Other of one, that everything is a movie, a series or a clip.
func (d *IndexData) EmptyKey() string {
	switch d.Args.Section {
	case shared.SectionTypeUploads:
		return "library.uploads.empty"
	case shared.SectionTypeLinks:
		return "library.links.empty"
	case shared.SectionTypeClips:
		return "library.clips.empty"
	case shared.SectionTypeOther:
		if d.Counts.All > 0 {
			return "library.other.empty"
		}
	case shared.SectionTypeMovies, shared.SectionTypeSeries:
		if d.Counts.All > 0 {
			return "library.media.empty"
		}
	}
	return "library.noTorrents"
}

type GenreOption struct {
	Slug     string
	Label    string
	Selected bool
}

// sectionContentType is the content type of each section that has a genre
// filter.
var sectionContentType = map[shared.SectionType]models.ContentType{
	shared.SectionTypeMovies: models.ContentTypeMovie,
	shared.SectionTypeSeries: models.ContentTypeSeries,
}

// makeGenreOptions turns the section's genres into the filter's options,
// sorted by label in the page language. The selected genre is always among
// them, even when nothing in the section has it any more, so the select
// shows what the list is filtered by.
func makeGenreOptions(present []string, selected string, lang string, label func(slug string) string) []GenreOption {
	if selected != "" && !slices.Contains(present, selected) {
		present = append(present, selected)
	}
	var opts []GenreOption
	for _, g := range present {
		if genre.IsSlug(g) {
			opts = append(opts, GenreOption{Slug: g, Label: label(g), Selected: g == selected})
		}
	}
	c := collate.New(language.Make(lang))
	slices.SortFunc(opts, func(a, b GenreOption) int { return c.CompareString(a.Label, b.Label) })
	return opts
}

func (s *Handler) bindIndexArgs(c *gin.Context) (args *shared.IndexArgs) {
	args = &shared.IndexArgs{}
	if c.Query("sort") == "" {
		args.Sort = models.SortTypeRecentlyAdded
	} else {
		if ss, err := strconv.Atoi(c.Query("sort")); err == nil {
			args.Sort = models.SortType(ss)
		}
	}
	if c.Param("type") == "" {
		args.Section = shared.SectionTypeAll
	} else {
		args.Section = shared.SectionType(c.Param("type"))
	}
	switch shared.WatchedFilter(c.Query("watched")) {
	case shared.WatchedFilterUnwatched:
		args.Watched = shared.WatchedFilterUnwatched
	case shared.WatchedFilterWatched:
		args.Watched = shared.WatchedFilterWatched
	default:
		args.Watched = shared.WatchedFilterAll
	}
	// Anything outside the vocabulary means no genre filter.
	if g := c.Query("genre"); genre.IsSlug(g) {
		args.Genre = g
	}
	return
}

func (s *Handler) index(c *gin.Context) {
	u := auth.GetUserFromContext(c)
	args := s.bindIndexArgs(c)
	// A visitor without an account gets the same page over their own list.
	// Everything below that asks for the user's rows asks for uuid.Nil's, and
	// there are none.
	var guest *GuestData
	if !u.HasAuth() {
		if guest = s.guest(c, args); guest == nil {
			return
		}
	}
	coll := args.Section == shared.SectionTypeCollections
	if raw := c.Query("c"); coll && raw != "" {
		id, err := uuid.FromString(raw)
		if err != nil {
			notFound(c)
			return
		}
		args.Collection = id
	}

	db := s.pg.Get()
	if db == nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.New("no db"))
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	// On every tab: Collections lists them, the others offer their names
	// to #bulk-collect. The open one is looked up among them, so someone
	// else's is not found, as an unknown one.
	cols, err := models.ListCollections(ctx, db, u.ID)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to list collections"))
		return
	}
	var open *models.Collection
	if args.Collection != uuid.Nil {
		for _, col := range cols {
			if uuid.Equal(col.ID, args.Collection) {
				open = col
			}
		}
		if open == nil {
			notFound(c)
			return
		}
	}

	ls, err := s.getLibraryList(ctx, u, args, guest.rows())
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to get library list"))
		return
	}

	// Annotate each item with UserWatched flag (bulk prefetch to avoid N+1).
	s.annotateWatched(ctx, db, u.ID, ls)

	// Localize content metadata (title, plot) to the user's language.
	if s.enricher != nil {
		lang := i18n.GetLang(c)
		for _, item := range ls {
			switch v := item.(type) {
			case *models.Movie:
				s.enricher.Localize(ctx, v.GetMetadata(), lang)
			case *models.Series:
				s.enricher.Localize(ctx, v.GetMetadata(), lang)
			}
		}
	}

	cnt, err := models.GetLibraryCounts(ctx, db, u.ID, guest.rows()...)
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to get library counts"))
		return
	}

	indexData := &IndexData{
		Args:        args,
		Items:       ls,
		Counts:      *cnt,
		Collections: cols,
		Collection:  open,
		WebDAV:      s.webdav,
		Guest:       guest,
	}
	if coll {
		metrics.CollectionOp(metrics.CollectionSurfaceSite, "list")
	}

	indexData.Quota = s.quota(ctx, u, claims.GetFromContext(c), args.Section)

	// The genre options come from the whole section, not from the filtered
	// list, so picking one genre does not take the others away.
	if ct, ok := sectionContentType[args.Section]; ok {
		present, err := models.GetLibraryGenres(ctx, db, u.ID, ct, guest.rows()...)
		if err != nil {
			_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to get library genres"))
			return
		}
		indexData.Genres = makeGenreOptions(present, args.Genre, i18n.GetLang(c), func(slug string) string {
			return i18n.T(c, "genre."+slug)
		})
	}

	// Detect rate-form prompt (from mark-watched redirect or explicit rate badge click).
	if u.HasAuth() && c.Query("rate-form") == "true" {
		rf := &RateFormData{}
		if vid := c.Query("rate-video-id"); vid != "" {
			// Explicit: user clicked the rate badge on a card.
			rf.VideoID = vid
			rf.Type = c.Query("rate-type")
			if cur, err := strconv.Atoi(c.Query("rate-current")); err == nil {
				rf.CurrentRating = cur
			}
		} else if from := c.Query("from"); from != "" {
			// From redirectWithRatePrompt after marking watched.
			// Path format: /library/{type}/{videoID}/mark
			parts := strings.Split(strings.Trim(from, "/"), "/")
			if len(parts) >= 3 {
				rf.Type = parts[1]
				rf.VideoID = parts[2]
			}
		}
		if rf.VideoID != "" {
			indexData.RateForm = rf
		}
	}

	wctx := web.NewContext(c)
	indexData.Vault = s.vaultStates(ctx, wctx.Vault, u.ID)
	// A failed "remove selected" comes back here with ?err= (remove.go), a
	// refused collection name with the name as well.
	if c.Query("status") == "error" {
		wctx = wctx.WithErrKey(c.Query("err"))
		if strings.HasPrefix(c.Query("from"), "/lib/collections/") {
			indexData.RefusedName = c.Query("name")
		}
	}
	s.tb.Build("library/index").HTML(http.StatusOK, wctx.WithData(indexData))
}

// vaultStates is the state of the user's pledges by resource, for the
// Vault marks; nil, and no query, where Vault is not configured (its nav
// link and routes are not there either: web.Context.Vault). A failure costs
// the marks, not the page.
func (s *Handler) vaultStates(ctx context.Context, enabled bool, userID uuid.UUID) map[string]vault.PledgeState {
	if !enabled {
		return nil
	}
	st, err := vault.GetUserPledgeStates(ctx, s.pg.Get(), userID)
	if err != nil {
		log.WithError(err).Warn("failed to get vault pledge states for the library")
		return nil
	}
	return st
}

// quota is the line of My files: the space its uploads use, from the same
// count as the profile's line. No other section counts it.
func (s *Handler) quota(ctx context.Context, u *auth.User, cd *claims.Data, section shared.SectionType) *uploads.Usage {
	if section != shared.SectionTypeUploads {
		return nil
	}
	return s.uploads.Usage(ctx, u, cd)
}

func (s *Handler) getLibraryList(ctx context.Context, u *auth.User, args *shared.IndexArgs, guest []*models.Library) (items []any, err error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("no db")
	}
	switch args.Section {
	case shared.SectionTypeAll:
		return s.getTorrentList(ctx, u.ID, db, args.Sort, models.LibraryAll, guest)
	case shared.SectionTypeTorrents:
		return s.getTorrentList(ctx, u.ID, db, args.Sort, models.LibraryTorrents, guest)
	case shared.SectionTypeUploads:
		return s.getTorrentList(ctx, u.ID, db, args.Sort, models.LibraryUploads, guest)
	case shared.SectionTypeLinks:
		return s.getTorrentList(ctx, u.ID, db, args.Sort, models.LibraryLinks, guest)
	case shared.SectionTypeClips:
		return s.getTorrentList(ctx, u.ID, db, args.Sort, models.LibraryClips, guest)
	case shared.SectionTypeOther:
		return s.getTorrentList(ctx, u.ID, db, args.Sort, models.LibraryOther, guest)
	case shared.SectionTypeMovies:
		return s.getMovieList(ctx, u.ID, db, args.Sort, libraryFilter(args), guest)
	case shared.SectionTypeSeries:
		return s.getSeriesList(ctx, u.ID, db, args.Sort, libraryFilter(args), guest)
	case shared.SectionTypeCollections:
		// The list of collections has no rows.
		if args.Collection == uuid.Nil {
			return nil, nil
		}
		ls, err := models.GetCollectionRows(ctx, db, u.ID, args.Collection, args.Sort)
		if err != nil {
			return nil, err
		}
		return rowItems(ctx, db, u.ID, ls), nil
	}
	return
}

func (s *Handler) getTorrentList(ctx context.Context, id uuid.UUID, db *pg.DB, sort models.SortType, kind models.LibraryKind, guest []*models.Library) (items []any, err error) {
	ls, err := models.GetLibraryRows(ctx, db, id, sort, kind, guest...)
	if err != nil {
		return
	}
	return rowItems(ctx, db, id, ls), nil
}

// rowItems are the rows of torrent_list. All, Other and a collection hold
// uploads too: a gone one is marked wherever it is listed.
func rowItems(ctx context.Context, db *pg.DB, userID uuid.UUID, ls []*models.Library) []any {
	items := make([]any, len(ls))
	for i, v := range ls {
		items[i] = v
	}
	annotateGone(ctx, db, userID, items)
	return items
}

func libraryFilter(args *shared.IndexArgs) models.LibraryFilter {
	return models.LibraryFilter{Watched: string(args.Watched), Genre: args.Genre}
}

func (s *Handler) getMovieList(ctx context.Context, id uuid.UUID, db *pg.DB, sort models.SortType, f models.LibraryFilter, guest []*models.Library) (items []any, err error) {
	ls, err := models.GetLibraryMovieListFiltered(ctx, db, id, sort, f, guest...)
	if err != nil {
		return
	}
	items = make([]any, len(ls))
	for i, v := range ls {
		items[i] = v
	}
	return
}

func (s *Handler) getSeriesList(ctx context.Context, id uuid.UUID, db *pg.DB, sort models.SortType, f models.LibraryFilter, guest []*models.Library) (items []any, err error) {
	ls, err := models.GetLibrarySeriesListFiltered(ctx, db, id, sort, f, guest...)
	if err != nil {
		return
	}
	items = make([]any, len(ls))
	for i, v := range ls {
		items[i] = v
	}
	return
}

// annotateGone marks the uploads in items whose files storage removed. A
// failed read marks none: the rows look as they did before the mark.
func annotateGone(ctx context.Context, db *pg.DB, userID uuid.UUID, items []any) {
	ids, err := models.UploadGoneIDs(ctx, db, userID)
	if err != nil {
		return
	}
	for _, it := range items {
		if l, ok := it.(*models.Library); ok && slices.Contains(ids, l.ResourceID) {
			l.Gone = true
		}
	}
}

// annotateWatched sets the transient UserWatched flag on each Movie/Series in
// items, using a single bulk query per kind against movie_status /
// series_status. Errors are swallowed: a missing watched badge is a
// display-only concern and must not fail rendering of the library page.
func (s *Handler) annotateWatched(ctx context.Context, db *pg.DB, userID uuid.UUID, items []any) {
	if len(items) == 0 {
		return
	}
	var movieIDs []string
	var seriesIDs []string
	movieByVideoID := map[string]*models.Movie{}
	seriesByVideoID := map[string]*models.Series{}

	for _, it := range items {
		switch v := it.(type) {
		case *models.Movie:
			if v.MovieMetadata != nil && v.MovieMetadata.VideoID != "" {
				movieIDs = append(movieIDs, v.MovieMetadata.VideoID)
				movieByVideoID[v.MovieMetadata.VideoID] = v
			}
		case *models.Series:
			if v.SeriesMetadata != nil && v.SeriesMetadata.VideoID != "" {
				seriesIDs = append(seriesIDs, v.SeriesMetadata.VideoID)
				seriesByVideoID[v.SeriesMetadata.VideoID] = v
			}
		}
	}

	if len(movieIDs) > 0 {
		if m, err := models.GetMovieStatusMap(ctx, db, userID, movieIDs); err == nil {
			for vid, status := range m {
				if mv := movieByVideoID[vid]; mv != nil {
					if status.Watched {
						mv.UserWatched = true
					}
					if status.Rating != nil {
						mv.UserRating = status.Rating
					}
				}
			}
		}
	}
	if len(seriesIDs) > 0 {
		if m, err := models.GetSeriesStatusMap(ctx, db, userID, seriesIDs); err == nil {
			for vid, status := range m {
				if sv := seriesByVideoID[vid]; sv != nil {
					if status.Watched {
						sv.UserWatched = true
					}
					if status.Rating != nil {
						sv.UserRating = status.Rating
					}
				}
			}
		}
	}
}
