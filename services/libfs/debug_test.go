package libfs

import (
	"context"
	"testing"

	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/webtor-io/web-ui/services/vfs"
)

type failingStat struct {
	BaseDirectory
	err error
}

func (f *failingStat) Stat(context.Context, string) (*vfs.FileInfo, error) { return nil, f.err }

// A refusal the client asked for (any 4xx, wrapped or not) is logged at warn;
// a server fault, including an error with no status, stays at error.
func TestDebugDirectoryLogsRefusalsAtWarn(t *testing.T) {
	hook := test.NewGlobal()
	for _, c := range []struct {
		err  error
		want log.Level
	}{
		{vfs.NewHTTPError(404, errors.New("file not found")), log.WarnLevel},
		{errors.Wrap(vfs.NewHTTPError(405, errors.New("in the collection")), "mkdir"), log.WarnLevel},
		{vfs.NewHTTPError(502, errors.New("rest-api down")), log.ErrorLevel},
		{errors.New("pg: connection refused"), log.ErrorLevel},
	} {
		hook.Reset()
		d := &DebugDirectory{Inner: &failingStat{err: c.err}}
		if _, err := d.Stat(context.Background(), "/x"); err != c.err {
			t.Fatalf("%v: the error must pass through unchanged, got %v", c.err, err)
		}
		e := hook.LastEntry()
		if e == nil || e.Level != c.want || e.Message != "stat" {
			t.Errorf("%v: logged %+v, want %v \"stat\"", c.err, e, c.want)
		}
	}
}

// Every method goes through the same choice: BaseDirectory refuses each of
// them with a 403, and each refusal is logged at warn under its own message.
func TestDebugDirectoryLogsEveryMethodsRefusalAtWarn(t *testing.T) {
	hook := test.NewGlobal()
	d := &DebugDirectory{Inner: &BaseDirectory{}}
	ctx := context.Background()
	for msg, call := range map[string]func(){
		"open":       func() { d.Open(ctx, "/x") },
		"read dir":   func() { d.ReadDir(ctx, "/x", false) },
		"stat":       func() { d.Stat(ctx, "/x") },
		"remove all": func() { d.RemoveAll(ctx, "/x", nil) },
		"create":     func() { d.Create(ctx, "/x", nil, nil) },
		"move":       func() { d.Move(ctx, "/x", "/y", nil) },
		"mkdir":      func() { d.Mkdir(ctx, "/x") },
		"copy":       func() { d.Copy(ctx, "/x", "/y", nil) },
	} {
		hook.Reset()
		call()
		if e := hook.LastEntry(); e == nil || e.Level != log.WarnLevel || e.Message != msg {
			t.Errorf("%s: logged %+v, want warning %q", msg, e, msg)
		}
	}
}
