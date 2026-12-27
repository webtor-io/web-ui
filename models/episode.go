package models

import (
	"context"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	"github.com/satori/go.uuid"
)

type Episode struct {
	tableName struct{} `pg:"episode"`

	EpisodeID         uuid.UUID      `pg:"episode_id,pk,type:uuid,default:uuid_generate_v4()"`
	SeriesID          uuid.UUID      `pg:"series_id"`
	Season            *int16         `pg:"season"`
	Episode           *int16         `pg:"episode"`
	ResourceID        string         `pg:"resource_id"`
	Title             *string        `pg:"title"`
	Path              *string        `pg:"path"`
	FileIdx           *int           `pg:"file_idx"`
	FileSize          *int64         `pg:"file_size"`
	Metadata          map[string]any `pg:"metadata,type:jsonb"`
	EpisodeMetadataID *uuid.UUID     `pg:"episode_metadata_id"`
	CreatedAt         time.Time      `pg:"created_at,default:now()"`
	UpdatedAt         time.Time      `pg:"updated_at,default:now()"`

	Series          *Series          `pg:"rel:has-one,fk:series_id"`
	MediaInfo       *MediaInfo       `pg:"rel:has-one,fk:resource_id"`
	EpisodeMetadata *EpisodeMetadata `pg:"rel:has-one,fk:episode_metadata_id"`
}

// GetFirstEpisodePathForSeries returns one representative episode filename
// for a series — enrichment judges the series by it and feeds Claude its
// root folder (Series rows themselves don't carry a path). Returns
// "" when the series has no episodes with a non-null path. Files of one number,
// or without any, go in the torrent's order: the judge's verdict is kept by the
// path, so it must not change between runs.
func GetFirstEpisodePathForSeries(ctx context.Context, db *pg.DB, seriesID uuid.UUID) (string, error) {
	var ep Episode
	err := db.Model(&ep).
		Context(ctx).
		Column("path").
		Where("series_id = ?", seriesID).
		Where("path IS NOT NULL").
		OrderExpr("season ASC NULLS LAST, episode ASC NULLS LAST, file_idx ASC NULLS LAST, path ASC").
		Limit(1).
		Select()
	if errors.Is(err, pg.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if ep.Path == nil {
		return "", nil
	}
	return *ep.Path, nil
}

// GetSiblingEpisodes returns every episode row of the series the file at
// (resourceID, path) belongs to, narrowed to the same resource -- the input
// of services/next_item. Empty when the file is not an enriched episode.
func GetSiblingEpisodes(ctx context.Context, db *pg.DB, resourceID string, path string) ([]*Episode, error) {
	var eps []*Episode
	_, err := db.QueryContext(ctx, &eps, `
		select e2.*
		from episode e
		join episode e2 on e2.resource_id = e.resource_id and e2.series_id = e.series_id
		where e.resource_id = ? and e.path = ?`, resourceID, path)
	if err != nil {
		return nil, err
	}
	return eps, nil
}
