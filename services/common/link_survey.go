package common

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"

	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
)

// LinkSurvey is the 7-day survey of web links pasted into the form and the
// share target (url-import E0 0.2): the shape of the link and keyed hashes,
// never the address. Remove it a week after it is switched on.
type LinkSurvey struct{ secret []byte }

// NewLinkSurvey is nil, and says so, without LINK_SURVEY_SECRET.
func NewLinkSurvey(c *cli.Context) *LinkSurvey {
	secret := c.String(LinkSurveySecretFlag)
	if secret == "" {
		log.Info("link survey: off, LINK_SURVEY_SECRET is not set")
		return nil
	}
	log.Info("link survey: on")
	return &LinkSurvey{secret: []byte(secret)}
}

// A host with a path: "Sintel.mkv" is a file name, not a link.
var surveyHostPathR = regexp.MustCompile(`^(?i)[a-z0-9-]+(\.[a-z0-9-]+)*\.[a-z]{2,}(:\d+)?/\S*$`)

var (
	surveyMediaExt = setOf("mp4 m4v mkv webm avi mov wmv flv mpg mpeg ts m2ts 3gp ogv mp3 m4a m4b aac flac ogg oga opus wav wma")
	surveyPageExt  = setOf("html htm php asp aspx jsp shtml")
)

func setOf(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// Log writes one "link survey" line when query is a web link and says so.
// Nil-safe.
func (s *LinkSurvey) Log(surface, query, visitor string, signedIn, accepted bool) bool {
	if s == nil {
		return false
	}
	q := strings.TrimSpace(query)
	scheme := "none"
	switch {
	case hasPrefixFold(q, "https://"):
		scheme = "https"
	case hasPrefixFold(q, "http://"):
		scheme = "http"
	case hasPrefixFold(q, "www."), surveyHostPathR.MatchString(q):
	default:
		return false
	}
	if q == "" || strings.IndexFunc(q, unicode.IsSpace) >= 0 {
		return false
	}
	pathKind, norm := "other", q
	raw := q
	if scheme == "none" {
		raw = "http://" + q
	}
	if u, err := url.Parse(raw); err == nil {
		pathKind, norm = surveyPathKind(u.Path), surveyNorm(u)
	}
	log.WithFields(log.Fields{
		"surface":     surface,
		"scheme":      scheme,
		"path":        pathKind,
		"hex40":       V1HashTokenR.MatchString(q),
		"signed_in":   signedIn,
		"accepted":    accepted,
		"query_len":   len(query),
		"url_mac":     s.mac("url", norm),
		"visitor_mac": s.mac("visitor", visitor),
	}).Info("link survey")
	return true
}

func (s *LinkSurvey) mac(kind, v string) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(kind + "\x00" + v))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

func surveyPathKind(p string) string {
	if p == "" || p == "/" {
		return "root"
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(path.Base(p)), "."))
	switch {
	case ext == "torrent":
		return "torrent_file"
	case surveyMediaExt[ext]:
		return "media_ext"
	case ext == "" || surveyPageExt[ext]:
		return "page"
	}
	return "other"
}

// surveyNorm is the subset of the spec's norm: scheme and host lower case,
// default port, fragment dropped, empty path "/". Path, its case, query,
// "www." and http vs https stay as they are.
func surveyNorm(u *url.URL) string {
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" && !(scheme == "http" && p == "80") && !(scheme == "https" && p == "443") {
		host += ":" + p
	}
	if u.User != nil {
		host = u.User.String() + "@" + host
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	out := scheme + "://" + host + p
	if u.ForceQuery || u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}
