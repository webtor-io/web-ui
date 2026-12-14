package libfs

import (
	"context"
	"io"
	"net/http"
	"net/url"

	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/services/vfs"
)

type DebugDirectory struct {
	BaseDirectory
	Debug bool
	Inner vfs.FileSystem
}

func (s *DebugDirectory) Open(ctx context.Context, path string) (io.ReadCloser, *url.URL, error) {
	ic, u, err := s.Inner.Open(ctx, path)
	if err != nil {
		logFailure(err, "open", log.Fields{"path": path})
		return nil, nil, err
	}
	log.WithField("path", path).Info("open")
	return ic, u, nil
}

func (s *DebugDirectory) ReadDir(ctx context.Context, path string, recursive bool) ([]vfs.FileInfo, error) {
	fis, err := s.Inner.ReadDir(ctx, path, recursive)
	if err != nil {
		logFailure(err, "read dir", log.Fields{"path": path})
		return nil, err
	}
	log.WithField("path", path).WithField("files", fis).Info("read dir")
	return fis, nil
}

func (s *DebugDirectory) Stat(ctx context.Context, path string) (*vfs.FileInfo, error) {
	fi, err := s.Inner.Stat(ctx, path)
	if err != nil {
		logFailure(err, "stat", log.Fields{"path": path})
		return nil, err
	}
	log.WithField("path", path).WithField("file", fi).Info("stat")
	return fi, nil
}

func (s *DebugDirectory) RemoveAll(ctx context.Context, path string, opts *vfs.RemoveAllOptions) error {
	err := s.Inner.RemoveAll(ctx, path, opts)
	if err != nil {
		logFailure(err, "remove all", log.Fields{"path": path})
		return err
	}
	log.WithField("path", path).Info("remove all")
	return nil
}

func (s *DebugDirectory) Create(ctx context.Context, path string, body io.ReadCloser, opts *vfs.CreateOptions) (*vfs.FileInfo, bool, error) {
	fi, ok, err := s.Inner.Create(ctx, path, body, opts)
	if err != nil {
		logFailure(err, "create", log.Fields{"path": path})
		return nil, false, err
	}
	log.WithField("path", path).WithField("file", fi).Info("create")
	return fi, ok, nil
}

func (s *DebugDirectory) Move(ctx context.Context, path, dest string, options *vfs.MoveOptions) (bool, error) {
	ok, err := s.Inner.Move(ctx, path, dest, options)
	if err != nil {
		logFailure(err, "move", log.Fields{"path": path, "dest": dest})
		return false, err
	}
	log.WithField("path", path).WithField("dest", dest).Info("move")
	return ok, nil
}

func (s *DebugDirectory) Mkdir(ctx context.Context, path string) error {
	if err := s.Inner.Mkdir(ctx, path); err != nil {
		logFailure(err, "mkdir", log.Fields{"path": path})
		return err
	}
	log.WithField("path", path).Info("mkdir")
	return nil
}

func (s *DebugDirectory) Copy(ctx context.Context, path, dest string, options *vfs.CopyOptions) (bool, error) {
	ok, err := s.Inner.Copy(ctx, path, dest, options)
	if err != nil {
		logFailure(err, "copy", log.Fields{"path": path, "dest": dest})
		return false, err
	}
	log.WithField("path", path).WithField("dest", dest).Info("copy")
	return ok, nil
}

var _ vfs.FileSystem = (*DebugDirectory)(nil)

// logFailure logs a refusal the client asked for -- any 4xx: a stat of a name
// that does not exist yet, rclone's MKCOL of an item already in a collection,
// a PUT into collections/ -- at warn, and only server faults at error. Every
// client probes with such requests (one rclone copy of a series sends one
// refused MKCOL per file), and at error they read as faults to everything
// that counts level=error in web-ui.
func logFailure(err error, msg string, fields log.Fields) {
	e := log.WithError(err).WithFields(fields)
	if vfs.StatusCode(err) < http.StatusInternalServerError {
		e.Warn(msg)
		return
	}
	e.Error(msg)
}
