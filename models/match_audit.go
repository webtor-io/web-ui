package models

import (
	"context"
	"fmt"

	"github.com/go-pg/pg/v10"
	"github.com/go-pg/pg/v10/types"
	"github.com/satori/go.uuid"
)

// MetadataMatchRow is one stored (parsed title → matched result title)
// link, projected for the fuzzy-match cleanup audit. ID is the movie_id
// or series_id, MetadataID the metadata row it links to; ResultTitle is the matched movie_metadata/series_metadata
// title, OriginalTitle its original-language title from tmdb.info ("" when
// tmdb.info has no row for the video id). The cleanup command evaluates
// each row against the enrichment guards and detaches the false positives.
type MetadataMatchRow struct {
	ID            uuid.UUID `pg:"id"`
	MetadataID    uuid.UUID `pg:"metadata_id"`
	ResourceID    string    `pg:"resource_id"`
	QueryTitle    string    `pg:"query_title"`
	QueryYear     *int16    `pg:"query_year"`
	ResultTitle   string    `pg:"result_title"`
	OriginalTitle string    `pg:"original_title"`
	VideoID       string    `pg:"video_id"`
}

// originalTitleExpr selects the original-language title of the tmdb.info
// row a metadata video id names: an IMDb id, or "tmdb<id>" for an entry
// without one (TMDB.resolveVideoID). movie_metadata and series_metadata do
// not keep it, and a single-word query is judged against it too
// (enrich.IsRejectableMatch), so it is read only for a title of one
// letter-and-digit run (NFKC first: a file name in decomposed form splits
// "é" into "e" and a mark). On 1/16 of prod movies reading it for every
// row took the scan past 60 s; gated 32 s, the scan alone 29 s
// (2026-12-21, one run each).
// %[1]s is the metadata alias, %[2]d the tmdb.info type, %[3]s the
// movie/series alias.
const originalTitleExpr = `CASE WHEN normalize(%[3]s.title, NFKC) !~ '[[:alnum:]][^[:alnum:]]+[[:alnum:]]' THEN coalesce(
	(SELECT coalesce(i.metadata->>'original_title', i.metadata->>'original_name')
		FROM tmdb.info AS i WHERE i.type = %[2]d AND i.imdb_id = %[1]s.video_id LIMIT 1),
	(SELECT coalesce(i.metadata->>'original_title', i.metadata->>'original_name')
		FROM tmdb.info AS i WHERE i.type = %[2]d
		AND i.tmdb_id = CASE WHEN %[1]s.video_id ~ '^tmdb[0-9]+$' THEN substr(%[1]s.video_id, 5)::int END)
) END AS original_title`

// ListMovieMetadataMatches returns every movie row that carries a
// metadata link, joined to the matched movie_metadata title. An untitled
// row (MetadataUntitled) is left out: its title was never the query, so
// the title guards have nothing to judge, and a short stand-in ("E01",
// "4K") would get its hint link detached.
func ListMovieMetadataMatches(ctx context.Context, db *pg.DB) ([]MetadataMatchRow, error) {
	var rows []MetadataMatchRow
	err := db.ModelContext(ctx, (*Movie)(nil)).
		ColumnExpr("movie.movie_id AS id").
		ColumnExpr("movie.movie_metadata_id AS metadata_id").
		ColumnExpr("movie.resource_id AS resource_id").
		ColumnExpr("movie.title AS query_title").
		ColumnExpr("movie.year AS query_year").
		ColumnExpr("mm.title AS result_title").
		ColumnExpr(fmt.Sprintf(originalTitleExpr, "mm", 1, "movie")).
		ColumnExpr("mm.video_id AS video_id").
		Join("JOIN movie_metadata AS mm ON mm.movie_metadata_id = movie.movie_metadata_id").
		Where("movie.metadata->? IS NULL", MetadataUntitled).
		Select(&rows)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// ListSeriesMetadataMatches returns every series row that carries a
// metadata link, joined to the matched series_metadata title. An untitled
// row is left out, as in ListMovieMetadataMatches.
func ListSeriesMetadataMatches(ctx context.Context, db *pg.DB) ([]MetadataMatchRow, error) {
	var rows []MetadataMatchRow
	err := db.ModelContext(ctx, (*Series)(nil)).
		ColumnExpr("series.series_id AS id").
		ColumnExpr("series.series_metadata_id AS metadata_id").
		ColumnExpr("series.resource_id AS resource_id").
		ColumnExpr("series.title AS query_title").
		ColumnExpr("series.year AS query_year").
		ColumnExpr("sm.title AS result_title").
		ColumnExpr(fmt.Sprintf(originalTitleExpr, "sm", 2, "series")).
		ColumnExpr("sm.video_id AS video_id").
		Join("JOIN series_metadata AS sm ON sm.series_metadata_id = series.series_metadata_id").
		Where("series.metadata->? IS NULL", MetadataUntitled).
		Select(&rows)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// matchedLinks lists the rows' links for (row id, metadata id) IN (?).
func matchedLinks(rows []MetadataMatchRow) types.ValueAppender {
	links := make([]interface{}, len(rows))
	for i, r := range rows {
		links[i] = []uuid.UUID{r.ID, r.MetadataID}
	}
	return pg.InMulti(links...)
}

// DetachMovieMetadata nulls movie_metadata_id of the given movie rows,
// un-enriching those resources (poster falls back to thumbnail). A row
// enriched again since it was listed keeps its movie_id, so only the link
// that was judged goes, not another one written meanwhile. The
// shared movie_metadata rows are left intact — they are keyed by
// video_id and may still back a legitimate match elsewhere. Returns the
// number of rows updated.
func DetachMovieMetadata(ctx context.Context, db *pg.DB, rows []MetadataMatchRow) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	res, err := db.ModelContext(ctx, (*Movie)(nil)).
		Set("movie_metadata_id = NULL").
		Set("updated_at = now()").
		Where("(movie_id, movie_metadata_id) IN (?)", matchedLinks(rows)).
		Update()
	if err != nil {
		return 0, err
	}
	return res.RowsAffected(), nil
}

// DetachSeriesMetadata nulls series_metadata_id of the given series rows.
// See DetachMovieMetadata.
func DetachSeriesMetadata(ctx context.Context, db *pg.DB, rows []MetadataMatchRow) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	res, err := db.ModelContext(ctx, (*Series)(nil)).
		Set("series_metadata_id = NULL").
		Set("updated_at = now()").
		Where("(series_id, series_metadata_id) IN (?)", matchedLinks(rows)).
		Update()
	if err != nil {
		return 0, err
	}
	return res.RowsAffected(), nil
}
