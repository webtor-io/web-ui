package webdav

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/pkg/errors"
	"github.com/webtor-io/web-ui/services/libfs"
	"github.com/webtor-io/web-ui/services/vfs"
)

type PrefixDirectory struct {
	libfs.BaseDirectory
	Separator string
	Inner     vfs.FileSystem
}

func (s *PrefixDirectory) Open(ctx context.Context, path string) (io.ReadCloser, *url.URL, error) {
	_, newPath, err := s.splitPath(path)
	if err != nil {
		return nil, nil, err
	}
	return s.Inner.Open(ctx, newPath)
}

func (s *PrefixDirectory) ReadDir(ctx context.Context, path string, recursive bool) ([]vfs.FileInfo, error) {
	prefix, newPath, err := s.splitPath(path)
	if err != nil {
		return nil, err
	}
	fis, err := s.Inner.ReadDir(ctx, newPath, recursive)
	if err != nil {
		return nil, err
	}
	return libfs.AddPrefixes(fis, prefix), nil
}

func (s *PrefixDirectory) Stat(ctx context.Context, path string) (*vfs.FileInfo, error) {
	prefix, newPath, err := s.splitPath(path)
	if err != nil {
		return nil, err
	}
	fi, err := s.Inner.Stat(ctx, newPath)
	if err != nil {
		return nil, err
	}
	return libfs.AddPrefix(fi, prefix), nil
}

func (s *PrefixDirectory) RemoveAll(ctx context.Context, path string, opts *vfs.RemoveAllOptions) error {
	_, newPath, err := s.splitPath(path)
	if err != nil {
		return err
	}
	return s.Inner.RemoveAll(ctx, newPath, opts)
}

func (s *PrefixDirectory) Create(ctx context.Context, path string, body io.ReadCloser, opts *vfs.CreateOptions) (*vfs.FileInfo, bool, error) {
	prefix, newPath, err := s.splitPath(path)
	if err != nil {
		return nil, false, err
	}
	fi, ok, err := s.Inner.Create(ctx, newPath, body, opts)
	if err != nil {
		return nil, false, err
	}
	return libfs.AddPrefix(fi, prefix), ok, nil
}

func (s *PrefixDirectory) Mkdir(ctx context.Context, path string) error {
	_, newPath, err := s.splitPath(path)
	if err != nil {
		return err
	}
	return s.Inner.Mkdir(ctx, newPath)
}

func (s *PrefixDirectory) Copy(ctx context.Context, path, dest string, options *vfs.CopyOptions) (bool, error) {
	newPath, newDest, err := s.splitPair(path, dest)
	if err != nil {
		return false, err
	}
	return s.Inner.Copy(ctx, newPath, newDest, options)
}

func (s *PrefixDirectory) Move(ctx context.Context, path, dest string, options *vfs.MoveOptions) (bool, error) {
	newPath, newDest, err := s.splitPair(path, dest)
	if err != nil {
		return false, err
	}
	return s.Inner.Move(ctx, newPath, newDest, options)
}

// splitPair strips the alias from a COPY or MOVE's path and its
// Destination: the tree below sees both from its own root. A Destination
// under another WebDAV address (someone else's, or an old one of the user)
// is refused: the request would act on two accounts at once.
func (s *PrefixDirectory) splitPair(path, dest string) (string, string, error) {
	prefix, newPath, err := s.splitPath(path)
	if err != nil {
		return "", "", err
	}
	destPrefix, newDest, err := s.splitPath(dest)
	if err != nil {
		return "", "", err
	}
	if destPrefix != prefix {
		return "", "", vfs.HTTPErrorf(http.StatusForbidden, "the Destination is under another WebDAV address")
	}
	return newPath, newDest, nil
}

func (s *PrefixDirectory) splitPath(path string) (string, string, error) {
	if strings.Contains(path, s.Separator) == false {
		return "", "", vfs.NewHTTPError(http.StatusBadRequest, errors.New("the path is not under a WebDAV address"))
	}
	path = strings.TrimPrefix(path, s.Separator)
	parts := strings.SplitN(path, s.Separator, 2)
	prefix := parts[0] + s.Separator
	newPath := parts[1]
	return prefix, newPath, nil
}

var _ vfs.FileSystem = (*PrefixDirectory)(nil)
