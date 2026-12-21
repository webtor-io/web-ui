package models

import uuid "github.com/satori/go.uuid"

type VideoContent struct {
	ResourceID string         `pg:"resource_id"`
	Title      string         `pg:"title"`
	Year       *int16         `pg:"year"`
	Metadata   map[string]any `pg:"metadata,type:jsonb"`
}

// MetadataUntitled is the Metadata key that marks a movie or series row
// whose path parsed to no title: its Title is a stand-in (a file or folder
// name), never searched, so only a hint can have linked the row.
const MetadataUntitled = "untitled"

type ContentType string

const (
	ContentTypeMovie  ContentType = "movie"
	ContentTypeSeries ContentType = "series"
)

type VideoContentWithMetadata interface {
	GetID() uuid.UUID
	GetContentType() ContentType
	GetContent() *VideoContent
	GetMetadata() *VideoMetadata
	GetPath() *string
	GetFileIdx() *int
	GetFileSize() *int64
	GetEpisode(season int, episode int) *Episode
}
