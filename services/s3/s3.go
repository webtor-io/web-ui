// Package s3 serves the shared library filesystem (services/libfs) over the S3
// REST API, so users can point rclone, the aws CLI, Cyberduck, s3fs or any other
// S3 client at their library.
//
// It is a sibling of services/webdav: same tree, same folder layout, different
// wire format. The top-level folders are exposed as buckets, which keeps
// bucket + key a plain concatenation into a filesystem path.
//
// Read-only by design except for two buckets, which mirror what WebDAV allows
// there: `torrents` (upload a .torrent to add it to the library, delete to
// remove it, copy to rename) and `collections` (a folder marker makes a
// collection, a copy from the library puts an item in, a delete takes it out).
package s3

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/lazymap"
	"github.com/webtor-io/web-ui/services/vfs"
)

const (
	defaultMaxKeys = 1000
	// maxInlineObject bounds what we are willing to buffer for an inline
	// response. Only .torrent files take that path; anything bigger means the
	// filesystem handed us something it should have redirected for.
	maxInlineObject = 32 << 20
	// DefaultRegion is echoed to clients that ask where the bucket lives, and is
	// what the profile page suggests. Any region in a credential scope is
	// accepted — we verify with whatever the client chose — but a client that
	// asks has to be told something.
	DefaultRegion = "us-east-1"
)

// Handler serves S3 requests against a virtual filesystem.
type Handler struct {
	FileSystem vfs.FileSystem
	// SigningSecret derives every user's secret access key (DeriveSecretKey).
	SigningSecret string
	// MountPath is the URL prefix the API is published at ("/s3"), i.e. the
	// endpoint users configure. It is stripped before a request path is read as
	// bucket + key.
	MountPath string
	// RenameBucket is where a CopyObject onto another key renames (the
	// filesystem's Move): torrents. Anywhere else a copy is the filesystem's
	// Copy, into CollectionsBucket only.
	RenameBucket string
	// CollectionsBucket is where folders are things, collections and their
	// items (design library-collections-2026-12-12 §5.3): an empty PUT of
	// "<folder>/" makes one, a HEAD or GET of it answers a 0-byte marker,
	// and copies land there.
	CollectionsBucket string
	// MaxWalkDirs/MaxWalkKeys bound a recursive listing.
	MaxWalkDirs int
	MaxWalkKeys int
	// Now is overridable in tests; signature verification needs a clock.
	Now func() time.Time

	walks *lazymap.LazyMap[[]entry]
}

func New(fs vfs.FileSystem, signingSecret string, mountPath string) *Handler {
	return &Handler{
		FileSystem:    fs,
		SigningSecret: signingSecret,
		MountPath:     strings.TrimSuffix(mountPath, "/"),
		MaxWalkDirs:   2000,
		MaxWalkKeys:   50000,
		Now:           time.Now,
		// Each cached walk holds every key under a prefix, so the cache is sized
		// against memory, not hit rate: worst case is Capacity × MaxWalkKeys
		// entries resident. web-ui has been OOM-killed by unbounded caches
		// before — keep this deliberately small and short-lived.
		walks: lazymap.New[[]entry](&lazymap.Config{
			Expire:      1 * time.Minute,
			ErrorExpire: 10 * time.Second,
			Capacity:    32,
		}),
	}
}

type userContextKey struct{}

// WithUser tags a request context with the owning user, which is all the S3
// layer needs to know about accounts — it keys its listing cache by it.
func WithUser(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, userContextKey{}, userID)
}

func userIDFromContext(ctx context.Context) (string, error) {
	id, ok := ctx.Value(userContextKey{}).(string)
	if !ok || id == "" {
		return "", errors.New("s3 user is not set in context")
	}
	return id, nil
}

// ServeHTTP handles one S3 request.
//
// r.URL must be the URI as the client sent it (path *and* query): the signature
// covers both, and the middleware chain in front of us rewrites them.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h.serve(w, r); err != nil {
		h.writeError(w, r, err)
	}
}

