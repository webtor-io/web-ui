package session

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// The own-add token opens only the torrent it names, for the session key it
// was signed for, for OwnAddTTL; a token minted for another purpose with the
// same secret opens nothing.
func TestOwnAddToken(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef01234567"
	now := time.Now()
	tok, err := SignOwnAdd("s", "k1", h, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckOwnAdd("s", tok, "k1", h, now.Add(9*time.Minute)); err != nil {
		t.Errorf("valid token refused: %v", err)
	}
	for name, err := range map[string]error{
		"another id":     CheckOwnAdd("s", tok, "k1", "fedcba9876543210fedcba9876543210fedcba98", now),
		"another key":    CheckOwnAdd("s", tok, "k2", h, now),
		"empty key":      CheckOwnAdd("s", tok, "", h, now),
		"another secret": CheckOwnAdd("s2", tok, "k1", h, now),
		"now+11m":        CheckOwnAdd("s", tok, "k1", h, now.Add(11*time.Minute)),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// The same claims under the .torrent link's audience (SignTorrentFileToken).
	other, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": h, "aud": "torrent-file", "key": "k1", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}).SignedString([]byte("s"))
	if err != nil {
		t.Fatal(err)
	}
	if CheckOwnAdd("s", other, "k1", h, now) == nil {
		t.Error("a torrent-file token is accepted as an own add")
	}
	// The own add's claims without an expiry (session.CheckToken).
	forever, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": h, "aud": "own-add", "key": "k1", "iat": now.Unix(),
	}).SignedString([]byte("s"))
	if err != nil {
		t.Fatal(err)
	}
	if CheckOwnAdd("s", forever, "k1", h, now) == nil {
		t.Error("a token without an expiry is accepted as an own add")
	}
	// A key-less token checked against no key: still nothing.
	keyless, err := SignOwnAdd("s", "", h, now)
	if err == nil && CheckOwnAdd("s", keyless, "", h, now) == nil {
		t.Error("an empty key opens an empty key's token")
	}
}
