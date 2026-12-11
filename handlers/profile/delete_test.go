package profile

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	"github.com/supertokens/supertokens-golang/recipe/session/sessmodels"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/vault"
)

// deleteTestUser is the account postDelete deletes.
var deleteTestUser = uuid.FromStringOrNil("01234567-89ab-cdef-0123-456789abcdef")

// postDelete runs POST /profile/delete for deleteTestUser, signed in. revoke
// stands in for the SuperTokens session (nil: no session, as on an instance
// without SuperTokens); recordsErr, vaultErr, seederErr and uploadsErr are
// what rest-api's deletion of the private tracker records, Vault's pledger
// lists, deleting the account's uploads on the seeder and erasing what web-ui
// derived from them answer. The returned steps are
// private-records/vault-uids/seeder/uploads/revoke/delete in the order they
// ran, and uid is the one rest-api was asked to delete the records of.
// cookies go with the request (sessionRequest).
func postDelete(t *testing.T, revoke func() error, recordsErr, vaultErr, seederErr, uploadsErr error, cookies ...*http.Cookie) (w *httptest.ResponseRecorder, steps []string, uid string) {
	t.Helper()
	origRecords, origVault, origSeeder, origUploads, origDelete := deletePrivateRecords, forgetVaultPledger, deleteAccountUploads, forgetUploads, deleteUser
	deletePrivateRecords = func(_ context.Context, _ *api.Api, id string) error {
		steps = append(steps, "private-records")
		uid = id
		return recordsErr
	}
	forgetVaultPledger = func(_ context.Context, _ *vault.Vault, userID uuid.UUID) error {
		steps = append(steps, "vault-uids")
		if userID != deleteTestUser {
			t.Errorf("vault asked to forget %v, want %v", userID, deleteTestUser)
		}
		return vaultErr
	}
	deleteAccountUploads = func(_ context.Context, _ *api.Api, _ *pg.DB, userID uuid.UUID) error {
		steps = append(steps, "seeder")
		if userID != deleteTestUser {
			t.Errorf("uploads of %v deleted on the seeder, want %v", userID, deleteTestUser)
		}
		return seederErr
	}
	forgetUploads = func(_ context.Context, _ *uploads.Service, userID uuid.UUID) error {
		steps = append(steps, "uploads")
		if userID != deleteTestUser {
			t.Errorf("uploads of %v forgotten, want %v", userID, deleteTestUser)
		}
		return uploadsErr
	}
	deleteUser = func(context.Context, *pg.DB, uuid.UUID) error {
		steps = append(steps, "delete")
		return nil
	}
	t.Cleanup(func() {
		deletePrivateRecords, forgetVaultPledger, deleteAccountUploads, forgetUploads, deleteUser = origRecords, origVault, origSeeder, origUploads, origDelete
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(deleteSessions)
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), auth.UserContext{}, &models.User{UserID: deleteTestUser})
		if revoke != nil {
			sess := &sessmodels.TypeSessionContainer{RevokeSession: func() error {
				steps = append(steps, "revoke")
				return revoke()
			}}
			ctx = context.WithValue(ctx, sessmodels.SessionContext, sessmodels.SessionContainer(sess))
		}
		c.Request = c.Request.WithContext(ctx)
	})
	r.POST("/profile/delete", (&Handler{pg: &cs.PG{}}).delete)
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/profile/delete", nil)
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	r.ServeHTTP(w, req)
	return w, steps, uid
}

// deleteSessions is the session middleware of postDelete and sessionRequest:
// a cookie one sets, the other reads.
var deleteSessions = sessions.Sessions("session", cookie.NewStore([]byte("test-secret")))

// sessionRequest runs h on a request carrying cookies, behind deleteSessions.
func sessionRequest(cookies []*http.Cookie, h gin.HandlerFunc) *httptest.ResponseRecorder {
	r := gin.New()
	r.Use(deleteSessions)
	r.GET("/", h)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	r.ServeHTTP(w, req)
	return w
}

// Self-hosted with a password the session is the password login's mark, and
// GET /logout, where the deletion lands, no longer deletes it: the deletion
// must, or the administrator stays signed in -- as the account just deleted,
// which the auth middleware recreates on the next request.
func TestDeleteEndsTheAdminSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	signedIn := sessionRequest(nil, func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set(auth.AdminSessionKey, true)
		_ = s.Save()
	}).Result().Cookies()
	mark := func(cookies []*http.Cookie) (v any) {
		sessionRequest(cookies, func(c *gin.Context) { v = sessions.Default(c).Get(auth.AdminSessionKey) })
		return v
	}
	if got := mark(signedIn); got != true {
		t.Fatalf("admin mark before the deletion is %v, want true", got)
	}

	w, steps, _ := postDelete(t, nil, nil, nil, nil, nil, signedIn...)
	if got := strings.Join(steps, " "); got != "private-records vault-uids seeder uploads delete" || w.Header().Get("Location") != "/logout" {
		t.Fatalf("steps [%s], location %q, want [private-records vault-uids seeder uploads delete] and /logout", got, w.Header().Get("Location"))
	}
	// The browser keeps its cookie unless the response replaced it.
	after := w.Result().Cookies()
	if len(after) == 0 {
		after = signedIn
	}
	if got := mark(after); got != nil {
		t.Fatalf("admin mark after the deletion is %v, want gone", got)
	}
}

