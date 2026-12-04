// Package linktest is what the tests of a link's errors share: rest-api's
// answers that quote the link in forms an exact cut misses, and the check
// that none of the link is left behind.
package linktest

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Link is what a visitor sends: a user:pass@, and a private tracker's key in
// its path and in its query.
const Link = "https://user:pw@tracker.invalid/dl/KEY0123/a.torrent?passkey=SECRET0"

// quoted is Link as rest-api might quote it: as sent, normalized (the host
// upper-cased, no user:pass@), escaped as a query value, and with its path
// and query escaped otherwise.
var quoted = strings.Join([]string{
	Link,
	"https://TRACKER.INVALID/dl/KEY0123/a.torrent?passkey=SECRET0",
	url.QueryEscape(Link),
	"https://user:pw@tracker.invalid/dl/%4BEY0123/a.torrent?passkey=%53ECRET0",
}, " ")

// Answer is rest-api's answer to POST /resource quoting Link, and Want, what
// a link's error says of it instead.
type Answer struct {
	Name, Body, Want string
	Status           int
}

func jsonBody(v map[string]string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Answers are an error without a code, a body that is not JSON (which the
// client prints as decimal bytes) and a link_* refusal.
var Answers = []Answer{
	{Name: "500 JSON", Status: http.StatusInternalServerError, Want: "status=500",
		Body: jsonBody(map[string]string{"error": "failed to fetch " + quoted})},
	{Name: "502 not JSON", Status: http.StatusBadGateway, Want: "status=502",
		Body: "bad gateway: " + quoted},
	{Name: "422 link_refused", Status: http.StatusUnprocessableEntity, Want: "status=422 code=link_refused",
		Body: jsonBody(map[string]string{"error": "refused " + quoted, "code": "link_refused"})},
}

var (
	bytesR   = regexp.MustCompile(`\[\d+(?: \d+)*\]`)
	escapedR = regexp.MustCompile(`%[0-9a-fA-F]{2}`)
)

// LeftBehind is every piece of Link found in out: its host (unless hostOK,
// for scheme://host, which a refusal of the form keeps), path, key and
// user:pass, in any case, escaped once or twice, or printed as a []byte.
func LeftBehind(out string, hostOK bool) []string {
	for _, m := range bytesR.FindAllString(out, -1) {
		var b []byte
		for _, f := range strings.Fields(strings.Trim(m, "[]")) {
			n, _ := strconv.Atoi(f)
			b = append(b, byte(n))
		}
		out += " " + string(b)
	}
	for range 2 {
		out = escapedR.ReplaceAllStringFunc(out, func(s string) string {
			b, _ := hex.DecodeString(s[1:])
			return string(b)
		})
	}
	out = strings.ToLower(out)
	words := []string{"/dl/", "key0123", "secret0", "user:pw"}
	if !hostOK {
		words = append(words, "tracker.invalid")
	}
	var left []string
	for _, w := range words {
		if strings.Contains(out, w) {
			left = append(left, w)
		}
	}
	return left
}