func (h *Handler) serve(w http.ResponseWriter, r *http.Request) *Error {
	if _, err := verifyRequest(r, r.URL, h.SigningSecret, h.now()); err != nil {
		return err
	}

	bucket, key := h.splitPath(r.URL)
	query := r.URL.Query()

	switch {
	case bucket == "":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return newError(http.StatusMethodNotAllowed, ErrCodeMethodNotAllowed, "Method not allowed on the service root", nil)
		}
		return h.listBuckets(w, r)
	case key == "":
		return h.serveBucket(w, r, bucket, query)
	default:
		return h.serveObject(w, r, bucket, key, query)
	}
}

func (h *Handler) serveBucket(w http.ResponseWriter, r *http.Request, bucket string, query url.Values) *Error {
	if err := h.checkBucket(r.Context(), bucket); err != nil {
		return err
	}
	if _, ok := query["location"]; ok && r.Method == http.MethodGet {
		return h.writeXML(w, http.StatusOK, &locationConstraint{XMLNS: s3NS, Value: DefaultRegion})
	}
	if _, ok := query["versioning"]; ok && r.Method == http.MethodGet {
		// Never versioned: S3's answer for such a bucket. rclone asks before
		// a purge, and logs an ERROR on a 501.
		return h.writeXML(w, http.StatusOK, &versioningConfiguration{XMLNS: s3NS})
	}
	for _, unsupported := range []string{"versioning", "policy", "acl", "cors", "lifecycle", "tagging", "uploads", "versions", "object-lock", "replication", "notification", "encryption", "accelerate", "logging", "website", "requestPayment"} {
		if _, ok := query[unsupported]; ok {
			return newError(http.StatusNotImplemented, ErrCodeNotImplemented, "This bucket sub-resource is not supported", nil)
		}
	}
	switch r.Method {
	case http.MethodHead:
		w.Header().Set("x-amz-bucket-region", DefaultRegion)
		w.WriteHeader(http.StatusOK)
		return nil
	case http.MethodGet:
		return h.listObjects(w, r, bucket, query)
	case http.MethodPut:
		// CreateBucket of a bucket that is there, which rclone sends before
		// every upload and copy and takes this answer for success.
		return newError(http.StatusConflict, ErrCodeBucketAlreadyOwned, "The bucket exists and is yours: buckets are fixed, nothing was created", nil)
	default:
		// Bucket creation/removal would mean creating library folders, which do
		// not exist as a concept: the five are fixed.
		return newError(http.StatusForbidden, ErrCodeAccessDenied, "Buckets are fixed and cannot be created, modified or deleted", nil)
	}
}

func (h *Handler) checkBucket(ctx context.Context, bucket string) *Error {
	fi, err := h.FileSystem.Stat(ctx, vfsPath(bucket, ""))
	if err != nil {
		return errorFromVFS(err, true)
	}
	if !fi.IsDir {
		return newError(http.StatusNotFound, ErrCodeNoSuchBucket, "The specified bucket does not exist", nil)
	}
	return nil
}

func (h *Handler) listBuckets(w http.ResponseWriter, r *http.Request) *Error {
	fis, err := h.FileSystem.ReadDir(r.Context(), "/", false)
	if err != nil {
		return errorFromVFS(err, true)
	}
	res := &listAllMyBucketsResult{XMLNS: s3NS}
	res.Owner = h.owner(r.Context())
	for _, fi := range fis {
		if !fi.IsDir {
			continue
		}
		res.Buckets.Bucket = append(res.Buckets.Bucket, bucket{
			Name:         strings.Trim(strings.TrimPrefix(fi.Path, "/"), "/"),
			CreationDate: formatListTime(fi.ModTime),
		})
	}
	return h.writeXML(w, http.StatusOK, res)
}

