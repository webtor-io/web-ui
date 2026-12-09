package session

import (
	"slices"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
)

// The demo add: a resource this session opened from an item of the demo
// menu (DEMO_EXAMPLES) by its link -- a page, a file, a post. Its page shows
// no ads and shows the example's credit (handlers/resource get.go,
// common.DemoOf). The resource's id is rest-api's answer to the example's
// address, which only the load job learns: the job signs it on its redirect
// (DemoParam), the page records it here. Unlike the own add it is no key to
// the page and is kept for anyone, signed in or not: everyone sees ads.
const (
	// DemoParam is the redirect's query parameter carrying the token.
	DemoParam    = "demo"
	demoAudience = "demo"
	// demoKey holds "<id> <example key>" pairs, the last demoKept: the menu
	// has a handful of items, and the session is a 4 KB cookie.
	demoKey  = "demo-adds"
	demoKept = 10
)

// SignDemo mints the token a link's load puts on its redirect when the form
// posted the demo example of key (common.DemoExample.Key): the resource id
// came from that example's address. Good for OwnAddTTL.
func SignDemo(secret, id, key string, now time.Time) (string, error) {
	return SignToken(secret, demoAudience, id, OwnAddTTL, now, jwt.MapClaims{"example": key})
}

// CheckDemo validates a demo token for the resource id (CheckToken's
// signature, audience, subject and expiry) and returns the example's key.
func CheckDemo(secret, raw, id string, now time.Time) (string, error) {
	claims, err := CheckToken(secret, demoAudience, raw, id, now)
	if err != nil {
		return "", err
	}
	key, _ := claims["example"].(string)
	if key == "" {
		return "", errors.Errorf("%s token without an example", demoAudience)
	}
	return key, nil
}

// AddDemoFromToken records the resource id as opened from the demo example
// the token names, when raw is a valid demo token for id.
func AddDemoFromToken(c *gin.Context, secret, raw, id string, now time.Time) bool {
	key, err := CheckDemo(secret, raw, id, now)
	if err != nil {
		return false
	}
	entry := strings.ToLower(id) + " " + key
	s := sessions.Default(c)
	list, _ := s.Get(demoKey).([]string)
	if slices.Contains(list, entry) {
		return true
	}
	list = append(list, entry)
	if len(list) > demoKept {
		list = list[len(list)-demoKept:]
	}
	s.Set(demoKey, list)
	if err := s.Save(); err != nil {
		log.WithError(err).Warn("failed to save the session's demo adds")
	}
	return true
}

// DemoKeys are the keys of the demo examples this session opened the
// resource id from.
func DemoKeys(c *gin.Context, id string) []string {
	list, _ := sessions.Default(c).Get(demoKey).([]string)
	var keys []string
	for _, e := range list {
		if rid, key, ok := strings.Cut(e, " "); ok && strings.EqualFold(rid, id) {
			keys = append(keys, key)
		}
	}
	return keys
}
