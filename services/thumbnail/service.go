// Package thumbnail generates a per-resource preview image during
// enrichment for torrents that have no IMDb-matched poster. The image
// is sourced in two tiers:
//
//  1. image_file — an existing folder/poster/cover .jpg inside the
//     torrent itself (scene releases and radarr/sonarr exports ship
//     these almost universally). Cheap: HTTP-GET + upload.
//  2. ffmpeg_frame — a single frame decoded from the longest video
//     item at a 5-minute offset. Fallback when no image file exists.
//
// A clip's tiers are its post's picture (thp's poster.jpg, clip_poster),
// then a frame a quarter in.
//
// Both sources end up in the same `webtor-web-ui-thumbnail` S3 bucket
// keyed by SHA-1 of the binary (dedup across resources that ship the
// same poster), with a row in public.thumbnail binding the hash to
// the (resource_id, path, offset_sec) it was generated from.
package thumbnail

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"  // register decoder
	_ "image/jpeg" // register decoder
	_ "image/png"  // register decoder
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	_ "golang.org/x/image/webp" // register webp decoder
	cs "github.com/webtor-io/common-services"
	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/torrent-store/links"
	"github.com/webtor-io/web-ui/helpers"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/uploads"
)

const (
	bucketFlag = "aws-thumbnail-bucket"

	// PosterCacheBucketFlag names the bucket of the poster renders:
	// handlers/library registers it, New reads it.
	PosterCacheBucketFlag = "aws-poster-cache-bucket"

	// MaxImageBytes caps an image-file pull so a torrent that mislabels
	// a 50 MB raw scan as poster.jpg doesn't OOM the web-ui pod. Real
	// posters are <2 MB; 10 MB leaves cushion for high-quality fanart.
	MaxImageBytes int64 = 10 * 1024 * 1024

	// ffmpegDefaultOffsetSec is the fallback when duration is unknown.
	// Five minutes skips most opening credits and studio idents in a
	// feature-length film without needing per-torrent introspection.
	ffmpegDefaultOffsetSec = 300

	// ffmpegMaxOffsetSec caps the duration-derived offset so a 3-hour
	// epic doesn't land us in the climax. 10 min is past every realistic
	// opening sequence but well clear of act-two pivots.
	ffmpegMaxOffsetSec = 600

	// FFmpegTimeout bounds the worst-case ffmpeg invocation. Warm
	// torrent + libavformat HTTP demuxer typically returns in 1-3 s;
	// the cap matters for cold seeks against a half-warmed torrent —
	// 60 s fits comfortably inside the 2-minute async budget set by
	// the streamContent / download flows.
	FFmpegTimeout = 60 * time.Second

	// ffmpeg runs inside the web-ui container: with nothing bounding it, a
	// frame of an 8K HEVC video took 3.6 GiB, the container's 5 GiB limit
	// killed web-ui with it, and the next open of the same video killed the
	// next pod, all three in 17 minutes (2026-10-09).
	//
	// ffmpegThreads pins the decoder's and the encoder's threads. On auto
	// they follow the node's cores, and the memory with them: one frame of
	// 4K HEVC 10-bit peaked at 1.07 GiB of address space on 6 cores, 1.5 on
	// 11, 0.57 on 2; 1080p H.264 at 0.2 on 2 (web-ui image, 2026-10-09).
	ffmpegThreads = "2"

	// ffmpegMaxVirtualKiB caps each ffmpeg's address space (ulimit -v):
	// over it ffmpeg fails to allocate and exits, the thumbnail fails and
	// the pod stays. 1.5 GiB is 2.7x the 4K peak above.
	ffmpegMaxVirtualKiB = 1536 * 1024

	// maxFramePixels: a video with frames larger than DCI 4K gets no
	// ffmpeg frame. Decoding one costs gigabytes and seconds of the
	// container's CPU, for a preview shown a few hundred pixels wide.
	maxFramePixels = 4096 * 2160

	// maxImagePixels: a torrent's own picture over it is not taken. Not
	// maxFramePixels: 7.5% of the stored covers are over that (a 3000x3000
	// album cover is), 0.3% over this (2026-12-29). Decoding one takes 160 MB
	// as an 8-bit PNG and up to 800 as a progressive JPEG, whose coefficients
	// are kept at 4 bytes a pixel for each of up to 4 components: hence
	// decodeSlot.
	maxImagePixels = 40_000_000

	// decodeTimeout bounds checkImage's wait for decodeSlot and the decoding
	// together: a pass of a progressive JPEG at the limit takes 10 ms and 80
	// bytes of the file, so 10 MB could ask for twenty minutes. The rest of
	// the caller's two minutes is for the frame that replaces the picture.
	decodeTimeout = 15 * time.Second

	// downloadHTTPTimeout bounds the image-file pull. THP export URL
	// is on-cluster and posters are small, but a cold torrent can take
	// a while to start serving — 15 s avoids a premature failover to
	// ffmpeg when image-file is just slow to first byte.
	downloadHTTPTimeout = 15 * time.Second
)

