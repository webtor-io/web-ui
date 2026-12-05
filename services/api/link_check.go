package api

import (
	"context"
	"net/http"

	"github.com/pkg/errors"
)

// LinkCheck is torrent-http-proxy's answer to one byte of a link's file
// (CheckLink): its status and the headers that name a refusal.
type LinkCheck struct {
	Status int
	// LinkError is link-seeder's class of a refusal (X-Link-Error).
	LinkError  string
	RetryAfter string
	// SeederReason is X-Seeder-Reason: busy on a 503 when the link-seeder
	// pods torrent-http-proxy tried each hold too many answers of this ID.
	SeederReason string
}

// linkErrors are the X-Link-Error classes of link-seeder (url-import Э2) a
// pre-check names; a class of a later stage reads "other".
var linkErrors = map[string]bool{
	"gone": true, "denied": true, "changed": true, "no_range": true, "refused": true,
	"blocked": true, "off": true, "verdict": true, "unreachable": true, "busy": true,
}

// CheckLink asks torrent-http-proxy for the first byte of u, a link's export
// URL, the way the probe asks: through ProxyURL. The body is closed unread:
// a source that ignored the Range answers 200 with the whole file. err is a
// transport failure only, its URL redacted by do.
func (s *Api) CheckLink(ctx context.Context, u string) (*LinkCheck, error) {
	req, err := s.makeTorrentHTTPProxyRequest(ctx, u)
	if err != nil {
		return nil, errors.Wrap(err, "failed to make new request")
	}
	req.Header.Set("Range", "bytes=0-0")
	res, err := s.do(req)
	if err != nil {
		return nil, errors.Wrap(err, "failed to do request")
	}
	_ = res.Body.Close()
	return &LinkCheck{
		Status:       res.StatusCode,
		LinkError:    res.Header.Get("X-Link-Error"),
		RetryAfter:   res.Header.Get("Retry-After"),
		SeederReason: res.Header.Get("X-Seeder-Reason"),
	}, nil
}

// Class is the answer as one of metrics.LinkPrecheckClasses: ok for the
// byte; link-seeder's class on its 404 or 424; blocked for a bare 403 (the
// proxy's gate on a banned ID); busy for the proxy's 429 and for link-seeder's
// 503 busy; error for any other 5xx; other for the rest.
func (c *LinkCheck) Class() string {
	switch {
	case c.Status == http.StatusOK || c.Status == http.StatusPartialContent:
		return "ok"
	case (c.Status == http.StatusNotFound || c.Status == http.StatusFailedDependency) && linkErrors[c.LinkError]:
		return c.LinkError
	case c.Status == http.StatusForbidden && c.LinkError == "":
		return "blocked"
	case c.Status == http.StatusTooManyRequests,
		c.Status == http.StatusServiceUnavailable && c.SeederReason == "busy":
		return "busy"
	case c.Status >= 500:
		return "error"
	}
	return "other"
}
