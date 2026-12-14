package webdav

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/webtor-io/web-ui/services/libfs"
	"github.com/webtor-io/web-ui/services/vfs"
	webdav "github.com/webtor-io/web-ui/services/webdav"
)

// destFS records the Destination the tree below the prefix gets.
type destFS struct {
	libfs.BaseDirectory
	dest string
}

func (f *destFS) Copy(_ context.Context, _, dest string, _ *vfs.CopyOptions) (bool, error) {
	f.dest = dest
	return true, nil
}

func (f *destFS) Move(_ context.Context, _, dest string, _ *vfs.MoveOptions) (bool, error) {
	f.dest = dest
	return true, nil
}

// A COPY or MOVE reaches the tree with the alias stripped from its
// Destination too; a Destination without the separator is the client's
// error (400, was a 500), one under another WebDAV address is refused: it
// would act on two accounts at once.
func TestPrefixStripsDestination(t *testing.T) {
	for _, method := range []string{"COPY", "MOVE"} {
		for dest, want := range map[string]int{
			"http://example.com/s/mine/webdav/collections/A/X/": http.StatusCreated,
			"/s/mine/webdav/collections/A/X/":                   http.StatusCreated,
			"http://example.com/s/other/webdav/torrents/x":      http.StatusForbidden,
			"http://example.com/elsewhere/x":                    http.StatusBadRequest,
		} {
			inner := &destFS{}
			h := &webdav.Handler{FileSystem: &PrefixDirectory{Separator: "webdav", Inner: inner}}
			r := httptest.NewRequest(method, "/s/mine/webdav/all/X/", nil)
			r.Header.Set("Destination", dest)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != want {
				t.Errorf("%s to %s: %d %q, want %d", method, dest, w.Code, w.Body.String(), want)
			}
			if want == http.StatusCreated && inner.dest != "/collections/A/X/" {
				t.Errorf("%s to %s: the tree got %q", method, dest, inner.dest)
			}
			if want != http.StatusCreated && inner.dest != "" {
				t.Errorf("%s to %s reached the tree", method, dest)
			}
		}
	}
}
