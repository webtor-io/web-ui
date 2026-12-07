package thumbnail_test

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/thumbnail"
	"github.com/webtor-io/web-ui/services/thumbnail/thumbtest"
)

// linkID is the n-th link ID of the tests.
func linkID(n int) string { return fmt.Sprintf("a71016d62482%028x", n) }

// clipDuration is the clip's length content-prober reports, in seconds.
const clipDuration = 15

// linkSource stands in for rest-api and torrent-http-proxy around one link of
// a single video: rest-api says the link's kind, thp answers poster.jpg with
// poster and the video's ~cp with a probe of clipDuration.
type linkSource struct {
	srv   *httptest.Server
	rid   string
	mu    sync.Mutex
	paths []string
	query []string // of each poster.jpg request
}

func startLink(t *testing.T, rid, kind string, poster http.HandlerFunc) *linkSource {
	t.Helper()
	f := &linkSource{rid: rid}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.mu.Unlock()
		switch r.URL.Path {
		case "/resource/" + rid:
			_, _ = fmt.Fprintf(w, `{"id":%q,"link":{"kind":%q,"host":"example.org"}}`, rid, kind)
		case "/resource/" + rid + "/list":
			_, _ = fmt.Fprint(w, `{"items":[{"id":"v1","name":"Some name.mp4","path":"/Some name.mp4","type":"file","media_format":"video","size":1000}],"items_count":1}`)
		case "/resource/" + rid + "/export/v1":
			_, _ = fmt.Fprintf(w, `{"exports":{"download":{"url":%q}}}`, f.downloadURL())
		case "/link/" + rid + "/Some name.mp4~cp":
			_, _ = fmt.Fprintf(w, `{"format":{"duration":"%d.000000"},"streams":[{"codec_type":"video","width":320,"height":180}]}`, clipDuration)
		case "/link/" + rid + "/poster.jpg":
			f.mu.Lock()
			f.query = append(f.query, r.URL.RawQuery)
			f.mu.Unlock()
			poster(w, r)
		default:
			t.Errorf("unexpected %v %v", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *linkSource) downloadURL() string {
	return f.srv.URL + "/link/" + f.rid + "/Some%20name.mp4?api-key=k&download=true&token=t"
}

// requests are the requests whose path starts with prefix.
func (f *linkSource) requests(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ps []string
	for _, p := range f.paths {
		if strings.HasPrefix(p, prefix) {
			ps = append(ps, p)
		}
	}
	return ps
}

func (f *linkSource) generate(t *testing.T, pg *cs.PG) (*models.Thumbnail, *thumbtest.Store, error) {
	t.Helper()
	s3, store := thumbtest.Start(t)
	s := thumbtest.Service(t, s3, pg, (&privateTorrent{srv: f.srv}).api(t))
	th, err := s.Generate(context.Background(), nil, f.rid)
	return th, store, err
}

func serve(status int, body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if status == http.StatusFailedDependency {
			w.Header().Set("Retry-After", "30")
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}
}

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func objectKey(data []byte, format string) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:]) + "." + format
}

func TestPosterURL(t *testing.T) {
	rid := linkID(1)
	got, err := thumbnail.PosterURL("https://thp.test/link/"+rid+"/Some%20name.mp4?api-key=k&download=true&token=t", rid)
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://thp.test/link/" + rid + "/poster.jpg?api-key=k&token=t"; got != want {
		t.Errorf("posterURL = %q, want %q", got, want)
	}
	if _, err := thumbnail.PosterURL("https://thp.test/link/"+linkID(2)+"/a.mp4?token=t", rid); err == nil {
		t.Error("an address of another resource: no error")
	}
}

func TestClipFrameOffset(t *testing.T) {
	for _, c := range []struct{ d, want int }{{15, 3}, {0, 1}, {-1, 1}} {
		if got := thumbnail.ClipFrameOffset(c.d); got != c.want {
			t.Errorf("clipFrameOffset(%d) = %d, want %d", c.d, got, c.want)
		}
	}
	if got := thumbnail.ClipFrameOffset(7200); got > thumbnail.FFmpegMaxOffsetSec {
		t.Errorf("clipFrameOffset(7200) = %d, over %d", got, thumbnail.FFmpegMaxOffsetSec)
	}
}

// A direct link (not a clip) has no picture: its middle is read from its
// source. Generate says so after rest-api's word, reading nothing of it.
func TestGenerateSkipsDirectLinks(t *testing.T) {
	db := pgtest.Start(t)
	pg := pgtest.CS(t, db)
	runs := thumbnail.FakeFFmpeg(t, jpegOf(t))
	f := startLink(t, linkID(1), "direct", serve(http.StatusOK, jpegOf(t)))
	_, store, err := f.generate(t, pg)
	if !errors.Is(err, thumbnail.ErrNoSource) {
		t.Errorf("err = %v, want ErrNoSource", err)
	}
	if got := f.requests("/"); len(got) != 1 || got[0] != "/resource/"+f.rid {
		t.Errorf("requests %v, want only the lookup", got)
	}
	if len(*runs) != 0 || len(store.Keys("thumbs")) != 0 {
		t.Errorf("%d ffmpeg runs, objects %v; want none", len(*runs), store.Keys("thumbs"))
	}
}

