package s3

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/request"
	"github.com/aws/aws-sdk-go/aws/session"
	awss3 "github.com/aws/aws-sdk-go/service/s3"
	"github.com/go-pg/pg/v10"
	"github.com/prometheus/client_golang/prometheus"
	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"
	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	s3 "github.com/webtor-io/web-ui/services/s3"
	"github.com/webtor-io/web-ui/services/web"
)

// The S3 handler as handlers/s3 builds it (protocol), over the real tree on
// a disposable database, rest-api stubbed as in handlers/webdav/rclone_test.go:
// a server that lists each torrent's files and serves their bytes, counted.

const (
	testSecret = "test-signing-secret"
	accessKey  = "99999999-8888-7777-6666-555555555555"
	film       = "Фильм первый" // Cyrillic and a space
	solo       = "Solo clip"
	twin       = "Twin" // two rows of this name
	hFilm      = "1111111111111111111111111111111111111111"
	hSolo      = "2222222222222222222222222222222222222222"
	hTwinA     = "3333333333333333333333333333333333333333"
	hTwinB     = "4444444444444444444444444444444444444444"
	hBig       = "5555555555555555555555555555555555555555"
)

var stubFiles = map[string][]ra.ListItem{
	hFilm: {
		{PathStr: "/" + film + "/movie.mkv", Size: 1000},
		{PathStr: "/" + film + "/Subs/en.srt", Size: 50},
		{PathStr: "/" + film + "/notes.txt", Size: 3},
	},
	hSolo:  {{PathStr: "/solo.mkv", Size: 300}},
	hTwinA: {{PathStr: "/a.mkv", Size: 1}},
	hTwinB: {{PathStr: "/b.mkv", Size: 2}},
	// Above the default multipart thresholds of aws-cli (8 MiB) and rclone
	// (copy_cutoff 4.768 GiB), and above the 5 GiB of a single S3 copy.
	hBig: {{PathStr: "/big.mkv", Size: 6 << 30}},
}

var stubNames = map[string]string{hFilm: film, hSolo: solo, hTwinA: twin, hTwinB: twin, hBig: "Big"}

// stub is rest-api: list (tree output, the direct children of path), export,
// and the bytes the export's URL serves, counted in served.
type stub struct {
	*httptest.Server
	mu     sync.Mutex
	served int64
}

