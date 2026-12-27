package main

import (
	"net/http"
	"sync"
	"time"

	"github.com/pkg/errors"
)

const (
	outageTries   = 3
	outageSilence = 10 * time.Second
	outagePause   = time.Minute
)

// outageGuard fails the requests to a metadata provider at once for a minute
// after three in a row waited outageSilence or longer in vain. Every title of a
// pack is asked about, each request may take the client's whole timeout, and the
// visitor waits for all of them. A failure at once holds nobody, and one lost
// connection fails all its requests; a caller with a shorter deadline says
// nothing of the provider. The mappers answer from their stored queries before
// they get here.
type outageGuard struct {
	next  http.RoundTripper // nil is the default transport
	mu    sync.Mutex
	hosts map[string]outage
}

type outage struct {
	inRow int
	until time.Time
}

func (g *outageGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.URL.Host
	g.mu.Lock()
	down := time.Now().Before(g.hosts[host].until)
	g.mu.Unlock()
	if down {
		return nil, errors.Errorf("%s does not answer, not asked for a minute", host)
	}
	next := g.next
	if next == nil {
		next = http.DefaultTransport
	}
	start := time.Now()
	resp, err := next.RoundTrip(req)
	if err != nil && time.Since(start) < outageSilence {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err == nil {
		delete(g.hosts, host)
		return resp, nil
	}
	if g.hosts == nil {
		g.hosts = map[string]outage{}
	}
	o := outage{inRow: g.hosts[host].inRow + 1}
	if o.inRow >= outageTries {
		o.until = time.Now().Add(outagePause)
	}
	g.hosts[host] = o
	return nil, err
}
