package web

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/webtor-io/web-ui/services/i18n"
)

// RedirectToSignIn sends the visitor to /login and, once signed in, back to
// this same URL: the path in the page's language, the query kept
// (/lib/movies?sort=2, /<hash>?file=…). from picks the login page's card
// (handlers/auth loginCardFor).
func RedirectToSignIn(c *gin.Context, from string) {
	lang := i18n.GetLang(c)
	returnURL := i18n.LangPath(lang, c.Request.URL.Path)
	if rq := c.Request.URL.RawQuery; rq != "" {
		returnURL += "?" + rq
	}
	v := url.Values{"from": {from}, "return-url": {returnURL}}
	c.Redirect(http.StatusFound, i18n.LangPath(lang, "/login")+"?"+v.Encode())
}

// RedirectNonCanonical 302-redirects any request whose Host header does
// not match the canonical domain to the same URI on redirectDomain.
// Used on staging: the deployment answers on its own hostname only,
// while the legacy public hostname (webtor.cc) still resolves to it and
// must bounce visitors to production. Implemented here rather than as
// an ingress-nginx redirect annotation because the controller's
// annotation validation rejects $request_uri, and a variable-free
// redirect would drop the path.
//
// 302, not 301: browsers cache 301 per-URL indefinitely, which would
// keep bouncing clients even after the hostnames are reshuffled.
// Returns nil when redirectDomain is empty (production).
//
// exempt lists hostnames this deployment also answers on in its own right —
// the S3 endpoint's dedicated host. Bouncing those would break every client:
// an S3 client does not follow a 302 to a different service, and a signature
// is not valid for the host it lands on anyway.
func RedirectNonCanonical(domain string, redirectDomain string, exempt ...string) gin.HandlerFunc {
	if redirectDomain == "" {
		return nil
	}
	target := strings.TrimSuffix(redirectDomain, "/")
	canonical := hostOnly(domain)
	allowed := map[string]bool{}
	for _, h := range exempt {
		allowed[hostOnly(h)] = true
	}
	return func(c *gin.Context) {
		host := hostOnly(c.Request.Host)
		if strings.EqualFold(host, canonical) || allowed[host] {
			c.Next()
			return
		}
		c.Redirect(http.StatusFound, target+c.Request.RequestURI)
		c.Abort()
	}
}

// hostOnly extracts a bare lowercase hostname from a URL or Host
// header value: scheme, path, and port are stripped.
func hostOnly(s string) string {
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	return strings.ToLower(s)
}