func (h *Handler) listObjects(w http.ResponseWriter, r *http.Request, bucketName string, query url.Values) *Error {
	req := &listRequest{
		Bucket:     bucketName,
		Delimiter:  query.Get("delimiter"),
		MaxKeys:    defaultMaxKeys,
		V2:         query.Get("list-type") == "2",
		EncodeURL:  strings.EqualFold(query.Get("encoding-type"), "url"),
		StartAfter: query.Get("start-after"),
		Token:      query.Get("continuation-token"),
		Prefix:     query.Get("prefix"),
	}
	if !req.V2 {
		req.StartAfter = query.Get("marker")
		req.Token = ""
	}
	if v := query.Get("max-keys"); v != "" {
		mk, err := strconv.Atoi(v)
		if err != nil || mk < 0 {
			return newError(http.StatusBadRequest, ErrCodeInvalidArgument, "Invalid max-keys", err)
		}
		req.MaxKeys = min(mk, defaultMaxKeys)
	}
	// encoding-type applies to the *response*. Request parameters arrive
	// encoded once, like every query parameter, and net/url has already decoded
	// them by the time we read them — decoding again would turn a literal "+"
	// inside a name into a space and the prefix would match nothing.

	if hasDotSegment(req.Prefix) {
		return newError(http.StatusBadRequest, ErrCodeInvalidArgument, "Invalid prefix", nil)
	}

	res, err := h.list(r.Context(), req)
	if err != nil {
		return err
	}

	out := &listBucketResult{
		XMLNS:       s3NS,
		Name:        bucketName,
		Prefix:      encodeListValue(req.Prefix, req.EncodeURL),
		Delimiter:   encodeListValue(req.Delimiter, req.EncodeURL),
		MaxKeys:     req.MaxKeys,
		IsTruncated: res.Truncated,
	}
	if req.EncodeURL {
		out.EncodingType = "url"
	}
	for _, o := range res.Objects {
		out.Contents = append(out.Contents, object{
			Key:          encodeListValue(o.Key, req.EncodeURL),
			LastModified: formatListTime(o.ModTime),
			ETag:         etagFor(&o),
			Size:         o.Size,
			StorageClass: "STANDARD",
		})
	}
	for _, p := range res.Prefixes {
		out.CommonPrefixes = append(out.CommonPrefixes, commonPrefix{Prefix: encodeListValue(p, req.EncodeURL)})
	}
	if req.V2 {
		keyCount := len(out.Contents) + len(out.CommonPrefixes)
		out.KeyCount = &keyCount
		out.ContinuationToken = req.Token
		// Echo what the client sent, in its own encoding.
		out.StartAfter = encodeListValue(req.StartAfter, req.EncodeURL)
		if res.Truncated {
			out.NextContinuationToken = res.NextToken
		}
	} else {
		out.Marker = encodeListValue(req.StartAfter, req.EncodeURL)
		// NextMarker is only meaningful with a delimiter; without one the client
		// pages by the last key it received (RFC-less, but universal S3
		// behaviour).
		if res.Truncated && req.Delimiter != "" {
			out.NextMarker = encodeListValue(lastKey(res), req.EncodeURL)
		}
	}
	return h.writeXML(w, http.StatusOK, out)
}

