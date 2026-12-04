package resource

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	ra "github.com/webtor-io/rest-api/services"
)

func TestTorrentFileToken(t *testing.T) {
	const secret = "s3cret"
	const hash = "08ada5a7a6183aae1e09d831df6748d566095a10"
	now := time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC)
	tok, err := SignTorrentFileToken(secret, hash, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckTorrentFileToken(secret, tok, hash, now.Add(time.Hour)); err != nil {
		t.Fatalf("fresh token rejected: %v", err)
	}
	if err := CheckTorrentFileToken(secret, tok, strings.ToUpper(hash), now); err != nil {
		t.Fatalf("infohash case must not matter: %v", err)
	}
	cases := []struct {
		name   string
		raw    string
		hash   string
		secret string
		at     time.Time
	}{
		{"expired", tok, hash, secret, now.Add(torrentFileTokenTTL + time.Minute)},
		{"other torrent", tok, "0000000000000000000000000000000000000000", secret, now},
		{"other secret", tok, hash, "other", now},
		{"empty", "", hash, secret, now},
		{"garbage", "not-a-token", hash, secret, now},
	}
	for _, c := range cases {
		if err := CheckTorrentFileToken(c.secret, c.raw, c.hash, c.at); err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
}

// A token signed for another audience with the same secret must not open a
// .torrent — the unsubscribe links in release emails share the secret.
func TestTorrentFileTokenRejectsOtherAudience(t *testing.T) {
	const secret = "s3cret"
	const hash = "08ada5a7a6183aae1e09d831df6748d566095a10"
	now := time.Now()
	tok, err := SignTorrentFileToken(secret, hash, now)
	if err != nil {
		t.Fatal(err)
	}
	// Re-sign the same claims under a different audience by tampering the
	// audience through the public helper is impossible, so mint one directly.
	other := mintForAudience(t, secret, hash, "release-subscription-unsubscribe", now)
	if err := CheckTorrentFileToken(secret, other, hash, now); err == nil {
		t.Fatal("token for another audience accepted")
	}
	if err := CheckTorrentFileToken(secret, tok, hash, now); err != nil {
		t.Fatal(err)
	}
}

// A token with the right claims but no expiry opens neither the .torrent nor
// the status stream: an expiry is required (session.CheckToken), not just
// checked when present.
func TestResourceTokensNeedAnExpiry(t *testing.T) {
	const secret = "s3cret"
	const hash = "08ada5a7a6183aae1e09d831df6748d566095a10"
	now := time.Now()
	for aud, check := range map[string]func(secret, raw, infohash string, now time.Time) error{
		torrentFileAudience: CheckTorrentFileToken,
		statusAudience:      CheckStatusToken,
	} {
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub": hash, "aud": aud, "iat": now.Unix(),
		}).SignedString([]byte(secret))
		if err != nil {
			t.Fatal(err)
		}
		if check(secret, tok, hash, now) == nil {
			t.Errorf("%s: a token without an expiry is accepted", aud)
		}
	}
}

func TestTorrentFileURLFallsBackWithoutSecret(t *testing.T) {
	gd := &ExtendedResource{ResourceResponse: &ra.ResourceResponse{ID: "08ada5a7a6183aae1e09d831df6748d566095a10"}}
	if got := NewHelper("").TorrentFileURL(gd); got != "/"+gd.ID+".torrent" {
		t.Fatalf("no secret: %s", got)
	}
	got := NewHelper("s3cret").TorrentFileURL(gd)
	if !strings.HasPrefix(got, "/"+gd.ID+".torrent?token=") {
		t.Fatalf("signed: %s", got)
	}
	if err := CheckTorrentFileToken("s3cret", strings.TrimPrefix(got, "/"+gd.ID+".torrent?token="), gd.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// A status token opens only the status stream of its own resource, for an
// hour; the .torrent token of the same resource does not open the stream.
func TestStatusToken(t *testing.T) {
	const secret = "s3cret"
	const hash = "08ada5a7a6183aae1e09d831df6748d566095a10"
	now := time.Date(2026, 9, 7, 19, 0, 0, 0, time.UTC)
	tok, err := SignStatusToken(secret, hash, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckStatusToken(secret, tok, hash, now.Add(30*time.Minute)); err != nil {
		t.Fatalf("fresh status token rejected: %v", err)
	}
	if err := CheckStatusToken(secret, tok, hash, now.Add(statusTokenTTL+time.Minute)); err == nil {
		t.Fatal("expired status token accepted")
	}
	if err := CheckStatusToken(secret, tok, "0000000000000000000000000000000000000000", now); err == nil {
		t.Fatal("status token accepted for another resource")
	}
	fileTok, _ := SignTorrentFileToken(secret, hash, now)
	if err := CheckStatusToken(secret, fileTok, hash, now); err == nil {
		t.Fatal(".torrent token opened the status stream")
	}
	if err := CheckTorrentFileToken(secret, tok, hash, now); err == nil {
		t.Fatal("status token fetched the .torrent")
	}
	if got := NewHelper("").StatusToken(hash); got != "" {
		t.Fatalf("no secret must mean no token, got %q", got)
	}
}
