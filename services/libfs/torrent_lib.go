package libfs

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	services "github.com/webtor-io/common-services"
	ra "github.com/webtor-io/rest-api/services"
	j "github.com/webtor-io/web-ui/jobs"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/private_torrent"
	"github.com/webtor-io/web-ui/services/vfs"
)

type TorrentLibraryDirectory struct {
	*BaseDirectory
	pg   *services.PG
	api  *api.Api
	jobs *j.Jobs
	// source names the protocol that mounted the tree, for the
	// private-torrent count (services/private_torrent).
	source string
}

func (s *TorrentLibraryDirectory) Open(ctx context.Context, name string) (io.ReadCloser, *url.URL, error) {
	l, err := s.getLibraryByName(ctx, torrentToName(name))
	if err != nil {
		return nil, nil, err
	}
	if l == nil {
		return nil, nil, vfs.NewHTTPError(404, errors.New("file not found"))
	}
	return s.readTorrent(ctx, l)

}

func (s *TorrentLibraryDirectory) Stat(ctx context.Context, name string) (*vfs.FileInfo, error) {
	l, err := s.getLibraryByName(ctx, torrentToName(name))
	if err != nil {
		return nil, err
	}
	if l == nil {
		return nil, vfs.NewHTTPError(404, errors.New("file not found"))
	}
	fi := s.libraryToFileInfo(l)
	return &fi, nil
}

func (s *TorrentLibraryDirectory) ReadDir(ctx context.Context, name string, recursive bool) ([]vfs.FileInfo, error) {
	ls, err := s.getLibraryList(ctx)
	if err != nil {
		return nil, err
	}
	fi := make([]vfs.FileInfo, len(ls))
	for i, v := range ls {
		fi[i] = s.libraryToFileInfo(v)
	}
	return fi, nil
}

func (s *TorrentLibraryDirectory) Create(ctx context.Context, name string, body io.ReadCloser, opts *vfs.CreateOptions) (*vfs.FileInfo, bool, error) {
	if !strings.HasSuffix(name, ".torrent") {
		return nil, false, vfs.NewHTTPError(400, errors.New("bad request"))
	}

	t, err := io.ReadAll(io.LimitReader(body, api.MaxTorrentSize+1))
	if err != nil {
		return nil, false, err
	}
	if len(t) > api.MaxTorrentSize {
		return nil, false, vfs.NewHTTPError(http.StatusRequestEntityTooLarge, errors.New("too large for a torrent"))
	}
	resp, info, err := s.storeTorrentToAPI(ctx, t)
	if err != nil {
		return nil, false, err
	}
	// Record the size of what GET serves, not of the upload: the store keeps
	// its own record (merged announce lists). Still a snapshot — the store can
	// merge more later, and GET takes its length from the bytes, so the
	// upload's size is a fine fallback. A private torrent's .torrent is served
	// to no user: asking would only be refused, so its row takes the upload's.
	size := int64(len(t))
	if wcc, err := getWebContext(ctx); err == nil && !resp.Private {
		if served, err := s.api.GetTorrentCached(ctx, wcc.ApiClaims, resp.ID); err == nil {
			size = int64(len(served))
		} else {
			log.WithError(err).WithField("resource_id", resp.ID).Warn("failed to read stored torrent size, using upload size")
		}
	}
	l, err := s.storeToLibrary(ctx, resp.ID, info, torrentToName(name), size)
	if err != nil {
		return nil, false, err
	}

	fi := s.libraryToFileInfoNew(l, size)
	return &fi, true, nil
}

func (s *TorrentLibraryDirectory) RemoveAll(ctx context.Context, name string, opts *vfs.RemoveAllOptions) error {
	l, err := s.getLibraryByName(ctx, torrentToName(name))
	if err != nil {
		return err
	}
	if l == nil {
		return vfs.NewHTTPError(404, errors.New("file not found"))
	}
	return s.removeFromLibrary(ctx, l)
}

