package session

import (
	"maps"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pkg/errors"
)

// SignToken mints a token signed with the session secret: HS256, for
// audience, about sub (lower-cased), valid for ttl from now, with the extra
// claims. The standard claims win over an extra of the same name. The one
// signer behind every such token (handlers/resource torrent_link.go, the
// own add): audiences keep a token minted for one purpose from opening
// another.
func SignToken(secret, audience, sub string, ttl time.Duration, now time.Time, extra jwt.MapClaims) (string, error) {
	if secret == "" {
		return "", errors.Errorf("cannot sign a %s token without a secret", audience)
	}
	claims := jwt.MapClaims{}
	maps.Copy(claims, extra)
	claims["sub"] = strings.ToLower(sub)
	claims["aud"] = audience
	claims["iat"] = now.Unix()
	claims["exp"] = now.Add(ttl).Unix()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
}

// CheckToken validates a SignToken token against audience and sub at now:
// an HMAC signature by secret, the audience, the subject, and an expiry,
// which must be there. It returns the claims for the caller's extras.
func CheckToken(secret, audience, raw, sub string, now time.Time) (jwt.MapClaims, error) {
	if secret == "" {
		return nil, errors.Errorf("cannot verify a %s token without a secret", audience)
	}
	t, err := jwt.Parse(strings.TrimSpace(raw), func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return []byte(secret), nil
	}, jwt.WithAudience(audience), jwt.WithSubject(strings.ToLower(sub)), jwt.WithExpirationRequired(), jwt.WithTimeFunc(func() time.Time { return now }))
	if err != nil {
		return nil, errors.Wrapf(err, "invalid %s token", audience)
	}
	return t.Claims.(jwt.MapClaims), nil
}
