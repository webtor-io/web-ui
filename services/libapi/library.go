package libapi

import (
	"strings"
	"time"

	"github.com/webtor-io/torrent-store/links"
	"github.com/webtor-io/web-ui/models"
)

// Library filters: the site's sections, two groups of them (design
// library-collections-2026-12-12 §3.1). They map onto the same queries the
// library UI's tabs use (models.GetLibrary*TorrentList, models.LibraryKind),
// so "movies" here means exactly what the Movies tab shows — a torrent with
// at least one recognized movie — rather than a second opinion derived from
// media_type.
const (
	// Source: all, torrents (neither an upload nor a link), uploads, links
	// (clips among them).
	LibraryTypeAll      = "all"
	LibraryTypeTorrents = "torrents"
	LibraryTypeUploads  = "uploads"
	LibraryTypeLinks    = "links"
	// Media, a partition of the library with priority clip > movie > series
	// > other: every item is in exactly one of them (as LibraryItem.Media).
	LibraryTypeMovies = "movies"
	LibraryTypeSeries = "series"
	LibraryTypeClips  = "clips"
	LibraryTypeOther  = "other"
)

// LibraryItem.Source values: where an item came from, by its id. An open
// set.
const (
	SourceTorrent = "torrent"
	SourceUpload  = "upload"
	SourceLink    = "link"
)

// Library sort orders, mirroring the UI's.
const (
	LibrarySortRecent = "recent"
	LibrarySortName   = "name"
	// LibrarySortYear orders by release year (movies and series sections
	// only — a bare torrent has no year).
	LibrarySortYear = "year"
	// LibrarySortRating orders by rating (movies and series sections only).
	LibrarySortRating = "rating"
)

// LibraryItem is one torrent in the user's library.
type LibraryItem struct {
	// ResourceID is the infohash, and the id every /resource endpoint takes.
	ResourceID string `json:"resource_id" example:"13579bdf02468ace13579bdf02468ace13579bdf"`
	// Name is the library name, which the user may have renamed; it starts as
	// the torrent name.
	Name       string    `json:"name" example:"Sample"`
	Size       int64     `json:"size" example:"734003200"`
	FilesCount int       `json:"files_count" example:"3"`
	AddedAt    time.Time `json:"added_at" example:"2026-01-02T15:04:05Z"`
	// Source is where the item came from, by its id: torrent, upload or link
	// (a clip is a link) — the type=torrents|uploads|links it is listed
	// under. An open set.
	Source string `json:"source" example:"torrent"`
	// Media is the one Media section the item is in: movie, series, clip or
	// other — type=movies|series|clips|other. An open set: a value a client
	// does not know reads as other, and type=other keeps listing it for as
	// long as /v1 lasts.
	Media string `json:"media" example:"movie"`
	// Collections are the ids of your collections that hold the item,
	// ordered by their names; empty, never null, when none does.
	Collections []string `json:"collections" example:"6ba7b810-9dad-11d1-80b4-00c04fd430c8"`
}

// LibraryListResponse pages the library. The field names follow rest-api's
// ListResponse (`items` / `items_count`) so a client handles both the same way.
type LibraryListResponse struct {
	Items []LibraryItem `json:"items"`
	// Count is the total number of matching items, not the size of this page.
	Count  int    `json:"items_count" example:"42"`
	Limit  int    `json:"limit" example:"100"`
	Offset int    `json:"offset" example:"0"`
	Type   string `json:"type" example:"all"`
	Sort   string `json:"sort" example:"recent"`
	// Watched echoes the applied watched-filter; omitted when not filtering.
	Watched string `json:"watched,omitempty" example:"unwatched"`
	// Collection echoes the collection the list is narrowed to; omitted when
	// not filtering.
	Collection string `json:"collection,omitempty" example:"6ba7b810-9dad-11d1-80b4-00c04fd430c8"`
}

// LibraryAddRequest adds an existing resource to the library. The resource has
// to be in the store already — POST /resource puts it there, and returns the id
// to use here.
type LibraryAddRequest struct {
	ResourceID string `json:"resource_id" binding:"required" example:"13579bdf02468ace13579bdf02468ace13579bdf"`
}