// preferredImageNames is a stem→priority map; lower numbers win. The
// list mirrors the conventions of radarr/sonarr/Jellyfin and most
// scene release naming guides — they ship a single artwork file with
// one of these stems alongside the video.
var preferredImageNames = map[string]int{
	"poster":    1,
	"folder":    2,
	"cover":     3,
	"movie":     4,
	"show":      5,
	"series":    5,
	"default":   6,
	"fanart":    7,
	"art":       8,
	"banner":    9,
	"thumb":     10,
	"thumbnail": 10,
}

var supportedImageExts = map[string]struct{}{
	"jpg":  {},
	"jpeg": {},
	"png":  {},
	"webp": {},
	"gif":  {},
}

// Sentinel — distinguishes "no source available" from real failures.
// Callers (enrich) log+continue on this and bubble up real errors.
var ErrNoSource = errors.New("thumbnail: no usable source in torrent")

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f, cli.StringFlag{
		Name:   bucketFlag,
		Usage:  "S3 bucket that stores generated resource thumbnails",
		EnvVar: "AWS_THUMBNAIL_BUCKET",
	})
}

type Service struct {
	s3Cl         *cs.S3Client
	pg           *cs.PG
	api          *api.Api
	cl           *http.Client
	bucket       string
	posterBucket string // the renders of thumbnails; empty: no render cache
}

// New returns nil when the deployment is missing any required infra so
// callers can keep their hot path branch-free — every method on a nil
// receiver is a no-op (Enabled() returns false).
func New(c *cli.Context, s3Cl *cs.S3Client, pg *cs.PG, a *api.Api, hcl *http.Client) *Service {
	bucket := c.String(bucketFlag)
	if bucket == "" || s3Cl == nil || pg == nil || a == nil {
		return nil
	}
	if hcl == nil {
		hcl = &http.Client{Timeout: downloadHTTPTimeout}
	}
	return &Service{s3Cl: s3Cl, pg: pg, api: a, cl: hcl, bucket: bucket, posterBucket: c.String(PosterCacheBucketFlag)}
}

func (s *Service) Enabled() bool { return s != nil }

// RenderPrefix is where poster_resolver keeps the renders of the thumbnail
// with this content hash.
func RenderPrefix(hash string) string { return "poster/thumb-" + hash + "/" }

// Erase removes a resource's pictures for good: its thumbnail rows and, for
// content no other resource's row names, the blob and its renders. Objects
// are keyed by content — the same cover file in a torrent and in an upload
// is one object — so an object stays while any row names it.
func (s *Service) Erase(ctx context.Context, resourceID string) error {
	if s == nil {
		return nil
	}
	db := s.pg.Get()
	if db == nil {
		return errors.New("no db")
	}
	contents, err := models.ListThumbnailContents(ctx, db, resourceID)
	if err != nil {
		return errors.Wrap(err, "failed to erase thumbnail")
	}
	for _, c := range contents {
		if err := s.eraseContent(ctx, db, resourceID, c.Hash); err != nil {
			return errors.Wrap(err, "failed to erase thumbnail")
		}
	}
	return nil
}

