package backends

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/lazymap"
	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/helpers"
	"github.com/webtor-io/web-ui/services/api"
	co "github.com/webtor-io/web-ui/services/link_resolver/common"
)

// Webtor implements Backend interface for Webtor
type Webtor struct {
	api      *api.Api
	storeMap *lazymap.LazyMap[*ra.ResourceResponse]
	// storeTimeout is how long a magnet's metadata is waited for. The site's
	// first try is a minute too: 99.8% of the magnets that resolve at all do
	// so within it (19,177 in the week to 2026-12-29).
	storeTimeout time.Duration
}

// NewWebtor creates a new Webtor backend
func NewWebtor(apiService *api.Api) *Webtor {
	return &Webtor{
		api: apiService,
		storeMap: lazymap.New[*ra.ResourceResponse](&lazymap.Config{
			Expire:      5 * time.Minute,
			ErrorExpire: 10 * time.Second,
			// A dead magnet holds its slot for all of storeTimeout, whoever
			// left: at the default 10, ten of them a minute kept every live
			// one waiting. rest-api takes as many at once.
			Concurrency: 100,
		}),
		storeTimeout: time.Minute,
	}
}

// EnsureResource registers the bare (hash-only) magnet with rest-api when
// it isn't already aware of the resource. Idempotent — concurrent calls
// for the same hash coalesce into a single StoreResource.
//
// The store belongs to none of its callers: it runs to its own storeTimeout,
// and each caller waits for it as long as its own ctx lasts. It used to run on
// the first caller's ctx. A player that opens two connections for one link and
// drops one then failed the other with "context canceled" (every one of 81
// such 500s sampled over 24-27.12.2026), and one that gives up after 10 s and
// asks again started the same magnet from zero each time.
//
// Stremio addons (Torrentio etc.) typically only ship the infohash, so a
// hash-only magnet is what we have. rest-api uses DHT (and any trackers
// the magnet picks up) to fetch torrent metadata.
func (s *Webtor) EnsureResource(ctx context.Context, apiClaims *api.Claims, hash string) error {
	res, err := s.api.GetResourceCached(ctx, apiClaims, hash)
	if err != nil {
		return errors.Wrap(err, "failed to get resource from API")
	}
	if res != nil {
		return nil
	}
	magnet := fmt.Sprintf("magnet:?xt=urn:btih:%s", hash)
	stored := make(chan error, 1)
	go func() {
		_, err := s.storeMap.Get(hash, func() (*ra.ResourceResponse, error) {
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.storeTimeout)
			defer cancel()
			r, err := s.api.StoreResource(sctx, apiClaims, []byte(magnet))
			// Both: a dial timeout is a DeadlineExceeded too, and it is ours.
			if sctx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
				return nil, errors.Wrap(co.ErrNoMetadata, err.Error())
			}
			return r, err
		})
		stored <- err
	}()
	select {
	case err = <-stored:
	case <-ctx.Done():
		err = ctx.Err()
	}
	return errors.Wrap(err, "failed to store resource")
}

// getExportItem asks rest-api for the export descriptor of the file at the
// given fileIdx. rest-api accepts a numeric content_id as a file-index
// shorthand into the torrent's natural file order, so we skip the /list
// round-trip we'd otherwise need to translate idx → SHA1.
func (s *Webtor) getExportItem(ctx context.Context, apiClaims *api.Claims, hash string, fileIdx int, exportType string) (*ra.ExportItem, error) {
	exportResp, err := s.api.ExportResourceContent(ctx, apiClaims, hash, strconv.Itoa(fileIdx), "")
	if err != nil {
		return nil, errors.Wrap(err, "failed to export resource content")
	}
	if exportResp.ExportItems == nil {
		return nil, fmt.Errorf("no export items returned")
	}
	item, exists := exportResp.ExportItems[exportType]
	if !exists {
		return nil, fmt.Errorf("%s export item not found", exportType)
	}
	return &item, nil
}

// ResolveLink generates a webtor streaming link with cached status.
// Ensures the resource is known to rest-api first so the export call
// can succeed even on a freshly-seen torrent.
func (s *Webtor) ResolveLink(ctx context.Context, apiClaims *api.Claims, hash string, fileIdx int) (string, bool, error) {
	log.WithFields(log.Fields{
		"hash":     hash,
		"file_idx": fileIdx,
	}).Debug("resolving webtor link")

	if err := s.EnsureResource(ctx, apiClaims, hash); err != nil {
		return "", false, errors.Wrap(err, "failed to ensure resource")
	}

	item, err := s.getExportItem(ctx, apiClaims, hash, fileIdx, "download")
	if err != nil {
		return "", false, errors.Wrap(err, "failed to get download export item")
	}
	cached := false
	if item.Meta != nil {
		cached = item.Meta.Cache
	}

	log.WithFields(log.Fields{
		"hash":     hash,
		"file_idx": fileIdx,
		"url":      helpers.RedactURL(item.URL),
		"cached":   cached,
	}).Info("generated webtor link")

	return item.URL, cached, nil
}
