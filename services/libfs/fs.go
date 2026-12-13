// Package libfs implements the user's library as a virtual filesystem
// (services/vfs.FileSystem).
//
// It is protocol-neutral on purpose: WebDAV (services/webdav) and S3
// (services/s3) both mount this exact tree, so the folder layout a user sees is
// identical whichever one they connect with. Nothing here may import a protocol
// package.
package libfs

import (
	services "github.com/webtor-io/common-services"
	j "github.com/webtor-io/web-ui/jobs"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/vfs"
)

// Root directory names. They are the contract every protocol exposes verbatim —
// WebDAV shows them as the top-level folders, S3 as the bucket list.
const (
	RootTorrents    = "torrents"
	RootAll         = "all"
	RootMovies      = "movies"
	RootSeries      = "series"
	RootCollections = "collections"
)

// New builds the library tree. The caller owns any protocol-specific wrapping —
// handlers/webdav puts a PrefixDirectory on top because its URLs carry an alias
// prefix, while S3 addresses the tree directly as bucket + key. source is the
// caller's name ("webdav", "s3") for the log lines and metrics that count what
// comes in, and it decides one thing: collections/ is WebDAV's alone until S3
// gets its bucket (design library-collections-2026-12-12, phase 4), so that
// S3 shows no bucket it cannot write yet.
func New(pg *services.PG, sapi *api.Api, jobs *j.Jobs, source string) vfs.FileSystem {
	td := &TorrentDirectory{
		api: sapi,
	}
	all := &ContentDirectory{
		Library:          &AllLibrary{},
		TorrentDirectory: td,
		pg:               pg,
	}
	root := &RootDirectory{
		Children: map[string]vfs.FileSystem{
			RootTorrents: &TorrentLibraryDirectory{
				pg:     pg,
				api:    sapi,
				jobs:   jobs,
				source: source,
			},
			RootAll: all,
			RootMovies: &ContentDirectory{
				Library:          &MovieLibrary{},
				TorrentDirectory: td,
				pg:               pg,
			},
			RootSeries: &ContentDirectory{
				Library:          &SeriesLibrary{},
				TorrentDirectory: td,
				pg:               pg,
			},
		},
	}
	if source == metrics.CollectionSurfaceWebDAV {
		root.Children[RootCollections] = &CollectionsDirectory{pg: pg, all: all, surface: source}
	}
	return &DebugDirectory{Inner: root}
}