// A clip's picture is its post's: thp's poster.jpg with the file's token,
// stored as it came, with no frame made.
func TestClipPoster(t *testing.T) {
	db := pgtest.Start(t)
	pg := pgtest.CS(t, db)
	for i, c := range []struct {
		name   string
		body   []byte
		format string
		w, h   int
	}{
		{"jpeg", jpegOf(t), "jpg", 8, 8},
		{"png", pngOf(t, 32, 18), "png", 32, 18},
	} {
		t.Run(c.name, func(t *testing.T) {
			runs := thumbnail.FakeFFmpeg(t, jpegOf(t))
			f := startLink(t, linkID(10+i), "clip", serve(http.StatusOK, c.body))
			th, store, err := f.generate(t, pg)
			if err != nil {
				t.Fatal(err)
			}
			if th.SourceKind != models.ThumbnailSourceClipPoster || th.Format != c.format || th.Width != c.w || th.Height != c.h {
				t.Errorf("thumbnail %+v, want the post's %s of %dx%d", th, c.format, c.w, c.h)
			}
			if keys := store.Keys("thumbs"); len(keys) != 1 || keys[0] != objectKey(c.body, c.format) {
				t.Errorf("objects %v, want the post's picture", keys)
			}
			if row, err := models.GetThumbnailByResourceID(context.Background(), db, f.rid); err != nil || row == nil || row.SourceKind != models.ThumbnailSourceClipPoster {
				t.Errorf("row %+v (%v), want the post's picture", row, err)
			}
			if len(*runs) != 0 {
				t.Errorf("%d ffmpeg runs, want none", len(*runs))
			}
			f.mu.Lock()
			q := f.query
			f.mu.Unlock()
			if len(q) != 1 || q[0] != "api-key=k&token=t" {
				t.Errorf("poster.jpg asked with %q, want the file's token and no download", q)
			}
		})
	}
}

// Without the post's picture -- none, not now, or not one we take -- the clip
// gets a frame a quarter in, after one try.
func TestClipPosterFallsBackToFrame(t *testing.T) {
	db := pgtest.Start(t)
	pg := pgtest.CS(t, db)
	var g bytes.Buffer
	if err := gif.Encode(&g, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	// A jpeg cut after its scan's marker and length: its header reads, its
	// pixels do not.
	jpg := jpegOf(t)
	truncated := jpg[:bytes.Index(jpg, []byte{0xff, 0xda})+4]
	if _, _, err := image.DecodeConfig(bytes.NewReader(truncated)); err != nil {
		t.Fatalf("the cut jpeg's header does not read: %v", err)
	}
	for i, c := range []struct {
		name   string
		poster http.HandlerFunc
	}{
		{"none", serve(http.StatusNotFound, nil)},
		{"not now", serve(http.StatusFailedDependency, nil)},
		{"not an image", serve(http.StatusOK, []byte("<html>no picture</html>"))},
		{"gif", serve(http.StatusOK, g.Bytes())},
		{"truncated", serve(http.StatusOK, truncated)},
	} {
		t.Run(c.name, func(t *testing.T) {
			frame := pngOf(t, 16, 9)
			runs := thumbnail.FakeFFmpeg(t, frame)
			f := startLink(t, linkID(20+i), "clip", c.poster)
			th, store, err := f.generate(t, pg)
			if err != nil {
				t.Fatal(err)
			}
			want := thumbnail.ClipFrameOffset(clipDuration)
			if th.SourceKind != models.ThumbnailSourceFFmpegFrame || th.OffsetSec != want {
				t.Errorf("thumbnail %+v, want a frame at %d s", th, want)
			}
			if keys := store.Keys("thumbs"); len(keys) != 1 || keys[0] != objectKey(frame, "jpg") {
				t.Errorf("objects %v, want the frame", keys)
			}
			if n := len(f.requests("/link/" + f.rid + "/poster.jpg")); n != 1 {
				t.Errorf("%d poster.jpg requests, want 1", n)
			}
			if len(*runs) != 1 || !strings.Contains(strings.Join((*runs)[0], " "), fmt.Sprintf("-ss %d -i %s ", want, f.downloadURL())) {
				t.Errorf("ffmpeg runs %q, want one at %d s of the file", *runs, want)
			}
		})
	}
}

// A picture that passes its signature but is huge in pixels (a pixel bomb)
// is not taken: decoding it is what the frame's limit is there to spare.
func TestClipPosterTooManyPixels(t *testing.T) {
	db := pgtest.Start(t)
	pg := pgtest.CS(t, db)
	bomb := pngOf(t, 4097, 2160)
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(bomb)); err != nil || cfg.Width*cfg.Height <= thumbnail.MaxFramePixels {
		t.Fatalf("the picture is not over the limit: %+v %v", cfg, err)
	}
	runs := thumbnail.FakeFFmpeg(t, jpegOf(t))
	f := startLink(t, linkID(30), "clip", serve(http.StatusOK, bomb))
	th, _, err := f.generate(t, pg)
	if err != nil {
		t.Fatal(err)
	}
	if th.SourceKind != models.ThumbnailSourceFFmpegFrame || len(*runs) != 1 {
		t.Errorf("thumbnail %+v after %d ffmpeg runs, want a frame", th, len(*runs))
	}
}
