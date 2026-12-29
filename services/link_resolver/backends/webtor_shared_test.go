package backends

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/services/api"
	co "github.com/webtor-io/web-ui/services/link_resolver/common"
)

// slowRestAPI is a rest-api that does not have hash yet and answers the store
// of its magnet once release is closed, or gives up when the store is
// abandoned.
type slowRestAPI struct {
	srv       *httptest.Server
	posts     atomic.Int32
	abandoned atomic.Int32
	arrived   chan struct{}
	release   chan struct{}
}

func startSlowRestAPI(t *testing.T, hash string) *slowRestAPI {
	t.Helper()
	f := &slowRestAPI{arrived: make(chan struct{}, 8), release: make(chan struct{})}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Until the body is read the server does not see the client leave.
		_, _ = io.Copy(io.Discard, r.Body)
		f.posts.Add(1)
		f.arrived <- struct{}{}
		select {
		case <-f.release:
			_, _ = w.Write([]byte(`{"id":"` + hash + `"}`))
		case <-r.Context().Done():
			f.abandoned.Add(1)
		case <-time.After(10 * time.Second): // srv.Close waits for handlers
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func within(t *testing.T, ch chan error, what string) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not return", what)
		return nil
	}
}

// The caller that started a store leaves (a player drops one of the two
// connections it opened for a link): it is told so at once, and the store goes
// on for the caller that still waits and for the one that asks again later.
func TestEnsureResourceOutlivesItsFirstCaller(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234568"
	f := startSlowRestAPI(t, hash)
	s := NewWebtor(newTestAPI(t, f.srv))
	call := func(ctx context.Context) chan error {
		ch := make(chan error, 1)
		go func() { ch <- s.EnsureResource(ctx, &api.Claims{}, hash) }()
		return ch
	}

	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	first := call(ctx)
	select {
	case <-f.arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("no store")
	}
	second := call(context.Background())
	time.Sleep(100 * time.Millisecond) // it joins the store in flight
	leave()
	if err := within(t, first, "the caller that left"); !errors.Is(err, context.Canceled) {
		t.Errorf("the caller that left: %v, want context.Canceled", err)
	}
	third := call(context.Background())
	time.Sleep(100 * time.Millisecond)
	close(f.release)
	for what, ch := range map[string]chan error{"the caller that stayed": second, "the caller that came after": third} {
		if err := within(t, ch, what); err != nil {
			t.Errorf("%s: %v, want the resource stored", what, err)
		}
	}
	if n, a := f.posts.Load(), f.abandoned.Load(); n != 1 || a != 0 {
		t.Errorf("%d stores, %d abandoned; want one that nobody cut", n, a)
	}
}

// Dead magnets whose callers are gone do not keep a live one waiting: each
// holds its slot until storeTimeout.
func TestEnsureResourceIsNotQueuedBehindDeadMagnets(t *testing.T) {
	const live = "0123456789abcdef0123456789abcdef0123456a"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), live) {
			_, _ = w.Write([]byte(`{"id":"` + live + `"}`))
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second): // srv.Close waits for handlers
		}
	}))
	t.Cleanup(srv.Close)
	s := NewWebtor(newTestAPI(t, srv))
	s.storeTimeout = 3 * time.Second
	ctx, leave := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer leave()
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Go(func() { _ = s.EnsureResource(ctx, &api.Claims{}, fmt.Sprintf("%040x", i)) })
	}
	wg.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.EnsureResource(ctx, &api.Claims{}, live); err != nil {
		t.Errorf("a live magnet behind 30 dead ones: %v", err)
	}
}

// rest-api that cannot be reached is our failure, not a magnet without
// metadata, although a dial timeout is a context.DeadlineExceeded as well.
func TestEnsureResourceTellsADialTimeoutApart(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef0123456b"
	f := startSlowRestAPI(t, hash)
	cl := f.srv.Client()
	next := cl.Transport
	cl.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			_, err := net.DialTimeout("tcp", r.URL.Host, 1)
			return nil, err
		}
		return next.RoundTrip(r)
	})
	s := NewWebtor(newTestAPI(t, f.srv))
	err := s.EnsureResource(context.Background(), &api.Claims{}, hash)
	if err == nil || errors.Is(err, co.ErrNoMetadata) {
		t.Errorf("err = %v, want the dial error as it is", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A magnet nobody has the metadata of is given up after storeTimeout, for
// good this time: the caller learns why, and rest-api is not left working.
func TestEnsureResourceGivesUp(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234569"
	f := startSlowRestAPI(t, hash)
	s := NewWebtor(newTestAPI(t, f.srv))
	s.storeTimeout = 100 * time.Millisecond
	ch := make(chan error, 1)
	go func() { ch <- s.EnsureResource(context.Background(), &api.Claims{}, hash) }()
	if err := within(t, ch, "the caller"); !errors.Is(err, co.ErrNoMetadata) {
		t.Errorf("err = %v, want co.ErrNoMetadata", err)
	}
	for i := 0; f.abandoned.Load() == 0; i++ {
		if i == 50 {
			t.Fatal("the store still runs in rest-api")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
