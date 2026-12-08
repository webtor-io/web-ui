package stremio

import (
	"context"

	"github.com/webtor-io/web-ui/services/metrics"
)

// DedupStream wraps another StreamsService and removes duplicate streams
// based on infohash and file index while preserving order
type DedupStream struct {
	inner StreamsService
}

// Ensure DedupStream implements StreamsService
var _ StreamsService = (*DedupStream)(nil)

// NewDedupStream creates a new deduplication stream service that wraps the given service
func NewDedupStream(inner StreamsService) *DedupStream {
	return &DedupStream{
		inner: inner,
	}
}

// GetName returns the name of this dedup stream service for logging purposes
func (d *DedupStream) GetName() string {
	return "DedupStream"
}

// dedupKey represents the unique key used for deduplication
type dedupKey struct {
	InfoHash string
	//FileIdx  uint8
	//Filename string
}

// GetStreams fetches streams from the inner service and removes duplicates
// based on infohash and file index while maintaining original order
func (d *DedupStream) GetStreams(ctx context.Context, contentType, contentID string) (*StreamsResponse, error) {
	// Get streams from inner service
	response, err := d.inner.GetStreams(ctx, contentType, contentID)
	if err != nil {
		return nil, err
	}

	if response == nil || len(response.Streams) == 0 {
		return response, nil
	}

	// Track seen combinations of infohash and file index
	seen := make(map[dedupKey]bool)
	var dedupedStreams []StreamItem

	// Process streams in order, keeping only the first occurrence of each unique combination
	for _, stream := range response.Streams {
		key := dedupKey{
			InfoHash: stream.InfoHash,
			//Filename: stream.BehaviorHints.Filename,
			//FileIdx:  stream.FileIdx,
		}

		// Only add the stream if we haven't seen this combination before.
		// One that plays from anything but a torrent — a link, a video id
		// (ytId), a page, usenet, an archive — is never a duplicate.
		if !seen[key] {
			seen[key] = true
			dedupedStreams = append(dedupedStreams, stream)
		} else if kind := streamKind(&stream); kind != metrics.StremioKindInfoHash && kind != "" {
			dedupedStreams = append(dedupedStreams, stream)
		}
	}

	return &StreamsResponse{
		Streams: dedupedStreams,
		// Source accounting passes through untouched — dedup changes what
		// the streams are, not where they came from.
		Sources:       response.Sources,
		SourcesFailed: response.SourcesFailed,
	}, nil
}