func newStub(t *testing.T) *stub {
	s := &stub{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) == 2 && parts[0] == "dl" {
			s.mu.Lock()
			s.served += 1000
			s.mu.Unlock()
			_, _ = w.Write(make([]byte, 1000))
			return
		}
		if len(parts) < 3 || parts[0] != "resource" {
			http.NotFound(w, r)
			return
		}
		switch parts[2] {
		case "list":
			base := strings.Trim(r.URL.Query().Get("path"), "/")
			var items []ra.ListItem
			seen := map[string]bool{}
			for _, f := range stubFiles[parts[1]] {
				rel := strings.TrimPrefix(f.PathStr, "/")
				dir := ""
				if base != "" {
					if !strings.HasPrefix(rel, base+"/") {
						continue
					}
					rel = strings.TrimPrefix(rel, base+"/")
					dir = "/" + base
				}
				if i := strings.Index(rel, "/"); i >= 0 {
					p := dir + "/" + rel[:i]
					if !seen[p] {
						seen[p] = true
						items = append(items, ra.ListItem{ID: p, PathStr: p, Type: ra.ListTypeDirectory})
					}
					continue
				}
				items = append(items, ra.ListItem{ID: f.PathStr, PathStr: f.PathStr, Type: ra.ListTypeFile, Size: f.Size, MimeType: "video/x-matroska"})
			}
			_ = json.NewEncoder(w).Encode(ra.ListResponse{Items: items, Count: len(items)})
		case "export":
			_ = json.NewEncoder(w).Encode(ra.ExportResponse{ExportItems: map[string]ra.ExportItem{"download": {URL: s.URL + "/dl/" + parts[1]}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *stub) api(t *testing.T) *api.Api {
	u, _ := url.Parse(s.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--webtor-secret=test", "--rapidapi-host="}); err != nil {
		t.Fatal(err)
	}
	return api.New(cli.NewContext(cli.NewApp(), fs, nil), s.Client())
}

// library is one user's library on a disposable database, every stub
// torrent in it; read counts what the handler reads of request bodies.
type library struct {
	db   *pg.DB
	uid  uuid.UUID
	read atomic.Int64
}

func newLibrary(t *testing.T) *library {
	db := pgtest.Start(t)
	var uid uuid.UUID
	if _, err := db.QueryOne(pg.Scan(&uid), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for id, name := range stubNames {
		if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes, created_at) VALUES (?, ?, 1, 1, ?)`, id, name, created); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, ?)`, uid, id, name); err != nil {
			t.Fatal(err)
		}
	}
	return &library{db: db, uid: uid}
}

// members is the names of the items in the collection named name.
func (l *library) members(t *testing.T, name string) string {
	t.Helper()
	var names []string
	if _, err := l.db.Query(&names, `SELECT t.name FROM collection_item ci JOIN collection c USING (collection_id) JOIN torrent_resource t ON t.resource_id = ci.resource_id WHERE c.user_id = ? AND c.name = ? ORDER BY 1`, l.uid, name); err != nil {
		t.Fatal(err)
	}
	return strings.Join(names, ",")
}

func (l *library) collections(t *testing.T) string {
	t.Helper()
	var names []string
	if _, err := l.db.Query(&names, `SELECT name FROM collection WHERE user_id = ? ORDER BY 1`, l.uid); err != nil {
		t.Fatal(err)
	}
	return strings.Join(names, ",")
}

func (l *library) rows(t *testing.T) int {
	t.Helper()
	n, err := l.db.Model((*models.Library)(nil)).Where("user_id = ?", l.uid).Count()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// serve is the handler for l's user, as handle hands it the request, over
// TLS as in production: botocore sends an empty PUT differently over it.
// observe, when set, sees each request after it is answered.
func (l *library) serve(t *testing.T, st *stub, observe func(r *http.Request, status int)) *httptest.Server {
	h := protocol(pgtest.CS(t, l.db), st.api(t), nil, testSecret, "")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), web.Context{}, &web.Context{User: &auth.User{ID: l.uid}, ApiClaims: &api.Claims{}})
		sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		r.Body = countingBody{r.Body, &l.read}
		h.ServeHTTP(sw, r.WithContext(s3.WithUser(ctx, l.uid.String())))
		if observe != nil {
			observe(r, sw.code)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	w.code = code
	w.ResponseWriter.WriteHeader(code)
}

func client(t *testing.T, srv *httptest.Server) *awss3.S3 {
	sess, err := session.NewSession(&aws.Config{
		Credentials:      credentials.NewStaticCredentials(accessKey, s3.DeriveSecretKey(testSecret, accessKey), ""),
		Endpoint:         aws.String(srv.URL),
		HTTPClient:       srv.Client(),
		Region:           aws.String("us-east-1"),
		S3ForcePathStyle: aws.Bool(true),
		MaxRetries:       aws.Int(0),
	})
	if err != nil {
		t.Fatal(err)
	}
	return awss3.New(sess)
}

// s3Ops is webui_collection_ops_total{surface="s3"} by op.
func s3Ops(t *testing.T) map[string]float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	ops := map[string]float64{}
	for _, f := range families {
		if f.GetName() != "webui_collection_ops_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			l := map[string]string{}
			for _, p := range m.GetLabel() {
				l[p.GetName()] = p.GetValue()
			}
			if l["surface"] == "s3" {
				ops[l["op"]] = m.GetCounter().GetValue()
			}
		}
	}
	return ops
}

// countingBody counts what the handler reads of a request's body.
type countingBody struct {
	io.ReadCloser
	n *atomic.Int64
}

func (b countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.n.Add(int64(n))
	return n, err
}

var etag40 = regexp.MustCompile(`^"[0-9a-f]{40}"$`)

// The request matrix of design library-collections-2026-12-12 §5.3, through
// the aws SDK. Nothing done in the collections bucket takes a row out of the
// library (§4.4).
func TestS3Collections(t *testing.T) {
	lib := newLibrary(t)
	st := newStub(t)
	cl := client(t, lib.serve(t, st, nil))
	rows := lib.rows(t)
	before := s3Ops(t)
	b := aws.String("collections")

	fails := func(what string, err error, status int, code, says string) {
		t.Helper()
		var rf awserr.RequestFailure
		if !errorsAs(err, &rf) || rf.StatusCode() != status || rf.Code() != code || !strings.Contains(rf.Message(), says) {
			t.Errorf("%s: %v, want %d %s saying %q", what, err, status, code, says)
		}
	}
	put := func(key string) error {
		_, err := cl.PutObject(&awss3.PutObjectInput{Bucket: b, Key: aws.String(key)})
		return err
	}
	// putChunked is an empty PUT as botocore sends it over TLS: aws-chunked,
	// a trailing checksum, decoded length 0, Transfer-Encoding: chunked; or,
	// buffered, with the frame's Content-Length, as a buffering proxy
	// forwards it.
	putChunked := func(key string, buffered bool) error {
		r, _ := cl.PutObjectRequest(&awss3.PutObjectInput{Bucket: b, Key: aws.String(key),
			Body: strings.NewReader("0\r\nx-amz-checksum-crc64nvme:AAAAAAAAAAA=\r\n\r\n")})
		r.Handlers.Build.PushBack(func(r *request.Request) {
			r.HTTPRequest.Header.Set("X-Amz-Content-Sha256", "STREAMING-UNSIGNED-PAYLOAD-TRAILER")
			r.HTTPRequest.Header.Set("Content-Encoding", "aws-chunked")
			r.HTTPRequest.Header.Set("X-Amz-Decoded-Content-Length", "0")
			r.HTTPRequest.Header.Set("X-Amz-Trailer", "x-amz-checksum-crc64nvme")
		})
		if !buffered {
			// Unsigned and unknown: "0" keeps the SDK from signing a length,
			// -1 after signing sends the body chunked.
			r.Handlers.Build.PushBack(func(r *request.Request) { r.HTTPRequest.Header.Set("Content-Length", "0") })
			r.Handlers.Sign.PushBack(func(r *request.Request) { r.HTTPRequest.ContentLength = -1 })
		}
		return r.Send()
	}
	copyObject := func(src, bucket, key string) (*awss3.CopyObjectOutput, error) {
		return cl.CopyObject(&awss3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String(key),
			CopySource: aws.String((&url.URL{Path: src}).EscapedPath())})
	}
	del := func(bucket, key string) error {
		_, err := cl.DeleteObject(&awss3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
		return err
	}
	list := func(prefix string, delim bool) []string {
		t.Helper()
		in := &awss3.ListObjectsV2Input{Bucket: b, Prefix: aws.String(prefix)}
		if delim {
			in.Delimiter = aws.String("/")
		}
		out, err := cl.ListObjectsV2(in)
		if err != nil {
			t.Fatalf("list %q: %v", prefix, err)
		}
		var keys []string
		for _, p := range out.CommonPrefixes {
			keys = append(keys, aws.StringValue(p.Prefix))
		}
		for _, o := range out.Contents {
			keys = append(keys, aws.StringValue(o.Key))
		}
		sort.Strings(keys)
		return keys
	}

	// ListBuckets: collections, sorted.
	lb, err := cl.ListBuckets(&awss3.ListBucketsInput{})
	if err != nil {
		t.Fatal(err)
	}
	var buckets []string
	for _, bk := range lb.Buckets {
		buckets = append(buckets, aws.StringValue(bk.Name))
	}
	if got := strings.Join(buckets, ","); got != "all,collections,movies,series,torrents" {
		t.Errorf("buckets %s", got)
	}
	if got := list("", true); len(got) != 0 {
		t.Errorf("collections of a new user: %v", got)
	}
	// CreateBucket of a bucket that is there: rclone's success.
	_, err = cl.CreateBucket(&awss3.CreateBucketInput{Bucket: b})
	fails("CreateBucket", err, http.StatusConflict, s3.ErrCodeBucketAlreadyOwned, "")

	// The marker of a collection makes it, aws-chunked too, and reads none
	// of it; again, or in another case, is 200.
	const kids = "Дети и мульты"
	lib.read.Store(0)
	if err := putChunked(kids+"/", false); err != nil {
		t.Errorf("PUT %s aws-chunked: %v", kids, err)
	}
	if err := putChunked(kids+"/", true); err != nil {
		t.Errorf("PUT %s aws-chunked, buffered: %v", kids, err)
	}
	if n := lib.read.Load(); n != 0 {
		t.Errorf("aws-chunked markers: %d bytes read", n)
	}
	for _, k := range []string{kids + "/", "дети и мульты/"} {
		if err := put(k); err != nil {
			t.Errorf("PUT %s: %v", k, err)
		}
	}
	if got := lib.collections(t); got != kids {
		t.Errorf("collections after the markers: %q", got)
	}
	fails("PUT bad./", put("bad./"), http.StatusBadRequest, s3.ErrCodeInvalidRequest, models.ErrCollectionNameEdge.Error())

	// The marker of an item or of its folder makes nothing (variant R), 200
	// where the CopyObject that follows can land; with no collection too.
	for _, k := range []string{kids + "/" + film + "/", kids + "/" + film + "/Subs/", "New/" + film + "/", "New/" + film + "/Subs/", kids + "/" + twin + "/"} {
		if err := put(k); err != nil {
			t.Errorf("PUT %s: %v", k, err)
		}
	}
	if got, c := lib.members(t, kids), lib.collections(t); got != "" || c != kids {
		t.Errorf("item markers added %q, collections %q", got, c)
	}
	for _, k := range []string{kids + "/Nope/", kids + "/" + film + "/Nope/", kids + "/" + film + "/notes.txt/", "New/Nope/"} {
		fails("PUT "+k, put(k), http.StatusForbidden, s3.ErrCodeAccessDenied, "")
	}

	// HEAD and GET of a folder: a 0-byte marker in this bucket, with the
	// slash; a miss without it and in any other bucket.
	for _, k := range []string{kids + "/", kids + "/" + film + "/"} {
		if k == kids+"/"+film+"/" {
			if _, err := copyObject("all/"+film+"/notes.txt", "collections", kids+"/"+film+"/notes.txt"); err != nil {
				t.Fatal(err)
			}
		}
		ho, err := cl.HeadObject(&awss3.HeadObjectInput{Bucket: b, Key: aws.String(k)})
		if err != nil || aws.Int64Value(ho.ContentLength) != 0 {
			t.Errorf("HEAD %s: %v, %v", k, ho, err)
		}
		g, err := cl.GetObject(&awss3.GetObjectInput{Bucket: b, Key: aws.String(k)})
		if err != nil {
			t.Errorf("GET %s: %v", k, err)
		} else if body, _ := io.ReadAll(g.Body); len(body) != 0 {
			t.Errorf("GET %s: %q", k, body)
		}
	}
	if err := del("collections", kids+"/"+film+"/notes.txt"); err != nil {
		t.Fatal(err)
	}
	for _, k := range [][2]string{{"collections", kids}, {"all", film + "/"}} {
		_, err := cl.HeadObject(&awss3.HeadObjectInput{Bucket: aws.String(k[0]), Key: aws.String(k[1])})
		fails("HEAD "+k[0]+"/"+k[1], err, http.StatusNotFound, "NotFound", "")
	}

	// PutObject with bytes: refused before a byte is read, counted.
	lib.read.Store(0)
	_, err = cl.PutObject(&awss3.PutObjectInput{Bucket: b, Key: aws.String(kids + "/" + film + "/movie.mkv"), Body: strings.NewReader("0123456789")})
	fails("PutObject with bytes", err, http.StatusForbidden, s3.ErrCodeAccessDenied, "copy an item")
	if n := lib.read.Load(); n != 0 {
		t.Errorf("PutObject with bytes: %d bytes read", n)
	}

	// CopyObject from all/ adds the item whole: 200, an ETag of 40 hex.
	served := st.served
	co, err := copyObject("all/"+film+"/movie.mkv", "collections", kids+"/"+film+"/movie.mkv")
	if err != nil || !etag40.MatchString(aws.StringValue(co.CopyObjectResult.ETag)) {
		t.Errorf("CopyObject: %v, %v", co, err)
	}
	if _, err := copyObject("all/"+film+"/Subs/en.srt", "collections", kids+"/"+film+"/Subs/en.srt"); err != nil {
		t.Errorf("CopyObject of a member: %v", err)
	}
	if got := lib.members(t, kids); got != film {
		t.Errorf("%s after CopyObject: %q", kids, got)
	}
	if st.served != served {
		t.Errorf("CopyObject read %d bytes of content", st.served-served)
	}
	// Into a collection that is not there: made.
	if _, err := copyObject("all/"+solo+"/solo.mkv", "collections", "Fresh/"+solo+"/solo.mkv"); err != nil {
		t.Errorf("CopyObject into a new collection: %v", err)
	}
	if got := lib.members(t, "Fresh"); got != solo {
		t.Errorf("Fresh: %q", got)
	}
	// The wrong destination: 400 with the key expected, and no collection.
	_, err = copyObject("all/"+film+"/movie.mkv", "collections", "Other/Wrong/movie.mkv")
	fails("CopyObject to a wrong key", err, http.StatusBadRequest, s3.ErrCodeInvalidRequest, "collections/Other/"+film+"/movie.mkv")
	_, err = copyObject("all/"+film+"/movie.mkv", "collections", "bad./"+film+"/movie.mkv")
	fails("CopyObject into a refused name", err, http.StatusBadRequest, s3.ErrCodeInvalidRequest, models.ErrCollectionNameEdge.Error())
	_, err = copyObject("all/"+twin+"/a.mkv", "collections", "Other/"+twin+"/a.mkv")
	fails("CopyObject of an ambiguous name", err, http.StatusForbidden, s3.ErrCodeAccessDenied, "ambiguous")
	_, err = copyObject("all/"+film+"/nope.mkv", "collections", "Other/"+film+"/nope.mkv")
	fails("CopyObject of no key", err, http.StatusNotFound, s3.ErrCodeNoSuchKey, "")
	if got := lib.collections(t); got != "Fresh,"+kids {
		t.Errorf("collections after the refused copies: %q", got)
	}
	// Anything else: 403, saying what copies.
	for _, c := range [][3]string{
		{"torrents/" + solo + ".torrent", "collections", kids + "/" + solo + ".torrent"},
		{"all/" + solo + "/solo.mkv", "all", "Copy/solo.mkv"},
		{"all/" + solo + "/solo.mkv", "movies", solo + "/solo.mkv"},
		{"all/" + solo + "/solo.mkv", "torrents", "x.torrent"},
		{"torrents/" + solo + ".torrent", "all", "x"},
	} {
		_, err := copyObject(c[0], c[1], c[2])
		fails("CopyObject "+c[0]+" to "+c[1]+"/"+c[2], err, http.StatusForbidden, s3.ErrCodeAccessDenied, "Nothing else copies")
	}
	// Between collections: adds; onto itself: 200, nothing changes.
	if _, err := copyObject("collections/"+kids+"/"+film+"/movie.mkv", "collections", "B/"+film+"/movie.mkv"); err != nil {
		t.Errorf("CopyObject between collections: %v", err)
	}
	if _, err := copyObject("collections/"+kids+"/"+film+"/movie.mkv", "collections", kids+"/"+film+"/movie.mkv"); err != nil {
		t.Errorf("CopyObject onto itself: %v", err)
	}
	if b, k := lib.members(t, "B"), lib.members(t, kids); b != film || k != film {
		t.Errorf("after the copies between collections: B %q, %s %q", b, kids, k)
	}
	// Inside torrents, a rename as before.
	if _, err := copyObject("torrents/"+solo+".torrent", "torrents", solo+" 2.torrent"); err != nil {
		t.Errorf("rename in torrents: %v", err)
	}
	if l, err := models.GetLibraryByName(context.Background(), lib.db, lib.uid, solo+" 2"); err != nil || l == nil || l.ResourceID != hSolo {
		t.Errorf("rename in torrents: %+v, %v", l, err)
	}

	// Listings: every collection with a delimiter, an empty one too; the
	// items; the files as in all/; nothing for a collection not there.
	if err := put("Empty/"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(list("", true), ","); got != "B/,Empty/,Fresh/,"+kids+"/" {
		t.Errorf("collections: %s", got)
	}
	if got := strings.Join(list(kids+"/", true), ","); got != kids+"/"+film+"/" {
		t.Errorf("%s: %s", kids, got)
	}
	if got := strings.Join(list(kids+"/"+film+"/", true), ","); got != kids+"/"+film+"/Subs/,"+kids+"/"+film+"/movie.mkv,"+kids+"/"+film+"/notes.txt" {
		t.Errorf("%s/%s: %s", kids, film, got)
	}
	if got := list("Nope/", true); len(got) != 0 {
		t.Errorf("a collection not there: %v", got)
	}
	// Recursively: the keys, no empty collection, no markers.
	rec := list("", false)
	if got := strings.Join(rec, ","); got != "B/"+film+"/Subs/en.srt,B/"+film+"/movie.mkv,B/"+film+"/notes.txt,Fresh/"+solo+"/solo.mkv,"+
		kids+"/"+film+"/Subs/en.srt,"+kids+"/"+film+"/movie.mkv,"+kids+"/"+film+"/notes.txt" {
		t.Errorf("recursive: %s", got)
	}
	// HEAD and GET of a key as in all/: GET follows the redirect to the
	// content.
	if ho, err := cl.HeadObject(&awss3.HeadObjectInput{Bucket: b, Key: aws.String("B/" + film + "/movie.mkv")}); err != nil || aws.Int64Value(ho.ContentLength) != 1000 {
		t.Errorf("HEAD of a key: %v, %v", ho, err)
	}
	if g, err := cl.GetObject(&awss3.GetObjectInput{Bucket: b, Key: aws.String("B/" + film + "/movie.mkv")}); err != nil {
		t.Errorf("GET of a key: %v", err)
	} else if body, _ := io.ReadAll(g.Body); len(body) != 1000 {
		t.Errorf("GET of a key: %d bytes", len(body))
	}

	// DeleteObject of any key of an item takes it out whole, and the
	// recursive listing (cached above) sees it at once.
	if err := del("collections", "B/"+film+"/Subs/en.srt"); err != nil {
		t.Errorf("DeleteObject: %v", err)
	}
	if got := lib.members(t, "B"); got != "" {
		t.Errorf("B after DeleteObject: %q", got)
	}
	if got := list("", false); len(got) != len(rec)-3 {
		t.Errorf("recursive after DeleteObject: %v", got)
	}
	// Again, a key not there, a collection not there: 204, nothing.
	for _, k := range []string{"B/" + film + "/Subs/en.srt", "B/" + film + "/movie.mkv", kids + "/" + film + "/nope.mkv", "Nope/x"} {
		if err := del("collections", k); err != nil {
			t.Errorf("DeleteObject %s: %v", k, err)
		}
	}
	if got := lib.members(t, kids); got != film {
		t.Errorf("%s after the deletes of keys not there: %q", kids, got)
	}
	// A folder with something in it, any bucket: 409, saying what to do
	// where something can be done; an empty collection's marker deletes it.
	for _, k := range [][3]string{{"collections", kids + "/", "delete the keys"}, {"collections", kids + "/" + film + "/", "delete the keys"}, {"all", film + "/", "read-only"}} {
		fails("DeleteObject "+k[0]+"/"+k[1], del(k[0], k[1]), http.StatusConflict, s3.ErrCodeConflict, k[2])
	}
	// A folder without its slash is no key, as for HEAD: 204, nothing.
	for _, k := range [][2]string{{"collections", "Empty"}, {"collections", "B"}, {"collections", kids + "/" + film}, {"collections", kids}, {"all", film}} {
		if err := del(k[0], k[1]); err != nil {
			t.Errorf("DeleteObject %s/%s: %v", k[0], k[1], err)
		}
	}
	if c, m := lib.collections(t), lib.members(t, kids); c != "B,Empty,Fresh,"+kids || m != film {
		t.Errorf("after the deletes without a slash: collections %q, %s %q", c, kids, m)
	}
	for _, k := range []string{"Empty/", "B/"} {
		if err := del("collections", k); err != nil {
			t.Errorf("DeleteObject %s: %v", k, err)
		}
	}
	if got := lib.collections(t); got != "Fresh,"+kids {
		t.Errorf("collections after the deletes: %q", got)
	}

	// Multipart, any request of it: 501 with the thresholds.
	_, err = cl.CreateMultipartUpload(&awss3.CreateMultipartUploadInput{Bucket: b, Key: aws.String(kids + "/" + film + "/movie.mkv")})
	fails("CreateMultipartUpload", err, http.StatusNotImplemented, s3.ErrCodeNotImplemented, "multipart_threshold = 1TB")
	_, err = cl.UploadPartCopy(&awss3.UploadPartCopyInput{Bucket: b, Key: aws.String("Fresh/" + solo + "/solo.mkv"), UploadId: aws.String("1"),
		PartNumber: aws.Int64(1), CopySource: aws.String((&url.URL{Path: "all/" + solo + "/solo.mkv"}).EscapedPath())})
	fails("UploadPartCopy", err, http.StatusNotImplemented, s3.ErrCodeNotImplemented, "copy_cutoff = 1T")
	// aws-cli's multipart copy asks for the source's tags first.
	_, err = cl.GetObjectTagging(&awss3.GetObjectTaggingInput{Bucket: aws.String("all"), Key: aws.String(film + "/movie.mkv")})
	fails("GetObjectTagging", err, http.StatusNotImplemented, s3.ErrCodeNotImplemented, "multipart_threshold = 1TB")

	// The 101st collection: 403 with the reason.
	n, err := lib.db.Model((*models.Collection)(nil)).Where("user_id = ?", lib.uid).Count()
	if err != nil {
		t.Fatal(err)
	}
	for i := n; i < models.CollectionLimit; i++ {
		if _, _, err := models.CreateCollection(context.Background(), lib.db, lib.uid, fmt.Sprintf("c%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	fails("PUT of the 101st", put("one more/"), http.StatusForbidden, s3.ErrCodeAccessDenied, models.ErrCollectionLimit.Error())
	_, err = copyObject("all/"+solo+"/solo.mkv", "collections", "one more/"+solo+"/solo.mkv")
	fails("CopyObject into the 101st", err, http.StatusForbidden, s3.ErrCodeAccessDenied, models.ErrCollectionLimit.Error())

	if got := lib.rows(t); got != rows {
		t.Errorf("library rows %d, were %d", got, rows)
	}
	after := s3Ops(t)
	for op, want := range map[string]float64{"create": 4, "add": 4, "remove": 2, "delete": 2, "put_denied": 1} {
		if got := after[op] - before[op]; got != want {
			t.Errorf("s3 %s counted %v, want %v", op, got, want)
		}
	}
}

func errorsAs(err error, target *awserr.RequestFailure) bool {
	if rf, ok := err.(awserr.RequestFailure); ok {
		*target = rf
		return true
	}
	return false
}