// eraseContent removes the resource's rows that name this content and, when
// no other row names it, the blob and its renders — in one transaction, under
// the lock store() takes for the hash. The resource may have no such row left
// (a purge took it): the content goes all the same. A storage failure rolls
// the rows back, so a retry finds the objects by them.
func (s *Service) eraseContent(ctx context.Context, db *pg.DB, resourceID, hash string) error {
	return db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		if err := models.AdvisoryXactLock(ctx, tx, hash); err != nil {
			return err
		}
		if err := models.DeleteResourceThumbnails(ctx, tx, resourceID, hash); err != nil {
			return err
		}
		n, err := models.CountThumbnailsByHash(ctx, tx, hash)
		if err != nil || n > 0 {
			return err
		}
		// Under every extension: until 2026-12-29 it was the file name's, so
		// one content can be there twice, and the last row names one of them.
		for ext := range supportedImageExts {
			if err := s.deleteObject(ctx, s.bucket, s.objectKey(hash, ext)); err != nil {
				return err
			}
		}
		return s.deleteRenders(ctx, hash)
	})
}

// deleteRenders removes the renders of the content hash.
// ponytail: one DELETE per render — a thumbnail has a handful (the widths the
// templates ask for, og, their blur and raw variants); DeleteObjects in
// batches if that ever grows.
func (s *Service) deleteRenders(ctx context.Context, hash string) error {
	if s.posterBucket == "" {
		return nil
	}
	var keys []string
	err := s.s3Cl.Get().ListObjectsV2PagesWithContext(ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String(s.posterBucket),
		Prefix: aws.String(RenderPrefix(hash)),
	}, func(p *s3.ListObjectsV2Output, _ bool) bool {
		for _, o := range p.Contents {
			keys = append(keys, aws.StringValue(o.Key))
		}
		return true
	})
	if err != nil {
		return errors.Wrap(err, "failed to list thumbnail renders")
	}
	for _, k := range keys {
		if err := s.deleteObject(ctx, s.posterBucket, k); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) deleteObject(ctx context.Context, bucket, key string) error {
	_, err := s.s3Cl.Get().DeleteObjectWithContext(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	return errors.Wrap(err, "failed to delete thumbnail object")
}

// Generate produces (or returns the existing) thumbnail for a resource.
// Idempotent: a row already in `public.thumbnail` short-circuits the
// expensive item-listing + S3 round-trip. Callers don't need to dedup
// upstream.
//
// Self-contained: when an image file isn't available and we fall back
// to ffmpeg, the picked video is probed in-line for duration so the
// seek offset lands at ~25 % rather than the blind 5-min default. The
// caller doesn't need to feed a probe in.
//
// A private torrent is listed and exported with the caller's claims:
// rest-api refuses a caller without a right to it, and its picture goes only
// to a viewer rest-api admits (poster_resolver.Service.Get).
//
// Returns ErrNoSource when the torrent has neither a usable image file
// nor a video item, or its video's frames are over maxFramePixels, or it is
// a link other than a clip — caller
// logs this at info and proceeds with the
// favicon fallback. Other errors are propagated so they show up in the
// daily error budget.
//
// An upload can be deleted while its frame is being made (up to two
// minutes, detached from the request): once the row is in, ask whether the
// upload is still there, and take the picture back if it is not — or if
// nobody can say. Only a picture this call wrote: an existing row is
// returned as it is, with no question asked.
func (s *Service) Generate(ctx context.Context, claims *api.Claims, resourceID string) (*models.Thumbnail, error) {
	owned := s != nil && uploads.Owned(resourceID)
	had := false
	if owned {
		if db := s.pg.Get(); db != nil {
			existing, err := models.GetThumbnailByResourceID(ctx, db, resourceID)
			had = err == nil && existing != nil
		}
	}
	t, err := s.generate(ctx, claims, resourceID)
	if t == nil || err != nil || !owned || had {
		return t, err
	}
	// The frame's own budget may be spent by now.
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if r, lerr := s.api.LookupResource(cctx, api.InternalClaims(), resourceID); lerr == nil && r != nil {
		return t, nil
	}
	// By the hash of what was written, not by the resource's rows: a purge may
	// have taken the row already, and the blob would be left with no row to
	// find it by.
	if eerr := s.eraseContent(cctx, s.pg.Get(), resourceID, t.Hash); eerr != nil {
		log.WithError(eerr).WithField("resource_id", resourceID).Warn("failed to take back the picture of a deleted upload")
	}
	return nil, errors.Wrap(ErrNoSource, "the upload is gone")
}

func (s *Service) generate(ctx context.Context, claims *api.Claims, resourceID string) (*models.Thumbnail, error) {
	if s == nil {
		return nil, nil
	}
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("no db")
	}
	if existing, err := models.GetThumbnailByResourceID(ctx, db, resourceID); err != nil {
		return nil, err
	} else if existing != nil {
		return existing, nil
	}

	// Of the links only a clip has a picture: its post's, else a frame. Any
	// other link's middle is read from its source.
	clip := false
	if links.Is(resourceID) {
		r, err := s.api.LookupResource(ctx, api.InternalClaims(), resourceID)
		if err != nil {
			return nil, errors.Wrap(err, "failed to look up the link")
		}
		if r == nil || r.Link == nil || r.Link.Kind != api.LinkKindClip {
			return nil, ErrNoSource
		}
		clip = true
	}

	items, err := s.listAllItems(ctx, claims, resourceID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to list resource items")
	}

	if img := pickBestImage(items); img != nil {
		t, gErr := s.generateFromImageFile(ctx, db, claims, resourceID, img)
		if gErr == nil {
			return t, nil
		}
		log.WithError(gErr).WithField("resource_id", resourceID).
			WithField("path", img.PathStr).Warn("image-file thumbnail failed, falling back to ffmpeg")
	}

	if vid := pickFirstVideo(items); vid != nil {
		dlURL, dlErr := s.api.DownloadURL(ctx, claims, resourceID, vid.ID)
		if dlErr != nil {
			return nil, errors.Wrap(dlErr, "failed to resolve video download URL")
		}
		if clip {
			t, gErr := s.generateFromClipPoster(ctx, db, resourceID, vid, dlURL)
			if gErr == nil {
				return t, nil
			}
			log.WithError(gErr).WithField("resource_id", resourceID).Info("clip poster failed, falling back to a frame")
		}
		mp := s.probe(ctx, dlURL)
		if px := framePixels(mp); px > maxFramePixels {
			return nil, errors.Wrapf(ErrNoSource, "video frames of %d px, over %d", px, maxFramePixels)
		}
		offset := pickFFmpegOffset(int(mp.DurationSec()))
		if clip {
			offset = clipFrameOffset(int(mp.DurationSec()))
		}
		t, gErr := s.generateFromFFmpegFrame(ctx, db, resourceID, vid, dlURL, offset)
		if gErr == nil {
			return t, nil
		}
		return nil, errors.Wrap(gErr, "ffmpeg-frame thumbnail failed")
	}

	// Audio-only torrent: try to pull the embedded album art (id3
	// APIC frame for mp3, METADATA_BLOCK_PICTURE for flac, cover atom
	// for m4a/aac). Most tagged music carries one, and it's the right
	// thing to show in a share preview.
	if aud := pickFirstAudio(items); aud != nil {
		t, gErr := s.generateFromAudioEmbeddedArt(ctx, db, claims, resourceID, aud)
		if gErr == nil {
			return t, nil
		}
		// Missing-art failures aren't surprising — many encodes ship
		// audio with no APIC. Log + degrade rather than bubbling.
		log.WithError(gErr).WithField("resource_id", resourceID).
			WithField("path", aud.PathStr).Info("audio embedded-art extraction failed")
	}

	return nil, ErrNoSource
}