func (h *Handler) serveObject(w http.ResponseWriter, r *http.Request, bucketName string, key string, query url.Values) *Error {
	if hasDotSegment(key) {
		return newError(http.StatusBadRequest, ErrCodeInvalidArgument, "Invalid key", nil)
	}
	// Multipart, any request of it: CreateMultipartUpload (POST ?uploads),
	// UploadPart and UploadPartCopy (PUT ?partNumber&uploadId), Complete,
	// Abort and ListParts (?uploadId). aws-cli and rclone copy a file above a
	// threshold that way, so the refusal names the setting that avoids it.
	// Read as the plain operation, DELETE ?uploadId= (AbortMultipartUpload)
	// removed the torrent from the library.
	_, uploads := query["uploads"]
	_, uploadID := query["uploadId"]
	_, part := query["partNumber"]
	if uploads || uploadID || (part && r.Method == http.MethodPut) {
		return errMultipart
	}
	// A sub-resource names a different operation on the same key: DELETE
	// ?tagging is DeleteObjectTagging, and read as the plain DeleteObject it
	// removes the torrent from the library. restore and select are POST
	// operations, but a DELETE carrying either would be that DeleteObject.
	for _, unsupported := range []string{"tagging", "acl", "retention", "legal-hold", "torrent", "attributes", "restore", "select"} {
		if _, ok := query[unsupported]; ok {
			if unsupported == "tagging" && r.Method == http.MethodGet {
				// GetObjectTagging is aws-cli's first request of a multipart
				// copy (--copy-props default): the multipart refusal would
				// never be seen.
				return errTagging
			}
			return newError(http.StatusNotImplemented, ErrCodeNotImplemented, "This object sub-resource is not supported", nil)
		}
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		return h.getObject(w, r, bucketName, key)
	case http.MethodPut:
		if src := r.Header.Get("x-amz-copy-source"); src != "" {
			return h.copyObject(w, r, bucketName, key, src)
		}
		// Empty is the decoded length: botocore over TLS sends even an empty
		// body aws-chunked with a trailing checksum, chunked or (behind a
		// buffering proxy) with the frame's length.
		// ponytail: a plain chunked empty PUT (no aws-chunked headers) still
		// reads as a body and gets 403; no client was seen sending one. If one
		// does, peek one byte of the body before deciding.
		empty := r.ContentLength == 0 || r.Header.Get("X-Amz-Decoded-Content-Length") == "0"
		if bucketName == h.CollectionsBucket && strings.HasSuffix(key, "/") && empty {
			return h.putMarker(w, r, bucketName, key)
		}
		return h.putObject(w, r, bucketName, key)
	case http.MethodDelete:
		return h.deleteObject(w, r, bucketName, key)
	case http.MethodPost:
		return newError(http.StatusNotImplemented, ErrCodeNotImplemented, "Multipart and POST uploads are not supported", nil)
	default:
		return newError(http.StatusMethodNotAllowed, ErrCodeMethodNotAllowed, "Method not allowed", nil)
	}
}

func (h *Handler) getObject(w http.ResponseWriter, r *http.Request, bucketName string, key string) *Error {
	fi, err := h.FileSystem.Stat(r.Context(), vfsPath(bucketName, key))
	if err != nil {
		return errorFromVFS(err, false)
	}
	if fi.IsDir {
		// There are no directories in S3. A client that asks for one is
		// probing, and expects a miss rather than a folder -- except where
		// folders are things: a collection or an item answers as the 0-byte
		// marker an empty PUT of it would be. Under its key with the slash
		// only: rclone HEADs "collections/A" to ask whether a remote is a
		// file.
		if bucketName != h.CollectionsBucket || !strings.HasSuffix(key, "/") {
			return newError(http.StatusNotFound, ErrCodeNoSuchKey, "The specified key does not exist", nil)
		}
		m := entry{Key: key}
		h.setObjectHeaders(w, &m)
		w.Header().Set("Last-Modified", fi.ModTime.UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusOK)
		return nil
	}

	e := toEntry(fi, bucketName)
	if r.Method == http.MethodHead {
		// HEAD is answered from metadata alone. Opening would ask the streaming
		// chain to mint a content URL, and clients HEAD constantly (rclone
		// checks every object before transferring it).
		h.setObjectHeaders(w, &e)
		w.WriteHeader(http.StatusOK)
		return nil
	}

	body, redirect, err := h.FileSystem.Open(r.Context(), vfsPath(bucketName, key))
	if err != nil {
		return errorFromVFS(err, false)
	}
	if body != nil {
		defer func() {
			_ = body.Close()
		}()
	}

	// Torrent content is served by the streaming chain, not by us: hand the
	// client a redirect rather than proxying gigabytes through web-ui. Every S3
	// client we support follows it (the target URL carries its own auth, so the
	// dropped Authorization header on cross-host redirect is fine).
	if redirect != nil {
		if redirect.String() == "" {
			return newError(http.StatusInternalServerError, ErrCodeInternalError, "Failed to resolve the content location", nil)
		}
		http.Redirect(w, r, redirect.String(), http.StatusTemporaryRedirect)
		return nil
	}
	if body == nil {
		return newError(http.StatusInternalServerError, ErrCodeInternalError, "Failed to open the object", nil)
	}

	// The only objects served inline are .torrent files, which are small and
	// already in memory upstream. Buffering them lets ServeContent answer Range
	// and conditional requests properly instead of forcing a bare 200 on a
	// client that asked for a range.
	buf, err := io.ReadAll(io.LimitReader(body, maxInlineObject+1))
	if err != nil {
		return newError(http.StatusInternalServerError, ErrCodeInternalError, "Failed to read the object", err)
	}
	if int64(len(buf)) > maxInlineObject {
		return newError(http.StatusInternalServerError, ErrCodeInternalError, "Object is too large to serve inline", nil)
	}
	// Content-Length, Last-Modified and Accept-Ranges are ServeContent's job
	// here — it has to be free to answer 206 with its own length.
	w.Header().Set("ETag", etagFor(&e))
	if e.MIMEType != "" {
		w.Header().Set("Content-Type", e.MIMEType)
	}
	http.ServeContent(w, r, key, e.ModTime, bytes.NewReader(buf))
	return nil
}

