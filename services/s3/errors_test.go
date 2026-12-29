package s3

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	awss3 "github.com/aws/aws-sdk-go/service/s3"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/libfs"
	"github.com/webtor-io/web-ui/services/vfs"
	"github.com/webtor-io/web-ui/services/web"
)

// S3 has no 422: a refused upload (a private torrent without a tracker) is the
// client's request that cannot be served, which S3 calls InvalidRequest.
func TestErrorFromVFS422(t *testing.T) {
	e := errorFromVFS(vfs.NewHTTPError(http.StatusUnprocessableEntity, nil), false)
	if e.Status != http.StatusBadRequest || e.Code != ErrCodeInvalidRequest || e.Message != "Invalid Request" {
		t.Errorf("got %d %s %q, want 400 InvalidRequest", e.Status, e.Code, e.Message)
	}
}

// CopyObject in torrents/ onto the name of another row is refused by the
// tree with a 412 (two rows of one name, one out of reach by it). It must
// reach the client as one 412, not as a 500 the SDK retries.
func TestCopyObjectOntoTakenNameIs412(t *testing.T) {
	db := pgtest.Start(t)
	var uid uuid.UUID
	if _, err := db.QueryOne(pg.Scan(&uid), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{"2222222222222222222222222222222222222222": "Solo", "5555555555555555555555555555555555555555": "Twin"} {
		if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, ?, 1, 1)`, id, name); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, ?)`, uid, id, name); err != nil {
			t.Fatal(err)
		}
	}
	h := New(libfs.New(pgtest.CS(t, db), nil, nil, "s3"), testSecret, "/s3")
	h.RenameBucket = libfs.RootTorrents
	var copies atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Amz-Copy-Source") != "" {
			copies.Add(1)
		}
		ctx := context.WithValue(WithUser(r.Context(), testUser), web.Context{}, &web.Context{User: &auth.User{ID: uid}, ApiClaims: &api.Claims{}})
		h.ServeHTTP(w, r.WithContext(ctx))
	}))
	defer srv.Close()
	_, err := newSignedClient(t, srv.URL).CopyObject(&awss3.CopyObjectInput{
		Bucket:     aws.String("torrents"),
		Key:        aws.String("Twin.torrent"),
		CopySource: aws.String("torrents/Solo.torrent"),
	})
	var rf awserr.RequestFailure
	if !errors.As(err, &rf) || rf.StatusCode() != http.StatusPreconditionFailed || rf.Code() != ErrCodePreconditionFailed {
		t.Fatalf("CopyObject onto a taken name: %v, want 412 %s", err, ErrCodePreconditionFailed)
	}
	if n := copies.Load(); n != 1 {
		t.Errorf("%d CopyObject requests, want 1: a 5xx is retried", n)
	}
	var names []string
	if _, err := db.Query(&names, `SELECT name FROM library WHERE user_id = ? ORDER BY 1`, uid); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names, ","); got != "Solo,Twin" {
		t.Errorf("library names %s, want Solo,Twin", got)
	}
}

// A refusal's reason reaches the client: it says what to do instead (the key
// a copy wants, the name a collection refused). 409 and 501 keep their
// status, where they were a 500 the SDKs retry.
func TestErrorFromVFSStatuses(t *testing.T) {
	for _, tc := range []struct {
		err     error
		status  int
		code    string
		message string
	}{
		{vfs.HTTPErrorf(http.StatusForbidden, "copy from all/"), http.StatusForbidden, ErrCodeAccessDenied, "copy from all/"},
		{vfs.NewHTTPError(http.StatusForbidden, nil), http.StatusForbidden, ErrCodeAccessDenied, "Access Denied"},
		{vfs.HTTPErrorf(http.StatusBadRequest, "the destination is x"), http.StatusBadRequest, ErrCodeInvalidRequest, "the destination is x"},
		{vfs.HTTPErrorf(http.StatusConflict, "no collection"), http.StatusConflict, ErrCodeConflict, "no collection"},
		{vfs.HTTPErrorf(http.StatusRequestEntityTooLarge, "too large for a torrent"), http.StatusBadRequest, ErrCodeEntityTooLarge, "too large for a torrent"},
		{vfs.NewHTTPError(http.StatusNotImplemented, nil), http.StatusNotImplemented, ErrCodeNotImplemented, "Not Implemented"},
	} {
		e := errorFromVFS(tc.err, false)
		if e.Status != tc.status || e.Code != tc.code || e.Message != tc.message {
			t.Errorf("%v: %d %s %q, want %d %s %q", tc.err, e.Status, e.Code, e.Message, tc.status, tc.code, tc.message)
		}
	}
}
