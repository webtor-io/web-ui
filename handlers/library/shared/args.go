package shared

import (
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/models"
)

// WatchedFilter is a tri-state filter for movie/series listings in the library:
// "" (all), "unwatched" (exclude watched), "watched" (only watched).
type WatchedFilter string

const (
	WatchedFilterAll       WatchedFilter = ""
	WatchedFilterUnwatched WatchedFilter = "unwatched"
	WatchedFilterWatched   WatchedFilter = "watched"
)

type IndexArgs struct {
	Sort    models.SortType
	Section SectionType
	Watched WatchedFilter
	// Genre is a genre slug (services/genre), "" for all genres.
	Genre string
	// Collection is the open collection of Collections (?c=), uuid.Nil on
	// the list of them.
	Collection uuid.UUID
	// Guest: the page of a visitor without an account. It has no tabs,
	// filters or marks that need one.
	Guest bool
}
