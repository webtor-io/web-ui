package web

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
)

// RedirectToSignIn sends the visitor to /login and, once signed in, back to
// this same URL: the path in the page's language, as it was sent, the query
// kept (/lib/movies?sort=2, /<hash>?file=…), within maxReturnURL
// (signInReturnURL). from picks the login page's card (handlers/auth
// loginCardFor).
func RedirectToSignIn(c *gin.Context, from string) {
	lang := i18n.GetLang(c)
	v := url.Values{"from": {from}, "return-url": {signInReturnURL(lang, c.Request.URL)}}
	c.Redirect(http.StatusFound, i18n.LangPath(lang, "/login")+"?"+v.Encode())
}

// SignInFirst answers a visitor a flag asks to sign in (handlers/session
// ResourceLinks): a page goes to the login form, with from's card, and comes
// back to the same URL afterwards; a script gets an empty 401, as from
// auth.HasAuth, which lib/async.js turns into that navigation. Neither
// carries anything of the resource, and neither is kept by a cache or an
// index. The refusal is logged with reason (the flag) and surface.
func SignInFirst(c *gin.Context, from, surface, reason string) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Robots-Tag", "noindex")
	if !auth.IsNavigation(c.Request) {
		session.LogRefusal(reason, surface, http.StatusUnauthorized)
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	session.LogRefusal(reason, surface, http.StatusFound)
	RedirectToSignIn(c, from)
}

// maxReturnURL bounds the return URL /login keeps in the session. The
// session is at most 4096 bytes and also holds the own-add list (50 hashes)
// and the player's track choices; over that its save fails and the way back
// is lost. A magnet with a few dozen trackers alone runs past 1 KB.
const maxReturnURL = 1024

// signInReturnURL is u in lang, path as it was sent: the percent-encoded
// magnet of the OS magnet: handler stays encoded, so a "%23" in its name does
// not turn into a fragment, and the way back is the very request that was
// refused. Longer than maxReturnURL, a magnet loses its trackers, then
// everything but its infohash, and comes back as /magnet:?…; any other URL
// loses its query; a path still too long (an encoded magnet's is the magnet)
// comes back home.
func signInReturnURL(lang string, u *url.URL) string {
	path := i18n.LangPath(lang, u.EscapedPath())
	full := path
	if u.RawQuery != "" {
		full += "?" + u.RawQuery
	}
	if len(full) <= maxReturnURL {
		return full
	}
	m := MagnetPathQuery(u)
	if u.Path == "/ext/magnet" {
		// Its query only carries the magnet: an empty /ext/magnet loads
		// nothing, and signed in, /magnet:?… loads the same torrent.
		m = u.Query().Get("url")
	}
	if !strings.HasPrefix(m, "magnet:") {
		return orHome(lang, path)
	}
	// As the magnet route reads it: path + RawQuery loses the "?".
	params := strings.Split(strings.TrimPrefix(m[len("magnet:"):], "?"), "&")
	for _, keep := range []func(key string) bool{
		func(k string) bool { return k != "tr" },
		func(k string) bool { return k == "xt" },
	} {
		var kept []string
		for _, p := range params {
			if k, _, _ := strings.Cut(p, "="); keep(k) {
				kept = append(kept, p)
			}
		}
		// A "#" decoded out of the encoded form would start a fragment, and
		// take whatever follows it, xt included.
		short := i18n.LangPath(lang, "/magnet:?"+strings.ReplaceAll(strings.Join(kept, "&"), "#", "%23"))
		if len(short) <= maxReturnURL {
			return short
		}
	}
	return orHome(lang, path)
}

func orHome(lang, path string) string {
	if len(path) > maxReturnURL {
		return i18n.LangPath(lang, "/")
	}
	return path
}

// MagnetPathQuery is the magnet a /magnet… URL carries, as the magnet route
// reads it: path and query of /magnet:?xt=… ("magnet:xt=…", the "?" lost),
// or the whole path of the OS magnet: handler's /magnet%3A%3Fxt%3D…, which
// arrives decoded. "" for any other path.
func MagnetPathQuery(u *url.URL) string {
	if !strings.HasPrefix(u.Path, "/magnet") {
		return ""
	}
	return strings.TrimPrefix(u.Path, "/") + u.RawQuery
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

// SignInURL is the /login link for a template: from names the source (the
// login page's card), returnPath is where to come back to, in lang. No way
// back is sent for an empty path, a sign-in page (/login has its own way
// back; /logout and /auth/ would loop), or a value over maxReturnURL (the
// session save would fail: see maxReturnURL).
// ponytail: returnPath is the decoded path without query, so a sign-in from
// /<hash>?file=… returns to the torrent root, and a '#' inside a magnet name
// is not escaped as signInReturnURL does; both are accepted ceilings.
func SignInURL(lang, from, returnPath string) string {
	v := url.Values{"from": {from}}
	p, _, _ := strings.Cut(returnPath, "?")
	if ret := i18n.LangPath(lang, returnPath); returnPath != "" &&
		p != "/login" && p != "/logout" && !strings.HasPrefix(p, "/auth/") &&
		len(ret) <= maxReturnURL {
		v.Set("return-url", ret)
	}
	return i18n.LangPath(lang, "/login") + "?" + v.Encode()
}
