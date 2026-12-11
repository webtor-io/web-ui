package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func withIdentityServer(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	ts := httptest.NewServer(h)
	old := PatreonIdentityURL
	PatreonIdentityURL = ts.URL
	t.Cleanup(func() { PatreonIdentityURL = old; ts.Close() })
}

func TestFetchPatreonIdentityReturnsIDWithoutEmail(t *testing.T) {
	withIdentityServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"id":"777","attributes":{}}}`))
	})
	u, err := FetchPatreonIdentity(context.Background(), http.DefaultClient, "tok")
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != "777" {
		t.Fatalf("id = %q", u.ID)
	}
}

func TestFetchPatreonIdentitySendsBearerToken(t *testing.T) {
	withIdentityServer(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"data":{"id":"1"}}`))
	})
	if _, err := FetchPatreonIdentity(context.Background(), http.DefaultClient, "tok"); err != nil {
		t.Fatal(err)
	}
}

func TestFetchPatreonIdentityFailsOnNon2xx(t *testing.T) {
	withIdentityServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	if _, err := FetchPatreonIdentity(context.Background(), http.DefaultClient, "tok"); err == nil {
		t.Fatal("expected error")
	}
}

func TestFetchPatreonIdentityFailsOnMissingID(t *testing.T) {
	withIdentityServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"attributes":{"email":"x@y"}}}`))
	})
	if _, err := FetchPatreonIdentity(context.Background(), http.DefaultClient, "tok"); err == nil {
		t.Fatal("expected error")
	}
}
