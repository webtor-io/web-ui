// Package poster_resolver picks the best available source image for a
// torrent resource and exposes it through one in-process cached entry
// point. Two consumers use this:
//
//   - Library / continue-watching cards (resized JPEG per width)
//   - Resource share previews (1200x630 OG canvas)
//
// Both share resolution (IMDb poster > per-resource thumbnail >
// brand-default), S3 cache (keyed by source-content), and lazymap dedup
// (keyed by request). Cross-resource sharing happens at the S3 layer
// — two resources matched to the same IMDb work serve the same cached
// object even though their request URLs differ.
package poster_resolver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"io"
	"net/http"

	"github.com/disintegration/imaging"
	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/thumbnail"
)

// SourceKind labels where the resolved image came from. Used for
// observability (logs/metrics) and to drive cache-key prefixing.
type SourceKind string

const (
	SourceIMDbMovie  SourceKind = "imdb_movie"
	SourceIMDbSeries SourceKind = "imdb_series"
	SourceThumbnail  SourceKind = "thumbnail"
	sourceDefault    SourceKind = "default"
)

// Source is the resolved instruction for one resource. CacheID is the
// stable content-key used to scope the S3 cache so two resources that
// resolve to the same artwork share the cached object. Fetch decodes
// the original bytes to an in-memory image; callers chain a render
// step (resize or canvas) before serving.
type Source struct {
	Kind    SourceKind
	CacheID string
	Fetch   func(ctx context.Context) (image.Image, error)
}

// Resolve picks the best available source for a resource_id. Order:
//
//  1. movie metadata → IMDb poster URL
//  2. series metadata → IMDb poster URL
//  3. per-resource thumbnail (image_file / ffmpeg_frame / audio_art)
//
// Returns (nil, nil) when nothing usable exists — caller decides what
// to do (404 for resize, brand-default for OG canvas).
//
// The *WithMetadata loaders preload the poster URL; the plain variants
// return rows with nil metadata. See handlers/resource/get.go for the
// same pattern.
func Resolve(ctx context.Context, db *pg.DB, thumb *thumbnail.Service, cl *http.Client, resourceID string) (*Source, error) {
	if movie, err := models.GetMovieWithMetadataByResourceID(ctx, db, resourceID); err == nil && movie != nil {
		md := movie.GetMetadata()
		if md != nil && md.PosterURL != "" && md.VideoID != "" {
			return posterSource(SourceIMDbMovie, md.VideoID, md.PosterURL, cl), nil
		}
	}
	if series, err := models.GetSeriesWithMetadataByResourceID(ctx, db, resourceID); err == nil && series != nil {
		md := series.GetMetadata()
		if md != nil && md.PosterURL != "" && md.VideoID != "" {
			return posterSource(SourceIMDbSeries, md.VideoID, md.PosterURL, cl), nil
		}
	}
	if thumb != nil && thumb.Enabled() {
		// The movie and series lookups above are FK-children of media_info,
		// so PurgeResourceByID (the ban path) removes them by cascade and
		// they simply miss for a purged resource. The thumbnail table has no
		// FK, so its row outlives the purge — and the thumbnail is a frame
		// extracted from the video itself, not external cover art. Serving
		// it after a ban would also serve it UNBLURRED, because the same
		// cascade removed the resource_metadata row that miss() reads to
		// decide on the blur.
		//
		// So ask whether the resource is still known to us before consulting
		// the thumbnail at all. Returning nil here happens before the S3
		// render cache is keyed in miss(), which matters: that cache is keyed
		// on image content with no resource_id in it, and nothing keyed on a
		// resource could ever evict it.
		known, err := models.MediaInfoExists(ctx, db, resourceID)
		if err != nil {
			return nil, errors.Wrap(err, "failed to check whether resource is still known")
		}
		if !known {
			return nil, nil
		}
		t, err := thumb.Get(ctx, resourceID)
		if err != nil {
			return nil, err
		}
		if t != nil {
			return thumbnailSource(t, thumb), nil
		}
	}
	return nil, nil
}

func posterSource(kind SourceKind, videoID, posterURL string, cl *http.Client) *Source {
	sum := sha256.Sum256([]byte(posterURL))
	return &Source{
		Kind: kind,
		// The poster URL is in the key: the provider changes a title's main
		// poster, the metadata follows, and a key of the video id alone kept
		// each width as first rendered, so widths drawn before and after the
		// change showed different posters (2026-12-20, a series' library card
		// and its page).
		CacheID: fmt.Sprintf("%s-%s-%x", kind, videoID, sum[:8]),
		Fetch: func(ctx context.Context) (image.Image, error) {
			req, err := http.NewRequestWithContext(ctx, "GET", posterURL, nil)
			if err != nil {
				return nil, err
			}
			resp, err := cl.Do(req)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			// A poster URL that is gone is "no poster", not a server error.
			// Metadata providers hand out placeholder URLs for titles they
			// have no artwork for, and some of those answer 404 with an HTML
			// page: decoding that read as "image: unknown format" and went
			// out as a 500 -- about forty a day (2026-09-20), each one a
			// broken card in a list. ErrNotFound is what the handler already
			// turns into a 404, which the card's CSS placeholder is for.
			if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
				return nil, errors.Wrapf(ErrNotFound, "poster source answered %d", resp.StatusCode)
			}
			// TMDB answers 403 for a picture it has taken down, at every size, and 404 for a name
			// it never had (2026-12-29). A warning, because a provider that refuses us altogether
			// looks the same here and must not pass for films without artwork.
			if resp.StatusCode == http.StatusForbidden {
				log.WithFields(log.Fields{"host": req.URL.Host, "video_id": videoID}).Warn("poster source refused the picture")
				return nil, errors.Wrapf(ErrNotFound, "poster source answered %d", resp.StatusCode)
			}
			if resp.StatusCode != http.StatusOK {
				return nil, errors.Errorf("poster source answered %d", resp.StatusCode)
			}
			img, err := imaging.Decode(resp.Body)
			if err != nil {
				return nil, errors.Wrap(err, "failed to decode poster")
			}
			return img, nil
		},
	}
}

func thumbnailSource(t *models.Thumbnail, svc *thumbnail.Service) *Source {
	return &Source{
		Kind:    SourceThumbnail,
		CacheID: "thumb-" + t.Hash,
		Fetch: func(ctx context.Context) (image.Image, error) {
			body, _, err := svc.GetBlob(ctx, t)
			if err != nil {
				return nil, err
			}
			if body == nil {
				return nil, errors.New("thumbnail blob missing in storage")
			}
			defer body.Close()
			raw, err := io.ReadAll(io.LimitReader(body, thumbnail.MaxImageBytes+1))
			if err != nil {
				return nil, err
			}
			img, _, err := image.Decode(bytes.NewReader(raw))
			if err != nil {
				// The object was read and is no picture: rows stored before
				// thumbnail.checkImage. Asking again gives the same bytes, so
				// it is "no poster", as a dead poster URL above; a read that
				// failed stays an error.
				log.WithError(err).WithField("resource_id", t.ResourceID).WithField("hash", t.Hash).
					Warn("stored thumbnail does not decode")
				return nil, errors.Wrapf(ErrNotFound, "failed to decode thumbnail: %v", err)
			}
			return img, nil
		},
	}
}