// TestDeleteEndsTheSessionFirst: the /logout the deletion redirects to used
// to carry the live session, and the auth middleware resolved it by email
// into a fresh empty account, so deleting an account recreated it at once.
func TestDeleteEndsTheSessionFirst(t *testing.T) {
	w, steps, _ := postDelete(t, func() error { return nil }, nil, nil, nil, nil)
	if got := strings.Join(steps, " "); got != "private-records vault-uids seeder uploads revoke delete" {
		t.Fatalf("steps [%s], want [private-records vault-uids seeder uploads revoke delete]", got)
	}
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/logout" {
		t.Fatalf("got %d to %q, want 302 to /logout", w.Code, w.Header().Get("Location"))
	}
	// No admin mark, no write to the session store (auth.EndAdminSession):
	// one that does not answer must not stop the deletion.
	if ck := w.Header().Values("Set-Cookie"); len(ck) != 0 {
		t.Fatalf("session saved without an admin mark: %v", ck)
	}
}

// A session that could not be ended keeps the account: deleting it anyway
// would bring back the recreation.
func TestDeleteKeepsTheAccountWhenTheSessionStays(t *testing.T) {
	_, steps, _ := postDelete(t, func() error { return context.DeadlineExceeded }, nil, nil, nil, nil)
	if got := strings.Join(steps, " "); got != "private-records vault-uids seeder uploads revoke" {
		t.Fatalf("steps [%s], want [private-records vault-uids seeder uploads revoke] only", got)
	}
}

func TestDeleteWithoutSuperTokensSession(t *testing.T) {
	w, steps, _ := postDelete(t, nil, nil, nil, nil, nil)
	if got := strings.Join(steps, " "); got != "private-records vault-uids seeder uploads delete" || w.Header().Get("Location") != "/logout" {
		t.Fatalf("steps [%s], location %q, want [private-records vault-uids seeder uploads delete] and /logout", got, w.Header().Get("Location"))
	}
}

// The account's private tracker records go first, through rest-api under
// the account's site uid, while the account still exists to retry from; then
// its uid comes off Vault's pledger lists, its uploads are deleted on the
// seeder and forgotten; only then do the session and the row go.
func TestDeleteRemovesPrivateRecordsFirst(t *testing.T) {
	w, steps, uid := postDelete(t, func() error { return nil }, nil, nil, nil, nil)
	if got := strings.Join(steps, " "); got != "private-records vault-uids seeder uploads revoke delete" {
		t.Fatalf("steps [%s], want [private-records vault-uids seeder uploads revoke delete]", got)
	}
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/logout" {
		t.Fatalf("got %d to %q, want 302 to /logout", w.Code, w.Header().Get("Location"))
	}
	if want := api.GenerateSessionIDFromUser(&auth.User{ID: deleteTestUser}); uid != want {
		t.Fatalf("rest-api asked to delete the records of %q, want %q", uid, want)
	}
}

// assertRetry: the deletion stopped with "try again", not on /logout.
func assertRetry(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	loc := w.Header().Get("Location")
	u, err := url.Parse(loc)
	if w.Code != http.StatusFound || err != nil || u.Path == "/logout" || u.Query().Get("err") != "error.generic" {
		t.Fatalf("got %d to %q, want a redirect with err=error.generic, not /logout", w.Code, loc)
	}
}

// rest-api failing to delete the records -- an old rest-api's 404, a refused
// internal claim -- keeps the session and the account: deleting it anyway
// leaves the records behind with nobody left to delete them. The text is
// "try again" whatever the cause: a bare 403 would otherwise read as a
// rights-holder block.
func TestDeleteAbortsOnRestAPIError(t *testing.T) {
	w, steps, _ := postDelete(t, func() error { return nil }, fmt.Errorf("%w url=/internal/private-trackers", api.ErrForbidden), nil, nil, nil)
	if got := strings.Join(steps, " "); got != "private-records" {
		t.Fatalf("steps [%s], want [private-records] only", got)
	}
	assertRetry(t, w)
}

// Vault failing to take the uid off a pledger list keeps the account too:
// the next try sends the lists again.
func TestDeleteAbortsOnVaultError(t *testing.T) {
	w, steps, _ := postDelete(t, func() error { return nil }, nil, errors.New("failed to remove the pledger of 0123456789abcdef0123456789abcdef01234567 from vault: connection refused"), nil, nil)
	if got := strings.Join(steps, " "); got != "private-records vault-uids" {
		t.Fatalf("steps [%s], want [private-records vault-uids] only", got)
	}
	assertRetry(t, w)
}

// Deleting the account's uploads on the seeder failing -- rest-api's 502, or
// below M1 -- keeps the account: once it is gone, upload_reserve goes with it
// and nothing names those uploads any more (decision № 3).
func TestDeleteAbortsOnSeederError(t *testing.T) {
	w, steps, _ := postDelete(t, func() error { return nil }, nil, nil, &api.UploadCallError{Op: "delete", Status: http.StatusBadGateway}, nil)
	if got := strings.Join(steps, " "); got != "private-records vault-uids seeder" {
		t.Fatalf("steps [%s], want [private-records vault-uids seeder] only", got)
	}
	assertRetry(t, w)
}

// Erasing the account's uploads failing keeps the account too: once the
// account is gone, the list of its uploads goes with it, and their pictures
// would stay in the buckets with nothing left to find them by.
func TestDeleteAbortsOnUploadsError(t *testing.T) {
	w, steps, _ := postDelete(t, func() error { return nil }, nil, nil, nil, errors.New("s3 down"))
	if got := strings.Join(steps, " "); got != "private-records vault-uids seeder uploads" {
		t.Fatalf("steps [%s], want [private-records vault-uids seeder uploads] only", got)
	}
	assertRetry(t, w)
}
