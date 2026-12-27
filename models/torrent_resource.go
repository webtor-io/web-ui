package models

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/go-pg/pg/v10"
)

type TorrentResource struct {
	tableName struct{} `pg:"torrent_resource"`

	ResourceID       string    `pg:"resource_id,pk"`
	Name             string    `pg:"name"`
	FileCount        int       `pg:"file_count"`
	SizeBytes        int64     `pg:"size_bytes"`
	CreatedAt        time.Time `pg:"created_at"`
	TorrentSizeBytes int64     `pg:"torrent_size_bytes"`
	// UpdatedAt is when an upload last changed its size or file count; nil
	// for torrents and for an upload whose contents never changed.
	UpdatedAt *time.Time `pg:"updated_at"`
	// LinkKind and LinkHost are rest-api's link.kind and link.host of a link
	// ("" for a torrent, an upload, and a link whose kind is not known yet).
	// The host is never an address.
	LinkKind string `pg:"link_kind"`
	LinkHost string `pg:"link_host"`

	LibraryEntries []*Library `pg:"rel:has-many,fk:resource_id"`
	MediaInfo      *MediaInfo `pg:"rel:has-one,fk:resource_id"`
}

// LinkKindClip is rest-api's link.kind of a clip: a video of a platform's
// public post (url-import Э4).
const LinkKindClip = "clip"

// IsClip: a post's video. Its one file is the clip itself.
func (r *TorrentResource) IsClip() bool {
	return r.LinkKind == LinkKindClip
}

// ShownName is the name the library shows: ShownName of the row's name.
func (r *TorrentResource) ShownName() string {
	return ShownName(r.Name, r.IsClip())
}

// ShownName is the name a resource is shown under: a clip's name is its
// post's title with the file's extension, shown without it. Anything else's
// name, dots and all, as it is.
func ShownName(name string, clip bool) string {
	if !clip {
		return name
	}
	return strings.TrimSuffix(name, path.Ext(name))
}

func GetResourcesWithoutMediaInfo(ctx context.Context, db *pg.DB) ([]*TorrentResource, error) {
	var resources []*TorrentResource

	err := db.Model(&resources).
		Context(ctx).
		Where("media_info.resource_id IS NULL").
		Join("LEFT JOIN media_info ON media_info.resource_id = torrent_resource.resource_id").
		Select()

	if err != nil {
		return nil, err
	}
	return resources, nil
}

func GetAllResources(ctx context.Context, db *pg.DB) ([]*TorrentResource, error) {
	var resources []*TorrentResource

	err := db.Model(&resources).Context(ctx).Select()

	if err != nil {
		return nil, err
	}
	return resources, nil
}

// GetErrorResources returns the library's resources whose enrichment failed or
// died, or finished without a match while a provider was down (media_info.error).
func GetErrorResources(ctx context.Context, db *pg.DB) ([]*TorrentResource, error) {
	var resources []*TorrentResource

	err := db.Model(&resources).
		Context(ctx).
		Join("JOIN media_info ON media_info.resource_id = torrent_resource.resource_id").
		Where("media_info.status in (?)", pg.In([]int16{
			int16(MediaInfoStatusProcessing),
			int16(MediaInfoStatusError),
		})).
		WhereOr("media_info.error IS NOT NULL").
		Select()

	if err != nil {
		return nil, err
	}
	return resources, nil
}

func GetResourceByID(ctx context.Context, db *pg.DB, id string) (*TorrentResource, error) {
	var resource TorrentResource
	err := db.Model(&resource).Context(ctx).Where("resource_id = ?", id).Limit(1).Select()

	if errors.Is(err, pg.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	return &resource, nil
}

// GetLinkIDsWithoutKind lists, ordered, the links some library holds whose
// kind was never stored: the one pass of `enrich link-kinds`.
func GetLinkIDsWithoutKind(ctx context.Context, db *pg.DB) ([]string, error) {
	var ids []string
	_, err := db.QueryContext(ctx, &ids, `SELECT resource_id FROM torrent_resource t
		WHERE resource_id LIKE ? AND link_kind IS NULL
		AND EXISTS (SELECT 1 FROM library l WHERE l.resource_id = t.resource_id)
		ORDER BY 1`, linkPattern)
	return ids, err
}

// SetLinkKind stores a link's kind and host unless it has a kind already;
// false: it had one.
func SetLinkKind(ctx context.Context, db *pg.DB, id, kind, host string) (bool, error) {
	res, err := db.ExecContext(ctx, `UPDATE torrent_resource SET link_kind = ?, link_host = NULLIF(?, '')
		WHERE resource_id = ? AND link_kind IS NULL`, kind, host, id)
	if err != nil {
		return false, err
	}
	return res.RowsAffected() > 0, nil
}
