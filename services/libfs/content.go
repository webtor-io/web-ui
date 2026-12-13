package libfs

import (
	"context"
	"io"
	"net/url"
	"strings"

	"github.com/pkg/errors"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/vfs"
)

type ContentDirectory struct {
	BaseDirectory
	*TorrentDirectory
	Library
	pg *cs.PG
}

func (s *ContentDirectory) Open(ctx context.Context, path string) (io.ReadCloser, *url.URL, error) {
	lr, err := s.getContentItem(ctx, path)
	if err != nil {
		return nil, nil, err
	}
	if lr == nil {
		return nil, nil, vfs.NewHTTPError(404, errors.New("file not found"))
	}
	return s.TorrentDirectory.Open(ctx, lr.Item.Torrent, lr.NewPath)
}

func (s *ContentDirectory) Stat(ctx context.Context, path string) (*vfs.FileInfo, error) {
	lr, err := s.getContentItem(ctx, path)
	if err != nil {
		return nil, err
	}
	if lr == nil {
		return nil, vfs.NewHTTPError(404, errors.New("file not found"))
	}
	if isRoot(lr.NewPath) {
		return &vfs.FileInfo{
			Path:    lr.Item.Torrent.Name + "/",
			ModTime: lr.Item.Torrent.CreatedAt,
			IsDir:   true,
		}, nil
	}
	fi, err := s.TorrentDirectory.Stat(ctx, lr.Item.Torrent, lr.NewPath)
	if err != nil {
		return nil, err
	}
	return AddPrefix(fi, lr.Root), nil
}

func (s *ContentDirectory) ReadDir(ctx context.Context, path string, recursive bool) ([]vfs.FileInfo, error) {
	if isRoot(path) {
		ls, err := s.getContentWithContext(ctx)
		if err != nil {
			return nil, err
		}
		var fis = make([]vfs.FileInfo, len(ls))
		for i, v := range ls {
			fis[i] = s.libraryToFileInfo(v)
		}
		return fis, nil
	}
	lr, err := s.getContentItem(ctx, path)
	if err != nil {
		return nil, err
	}
	if lr == nil {
		return nil, vfs.NewHTTPError(404, errors.New("file not found"))
	}
	fis, err := s.TorrentDirectory.ReadDir(ctx, lr.Item.Torrent, lr.NewPath, recursive)
	if err != nil {
		return nil, err
	}
	return AddPrefixes(fis, lr.Root), nil
}

func (s *ContentDirectory) getContentWithContext(ctx context.Context) ([]*models.Library, error) {
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("db is nil")
	}
	wcc, err := getWebContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.GetContent(ctx, db, wcc.User.ID)
}

func (s *ContentDirectory) getContentItem(ctx context.Context, path string) (*ContentItemResponse, error) {
	parts := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 2)
	name := parts[0]
	db := s.pg.Get()
	if db == nil {
		return nil, errors.New("db is nil")
	}
	wcc, err := getWebContext(ctx)
	if err != nil {
		return nil, err
	}
	l, err := models.GetLibraryByTorrentName(ctx, db, wcc.User.ID, name)
	if err != nil {
		return nil, err
	}
	if l == nil {
		return nil, nil
	}
	np := strings.TrimPrefix(path, "/"+l.Torrent.Name)
	return &ContentItemResponse{
		Item:    l,
		NewPath: np,
		Root:    "/" + name + "/",
	}, nil
}

// byName lists the rows of this root named name, NFC and case aside, as
// collections/ compares (§4.3); a pack listed once per movie in movies/
// counts once. With orSuffixed a row matches by its suffixed name (§4.3)
// too: a collection may name an item so.
//
// ponytail: loads the whole root for one name, per COPY (one per file) and
// per MKCOL: ~11 µs a library row on a local database, so a COPY took 18 ms
// at 1000 rows, 57 ms at 5000, 211 ms at 20000 (2026-12-13). A query by
// name per root (NFC and case in SQL, the suffixed form too) when large
// libraries copy into collections.
func (s *ContentDirectory) byName(ctx context.Context, name string, orSuffixed bool) ([]*models.Library, error) {
	ls, err := s.getContentWithContext(ctx)
	if err != nil {
		return nil, err
	}
	key := itemKey(name)
	seen := map[string]bool{}
	var rows []*models.Library
	for _, l := range ls {
		if l.Torrent == nil || seen[l.ResourceID] {
			continue
		}
		if itemKey(l.Torrent.Name) != key && (!orSuffixed || itemKey(suffixed(l)) != key) {
			continue
		}
		seen[l.ResourceID] = true
		rows = append(rows, l)
	}
	return rows, nil
}

// one is the row of this root named name, for adding it to a collection by
// that name: none is a 404, two or more a 403 -- the name cannot say which
// is meant (models.GetLibraryByTorrentName would take either).
func (s *ContentDirectory) one(ctx context.Context, name string) (*models.Library, error) {
	rows, err := s.byName(ctx, name, false)
	if err != nil {
		return nil, err
	}
	switch len(rows) {
	case 0:
		return nil, vfs.NewHTTPError(404, errors.New("file not found"))
	case 1:
		return rows[0], nil
	}
	return nil, vfs.HTTPErrorf(403, "%d items of your library are named %q: the name is ambiguous, add the one you mean on the site", len(rows), name)
}

func (s *ContentDirectory) sourceItem(ctx context.Context, path string) (*models.Library, string, error) {
	segs, err := segments(path)
	if err != nil {
		return nil, "", err
	}
	if len(segs) == 0 {
		return nil, "", vfs.HTTPErrorf(403, "a whole root cannot be copied: copy its items")
	}
	row, err := s.one(ctx, segs[0])
	if err != nil {
		return nil, "", err
	}
	rest := ""
	if len(segs) > 1 {
		rest = "/" + strings.Join(segs[1:], "/")
	}
	return row, rest, nil
}

type ContentItemResponse struct {
	Item    *models.Library
	NewPath string
	Root    string
}

func (s *ContentDirectory) libraryToFileInfo(l *models.Library) vfs.FileInfo {
	return vfs.FileInfo{
		Path:    l.Torrent.Name + "/",
		ModTime: l.Torrent.CreatedAt,
		IsDir:   true,
	}
}

var _ vfs.FileSystem = (*ContentDirectory)(nil)
