package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pkg/errors"
)

const (
	uploadsTestID  = "9c5db5752b7c0123456789abcdef0123456789ab"
	uploadsTestUID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// fixtureViewer is the viewer of the contract's fixture A (§1.2).
var fixtureViewer = Claims{Uid: uploadsTestUID, SessionID: "session", Domain: "example.org",
	Agent: "agent/1.0", RemoteAddress: "192.0.2.10"}

// The three calls go to rest-api's /internal/uploads with web-ui's own
// claims: the upload rides in the path or the body, never in X-Token.
func TestUploadCallsGoToRestAPI(t *testing.T) {
	type call struct {
		path   string
		body   []byte
		length int64
		claims jwt.MapClaims
	}
	var mu sync.Mutex
	var calls []call
	s := restAPIStub(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c := call{r.Method + " " + r.URL.EscapedPath() + "?" + r.URL.RawQuery, b, r.ContentLength, claimsOf(t, r)}
		mu.Lock()
		calls = append(calls, c)
		mu.Unlock()
		if r.Method == http.MethodPost {
			_, _ = io.WriteString(w, `{"id":"`+uploadsTestID+`","token":"t"}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	ctx := context.Background()
	want := &UploadToken{ID: uploadsTestID, Token: "t"}
	req := &UploadTokenRequest{Up: "new", Lim: 10737418240, Exp: 1798761600, Viewer: ViewerOf(&fixtureViewer)}
	if tok, err := s.IssueUploadToken(ctx, req); err != nil || !reflect.DeepEqual(tok, want) {
		t.Errorf("IssueUploadToken new = %+v, %v; want %+v", tok, err, want)
	}
	add := *req
	add.ID, add.Up = uploadsTestID, "add"
	if tok, err := s.IssueUploadToken(ctx, &add); err != nil || !reflect.DeepEqual(tok, want) {
		t.Errorf("IssueUploadToken add = %+v, %v; want %+v", tok, err, want)
	}
	if err := s.SealUpload(ctx, uploadsTestID); err != nil {
		t.Errorf("SealUpload = %v", err)
	}
	for _, id := range []string{uploadsTestID, "a/b?c"} {
		if tombstoned, err := s.DeleteUpload(ctx, id); !tombstoned || err != nil {
			t.Errorf("DeleteUpload(%q) = %v, %v; want true, nil", id, tombstoned, err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	var paths []string
	for _, c := range calls {
		paths = append(paths, c.path)
	}
	wantPaths := []string{"POST /internal/uploads/token?", "POST /internal/uploads/token?",
		"PUT /internal/uploads/" + uploadsTestID + "?", "DELETE /internal/uploads/" + uploadsTestID + "?",
		"DELETE /internal/uploads/a%2Fb%3Fc?"}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Fatalf("requests %q, want %q", paths, wantPaths)
	}
	for _, c := range calls {
		if c.claims["internal"] != true {
			t.Errorf("%s: internal = %v, want true", c.path, c.claims["internal"])
		}
		for _, k := range []string{"uid", "hash", "up", "lim"} {
			if v, ok := c.claims[k]; ok {
				t.Errorf("%s: X-Token carries %s %v", c.path, k, v)
			}
		}
		if !strings.HasPrefix(c.path, "POST ") && c.length != 0 {
			t.Errorf("%s: Content-Length %d, want 0", c.path, c.length)
		}
	}
	var first, wantFirst, second map[string]any
	for _, j := range []struct {
		b []byte
		v *map[string]any
	}{
		{calls[0].body, &first},
		{[]byte(`{"up":"new","lim":10737418240,"exp":1798761600,"viewer":{"uid":"` + uploadsTestUID +
			`","sessionID":"session","domain":"example.org","role":"","rate":"","agent":"agent/1.0","remoteAddress":"192.0.2.10"}}`), &wantFirst},
		{calls[1].body, &second},
	} {
		if err := json.Unmarshal(j.b, j.v); err != nil {
			t.Fatalf("%s: %v", j.b, err)
		}
	}
	if !reflect.DeepEqual(first, wantFirst) {
		t.Errorf("the first body %v, want %v", first, wantFirst)
	}
	if second["id"] != uploadsTestID || second["up"] != "add" {
		t.Errorf("the second body %v, want id %s and up add", second, uploadsTestID)
	}
}

// Each call reads rest-api's answer by status alone. Anything but its success
// is a *UploadCallError naming the call and the status, and none, a 403 too,
// reads as a ban of the content (ErrForbidden).
func TestUploadCallAnswers(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(s *Api) (bool, error){
		"token": func(s *Api) (bool, error) {
			tok, err := s.IssueUploadToken(ctx, &UploadTokenRequest{Up: "new", Lim: 1, Exp: 1798761600, Viewer: ViewerOf(&fixtureViewer)})
			return tok != nil, err
		},
		"seal": func(s *Api) (bool, error) {
			err := s.SealUpload(ctx, uploadsTestID)
			return err == nil, err
		},
		"delete": func(s *Api) (bool, error) { return s.DeleteUpload(ctx, uploadsTestID) },
	}
	for _, c := range []struct {
		op     string
		status int
		ok     bool  // a token, a seal, a tombstone
		err    error // nil or the sentinel
	}{
		{"token", http.StatusOK, true, nil},
		{"seal", http.StatusNoContent, true, nil},
		{"seal", http.StatusGone, false, ErrUploadGone},
		{"delete", http.StatusNoContent, true, nil},
		{"delete", http.StatusGone, false, nil},
	} {
		ok, err := calls[c.op](answering(t, c.status, `{"error":"x"}`))
		if ok != c.ok || (c.err == nil && err != nil) || (c.err != nil && !errors.Is(err, c.err)) {
			t.Errorf("%s %d: %v, %v; want %v, %v", c.op, c.status, ok, err, c.ok, c.err)
		}
	}
	// The texts the criteria of the rollout read.
	texts := map[string]string{
		"delete 502": "upload delete: status 502",
		"seal 502":   "upload seal: status 502",
		"token 404":  "upload token: status 404: rest-api has no /internal/uploads",
	}
	for _, op := range []string{"token", "seal", "delete"} {
		for _, status := range []int{400, 403, 404, 500, 502, 503} {
			ok, err := calls[op](answering(t, status, `{"error":"x"}`))
			var ce *UploadCallError
			if ok || !errors.As(err, &ce) || *ce != (UploadCallError{Op: op, Status: status}) {
				t.Errorf("%s %d: %v, %v; want false and UploadCallError{%s, %d}", op, status, ok, err, op, status)
				continue
			}
			if errors.Is(err, ErrForbidden) || strings.Contains(err.Error(), "access is forbidden") {
				t.Errorf("%s %d: ErrForbidden: %v", op, status, err)
			}
			if want, ok := texts[fmt.Sprintf("%s %d", op, status)]; ok && err.Error() != want {
				t.Errorf("%s %d: %q, want %q", op, status, err, want)
			}
		}
	}
}

// rest-api's body may hold a token or a uid: no error of a call carries it.
func TestUploadCallErrorsCarryNoBody(t *testing.T) {
	ctx := context.Background()
	const secretBody = `{"error":"eyJhbGciOiJIUzI1NiJ9.SECRET.SIG uid aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
	clean := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: no error", name)
			return
		}
		for _, s := range []string{"SECRET", uploadsTestUID} {
			if strings.Contains(err.Error(), s) {
				t.Errorf("%s: %q carries %s", name, err, s)
			}
		}
	}
	for _, status := range []int{http.StatusForbidden, http.StatusInternalServerError} {
		s := answering(t, status, secretBody)
		_, err := s.IssueUploadToken(ctx, &UploadTokenRequest{Up: "new", Lim: 1, Exp: 1798761600})
		clean(fmt.Sprintf("token %d", status), err)
		clean(fmt.Sprintf("seal %d", status), s.SealUpload(ctx, uploadsTestID))
		_, err = s.DeleteUpload(ctx, uploadsTestID)
		clean(fmt.Sprintf("delete %d", status), err)
	}
	s := answering(t, http.StatusOK, `{"id":7,"token":"eyJSECRET"}`)
	tok, err := s.IssueUploadToken(ctx, &UploadTokenRequest{Up: "new", Lim: 1, Exp: 1798761600})
	if tok != nil {
		t.Errorf("token 200, a number for id: %+v, want none", tok)
	}
	clean("token 200, a number for id", err)
}

// A failure on the way names the call and the endpoint, not the address it
// was sent to; a refused connection says so, which the user sees as the
// service being unavailable.
func TestUploadCallsTransport(t *testing.T) {
	ctx := context.Background()
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	for _, c := range []struct {
		name    string
		s       *Api
		refused bool
	}{
		{"aborted", restAPIStub(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }), false},
		{"closed", func() *Api { s := restAPIStub(t, nil); s.url = dead.URL; return s }(), true},
	} {
		_, terr := c.s.IssueUploadToken(ctx, &UploadTokenRequest{Up: "new", Lim: 1, Exp: 1798761600})
		_, derr := c.s.DeleteUpload(ctx, uploadsTestID)
		for op, err := range map[string]error{"token": terr, "seal": c.s.SealUpload(ctx, uploadsTestID), "delete": derr} {
			if err == nil {
				t.Errorf("%s, %s: no error", c.name, op)
				continue
			}
			msg := err.Error()
			if !strings.HasPrefix(msg, "upload "+op+": ") || !strings.Contains(msg, uploadsPath) {
				t.Errorf("%s, %s: %q, want it to start with %q and name %s", c.name, op, msg, "upload "+op+": ", uploadsPath)
			}
			if strings.Contains(msg, c.s.url) {
				t.Errorf("%s, %s: %q carries the stub's address %s", c.name, op, msg, c.s.url)
			}
			if c.refused && !strings.Contains(msg, "connection refused") {
				t.Errorf("%s, %s: %q, want connection refused", c.name, op, msg)
			}
		}
	}
}

// Without a secret, or through RapidAPI, nothing is sent: rest-api could not
// verify internal, and RapidAPI has no /internal/.
func TestUploadCallsOff(t *testing.T) {
	ctx := context.Background()
	stub := func(n *atomic.Int32) *Api {
		return restAPIStub(t, func(w http.ResponseWriter, _ *http.Request) {
			n.Add(1)
			w.WriteHeader(http.StatusNoContent)
		})
	}
	if !stub(new(atomic.Int32)).UploadCallsAvailable() {
		t.Error("a secret and no RapidAPI: calls are off")
	}
	for _, c := range []struct {
		name string
		off  func(s *Api)
	}{
		{"no secret", func(s *Api) { s.secret = "" }},
		{"rapidAPI", func(s *Api) { s.rapidAPI = true }},
	} {
		var n atomic.Int32
		s := stub(&n)
		c.off(s)
		if s.UploadCallsAvailable() {
			t.Errorf("%s: calls are available", c.name)
		}
		_, terr := s.IssueUploadToken(ctx, &UploadTokenRequest{Up: "new", Lim: 1, Exp: 1798761600})
		tombstoned, derr := s.DeleteUpload(ctx, uploadsTestID)
		for op, err := range map[string]error{"token": terr, "seal": s.SealUpload(ctx, uploadsTestID), "delete": derr} {
			if !errors.Is(err, ErrUploadCallsOff) {
				t.Errorf("%s, %s: %v, want ErrUploadCallsOff", c.name, op, err)
			}
		}
		if tombstoned {
			t.Errorf("%s: delete tombstoned", c.name)
		}
		if got := n.Load(); got != 0 {
			t.Errorf("%s: %d requests, want 0", c.name, got)
		}
	}
}

func TestViewerOfCopiesSevenClaims(t *testing.T) {
	c := fixtureViewer
	c.Rate, c.Role = "10M", "free"
	c.Hash, c.Rules, c.Internal, c.Up, c.Lim = cacheTestHash, []Rule{{Kind: "grace"}}, true, "add", 1
	c.Subject = "s"
	want := UploadViewer{UID: uploadsTestUID, SessionID: "session", Domain: "example.org", Role: "free", Rate: "10M",
		Agent: "agent/1.0", RemoteAddress: "192.0.2.10"}
	if got := ViewerOf(&c); got != want {
		t.Errorf("ViewerOf = %+v, want %+v", got, want)
	}
}

// jsonKeys is the keys of v's JSON object.
func jsonKeys(t *testing.T, v any) map[string]bool {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for k := range m {
		keys[k] = true
	}
	return keys
}

// Every claim of Claims is the viewer's or one a write token sets or drops
// itself (contract §1.2): a new one fails here instead of vanishing from the
// write tokens rest-api signs.
func TestViewerCoversClaims(t *testing.T) {
	at := jwt.NewNumericDate(time.Unix(1798761600, 0))
	c := Claims{
		RegisteredClaims: jwt.RegisteredClaims{Issuer: "i", Subject: "s", Audience: jwt.ClaimStrings{"a"},
			ExpiresAt: at, NotBefore: at, IssuedAt: at, ID: "j"},
		Rate: "10M", Role: "free", SessionID: "session", Domain: "example.org", Agent: "agent/1.0", RemoteAddress: "192.0.2.10",
		Hash: uploadsTestID, Rules: []Rule{{Kind: "grace"}}, Uid: uploadsTestUID, Internal: true, Up: "add", Lim: 1,
	}
	want := jsonKeys(t, UploadViewer{})
	for _, k := range []string{"iss", "sub", "aud", "exp", "nbf", "iat", "jti", "hash", "rules", "internal", "up", "lim"} {
		want[k] = true
	}
	if got := jsonKeys(t, &c); !reflect.DeepEqual(got, want) {
		t.Errorf("keys %v, want %v: a claim of Claims is neither the viewer's nor a known non-viewer one: add it to UploadViewer and to rest-api's uploadViewer", got, want)
	}
}

// The contract's fixtures A and B (§1.2), verbatim.
const (
	wireFixtureA = `{"exp":1798761600,"sessionID":"session","domain":"example.org","agent":"agent/1.0",
   "remoteAddress":"192.0.2.10","hash":"9c5db5752b7c0123456789abcdef0123456789ab",
   "uid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","up":"new","lim":10737418240}`
	wireFixtureB = `{"exp":1798761600,"rate":"10M","role":"free","sessionID":"session","domain":"example.org",
   "agent":"agent/1.0","remoteAddress":"192.0.2.10","hash":"9c5db5752b7c0123456789abcdef0123456789ab",
   "uid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","up":"add","lim":1}`
)

// A write token's payload, built the way web-ui's Grant built it at 45211ce,
// is the contract's fixture: rest-api's token for the same viewer is the same
// to torrent-http-proxy and the seeder.
func TestWriteTokenWireForm(t *testing.T) {
	grant := func(ac Claims, up string, lim int64) map[string]any {
		c := ac
		c.Hash, c.Rules, c.Internal, c.Up, c.Lim = uploadsTestID, nil, false, up, lim
		c.RegisteredClaims = jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Unix(1798761600, 0))}
		b, err := json.Marshal(&c)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	a := fixtureViewer
	a.Hash, a.Rules, a.Internal = cacheTestHash, []Rule{{Kind: "grace"}}, true
	b := a
	b.Role, b.Rate = "free", "10M"
	for _, c := range []struct {
		name, fixture string
		got           map[string]any
	}{
		{"A", wireFixtureA, grant(a, "new", 10737418240)},
		{"B", wireFixtureB, grant(b, "add", 1)},
	} {
		var want map[string]any
		if err := json.Unmarshal([]byte(c.fixture), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(c.got, want) {
			t.Errorf("fixture %s: %v, want %v", c.name, c.got, want)
		}
	}
}