func (h *Handler) putObject(w http.ResponseWriter, r *http.Request, bucketName string, key string) *Error {
	body, cerr := decodeBody(r)
	if cerr != nil {
		return cerr
	}
	defer func() {
		_ = body.Close()
	}()
	fi, _, err := h.FileSystem.Create(r.Context(), vfsPath(bucketName, key), body, &vfs.CreateOptions{
		IfMatch:     vfs.ConditionalMatch(r.Header.Get("If-Match")),
		IfNoneMatch: vfs.ConditionalMatch(r.Header.Get("If-None-Match")),
	})
	if err != nil {
		return errorFromVFS(err, false)
	}
	h.dropWalks(r.Context())
	e := toEntry(fi, bucketName)
	w.Header().Set("ETag", etagFor(&e))
	w.WriteHeader(http.StatusOK)
	return nil
}

// putMarker is an empty PUT of "<folder>/" in collections: a folder marker,
// which Cyberduck's New Folder and rclone's directory_markers send. "A/"
// makes the collection A, 200 when it is there already; "A/X/" and
// "A/X/<sub>/" make nothing (variant R of design §10.2: the CopyObject that
// follows adds X, and makes A), 200 where the tree would answer that MKCOL
// with 405 or 409, i.e. where that CopyObject can land. A refused name is
// 400, the collection limit and anything not in the library 403.
func (h *Handler) putMarker(w http.ResponseWriter, r *http.Request, bucketName string, key string) *Error {
	err := h.FileSystem.Mkdir(r.Context(), vfsPath(bucketName, key))
	switch vfs.StatusCode(err) {
	case http.StatusOK, http.StatusMethodNotAllowed, http.StatusConflict:
	default:
		return errorFromVFS(err, false)
	}
	h.dropWalks(r.Context())
	m := entry{Key: key}
	w.Header().Set("ETag", etagFor(&m))
	w.WriteHeader(http.StatusOK)
	return nil
}

func (h *Handler) copyObject(w http.ResponseWriter, r *http.Request, bucketName string, key string, source string) *Error {
	src, err := url.PathUnescape(strings.TrimPrefix(source, "/"))
	if err != nil {
		return newError(http.StatusBadRequest, ErrCodeInvalidArgument, "Malformed x-amz-copy-source", err)
	}
	srcBucket, srcKey, _ := strings.Cut(src, "/")
	from, to := vfsPath(srcBucket, srcKey), vfsPath(bucketName, key)
	switch {
	case srcBucket == bucketName && srcKey == key:
		// A copy onto itself (metadata-only copy) is a no-op the client just
		// wants acknowledged.
	case srcBucket == h.RenameBucket && bucketName == h.RenameBucket:
		// S3 has no rename: clients do copy-then-delete. A .torrent is its
		// library row, which a copy cannot duplicate, so a copy onto another
		// key renames it.
		_, err = h.FileSystem.Move(r.Context(), from, to, &vfs.MoveOptions{})
	case srcBucket == h.RenameBucket || bucketName != h.CollectionsBucket:
		return errCopy
	default:
		// Puts the source's item into the collection whole, making the
		// collection when there is none: an S3 client makes no folder first.
		// Inside collections too, so that `aws s3 cp` there adds rather
		// than moves the membership.
		_, err = h.FileSystem.Copy(r.Context(), from, to, &vfs.CopyOptions{MakeCollection: true})
	}
	if err != nil {
		return errorFromVFS(err, false)
	}
	if from != to {
		h.dropWalks(r.Context())
	}
	fi, err := h.FileSystem.Stat(r.Context(), to)
	if err != nil {
		return errorFromVFS(err, false)
	}
	e := toEntry(fi, bucketName)
	return h.writeXML(w, http.StatusOK, &copyObjectResult{
		XMLNS:        s3NS,
		LastModified: formatListTime(fi.ModTime),
		ETag:         etagFor(&e),
	})
}

