package j

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/web"
)

// A link's load makes its picture before the redirect, so the page opened
// next does not show (and the edge does not keep) a 404 poster: it waits for
// it clipPosterWait at most, and the picture goes on in the background with
// its own two minutes. A torrent's load does not.
func TestLoadWaitsForClipPoster(t *testing.T) {
	const linkID = "a71016d624820123456789abcdef0123456789ab"
	const torrent = "0123456789abcdef0123456789abcdef01234567"
	defer func(w time.Duration) { clipPosterWait = w }(clipPosterWait)
	clipPosterWait = 500 * time.Millisecond

	type call struct {
		id     string
		claims *api.Claims
		ctx    context.Context
	}
	load := func(id string, gen func(ctx context.Context) error) (time.Duration, chan call) {
		t.Helper()
		st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
		jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"id":"` + id + `","name":"A post.mp4","link":{"kind":"clip","host":"video.example.org"}}`))
		}), st)()
		calls := make(chan call, 1)
		jobs.poster = func(ctx context.Context, c *api.Claims, rID string) (*models.Thumbnail, error) {
			calls <- call{rID, c, ctx}
			return nil, gen(ctx)
		}
		wc := &web.Context{Lang: "en", ApiClaims: &api.Claims{Uid: "u1"}}
		start := time.Now()
		if _, _, err := jobs.Load(context.Background(), wc, &scripts.LoadArgs{Query: "https://example.org/p/1", Link: true, Source: "site"}); err != nil {
			t.Fatal(err)
		}
		lid := st.waitClosed(t, id)
		took := time.Since(start)
		if !hasItem(st.log(lid), func(i job.LogItem) bool { return i.Level == job.Redirect && i.Location == "/"+id }) {
			t.Errorf("%s: no redirect: %+v", id, st.log(lid))
		}
		select {
		case c := <-calls:
			if c.claims != wc.ApiClaims {
				t.Errorf("the picture is made with claims %+v, want the visitor's", c.claims)
			}
			calls <- c
		default:
		}
		return took, calls
	}

	// A slow picture: the redirect comes at clipPosterWait, not later, and
	// the picture is still being made, with its own budget.
	release := make(chan struct{})
	defer close(release)
	took, calls := load(linkID, func(ctx context.Context) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return ctx.Err()
	})
	if took < clipPosterWait || took > clipPosterWait+2*time.Second {
		t.Errorf("slow picture: the redirect came after %v, want about %v", took, clipPosterWait)
	}
	select {
	case c := <-calls:
		if c.id != linkID {
			t.Errorf("the picture of %s, want %s", c.id, linkID)
		}
		if c.ctx.Err() != nil {
			t.Error("the picture's making ended with the job's wait")
		}
		if dl, ok := c.ctx.Deadline(); !ok || time.Until(dl) < time.Minute || time.Until(dl) > 2*time.Minute {
			t.Errorf("the picture's budget ends at %v, want about two minutes", dl)
		}
	default:
		t.Fatal("a link's load made no picture")
	}

	// A quick picture: the redirect does not wait out clipPosterWait.
	clipPosterWait = 3 * time.Second
	if took, calls := load(linkID, func(context.Context) error { return nil }); took >= time.Second || len(calls) != 1 {
		t.Errorf("quick picture: the redirect came after %v (%d pictures), want at once", took, len(calls))
	}

	// A torrent: no picture asked for.
	if _, calls := load(torrent, func(context.Context) error { return nil }); len(calls) != 0 {
		t.Error("a torrent's load made a picture")
	}
}
