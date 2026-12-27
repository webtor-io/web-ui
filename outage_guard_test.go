package main

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

type stubTransport struct {
	asked int
	hangs func(n int) bool
}

func (s *stubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if s.asked++; s.hangs(s.asked) {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
}

func TestOutageGuard(t *testing.T) {
	for _, c := range []struct {
		name  string
		hangs func(n int) bool
		leave bool          // the caller cancels after a second
		pause time.Duration // before the 31st request
		asked int
	}{
		{"silent", func(int) bool { return true }, false, 0, 3},
		{"silent, asked once more after the pause", func(int) bool { return true }, false, outagePause, 4},
		{"back after the pause", func(n int) bool { return n < 4 }, false, outagePause, 13},
		{"every third answers", func(n int) bool { return n%3 != 0 }, false, 0, 40},
		{"the callers leave", func(int) bool { return true }, true, 0, 40},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stub := &stubTransport{hangs: c.hangs}
				cl := &http.Client{Transport: &outageGuard{next: stub}, Timeout: 20 * time.Second}
				get := func(url string) error {
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					if c.leave {
						time.AfterFunc(time.Second, cancel)
					}
					req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
					if err != nil {
						t.Fatal(err)
					}
					resp, err := cl.Do(req)
					if err == nil {
						_ = resp.Body.Close()
					}
					return err
				}
				for i := range 40 {
					if i == 30 {
						time.Sleep(c.pause)
					}
					_ = get("https://provider.example/3/search")
				}
				if stub.asked != c.asked {
					t.Errorf("asked %d times, want %d", stub.asked, c.asked)
				}
				stub.hangs = func(int) bool { return false }
				if err := get("https://other.example/"); err != nil {
					t.Errorf("another provider: %v", err)
				}
			})
		})
	}
}