// deleteObject removes a key. A folder goes only when it is empty: S3 does
// not delete what is under a prefix, and a client that deletes "A/" means the
// marker, not the collection's items. A key of an item of a collection takes
// the item out of it whole (RemoveAllOptions.WholeItem): `aws s3 rm
// --recursive` of the item's folder deletes its keys one by one, the first
// takes the item out, the rest find nothing.
func (h *Handler) deleteObject(w http.ResponseWriter, r *http.Request, bucketName string, key string) *Error {
	path := vfsPath(bucketName, key)
	fi, err := h.FileSystem.Stat(r.Context(), path)
	if err == nil && fi.IsDir {
		if !strings.HasSuffix(key, "/") {
			// A folder is a key only with its slash, as for HEAD and GET:
			// this key is not there.
			w.WriteHeader(http.StatusNoContent)
			return nil
		}
		fis, err := h.FileSystem.ReadDir(r.Context(), path, false)
		if err != nil {
			return errorFromVFS(err, false)
		}
		if len(fis) > 0 && bucketName != h.CollectionsBucket {
			return newError(http.StatusConflict, ErrCodeConflict, "The folder is not empty, and nothing under it can be deleted: this bucket is read-only", nil)
		}
		if len(fis) > 0 {
			return newError(http.StatusConflict, ErrCodeConflict, "The folder is not empty: delete the keys under it (aws s3 rm --recursive, rclone purge)", nil)
		}
	}
	if err == nil {
		err = h.FileSystem.RemoveAll(r.Context(), path, &vfs.RemoveAllOptions{WholeItem: true})
		h.dropWalks(r.Context())
	}
	// DeleteObject is idempotent in S3: a missing key is still a 204. Clients
	// rely on it — a move is copy-then-delete, and our copy already moved the
	// source away, so the delete that follows must not fail the operation.
	if err != nil && !vfs.IsNotFound(err) {
		return errorFromVFS(err, false)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

var (
	errCopy = newError(http.StatusForbidden, ErrCodeAccessDenied,
		"CopyObject puts an item of all, movies, series or collections into a collection: "+
			"copy <bucket>/<item>/<path> to collections/<collection>/<item>/<path>. "+
			"Inside torrents it renames a .torrent. Nothing else copies", nil)
	errMultipart = newError(http.StatusNotImplemented, ErrCodeNotImplemented,
		"Multipart uploads and copies are not supported. Copy one request per file: "+
			"aws-cli multipart_threshold = 1TB (s3 section of the profile), rclone copy_cutoff = 1T", nil)
	errTagging = newError(http.StatusNotImplemented, ErrCodeNotImplemented,
		"Object tags are not supported. aws-cli asks for them before a multipart copy, which is not supported either: "+
			"set multipart_threshold = 1TB in the s3 section of the profile", nil)
)

// dropWalks forgets the user's cached recursive listings after a write, so
// that the next one sees it (a listing used to lag a write by up to the
// cache's minute).
//
// ponytail: this pod's cache only. With more than one replica, a listing
// another pod serves lags a write by up to the minute (design §9 risk 9); a
// shared invalidation (NATS) when that bites.
func (h *Handler) dropWalks(ctx context.Context) {
	userID, err := userIDFromContext(ctx)
	if err != nil {
		return
	}
	for _, k := range h.walks.Keys() {
		if strings.HasPrefix(k, userID+"|") {
			h.walks.Drop(k)
		}
	}
}

func (h *Handler) setObjectHeaders(w http.ResponseWriter, e *entry) {
	w.Header().Set("Content-Length", strconv.FormatInt(e.Size, 10))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", etagFor(e))
	if e.MIMEType != "" {
		w.Header().Set("Content-Type", e.MIMEType)
	}
	if !e.ModTime.IsZero() {
		w.Header().Set("Last-Modified", e.ModTime.UTC().Format(http.TimeFormat))
	}
}

// etagFor produces a stable, deliberately non-MD5 ETag.
//
// It must never be 32 hex characters: rclone (and others) treat a 32-hex ETag as
// the object's MD5 and verify downloads against it, which would fail every
// transfer since we never hash the content. A 40-char sha1 of the identity fails
// that pattern and is read as "no checksum available".
func etagFor(e *entry) string {
	if e.ETag != "" {
		return strconv.Quote(e.ETag)
	}
	sum := sha1.Sum([]byte(e.Key + "|" + strconv.FormatInt(e.Size, 10) + "|" + e.ModTime.UTC().Format(time.RFC3339)))
	return strconv.Quote(hex.EncodeToString(sum[:]))
}

func (h *Handler) owner(ctx context.Context) owner {
	id, err := userIDFromContext(ctx)
	if err != nil {
		id = "webtor"
	}
	return owner{ID: id, DisplayName: "webtor"}
}

// splitPath turns the request URI into bucket + key, path-style. Virtual-host
// style (bucket.endpoint) would need wildcard DNS and is not supported; clients
// must use force_path_style, which is the default for non-AWS endpoints.
func (h *Handler) splitPath(u *url.URL) (string, string) {
	p := strings.TrimPrefix(u.Path, h.MountPath)
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return "", ""
	}
	bucketName, key, _ := strings.Cut(p, "/")
	return bucketName, key
}

func (h *Handler) now() time.Time {
	if h.Now == nil {
		return time.Now()
	}
	return h.Now()
}

func (h *Handler) writeXML(w http.ResponseWriter, status int, body any) *Error {
	buf, err := xml.Marshal(body)
	if err != nil {
		return newError(http.StatusInternalServerError, ErrCodeInternalError, "Failed to encode response", err)
	}
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("Content-Length", strconv.Itoa(len(xml.Header)+len(buf)))
	w.WriteHeader(status)
	_, _ = io.WriteString(w, xml.Header)
	_, _ = w.Write(buf)
	return nil
}

// WriteError renders an S3 error document. Exported because the gin layer
// rejects unauthenticated requests before this handler is reached, and an S3
// client shown a bare 403 with an empty body reports something unhelpful.
func WriteError(w http.ResponseWriter, r *http.Request, e *Error) {
	writeError(w, r, e)
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, e *Error) {
	writeError(w, r, e)
}

func writeError(w http.ResponseWriter, r *http.Request, e *Error) {
	entry := log.WithError(e).WithField("path", r.URL.Path).WithField("method", r.Method)
	switch {
	case e.Status >= http.StatusInternalServerError:
		entry.Error("s3 request failed")
	case e.Status == http.StatusNotFound:
		// A miss is the normal way an S3 client asks "does this exist?" — rclone
		// HEADs every object before touching it. Logging those at warn level
		// would drown the errors that matter.
		entry.Debug("s3 object not found")
	default:
		entry.Warn("s3 request rejected")
	}
	body, err := xml.Marshal(&errorResponse{
		Code:             e.Code,
		Message:          e.Message,
		Resource:         r.URL.Path,
		CanonicalRequest: e.CanonicalRequest,
		StringToSign:     e.StringToSign,
	})
	if err != nil {
		http.Error(w, e.Message, e.Status)
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("Content-Length", strconv.Itoa(len(xml.Header)+len(body)))
	w.WriteHeader(e.Status)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, xml.Header)
	_, _ = w.Write(body)
}

// encodeListValue applies encoding-type=url when the client asked for it.
//
// Percent-encoding, the way Amazon does it — NOT url.QueryEscape. The two
// differ on the space: QueryEscape writes "+", which only decodes back to a
// space in a form decoder. Clients that percent-decode (Cyberduck among them)
// would render "+" literally and then ask for a key nobody has. Slashes stay
// readable; everything else, "+" included, goes out as %XX.
func encodeListValue(v string, encode bool) string {
	if !encode || v == "" {
		return v
	}
	return uriEncode(v, false)
}
