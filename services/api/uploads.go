package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/pkg/errors"
)

// uploadsPath is rest-api's internal endpoint of uploads; also the label of
// its transport errors.
const uploadsPath = "/internal/uploads"

// ErrUploadGone is rest-api's 410 to a seal: the seeder has no directory for
// the upload.
var ErrUploadGone = errors.New("upload is gone")

// ErrUploadCallsOff: no request is sent without WEBTOR_API_SECRET (rest-api
// could not verify internal) or through RapidAPI (no /internal/ there).
var ErrUploadCallsOff = errors.New("upload calls are off: no WEBTOR_API_SECRET, or rest-api is reached through RapidAPI")

// UploadCallError is any answer of rest-api's /internal/uploads that is not
// the call's success: its status only, never rest-api's text. A 403 is not
// ErrForbidden: rest-api refused web-ui's claims, no rightholder the content.
type UploadCallError struct {
	Op     string // "token", "seal" or "delete"
	Status int
}

// Error is "upload <op>: status <N>"; for 404, "upload <op>: status 404:
// rest-api has no /internal/uploads" -- a rest-api below M1.
func (e *UploadCallError) Error() string {
	msg := fmt.Sprintf("upload %s: status %d", e.Op, e.Status)
	if e.Status == http.StatusNotFound {
		msg += ": rest-api has no " + uploadsPath
	}
	return msg
}

// UploadViewer is the viewer whose claims a write token carries.
type UploadViewer struct {
	UID           string `json:"uid"`
	SessionID     string `json:"sessionID"`
	Domain        string `json:"domain"`
	Role          string `json:"role"`
	Rate          string `json:"rate"`
	Agent         string `json:"agent"`
	RemoteAddress string `json:"remoteAddress"`
}

// ViewerOf copies the seven claims a write token carries, field by field.
func ViewerOf(c *Claims) UploadViewer {
	return UploadViewer{UID: c.Uid, SessionID: c.SessionID, Domain: c.Domain, Role: c.Role, Rate: c.Rate,
		Agent: c.Agent, RemoteAddress: c.RemoteAddress}
}

// UploadTokenRequest asks rest-api for a write token: no ID with up "new"
// creates the upload, an ID with "add" grows it.
type UploadTokenRequest struct {
	ID     string       `json:"id,omitempty"`
	Up     string       `json:"up"`
	Lim    int64        `json:"lim"`
	Exp    int64        `json:"exp"` // unix seconds
	Viewer UploadViewer `json:"viewer"`
}

// UploadToken is rest-api's write token and the upload's ID, new for "new".
type UploadToken struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

// UploadCallsAvailable says web-ui may call /internal/uploads: it has the
// secret rest-api verifies internal with, and reaches rest-api directly.
func (s *Api) UploadCallsAvailable() bool {
	return s.secret != "" && !s.rapidAPI
}

// IssueUploadToken asks rest-api for a write token; any answer but 200 is an
// error.
func (s *Api) IssueUploadToken(ctx context.Context, r *UploadTokenRequest) (*UploadToken, error) {
	body, err := json.Marshal(r)
	if err != nil {
		return nil, errors.Wrap(err, "upload token")
	}
	var t UploadToken
	status, err := s.uploadCall(ctx, "token", http.MethodPost, "/token", body, &t)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, &UploadCallError{Op: "token", Status: status}
	}
	return &t, nil
}

// SealUpload closes the upload id for writes on the seeder: 204 is nil, 410
// is ErrUploadGone, the seeder has no directory for it.
func (s *Api) SealUpload(ctx context.Context, id string) error {
	status, err := s.uploadCall(ctx, "seal", http.MethodPut, "/"+url.PathEscape(id), nil, nil)
	switch {
	case err != nil:
		return err
	case status == http.StatusNoContent:
		return nil
	case status == http.StatusGone:
		return ErrUploadGone
	}
	return &UploadCallError{Op: "seal", Status: status}
}

// DeleteUpload deletes the upload id on the seeder. tombstoned: 204, the
// seeder wrote the upload's tombstone and it never grows back. 410 is no
// error either, but says less: the directory is not there, whether as a
// tombstone or because the call reached another node.
func (s *Api) DeleteUpload(ctx context.Context, id string) (tombstoned bool, err error) {
	status, err := s.uploadCall(ctx, "delete", http.MethodDelete, "/"+url.PathEscape(id), nil, nil)
	switch {
	case err != nil:
		return false, err
	case status == http.StatusNoContent:
		return true, nil
	case status == http.StatusGone:
		return false, nil
	}
	return false, &UploadCallError{Op: "delete", Status: status}
}

// uploadCall sends method to rest-api's uploadsPath+path with web-ui's own
// claims and answers the status, reading a 200 into v. The body of any other
// answer is never read: rest-api's text stays out of web-ui's errors.
func (s *Api) uploadCall(ctx context.Context, op, method, path string, body []byte, v any) (int, error) {
	if !s.UploadCallsAvailable() {
		return 0, ErrUploadCallsOff
	}
	res, err := s.doRequestRaw(ctx, InternalClaims(), s.url+uploadsPath+path, method, body)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			ue.URL = uploadsPath
		}
		return 0, errors.Wrap(err, "upload "+op)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusOK && v != nil {
		if err := json.NewDecoder(res.Body).Decode(v); err != nil {
			return 0, errors.Wrap(err, "upload "+op)
		}
	}
	return res.StatusCode, nil
}
