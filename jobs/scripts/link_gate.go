package scripts

import (
	"context"
	"errors"
	"net/url"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/torrent-store/links"

	"github.com/webtor-io/web-ui/helpers"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/metrics"
)

// linkPrecheckTimeout bounds the one-byte question to a link's source.
const linkPrecheckTimeout = 20 * time.Second

// LinkSourceError is a link's source refusing the pre-check (linkGate):
// Class is one of metrics.LinkPrecheckClasses other than ok.
type LinkSourceError struct {
	Class, RetryAfter string
}

func (e *LinkSourceError) Error() string {
	return "link source: " + e.Class
}

// linkGate asks a link's source, through torrent-http-proxy, for the first
// byte of u (the viewer's export URL, token and all) before the action
// waits on the file. A link has no swarm: instead of a warm-up and the
// no-peers watchdog, its refusal is the card of its class. Not a link: no
// request, false. The URL is in no log line, label or error.
func (s *ActionScript) linkGate(ctx context.Context, j *job.Job, resourceID, u string) (isLink bool, err error) {
	if !links.Is(resourceID) {
		return false, nil
	}
	j.InProgress(s.t("job.checkingMagnet"))
	cctx, cancel := context.WithTimeout(ctx, linkPrecheckTimeout)
	defer cancel()
	lc, cerr := s.api.CheckLink(cctx, u)
	class := "error"
	cause := ""
	if cerr == nil {
		class = lc.Class()
	} else {
		lc = &api.LinkCheck{}
		// The transport's own words, without the request line: *url.Error
		// prints the export URL (file name, token) around them.
		var ue *url.Error
		if errors.As(cerr, &ue) {
			cerr = ue.Err
		}
		cause = helpers.RedactURL(cerr.Error())
	}
	metrics.LinkPrecheck(class)
	if class == "ok" {
		j.Done()
		return true, nil
	}
	log.WithFields(log.Fields{"class": class, "status": lc.Status, "resource_id": resourceID, "cause": cause}).Warn("link precheck refused")
	return true, &LinkSourceError{Class: class, RetryAfter: lc.RetryAfter}
}

// LinkSourceData is the link's card (action/errors/link_source): the class,
// its text and heading keys, and its buttons. Retry: the refusal may pass
// (the form posts the action again). NewVersion: the file changed at its
// source.
type LinkSourceData struct {
	Class, Key, Title string
	Retry, NewVersion bool
	// No Purge, unlike SlowDownloadData's: the card is DoNotCache, so its
	// "Try again" meets no stored run to ask past.
	Resubmit
}

// linkCards: the card of each class; any other class reads as "other".
var linkCards = map[string]LinkSourceData{
	"gone":        {Key: "link.gone", Title: "link.title"},
	"denied":      {Key: "link.denied", Title: "link.title", Retry: true},
	"changed":     {Key: "link.changed", Title: "link.title", NewVersion: true},
	"no_range":    {Key: "link.norange", Title: "link.title"},
	"blocked":     {Key: "link.blocked", Title: "link.title"},
	"refused":     {Key: "link.unavailable", Title: "link.title"},
	"unreachable": {Key: "link.unreachable", Title: "link.titleWait", Retry: true},
	"busy":        {Key: "link.sourceBusy", Title: "link.titleWait", Retry: true},
	"error":       {Key: "link.unavailable", Title: "link.titleWait", Retry: true},
}

// linkSourceData is the card of class (off, verdict and other read alike:
// temporarily unavailable, nothing to press).
func linkSourceData(class string) LinkSourceData {
	d, ok := linkCards[class]
	if !ok {
		d = LinkSourceData{Key: "link.unavailable", Title: "link.titleWait"}
	}
	d.Class = class
	return d
}