// pickFFmpegOffset returns the seek-in-seconds for `ffmpeg -ss`. With a
// known duration: a quarter of the way through, capped at 10 min. With
// no duration: a 5-minute default. Floor of 30 s so very short clips
// still skip leader frames / black intros.
func pickFFmpegOffset(durationSec int) int {
	if durationSec <= 0 {
		return ffmpegDefaultOffsetSec
	}
	off := durationSec / 4
	if off > ffmpegMaxOffsetSec {
		off = ffmpegMaxOffsetSec
	}
	if off < 30 {
		off = 30
	}
	if off > durationSec-1 && durationSec > 1 {
		off = durationSec - 1
	}
	return off
}

// clipFrameOffset is pickFFmpegOffset for a clip: a quarter in, 1 s with no
// duration, and no 30 s floor -- that floor is the last frame of a short clip.
func clipFrameOffset(durationSec int) int {
	if durationSec <= 0 {
		return 1
	}
	return min(durationSec/4, ffmpegMaxOffsetSec)
}

// posterURL is the address of a clip's post's picture: thp's file address
// with poster.jpg for the file's name, the token and the api-key kept, no
// download. Its errors quote no address: the address carries the token.
func posterURL(downloadURL, resourceID string) (string, error) {
	u, err := url.Parse(downloadURL)
	if err != nil {
		return "", errors.New("unparsable download URL")
	}
	i := strings.Index(u.Path, "/"+resourceID+"/")
	if i < 0 {
		return "", errors.New("no resource in the download URL")
	}
	u.Path, u.RawPath = u.Path[:i+len(resourceID)+2]+"poster.jpg", ""
	q := u.Query()
	q.Del("download")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Get returns the thumbnail row for a resource (or nil if none) — used
// by the OG-image handler to discover whether a thumbnail exists.
func (s *Service) Get(ctx context.Context, resourceID string) (*models.Thumbnail, error) {
	if s == nil {
		return nil, nil
	}
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("no db")
	}
	return models.GetThumbnailByResourceID(ctx, db, resourceID)
}

