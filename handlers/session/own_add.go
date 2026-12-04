package session

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
)

// A link (LINKS) has no infohash before its load job asks rest-api, so the
// form cannot record it as the session's own add the way it records a
// magnet (AddResource in POST /). The job signs its redirect instead, with
// a key this session holds, and the resource page takes a valid token as
// the session's add: a guest under RESOURCE_LINKS_REQUIRE_SIGN_IN opens the
// torrent their link resolved to, and nobody else does.
const (
	// OwnAddParam is the redirect's query parameter carrying the token.
	OwnAddParam = "own"
	// OwnAddTTL: the job signs at its redirect, so the token only has to
	// outlive the way from the job's last log line to the page.
	OwnAddTTL = 10 * time.Minute

	ownKeyKey      = "own-key"
	ownAddAudience = "own-add"
)

// OwnKey is this session's own-add key, created and saved on first use.
//
// A key of its own, not the session's ID: the cookie store (no Redis) has
// an empty ID, and the cookie's value changes on every save, so neither
// names the session from the POST to the page after the job
// (services/api/api.go, GenerateSessionID).
func OwnKey(c *gin.Context) string {
	s := sessions.Default(c)
	if k, _ := s.Get(ownKeyKey).(string); k != "" {
		return k
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails (crypto/rand, Go 1.24+)
	k := hex.EncodeToString(b)
	s.Set(ownKeyKey, k)
	if err := s.Save(); err != nil {
		log.WithError(err).Warn("failed to save the session's own-add key")
	}
	return k
}

// SignOwnAdd mints the token the load job puts on a link's redirect: the
// torrent id, for the session holding key, for OwnAddTTL.
//
// A copy of handlers/resource signResourceToken plus the key claim: that
// package imports this one, and its signature has no room for the key.
func SignOwnAdd(secret, key, id string, now time.Time) (string, error) {
	if secret == "" {
		return "", errors.Errorf("cannot sign an %s token without a secret", ownAddAudience)
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": strings.ToLower(id),
		"aud": ownAddAudience,
		"key": key,
		"iat": now.Unix(),
		"exp": now.Add(OwnAddTTL).Unix(),
	}).SignedString([]byte(secret))
}

// CheckOwnAdd validates an own-add token for the torrent id and the session
// key: signature, audience, subject, expiry, and the key, which must not be
// empty. A copy of handlers/resource checkResourceToken plus the key.
func CheckOwnAdd(secret, raw, key, id string, now time.Time) error {
	if secret == "" {
		return errors.Errorf("cannot verify an %s token without a secret", ownAddAudience)
	}
	if key == "" {
		return errors.Errorf("no session key for an %s token", ownAddAudience)
	}
	t, err := jwt.Parse(strings.TrimSpace(raw), func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return []byte(secret), nil
	}, jwt.WithAudience(ownAddAudience), jwt.WithSubject(strings.ToLower(id)), jwt.WithExpirationRequired(), jwt.WithTimeFunc(func() time.Time { return now }))
	if err != nil {
		return errors.Wrapf(err, "invalid %s token", ownAddAudience)
	}
	if k, _ := t.Claims.(jwt.MapClaims)["key"].(string); k != key {
		return errors.Errorf("%s token of another session", ownAddAudience)
	}
	return nil
}

// AddOwnFromToken records the torrent id as this session's own add when raw
// is a valid token for it and this session's key. A session without a key
// (another browser) is not given one: it cannot hold the token's.
func AddOwnFromToken(c *gin.Context, secret, raw, id string, now time.Time) bool {
	key, _ := sessions.Default(c).Get(ownKeyKey).(string)
	if CheckOwnAdd(secret, raw, key, id, now) != nil {
		return false
	}
	AddResource(c, id)
	return true
}