// LibraryRenameRequest renames a library entry. It changes the name everywhere
// the item is shown — the library UI, WebDAV and S3 — because they all read the
// same row.
type LibraryRenameRequest struct {
	Name string `json:"name" binding:"required" example:"Sample (2010)"`
}

// NewLibraryItem flattens a library row, its torrent and its labels
// (models.GetLibraryLabels) into the wire shape. The torrent relation may be
// missing on a row written before enrichment ran; the zero sizes are honest
// in that case, and the id is what a client acts on. A row without labels
// (gone between the two queries) reads as other, in no collection.
func NewLibraryItem(l *models.Library, lb *models.LibraryLabels) LibraryItem {
	item := LibraryItem{
		ResourceID:  l.ResourceID,
		Name:        l.Name,
		AddedAt:     l.CreatedAt,
		Source:      source(l.ResourceID),
		Media:       models.MediaOther,
		Collections: []string{},
	}
	if lb != nil {
		item.Media = lb.Media
		if lb.Collections != nil {
			item.Collections = lb.Collections
		}
	}
	if l.Torrent != nil {
		if item.Name == "" {
			item.Name = l.Torrent.Name
		}
		item.Size = l.Torrent.SizeBytes
		item.FilesCount = l.Torrent.FileCount
	}
	return item
}

// source tells an item's source by the prefix of its id, as the sections'
// LIKE patterns do (models.LibraryTorrents, LibraryUploads, LibraryLinks).
func source(id string) string {
	switch {
	case strings.HasPrefix(id, models.UploadPrefix):
		return SourceUpload
	case strings.HasPrefix(id, links.Prefix):
		return SourceLink
	}
	return SourceTorrent
}

// Watched-filter values for the library listing (movies and series sections
// only — watched state hangs off their metadata).
const (
	LibraryWatchedAll       = "all"
	LibraryWatchedWatched   = "watched"
	LibraryWatchedUnwatched = "unwatched"
)

// Collection is one of your collections: a private, flat, named set of
// library items. An item is a whole library entry and may be in any number of
// collections; removing it from one, or deleting the collection, never takes
// it out of the library.
type Collection struct {
	ID   string `json:"id" example:"6ba7b810-9dad-11d1-80b4-00c04fd430c8"`
	Name string `json:"name" example:"Kids"`
	// ItemsCount is how many library items the collection holds.
	ItemsCount int       `json:"items_count" example:"12"`
	CreatedAt  time.Time `json:"created_at" example:"2026-01-02T15:04:05Z"`
}

// NewCollection is the wire shape of a collection row.
func NewCollection(c *models.Collection) Collection {
	return Collection{ID: c.ID.String(), Name: c.Name, ItemsCount: c.ItemsCount, CreatedAt: c.CreatedAt}
}

// CollectionListResponse lists every collection of the account (100 at
// most), by name regardless of case; `items` / `items_count` as everywhere.
type CollectionListResponse struct {
	Items []Collection `json:"items"`
	Count int          `json:"items_count" example:"3"`
}

// CollectionRequest names a collection, new or renamed: 1–64 characters
// once surrounding spaces are trimmed; no "/", "\" or control characters; no
// leading dot, no trailing dot or space. Names differing only in case are
// the same collection. The tag on Name is validate, not binding: swag marks
// it required, gin leaves an empty or missing name to models.CollectionName,
// whose refusal says why.
type CollectionRequest struct {
	Name string `json:"name" validate:"required" example:"Kids"`
}

// CollectionItemsRequest puts library items into a collection.
type CollectionItemsRequest struct {
	// ResourceIDs are 1 to 1000 ids of your library items.
	ResourceIDs []string `json:"resource_ids" binding:"required" example:"13579bdf02468ace13579bdf02468ace13579bdf"`
}

// CollectionItemsResponse says what putting items into a collection did.
type CollectionItemsResponse struct {
	// Added is how many items were not in the collection yet.
	Added int `json:"added" example:"2"`
	// ItemsCount is how many items the collection holds now.
	ItemsCount int `json:"items_count" example:"14"`
	// NotInLibrary are the ids sent that are not in your library, in the
	// order sent: nothing was done with them. Empty, never null.
	NotInLibrary []string `json:"not_in_library"`
}