// GetBlob streams the raw binary out of S3 keyed by the thumbnail's hash.
// Returns (nil, 0, nil) when the row's S3 object has disappeared so the
// caller can fall back gracefully instead of returning a 500.
func (s *Service) GetBlob(ctx context.Context, t *models.Thumbnail) (io.ReadCloser, int64, error) {
	if s == nil {
		return nil, 0, errors.New("thumbnail service not configured")
	}
	cl := s.s3Cl.Get()
	out, err := cl.GetObjectWithContext(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(s.objectKey(t.Hash, t.Format)),
	})
	if err != nil {
		if awsErr, ok := err.(awserr.Error); ok && awsErr.Code() == s3.ErrCodeNoSuchKey {
			return nil, 0, nil
		}
		return nil, 0, errors.Wrap(err, "failed to get thumbnail object")
	}
	var size int64
	if out.ContentLength != nil {
		size = *out.ContentLength
	}
	return out.Body, size, nil
}

func (s *Service) objectKey(hash, format string) string {
	if format == "" {
		return hash
	}
	return hash + "." + format
}

// listAllItems paginates through the resource's flat file listing. Cached
// upstream — the page-fetch overhead is minimal but rest-api caches the
// full response per (resource, claims) too.
func (s *Service) listAllItems(ctx context.Context, claims *api.Claims, resourceID string) ([]ra.ListItem, error) {
	limit := uint(100)
	offset := uint(0)
	var items []ra.ListItem
	for {
		resp, err := s.api.ListResourceContentCached(ctx, claims, resourceID, &api.ListResourceContentArgs{
			Limit:  limit,
			Offset: offset,
		})
		if err != nil {
			return nil, err
		}
		items = append(items, resp.Items...)
		if api.LastListPage(resp, offset) {
			break
		}
		offset += limit
	}
	return items, nil
}

// pickBestImage scans items for the highest-priority artwork file.
// Lower preferredImageNames priority wins; ties broken by larger size
// (more detail). Items outside supportedImageExts are skipped — webp
// and gif are kept because Telegram/iMessage handle both fine.
func pickBestImage(items []ra.ListItem) *ra.ListItem {
	type cand struct {
		item *ra.ListItem
		prio int
		size int64
	}
	var cands []cand
	for i := range items {
		it := &items[i]
		if it.MediaFormat != ra.Image {
			continue
		}
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(it.Name), "."))
		if _, ok := supportedImageExts[ext]; !ok {
			continue
		}
		stem := strings.ToLower(strings.TrimSuffix(it.Name, filepath.Ext(it.Name)))
		prio, hit := preferredImageNames[stem]
		if !hit {
			// Fallback bucket for unrecognised stems — still better than
			// no preview at all. Priority 99 places them strictly below
			// every named convention.
			prio = 99
		}
		cands = append(cands, cand{item: it, prio: prio, size: it.Size})
	}
	if len(cands) == 0 {
		return nil
	}
	sort.SliceStable(cands, func(a, b int) bool {
		if cands[a].prio != cands[b].prio {
			return cands[a].prio < cands[b].prio
		}
		return cands[a].size > cands[b].size
	})
	return cands[0].item
}

