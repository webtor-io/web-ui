package web

import (
	"bufio"
	"net"
	"net/http"
	"strings"

	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/helpers"
)

// sameSiteRedirects is the last word on every redirect this server writes,
// gin's, i18n's and the protocol handlers' alike: a Location that begins as a
// path of this site and that a browser would open on another ("//host/x",
// "/\host/x") goes out as the home page. Such a Location is always a mistake,
// made of a request's own path or of a return address. A redirect that means
// to leave the site (a checkout, a sign-in provider, a file's own host) names
// its scheme, and is not touched: where that address comes from is its
// handler's to check.
func sameSiteRedirects(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&sameSiteWriter{w}, r)
	})
}

// sameSiteWriter also hands on what gin asks of a server's ResponseWriter by
// type: Flush for the event streams, Hijack and CloseNotify.
type sameSiteWriter struct{ http.ResponseWriter }

func (w *sameSiteWriter) WriteHeader(code int) {
	if loc := w.Header().Get("Location"); code >= 300 && code < 400 && namesHostAsPath(loc) {
		log.WithField("location", helpers.RedactURL(loc)).Warn("redirect to another site by a path, sent home instead")
		w.Header().Set("Location", "/")
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *sameSiteWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *sameSiteWriter) Flush() { w.ResponseWriter.(http.Flusher).Flush() }

func (w *sameSiteWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.ResponseWriter.(http.Hijacker).Hijack()
}

func (w *sameSiteWriter) CloseNotify() <-chan bool {
	return w.ResponseWriter.(http.CloseNotifier).CloseNotify()
}

// namesHostAsPath says whether a browser reads loc as "//host/…". As the URL
// standard has it: spaces and control characters in front are dropped, tabs
// and line ends anywhere, and "\" is "/".
func namesHostAsPath(loc string) bool {
	loc = strings.TrimLeftFunc(loc, func(r rune) bool { return r <= ' ' })
	loc = strings.NewReplacer("\t", "", "\n", "", "\r", "", `\`, "/").Replace(loc)
	return strings.HasPrefix(loc, "//")
}
