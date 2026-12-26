package job

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"
)

// scriptFunc is a script made of a function.
type scriptFunc func(ctx context.Context, j *Job) error

func (f scriptFunc) Run(ctx context.Context, j *Job) error { return f(ctx, j) }

func startJob(t *testing.T, script scriptFunc) *Jobs {
	t.Helper()
	q := newJobs("q", &NilStorage{})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	q.Enqueue(ctx, cancel, "id", script, true)
	return q
}

// read is the whole log one viewer gets.
func read(ctx context.Context, q *Jobs) ([]LogItem, error) {
	c, ok, err := q.Log(ctx, "id")
	if err != nil || !ok {
		return nil, fmt.Errorf("no log: %v, %v", ok, err)
	}
	var items []LogItem
	for {
		select {
		case i, ok := <-c:
			if !ok {
				return items, nil
			}
			items = append(items, i)
		case <-ctx.Done():
			return items, errors.New("the log never ended")
		}
	}
}

// A viewer who comes at any moment of a run gets every line once, in order: a
// player drawn twice starts twice, one that is lost never starts.
func TestLogGivesEveryLineOnce(t *testing.T) {
	const lines = 200
	q := startJob(t, func(_ context.Context, j *Job) error {
		for i := range lines {
			j.Info(strconv.Itoa(i))
			time.Sleep(50 * time.Microsecond)
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	const viewers = 100
	bad := make(chan string, viewers)
	for range viewers {
		time.Sleep(100 * time.Microsecond)
		go func() {
			items, err := read(ctx, q)
			next := 0
			for _, i := range items {
				if i.Level != Info {
					continue
				}
				if i.Message != strconv.Itoa(next) {
					bad <- fmt.Sprintf("line %s, want %d", i.Message, next)
					return
				}
				next++
			}
			if err != nil || next != lines {
				bad <- fmt.Sprintf("%d lines of %d, %v", next, lines, err)
				return
			}
			bad <- ""
		}()
	}
	n := 0
	for range viewers {
		if s := <-bad; s != "" {
			if n++; n < 4 {
				t.Error(s)
			}
		}
	}
	if n > 0 {
		t.Errorf("%d of %d viewers got another log", n, viewers)
	}
}

// The script does not wait for a viewer who left or who does not read.
func TestLogWaitsForNobody(t *testing.T) {
	watched, done := make(chan struct{}), make(chan struct{})
	q := startJob(t, func(_ context.Context, j *Job) error {
		j.Info("first")
		<-watched
		for i := range 50 {
			j.Info(strconv.Itoa(i))
		}
		close(done)
		return nil
	})
	ctx, leave := context.WithCancel(context.Background())
	for _, stays := range []bool{false, true} {
		vctx := ctx
		if stays {
			vctx = context.Background()
		}
		c, ok, err := q.Log(vctx, "id")
		if err != nil || !ok {
			t.Fatalf("no log: %v, %v", ok, err)
		}
		<-c
		<-c // open and first: from here on the viewer follows the run
	}
	time.Sleep(50 * time.Millisecond)
	leave()
	time.Sleep(50 * time.Millisecond)
	close(watched)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the script still waits for its viewers")
	}
}
