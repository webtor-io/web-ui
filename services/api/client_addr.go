package api

import (
	"net"
	"net/http"
	"strings"

	"github.com/webtor-io/web-ui/services/egress"
)

// cloudflareRanges are Cloudflare's published edge ranges
// (https://www.cloudflare.com/ips-v4, https://www.cloudflare.com/ips-v6),
// copied 2026-12-03 without re-fetching them; refresh from those two URLs.
// A hop outside them sending CF-Connecting-IP is a client writing its own.
var cloudflareRanges = func() []*net.IPNet {
	var out []*net.IPNet
	for _, s := range strings.Fields(`
		173.245.48.0/20 103.21.244.0/22 103.22.200.0/22 103.31.4.0/22
		141.101.64.0/18 108.162.192.0/18 190.93.240.0/20 188.114.96.0/20
		197.234.240.0/22 198.41.128.0/17 162.158.0.0/15 104.16.0.0/13
		104.24.0.0/14 172.64.0.0/13 131.0.72.0/22
		2400:cb00::/32 2606:4700::/32 2803:f800::/32 2405:b500::/32
		2405:8100::/32 2a06:98c0::/29 2c0f:f248::/32`) {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}()

func fromCloudflare(ip net.IP) bool {
	for _, n := range cloudflareRanges {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ClientAddr is the visitor's address as the nearest proxy saw it, in
// net.IP.String() form ("" when the TCP peer is unreadable).
//
// web-ui's TCP peer is the ingress controller (hostNetwork: false in
// helmfiles/common/values/nginx-ingress.yaml.gotmpl of the infra repo), so it
// is a private pod address. The ingress writes the address it accepted the
// connection from as the right element of X-Forwarded-For; anything left of
// it — there only when a proxy appends instead of replacing — is text the
// client sent, so the left element is the one a script picks for itself.
// Hence: a private peer means the right element if it parses, otherwise the
// peer; never an element further left. A private right element is returned
// as is: production has one ingress, and a second private hop would merely
// share one key among its visitors. A public peer talks to web-ui directly,
// and both headers are its own words.
//
// When the address so found is a Cloudflare edge, CF-Connecting-IP is the
// visitor; from anyone else the header is not trusted. In production, for
// traffic through Cloudflare, the result is the same CF-Connecting-IP that
// getRemoteAddress trusted unconditionally before this function existed.
func ClientAddr(r *http.Request) string {
	if ip := clientIP(r); ip != nil {
		return ip.String()
	}
	return ""
}

func clientIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return nil
	}
	if egress.IsPrivateIP(ip) {
		xff := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(xff) - 1; i >= 0; i-- {
			if v := strings.TrimSpace(xff[i]); v != "" {
				if right := net.ParseIP(v); right != nil {
					ip = right
				}
				break
			}
		}
	}
	if fromCloudflare(ip) {
		if cf := net.ParseIP(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); cf != nil {
			ip = cf
		}
	}
	return ip
}

// VisitorKey is the rate-limit bucket of a visitor: the account when signed
// in, otherwise ClientAddr — for IPv6 its /64, which one subscriber gets
// whole and can rotate through freely.
func VisitorKey(r *http.Request, uid string) string {
	if uid != "" {
		return "u:" + uid
	}
	if ip := clientIP(r); ip != nil && ip.To4() == nil {
		return "a:" + ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
	}
	return "a:" + ClientAddr(r)
}