// pickFirstVideo returns the largest video item — file size is a good
// proxy for "the main feature" in mixed packs (extras, samples and
// trailers come in much smaller than the actual movie).
func pickFirstVideo(items []ra.ListItem) *ra.ListItem {
	var best *ra.ListItem
	for i := range items {
		it := &items[i]
		if it.MediaFormat != ra.Video {
			continue
		}
		if best == nil || it.Size > best.Size {
			best = it
		}
	}
	return best
}

// pickFirstAudio returns the largest audio item. Used only when the
// torrent has no video at all — embedded album art on the longest
// track is the best guess for the release-level cover image.
func pickFirstAudio(items []ra.ListItem) *ra.ListItem {
	var best *ra.ListItem
	for i := range items {
		it := &items[i]
		if it.MediaFormat != ra.Audio {
			continue
		}
		if best == nil || it.Size > best.Size {
			best = it
		}
	}
	return best
}

func (s *Service) generateFromImageFile(ctx context.Context, db *pg.DB, claims *api.Claims, resourceID string, item *ra.ListItem) (*models.Thumbnail, error) {
	dlURL, err := s.api.DownloadURL(ctx, claims, resourceID, item.ID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to resolve image download URL")
	}
	data, err := s.fetchCapped(ctx, dlURL, MaxImageBytes)
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch image bytes")
	}
	cfg, format, err := checkImage(ctx, data, maxImagePixels)
	if err != nil {
		return nil, errors.Wrap(err, "the image file")
	}
	return s.store(ctx, db, resourceID, item.PathStr, 0,
		models.ThumbnailSourceImageFile, data, format, cfg.Width, cfg.Height)
}

// decodeSlot lets one checkImage decode at a time in the pod: a thumbnail is
// made for every torrent that is played, and any of them can bring a picture
// at the limit.
var decodeSlot = make(chan struct{}, 1)

// checkImage decodes a picture that came from outside, so that what cannot be
// served is not stored: until 2026-12-29 a file was taken by its extension,
// and one that did not decode failed every poster request of its resource. It
// returns the format of the bytes, whatever the file's name says, and takes
// those of supportedImageExts only: a bmp named .jpg is refused. The size is
// checked before the pixels are read, and a decoder's panic is an error: the
// caller is a goroutine nothing recovers.
func checkImage(ctx context.Context, data []byte, maxPixels int) (cfg image.Config, format string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.Errorf("the decoder panicked: %v", r)
		}
	}()
	cfg, format, err = image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return cfg, "", errors.Wrap(err, "not an image")
	}
	if format == "jpeg" {
		format = "jpg"
	}
	if _, ok := supportedImageExts[format]; !ok {
		return cfg, "", errors.Errorf("unsupported format %s", format)
	}
	if px := cfg.Width * cfg.Height; px > maxPixels {
		return cfg, "", errors.Errorf("%d px, over %d", px, maxPixels)
	}
	ctx, cancel := context.WithTimeout(ctx, decodeTimeout)
	defer cancel()
	select {
	case decodeSlot <- struct{}{}:
		defer func() { <-decodeSlot }()
	case <-ctx.Done():
		return cfg, "", ctx.Err()
	}
	if _, _, err = image.Decode(ctxReader{ctx, bytes.NewReader(data)}); err != nil {
		return cfg, "", errors.Wrap(err, "does not decode")
	}
	return cfg, format, nil
}

// ctxReader stops a decoder, which takes no ctx, at its next read.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// generateFromClipPoster stores a clip's post's picture, one try: thp answers
// poster.jpg with it, 404 with none, 424 with none for now. A picture over
// maxFramePixels is not decoded: its signature passes, its pixels would cost
// what the frame's limit spares.
func (s *Service) generateFromClipPoster(ctx context.Context, db *pg.DB, resourceID string, item *ra.ListItem, dlURL string) (*models.Thumbnail, error) {
	u, err := posterURL(dlURL, resourceID)
	if err != nil {
		return nil, err
	}
	data, err := s.fetchCapped(ctx, u, MaxImageBytes)
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch the post's picture")
	}
	cfg, format, err := checkImage(ctx, data, maxFramePixels)
	if err != nil {
		return nil, errors.Wrap(err, "the post's picture")
	}
	if format == "gif" {
		return nil, errors.New("the post's picture is a gif")
	}
	return s.store(ctx, db, resourceID, item.PathStr, 0,
		models.ThumbnailSourceClipPoster, data, format, cfg.Width, cfg.Height)
}

