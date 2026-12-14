package libfs

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/pkg/errors"
	"github.com/webtor-io/web-ui/services/vfs"
)

type RootDirectory struct {
	BaseDirectory
	Children map[string]vfs.FileSystem
}

func (s *RootDirectory) Open(ctx context.Context, path string) (io.ReadCloser, *url.URL, error) {
	c := s.getChild(path)
	if c == nil {
		return nil, nil, vfs.NewHTTPError(404, errors.New("file not found"))
	}
	if c.Root == path {
		return nil, nil, vfs.NewHTTPError(403, errors.New("operation not permitted"))
	}
	return c.Child.Open(ctx, c.NewPath)
}

func (s *RootDirectory) ReadDir(ctx context.Context, path string, recursive bool) ([]vfs.FileInfo, error) {
	if isRoot(path) {
		names := make([]string, 0, len(s.Children))
		for k := range s.Children {
			names = append(names, k)
		}
		sort.Strings(names)
		dirs := make([]vfs.FileInfo, len(names))
		for i, k := range names {
			dirs[i] = newDirectoryFileInfo(k)
		}
		return dirs, nil
	}
	c := s.getChild(path)
	if c == nil {
		return nil, vfs.NewHTTPError(404, errors.New("file not found"))
	}
	fis, err := c.Child.ReadDir(ctx, c.NewPath, recursive)
	if err != nil {
		return nil, err
	}
	return AddPrefixes(fis, c.Root), nil
}

func (s *RootDirectory) Stat(ctx context.Context, path string) (*vfs.FileInfo, error) {
	if isRoot(path) {
		fi := newDirectoryFileInfo("/")
		return &fi, nil
	}
	c := s.getChild(path)
	if c == nil {
		return nil, vfs.NewHTTPError(404, errors.New("file not found"))
	}
	if c.Root == path {
		fi := newDirectoryFileInfo(c.Name)
		return &fi, nil
	}
	fi, err := c.Child.Stat(ctx, c.NewPath)
	if err != nil {
		return nil, err
	}
	return AddPrefix(fi, c.Root), nil
}

func (s *RootDirectory) RemoveAll(ctx context.Context, path string, opts *vfs.RemoveAllOptions) error {
	if isRoot(path) {
		return vfs.NewHTTPError(403, errors.New("operation not permitted"))
	}
	c := s.getChild(path)
	if c == nil {
		return vfs.NewHTTPError(404, errors.New("file not found"))
	}
	if c.Root == path {
		return vfs.NewHTTPError(403, errors.New("operation not permitted"))
	}
	return c.Child.RemoveAll(ctx, c.NewPath, opts)
}
func (s *RootDirectory) Create(ctx context.Context, path string, body io.ReadCloser, opts *vfs.CreateOptions) (*vfs.FileInfo, bool, error) {
	c := s.getChild(path)
	if c == nil {
		return nil, false, vfs.NewHTTPError(403, errors.New("operation not permitted"))
	}
	if c.Root == path {
		return nil, false, vfs.NewHTTPError(403, errors.New("operation not permitted"))
	}
	fi, ok, err := c.Child.Create(ctx, c.NewPath, body, opts)
	if err != nil {
		return nil, false, err
	}
	return AddPrefix(fi, c.Root), ok, nil
}

func (s *RootDirectory) Mkdir(ctx context.Context, path string) error {
	c := s.getChild(path)
	if c == nil {
		return vfs.NewHTTPError(403, errors.New("operation not permitted"))
	}
	if c.Root == path {
		return vfs.HTTPErrorf(http.StatusMethodNotAllowed, "%s exists", c.Root)
	}
	return c.Child.Mkdir(ctx, c.NewPath)
}

// errCopyMove is every COPY and MOVE outside the matrix of design §5.2: a
// whole root or collection, out of collections/, into all|movies|series, out
// of torrents/.
var errCopyMove = vfs.HTTPErrorf(http.StatusForbidden, "COPY and MOVE go from all/, movies/, series/ or a collection into collections/<collection>/<item>, or rename inside torrents/ or collections/")

// pair routes a COPY or MOVE to the roots of its source and of its
// destination, neither a root itself.
func (s *RootDirectory) pair(path, dest string) (*ChildResponse, *ChildResponse, error) {
	src := s.getChild(path)
	if src == nil {
		return nil, nil, vfs.NewHTTPError(404, errors.New("file not found"))
	}
	dst := s.getChild(dest)
	if src.Root == path || dst == nil || dst.Root == dest {
		return nil, nil, errCopyMove
	}
	return src, dst, nil
}

// Copy adds an item to a collection: from all|movies|series or from another
// collection. Nothing else copies.
func (s *RootDirectory) Copy(ctx context.Context, path, dest string, options *vfs.CopyOptions) (bool, error) {
	src, dst, err := s.pair(path, dest)
	if err != nil {
		return false, err
	}
	if cd, ok := dst.Child.(*CollectionsDirectory); ok {
		if from, ok := src.Child.(itemSource); ok {
			return cd.add(ctx, from, src.NewPath, dst.NewPath, options != nil && options.NoOverwrite, options != nil && options.MakeCollection)
		}
	}
	return false, errCopyMove
}

// Move renames inside torrents/ and inside collections/, and adds to a
// collection from all|movies|series, the source staying where it is (owner's
// decision of 2026-12-12, design §10.10).
func (s *RootDirectory) Move(ctx context.Context, path, dest string, options *vfs.MoveOptions) (bool, error) {
	src, dst, err := s.pair(path, dest)
	if err != nil {
		return false, err
	}
	if src.Name == dst.Name && (src.Name == RootTorrents || src.Name == RootCollections) {
		return src.Child.Move(ctx, src.NewPath, dst.NewPath, options)
	}
	if cd, ok := dst.Child.(*CollectionsDirectory); ok {
		if from, ok := src.Child.(*ContentDirectory); ok {
			return cd.add(ctx, from, src.NewPath, dst.NewPath, options != nil && options.NoOverwrite, false)
		}
	}
	return false, errCopyMove
}

type ChildResponse struct {
	Child   vfs.FileSystem
	Name    string // the root's: RootAll, …
	NewPath string // the path inside the root, from its "/"
	Root    string // "/<Name>/"
}

func (s *RootDirectory) getChild(path string) *ChildResponse {
	for name, d := range s.Children {
		cr := "/" + name + "/"
		if strings.HasPrefix(path, cr) {
			return &ChildResponse{
				Child:   d,
				Name:    name,
				NewPath: strings.TrimPrefix(path, "/"+name),
				Root:    cr,
			}
		}
	}
	return nil
}
