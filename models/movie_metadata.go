package models

import (
	"context"
	"errors"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	"time"
)

type MovieMetadata struct {
	*VideoMetadata

	tableName struct{} `pg:"movie_metadata"`

	MovieMetadataID uuid.UUID `pg:"movie_metadata_id,pk,type:uuid,default:uuid_generate_v4()"`
	CreatedAt       time.Time `pg:"created_at,default:now()"`
	UpdatedAt       time.Time `pg:"updated_at,default:now()"`
}

// LinkMovieToMetadata links the row as it was read: one that a newer enrichment
// has written in its place has its movie_id and another created_at, and stays as
// it is.
func LinkMovieToMetadata(
	ctx context.Context,
	db *pg.DB,
	m *Movie,
	metadataID uuid.UUID,
) error {
	_, err := db.Model(&Movie{}).
		Set("movie_metadata_id = ?", metadataID).
		Where("movie_id = ?", m.MovieID).
		Where("created_at = ?", m.CreatedAt).
		Context(ctx).
		Update()
	return err
}

// UnlinkMovieFromMetadata removes a file's link to an entry. A row that
// points to another entry by now keeps it.
func UnlinkMovieFromMetadata(ctx context.Context, db *pg.DB, resourceID, path string, metadataID uuid.UUID) error {
	_, err := db.ModelContext(ctx, (*Movie)(nil)).
		Set("movie_metadata_id = NULL").
		Set("updated_at = now()").
		Where("resource_id = ?", resourceID).
		Where("path = ?", path).
		Where("movie_metadata_id = ?", metadataID).
		Update()
	return err
}

func UpsertMovieMetadata(
	ctx context.Context,
	db *pg.DB,
	md *VideoMetadata,
) (uuid.UUID, error) {
	meta := &MovieMetadata{
		VideoMetadata: md,
	}

	// genres keeps the stored value when this write has none (NULL, from a
	// mapper without genre data): the same video id is the same title, so
	// TMDB's genres stay true when OMDB or Kinopoisk rewrites the row.
	_, err := db.Model(meta).
		Context(ctx).
		OnConflict("(video_id) DO UPDATE").
		Set(`
			title = EXCLUDED.title,
			year = EXCLUDED.year,
			plot = EXCLUDED.plot,
			poster_url = EXCLUDED.poster_url,
			rating = EXCLUDED.rating,
			genres = COALESCE(EXCLUDED.genres, movie_metadata.genres)
		`).
		Returning("movie_metadata_id").
		Insert()
	if err != nil {
		return uuid.NewV4(), err
	}

	return meta.MovieMetadataID, nil
}

func GetMovieMetadataByVideoID(
	ctx context.Context,
	db *pg.DB,
	imdbID string,
) (*MovieMetadata, error) {
	var meta MovieMetadata

	err := db.Model(&meta).
		Context(ctx).
		Where("video_id = ?", imdbID).
		Limit(1).
		Select()

	if errors.Is(err, pg.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	return &meta, nil
}