// Move renames a .torrent inside torrents/: dest is a name there, not a
// path (a nested one was cut to its base name, and the row renamed whatever
// the destination), and not the name of another row (two rows of one name,
// one of them out of reach by it).
func (s *TorrentLibraryDirectory) Move(ctx context.Context, name, dest string, options *vfs.MoveOptions) (bool, error) {
	to := torrentToName(dest)
	if to == "" || strings.Contains(to, "/") {
		return false, vfs.HTTPErrorf(403, "a .torrent is renamed inside torrents/ only")
	}
	ls, err := s.getLibraryByName(ctx, torrentToName(name))
	if err != nil {
		return false, err
	}
	if ls == nil {
		return false, vfs.NewHTTPError(404, errors.New("file not found"))
	}
	other, err := s.getLibraryByName(ctx, to)
	if err != nil {
		return false, err
	}
	// ponytail: check, then update, no lock and no unique (user_id, name):
	// two renames onto one free name at once both pass. Nothing else keeps
	// names unique either (an add of a torrent of a taken name, the API's
	// rename), so a lock here alone buys nothing; a per-user
	// models.AdvisoryXactLock around every writer of library.name when
	// names are to be unique.
	if other != nil && other.ResourceID != ls.ResourceID {
		return false, vfs.HTTPErrorf(412, "%s.torrent exists", to)
	}
	ls.Name = to
	err = s.updateLibraryName(ctx, ls)
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *TorrentLibraryDirectory) storeToLibrary(ctx context.Context, resourceID string, info *metainfo.Info, name string, torrentSize int64) (*models.Library, error) {
	wcc, err := getWebContext(ctx)
	if err != nil {
		return nil, err
	}
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("db is nil")
	}
	l, err := models.AddTorrentToLibrary(ctx, db, wcc.User.ID, resourceID, info, name, torrentSize)
	if err != nil {
		return nil, err
	}
	_, _ = s.jobs.Enrich(wcc, resourceID)
	return l, nil
}

func (s *TorrentLibraryDirectory) storeTorrentToAPI(ctx context.Context, t []byte) (*ra.ResourceResponse, *metainfo.Info, error) {
	wcc, err := getWebContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	b := io.NopCloser(bytes.NewReader(t))
	mi, err := metainfo.Load(b)
	if err != nil {
		return nil, nil, err
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return nil, nil, err
	}
	private_torrent.LogUpload(t, wcc.User, s.source)
	resp, err := s.api.StoreResource(ctx, wcc.ApiClaims, t)
	if err != nil {
		return nil, nil, err
	}
	return resp, &info, nil
}

func (s *TorrentLibraryDirectory) readTorrent(ctx context.Context, l *models.Library) (io.ReadCloser, *url.URL, error) {
	wcc, err := getWebContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	resp, err := s.api.GetTorrentCached(ctx, wcc.ApiClaims, l.Torrent.ResourceID)
	if err != nil {
		return nil, nil, err
	}
	return torrentBody{bytes.NewReader(resp)}, nil, nil
}

// torrentBody keeps the .torrent bytes seekable, so the webdav handler serves
// them through http.ServeContent, which takes Content-Length from the bytes.
// io.NopCloser hid Seek and the handler declared the stored torrent_size_bytes
// instead — recorded at upload, while rest-api serves torrent-store's current
// record (merged announce lists grow it, private torrents served without
// trackers shrink it) — and the response broke off short of that length
// either way (net/http rejects a write past it whole).
type torrentBody struct{ *bytes.Reader }

func (torrentBody) Close() error { return nil }

func (s *TorrentLibraryDirectory) removeFromLibrary(ctx context.Context, l *models.Library) error {
	db := s.pg.Get()
	if db == nil {
		return errors.New("db is nil")
	}
	wcc, err := getWebContext(ctx)
	if err != nil {
		return err
	}
	return models.RemoveFromLibrary(ctx, db, wcc.User.ID, l.Torrent.ResourceID)
}

func (s *TorrentLibraryDirectory) updateLibraryName(ctx context.Context, l *models.Library) error {
	db := s.pg.Get()
	if db == nil {
		return errors.New("db is nil")
	}
	return models.UpdateLibraryName(ctx, db, l)
}

func (s *TorrentLibraryDirectory) getLibraryList(ctx context.Context) ([]*models.Library, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("db is nil")
	}
	wcc, err := getWebContext(ctx)
	if err != nil {
		return nil, err
	}
	return models.GetLibraryTorrentsList(ctx, db, wcc.User.ID, models.SortTypeName, models.LibraryTorrents)
}

func (s *TorrentLibraryDirectory) getLibraryByName(ctx context.Context, name string) (*models.Library, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("db is nil")
	}
	wcc, err := getWebContext(ctx)
	if err != nil {
		return nil, err
	}
	return models.GetLibraryByName(ctx, db, wcc.User.ID, name)
}

var _ vfs.FileSystem = (*TorrentLibraryDirectory)(nil)

func torrentToName(path string) string {
	return strings.TrimSuffix(strings.TrimPrefix(path, "/"), ".torrent")
}

func (s *TorrentLibraryDirectory) libraryToFileInfo(l *models.Library) vfs.FileInfo {
	return vfs.FileInfo{
		Path:     l.Name + ".torrent",
		ModTime:  l.CreatedAt,
		MIMEType: "application/x-bittorrent",
		Size:     l.Torrent.TorrentSizeBytes,
	}
}

func (s *TorrentLibraryDirectory) libraryToFileInfoNew(l *models.Library, size int64) vfs.FileInfo {
	return vfs.FileInfo{
		Path:     l.Name + ".torrent",
		ModTime:  l.CreatedAt,
		MIMEType: "application/x-bittorrent",
		Size:     size,
	}
}
