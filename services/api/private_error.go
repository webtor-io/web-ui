package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/pkg/errors"
	ra "github.com/webtor-io/rest-api/services"
)

// Codes and reasons of rest-api's refusals, as its error body names them.
const (
	CodePrivateTorrent           = "private_torrent"
	CodePrivateTorrentFile       = "private_torrent_file"
	CodePrivateNeedsAccount      = "private_needs_account"
	CodePrivateNoTracker         = "private_no_tracker"
	CodePrivateTooManyTrackers   = "private_too_many_trackers"
	CodePrivateMagnet            = "private_magnet"
	CodePrivateTrackerRefused    = "private_tracker_refused"
	CodePrivateUnavailable       = "private_unavailable"
	CodePrivateVerifyUnavailable = "private_verify_unavailable"
	CodeStoreOutdated            = "store_outdated"
	LinkCodePrefix               = "link_"
	CodeLinkSeveral              = "link_several"
	CodeLinkRate                 = "link_rate"
	CodeLinkBusy                 = "link_busy"
	CodeLinkFile                 = "link_file"
	CodeLinkCloud                = "link_cloud"
	CodeLinkClipBroken           = "link_clip_broken"
	CodeRateLimited              = "rate_limited" // a 429 that names no code
	ReasonSignIn                 = "sign_in"
	ReasonNoRecord               = "no_record"
)

// LinkCandidate is one torrent of a page or one clip of a post a link_several
// answer offers; rest-api's module has no such field, so web-ui reads it by
// its own type. Pick is what goes back as ?pick=: a torrent's infohash or a
// clip's position (url-import Э4), always set after errorFromResponse.
type LinkCandidate struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Infohash string `json:"infohash"`
	Pick     string `json:"pick"`
	Duration int    `json:"duration,omitempty"` // a clip's length in seconds; absent when unknown
}

// Number is a clip's place in its post, from 1 (its pick is the position,
// from 0); 0 for a pick that is not one (a torrent's infohash).
func (c LinkCandidate) Number() int {
	n, err := strconv.Atoi(c.Pick)
	if err != nil {
		return 0
	}
	return n + 1
}

// Length is a clip's duration as M:SS, H:MM:SS from an hour, "" when unknown.
func (c LinkCandidate) Length() string {
	if c.Duration <= 0 {
		return ""
	}
	h, m, s := c.Duration/3600, c.Duration/60%60, c.Duration%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// BadRequestError is a 400 without a code but with a readable body (an older
// rest-api reading an address as a .torrent, a broken magnet). Its text is the
// one errors.New(e.Error) always had, so matching by text stays.
type BadRequestError struct{ Msg string }

func (e *BadRequestError) Error() string { return e.Msg }

// PrivateError is rest-api's answer that names a code, or any 429. Callers
// read it by type, never by its text. It carries no URL: a URL may hold a key.
type PrivateError struct {
	Status     int // rest-api's status: 403, 422, 429, 503
	Code       string
	Reason     string          // sign_in | no_record | token_in_query, or the tracker's refusal class
	Message    string          // rest-api's English text: no URLs, no keys
	RetryAfter string          // the raw Retry-After header
	Candidates []LinkCandidate // link_several only
}

// Error is what "user error shown" logs: a link_* refusal reads as a link's,
// any other code as a private torrent's, as it always did.
func (e *PrivateError) Error() string {
	what := "private torrent"
	if strings.HasPrefix(e.Code, LinkCodePrefix) {
		what = "link"
	}
	return fmt.Sprintf("%s refused: status=%d code=%s reason=%s", what, e.Status, e.Code, e.Reason)
}

// Is keeps a coded private_magnet the ErrPrivateMagnet it was before rest-api
// named codes: the magnet card, Stremio and the JSON API read it by identity.
func (e *PrivateError) Is(target error) bool {
	return target == ErrPrivateMagnet && e.Code == CodePrivateMagnet
}

func (e *PrivateError) HTTPStatus() int {
	return e.Status
}

// IsPrivateRefusal says rest-api refused a private torrent (403 or 422 with a
// code): a decision about this torrent, not a failure; 503 and 429 are failures.
func IsPrivateRefusal(err error) bool {
	var pe *PrivateError
	return errors.As(err, &pe) && (pe.Status == http.StatusForbidden || pe.Status == http.StatusUnprocessableEntity)
}

// errorFromResponse reads rest-api's answer that is neither 200 nor 404.
// label names the request in errors without a code: the URL, or a constant
// where the path holds what must not reach a log.
func errorFromResponse(res *http.Response, body []byte, label string) error {
	var e struct {
		ra.ErrorResponse
		Candidates []LinkCandidate `json:"candidates"`
	}
	perr := json.Unmarshal(body, &e)
	if perr != nil {
		e.ErrorResponse, e.Candidates = ra.ErrorResponse{}, nil
	}
	for i := range e.Candidates {
		if e.Candidates[i].Pick == "" { // a rest-api before Э4: a torrent is picked by its infohash
			e.Candidates[i].Pick = e.Candidates[i].Infohash
		}
	}
	if e.Code != "" || res.StatusCode == http.StatusTooManyRequests {
		code := e.Code
		if code == "" {
			code = CodeRateLimited
		}
		return &PrivateError{
			Status:     res.StatusCode,
			Code:       code,
			Reason:     e.Reason,
			Message:    e.Error,
			RetryAfter: res.Header.Get("Retry-After"),
			Candidates: e.Candidates,
		}
	}
	switch res.StatusCode {
	case http.StatusBadRequest:
		if perr == nil {
			return &BadRequestError{Msg: e.Error}
		}
	case http.StatusForbidden:
		return fmt.Errorf("%w url=%v", ErrForbidden, label)
	case http.StatusUnprocessableEntity:
		return fmt.Errorf("%w url=%v", ErrPrivateMagnet, label)
	}
	if perr != nil {
		return &UncodedError{Status: res.StatusCode, Err: errors.Wrapf(perr, "failed to parse status=%v body=%v url=%v", res.StatusCode, body, label)}
	}
	return &UncodedError{Status: res.StatusCode, Err: errors.New(e.Error)}
}

// UncodedError is rest-api's answer that names no code and has no type of its
// own (a 5xx, a body that is not JSON): the text it always had, and the
// status, which LinkFailure reports in its place.
type UncodedError struct {
	Status int
	Err    error
}

func (e *UncodedError) Error() string { return e.Err.Error() }

func (e *UncodedError) Unwrap() error { return e.Err }

// LinkFailure is err, rest-api's failure to store a link, as a link's error
// tells it: the status and code rest-api answered ("status=500",
// "status=422 code=link_timeout"), or the Go type of a failure that got no
// answer. Never rest-api's text or reason: either may quote the link in a
// form no cut matches (the host's case, its escaping, a user:pass@).
func LinkFailure(err error) string {
	var pe *PrivateError
	var se *UncodedError
	switch {
	case errors.As(err, &pe):
		return fmt.Sprintf("status=%d code=%s", pe.Status, pe.Code)
	case errors.As(err, &se):
		return fmt.Sprintf("status=%d", se.Status)
	case errors.As(err, new(*BadRequestError)):
		return fmt.Sprintf("status=%d", http.StatusBadRequest)
	case errors.Is(err, ErrForbidden):
		return fmt.Sprintf("status=%d", http.StatusForbidden)
	case errors.Is(err, ErrPrivateMagnet):
		return fmt.Sprintf("status=%d", http.StatusUnprocessableEntity)
	}
	return fmt.Sprintf("%T", err)
}