func (s *Service) generateFromFFmpegFrame(ctx context.Context, db *pg.DB, resourceID string, item *ra.ListItem, dlURL string, offsetSec int) (*models.Thumbnail, error) {
	data, err := runFFmpeg(ctx,
		"-loglevel", "error",
		"-threads", ffmpegThreads,
		"-ss", fmt.Sprintf("%d", offsetSec),
		"-i", dlURL,
		"-frames:v", "1",
		"-threads", ffmpegThreads,
		"-c:v", "mjpeg",
		"-q:v", "3",
		"-f", "image2pipe",
		"-",
	)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("ffmpeg produced empty output")
	}
	w, h := decodeDimensions(data)
	return s.store(ctx, db, resourceID, item.PathStr, offsetSec,
		models.ThumbnailSourceFFmpegFrame, data, "jpg", w, h)
}

// generateFromAudioEmbeddedArt extracts the cover image embedded in
// the audio file's tags via `ffmpeg -map 0:v?`. Works for id3v2 APIC
// (mp3), METADATA_BLOCK_PICTURE (flac), and the cover atom in m4a/aac.
// No -ss seek — embedded pictures are not in the audio timeline.
func (s *Service) generateFromAudioEmbeddedArt(ctx context.Context, db *pg.DB, claims *api.Claims, resourceID string, item *ra.ListItem) (*models.Thumbnail, error) {
	dlURL, err := s.api.DownloadURL(ctx, claims, resourceID, item.ID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to resolve audio download URL")
	}

	data, err := runFFmpeg(ctx,
		"-loglevel", "error",
		"-threads", ffmpegThreads,
		"-i", dlURL,
		"-map", "0:v?", // optional video stream = embedded picture
		"-frames:v", "1",
		"-threads", ffmpegThreads,
		"-c:v", "mjpeg",
		"-q:v", "3",
		"-f", "image2pipe",
		"-",
	)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("no embedded album art")
	}
	w, h := decodeDimensions(data)
	return s.store(ctx, db, resourceID, item.PathStr, 0,
		models.ThumbnailSourceAudioArt, data, "jpg", w, h)
}

// ffmpegSlots bounds the ffmpegs running at once in the pod: each under
// ffmpegMaxVirtualKiB, two of them stay under 3 GiB next to web-ui's own
// ~1.2 GiB, inside the container's 5 GiB.
var ffmpegSlots = make(chan struct{}, 2)

// ffmpegBin is the program runFFmpeg runs; tests swap it.
var ffmpegBin = "ffmpeg"

// runFFmpeg runs ffmpeg with args, under FFmpegTimeout, the address-space
// cap and a slot, and returns its stdout. On failure its stderr is in the
// error, redacted: on a failed open ffmpeg quotes its input, thp's URL with
// the token and the api-key (60 log lines in a week, 2026-10-09). A var: the
// tests outside the package swap it (export_test.go).
var runFFmpeg = func(ctx context.Context, args ...string) ([]byte, error) {
	select {
	case ffmpegSlots <- struct{}{}:
		defer func() { <-ffmpegSlots }()
	case <-ctx.Done():
		return nil, errors.Wrap(ctx.Err(), "no ffmpeg slot")
	}
	cctx, cancel := context.WithTimeout(ctx, FFmpegTimeout)
	defer cancel()
	// exec leaves one process, so the context's kill reaches ffmpeg. Where
	// the cap cannot be set, ffmpeg does not run at all.
	script := fmt.Sprintf(`ulimit -v %d && exec "$0" "$@"`, ffmpegMaxVirtualKiB)
	cmd := exec.CommandContext(cctx, "sh", append([]string{"-c", script, ffmpegBin}, args...)...)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, errors.Wrapf(err, "ffmpeg failed: %s", helpers.RedactURL(strings.TrimSpace(stderr.String())))
	}
	return out.Bytes(), nil
}

