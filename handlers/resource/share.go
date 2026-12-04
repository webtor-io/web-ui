package resource

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	sv "github.com/webtor-io/web-ui/services/common"
)

// The bare-infohash fallback is sv.V1HashTokenR, a standalone 40-hex token —
// the same rule the search form applies to a pasted URL. Share-sheet input is
// arbitrary text and URLs, where the old lenient {5,40} first match turned
// nearly any shared link into a bogus magnet ("facebook.com/story/123" →
// btih:faceb) and truncated v2-only btmh digests into syntactically valid but
// nonexistent v1 hashes.

// share is the Web Share Target endpoint (manifest share_target): an
// installed PWA receives shared text from the Android share sheet here.
func (s *Handler) share(c *gin.Context) {
	path, ok := resolveSharePath(c.Query("title"), c.Query("text"), c.Query("url"))
	s.surveyShared(c, ok)
	if !ok {
		c.Redirect(http.StatusFound, "/")
		return
	}
	c.Redirect(http.StatusFound, path)
}

var shareWebURLR = regexp.MustCompile(`(?i)\bhttps?://\S+`)

// surveyShared hands the first web link of the shared fields (url, text,
// title) to the link survey, once per request.
func (s *Handler) surveyShared(c *gin.Context, accepted bool) {
	for _, f := range []string{"url", "text", "title"} {
		if l := shareWebURLR.FindString(c.Query(f)); l != "" {
			s.survey.Log("share", l, api.VisitorKey(c.Request, claimsUID(c)), auth.GetUserFromContext(c).HasAuth(), accepted)
			return
		}
	}
}

// resolveSharePath extracts a magnet URI or bare infohash from shared
// share-sheet fields and maps it onto the existing GET /:resource_id
// magnet route. Returns false when nothing streamable was shared.
func resolveSharePath(title, text, url string) (string, bool) {
	candidates := []string{url, text, title}
	for _, cand := range candidates {
		if m, ok := extractMagnet(cand); ok {
			if _, canonical, err := sv.ResolveQueryHash(m); err == nil {
				return "/" + canonical, true
			}
		}
	}
	for _, cand := range candidates {
		if h := sv.V1HashTokenR.FindString(cand); h != "" {
			return "/magnet:?xt=urn:btih:" + strings.ToLower(h), true
		}
	}
	return "", false
}

// extractMagnet cuts a magnet URI out of surrounding text, up to the
// first whitespace character.
func extractMagnet(s string) (string, bool) {
	i := strings.Index(s, "magnet:?")
	if i < 0 {
		return "", false
	}
	m := s[i:]
	if j := strings.IndexFunc(m, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r'
	}); j >= 0 {
		m = m[:j]
	}
	return m, true
}