// probe asks content-prober about the picked file: its duration, so the
// ffmpeg seek lands at ~25 % in instead of the blind 5-min default, and
// its frame size. Best-effort: on any failure (timeout, prober down) it is
// nil, and the caller falls back to the default offset, its ffmpeg bounded
// by the cap alone.
//
// content-prober caches the answer, so a streamContent probe of the same
// file is reused.
func (s *Service) probe(ctx context.Context, dlURL string) *api.MediaProbe {
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	mp, err := s.api.GetMediaProbe(pctx, api.ContentProbeURL(dlURL))
	if err != nil {
		return nil
	}
	return mp
}

// framePixels is the largest video frame in mp, in pixels (0 when unknown).
// The largest, because that is the stream ffmpeg picks.
func framePixels(mp *api.MediaProbe) int {
	if mp == nil {
		return 0
	}
	px := 0
	for _, st := range mp.Streams {
		if st.CodecType == "video" && st.Width*st.Height > px {
			px = st.Width * st.Height
		}
	}
	return px
}

func (s *Service) fetchCapped(ctx context.Context, u string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.cl.Do(req)
	if err != nil {
		// A transport error quotes the URL, thp's with the token and the
		// api-key: redacted, as services/api do() has it.
		if ue, ok := err.(*url.Error); ok {
			ue.URL = helpers.RedactURL(ue.URL)
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.Errorf("unexpected status %d", resp.StatusCode)
	}
	// io.LimitReader silently truncates; we want to fail loudly so a
	// torrent shipping a 50 MB "poster" never ends up half-saved. +1
	// lets us detect overrun on the read.
	buf, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(buf)) > maxBytes {
		return nil, errors.Errorf("image exceeds %d bytes", maxBytes)
	}
	return buf, nil
}

// store wraps the S3 PutObject + DB upsert in an advisory-locked
// transaction so two parallel enrich runs for the same resource don't
// race on either side.
func (s *Service) store(ctx context.Context, db *pg.DB, resourceID, path string, offsetSec int,
	kind models.ThumbnailSourceKind, data []byte, format string, width, height int) (*models.Thumbnail, error) {

	sum := sha1.Sum(data)
	hash := hex.EncodeToString(sum[:])

	t := &models.Thumbnail{
		ResourceID: resourceID,
		Path:       path,
		OffsetSec:  offsetSec,
		SourceKind: kind,
		Hash:       hash,
		Format:     format,
		Size:       int64(len(data)),
		Width:      width,
		Height:     height,
	}

	err := db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		if err := models.AdvisoryXactLock(ctx, tx, hash); err != nil {
			return err
		}
		if err := s.putObject(ctx, hash, format, data); err != nil {
			return err
		}
		// UpsertThumbnail handles (resource_id, path, offset_sec)
		// uniqueness; using tx here would need a separate model variant.
		// The advisory lock + idempotent S3 put already cover the race,
		// so a same-tx insert is not load-bearing.
		return models.UpsertThumbnail(ctx, db, t)
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (s *Service) putObject(ctx context.Context, hash, format string, data []byte) error {
	cl := s.s3Cl.Get()
	_, err := cl.PutObjectWithContext(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(s.objectKey(hash, format)),
		Body:        bytes.NewReader(data),
		ContentType: aws.String(contentTypeFor(format)),
	})
	if err != nil {
		return errors.Wrap(err, "failed to put thumbnail object")
	}
	return nil
}

func decodeDimensions(data []byte) (int, int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// ContentTypeFor returns the HTTP Content-Type for serving a thumbnail
// stored in `format`. Exposed so the OG-image handler can pass the
// correct header when proxying raw thumbnails.
func ContentTypeFor(format string) string { return contentTypeFor(format) }

func contentTypeFor(format string) string {
	switch strings.ToLower(format) {
	case "jpg", "jpeg":
		return "image/jpeg"
	case "png":
		return "image/png"
	case "webp":
		return "image/webp"
	case "gif":
		return "image/gif"
	}
	return "application/octet-stream"
}
