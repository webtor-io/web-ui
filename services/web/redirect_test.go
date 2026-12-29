package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/webtor-io/web-ui/helpers"
	"github.com/webtor-io/web-ui/services/i18n"
)

// The library and resource pages send a visitor to sign in and back: the
// return path keeps the language prefix and the whole query, and from names
// the card.
func TestRedirectToSignIn(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(i18n.GinMiddleware(i18n.New(os.DirFS("../../locales"))))
	r.GET("/*path", func(c *gin.Context) { RedirectToSignIn(c, "library") })
	for _, tc := range []struct{ lang, uri, want string }{
		{"", "/lib/movies?sort=2&genre=drama", "/login?from=library&return-url=%2Flib%2Fmovies%3Fsort%3D2%26genre%3Ddrama"},
		{"ru", "/lib", "/ru/login?from=library&return-url=%2Fru%2Flib"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.uri, nil)
		if tc.lang != "" {
			req.Header.Set(i18n.LangHeader, tc.lang)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusFound || w.Header().Get("Location") != tc.want {
			t.Errorf("%s %s: %d %q, want 302 %q", tc.lang, tc.uri, w.Code, w.Header().Get("Location"), tc.want)
		}
	}
}

// signInReturn is the return-url RedirectToSignIn hands /login for uri in
// lang ("": English).
func signInReturn(t *testing.T, lang, uri string) string {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.UseRawPath = true // as in production (New)
	r.Use(i18n.GinMiddleware(i18n.New(os.DirFS("../../locales"))))
	r.GET("/*path", func(c *gin.Context) { RedirectToSignIn(c, "magnet") })
	req := httptest.NewRequest(http.MethodGet, uri, nil)
	if lang != "" {
		req.Header.Set(i18n.LangHeader, lang)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	loc, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || err != nil {
		t.Fatalf("%s: %d %q", uri, w.Code, w.Header().Get("Location"))
	}
	return loc.Query().Get("return-url")
}

// The return URL rides in the session, which is bounded: past 1024 bytes a
// magnet drops its trackers, then everything but its infohash, and anything
// else drops its query. Shorter URLs come back exactly as they were sent.
func TestRedirectToSignIn_ReturnURLCap(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	var trackers, encTrackers string
	for i := 0; i < 30; i++ {
		tr := fmt.Sprintf("udp%%3A%%2F%%2Ftracker-%02d.example.org%%3A1337%%2Fannounce", i)
		trackers += "&tr=" + tr
		encTrackers += "%26tr%3D" + strings.ReplaceAll(tr, "%", "%25")
	}
	long := "magnet:?xt=urn:btih:" + hash + "&dn=x" + trackers
	short := "/magnet:?xt=urn:btih:" + hash + "&dn=x&tr=udp%3A%2F%2Ft.example%3A1337"
	// sized is a magnet with five trackers, n bytes long with its name;
	// named is the same magnet without its trackers.
	head := "/magnet:?xt=urn:btih:" + hash
	five := trackers[:5*len(trackers)/30]
	sized := func(n int) string { return head + five + "&dn=" + strings.Repeat("n", n-len(head+five+"&dn=")) }
	named := func(n int) string { return head + "&dn=" + strings.Repeat("n", n-len(head+five+"&dn=")) }
	for _, tc := range []struct{ name, lang, uri, want string }{
		{"magnet just under the cap", "", sized(1000), sized(1000)},
		{"magnet at the cap", "", sized(1024), sized(1024)},
		{"magnet a byte over the cap", "", sized(1025), named(1025)},
		{"magnet", "", "/" + long, "/magnet:?xt=urn:btih:" + hash + "&dn=x"},
		{"magnet, lang", "ru", "/" + long, "/ru/magnet:?xt=urn:btih:" + hash + "&dn=x"},
		{"magnet, long name", "", "/magnet:?xt=urn:btih:" + hash + "&dn=" + strings.Repeat("n", 1100) + trackers, "/magnet:?xt=urn:btih:" + hash},
		{"encoded magnet", "", "/magnet%3A%3Fxt%3Durn%3Abtih%3A" + hash + "%26dn%3Da%2523b" + encTrackers, "/magnet:?xt=urn:btih:" + hash + "&dn=a%23b"},
		{"encoded magnet, # before xt", "", "/magnet%3A%3Fdn%3Da%23b%26xt%3Durn%3Abtih%3A" + hash + encTrackers, "/magnet:?dn=a%23b&xt=urn:btih:" + hash},
		{"extension", "", "/ext/magnet?" + url.Values{"url": {long}, "utm_source": {"chrome-ext"}}.Encode(), "/magnet:?xt=urn:btih:" + hash + "&dn=x"},
		{"resource", "", "/" + hash + "?file=" + strings.Repeat("f", 1100), "/" + hash},
		{"long path", "", "/" + strings.Repeat("p", 1100), "/"},
		{"short magnet", "ru", short, "/ru" + short},
		{"short encoded magnet", "", "/magnet%3A%3Fxt%3Durn%3Abtih%3A" + hash + "%26dn%3Da%2523b", "/magnet%3A%3Fxt%3Durn%3Abtih%3A" + hash + "%26dn%3Da%2523b"},
	} {
		got := signInReturn(t, tc.lang, tc.uri)
		if got != tc.want {
			t.Errorf("%s: return-url %q, want %q", tc.name, got, tc.want)
		}
		if len(got) > 1024 {
			t.Errorf("%s: return-url is %d bytes", tc.name, len(got))
		}
	}
}

// The /login request a magnet's refusal leads to carries the magnet in its
// return-url, and its access-log line keeps only the magnet's name and
// infohash. A magnet path without a usable RawPath (a /<lang>/ prefix
// stripped, or only its "?" escaped) comes back as /magnet:%3F…, which the
// login query encodes as magnet%3A%253F….
func TestRedirectToSignIn_LoginLogLineRedactsTheMagnet(t *testing.T) {
	const (
		hash = "0123456789abcdef0123456789abcdef01234567"
		key  = "SECRETKEY0123456789"
	)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.UseRawPath = true // as in production (New)
	r.Use(i18n.GinMiddleware(i18n.New(os.DirFS("../../locales"))))
	r.GET("/*path", func(c *gin.Context) { RedirectToSignIn(c, "magnet") })
	h := i18n.HTTPMiddleware(nil)(r)
	for _, uri := range []string{
		"/ru/magnet%3A%3Fxt%3Durn%3Abtih%3A" + hash + "%26dn%3Dx%26as%3Dhttps%253A%252F%252Fprivate.example%252Fdl%253Fuk%253D" + key + "%26tr%3Dudp%253A%252F%252Ft.example%253A1337%252F" + key,
		"/magnet:%3Fxt=urn:btih:" + hash + "&dn=x&as=https%253A%252F%252Fprivate.example%252Fdl%253Fuk%253D" + key + "&tr=udp%253A%252F%252Ft.example%253A1337%252F" + key,
		"/magnet:?xt=urn:btih:" + hash + "&dn=x&as=https%3A%2F%2Fprivate.example%2Fdl%3Fuk%3D" + key,
		"/magnet%3A%3Fxt%3Durn%3Abtih%3A" + hash + "%26dn%3Dx%26as%3Dhttps%253A%252F%252Fprivate.example%252Fdl%253Fuk%253D" + key,
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, uri, nil))
		loc, err := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusFound || err != nil {
			t.Fatalf("%s: %d %q", uri, w.Code, w.Header().Get("Location"))
		}
		line := helpers.RedactURL(loc.Path + "?" + loc.RawQuery)
		if strings.Contains(line, key) || !strings.Contains(line, hash) {
			t.Errorf("%s: the /login line logs as %q", uri, line)
		}
	}
}

func TestRedirectNonCanonical(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RedirectNonCanonical("https://stage-x7q.webtor.cc", "https://webtor.io"))
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "home") })
	r.GET("/foo", func(c *gin.Context) { c.String(http.StatusOK, "foo") })

	cases := []struct {
		host         string
		uri          string
		wantStatus   int
		wantLocation string
	}{
		{"stage-x7q.webtor.cc", "/", http.StatusOK, ""},
		{"STAGE-X7Q.webtor.cc", "/foo", http.StatusOK, ""},
		{"stage-x7q.webtor.cc:443", "/foo", http.StatusOK, ""},
		{"webtor.cc", "/", http.StatusFound, "https://webtor.io/"},
		{"webtor.cc", "/foo?bar=1&baz=2", http.StatusFound, "https://webtor.io/foo?bar=1&baz=2"},
		{"anything.webtor.cc", "/foo", http.StatusFound, "https://webtor.io/foo"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.uri, nil)
		req.Host = tc.host
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.wantStatus {
			t.Errorf("host %q uri %q: status = %d, want %d", tc.host, tc.uri, w.Code, tc.wantStatus)
		}
		if got := w.Header().Get("Location"); got != tc.wantLocation {
			t.Errorf("host %q uri %q: Location = %q, want %q", tc.host, tc.uri, got, tc.wantLocation)
		}
	}
}

func TestRedirectNonCanonicalDisabled(t *testing.T) {
	if RedirectNonCanonical("https://webtor.io", "") != nil {
		t.Error("expected nil middleware when redirect domain is empty")
	}
}

// A sign-in link names its source and, within maxReturnURL, comes back to the
// page in its language; never to a sign-in page, whose own way back /login
// already holds.
func TestSignInURL(t *testing.T) {
	at1024 := "/" + strings.Repeat("a", 1020) // "/ru" + this = 1024 bytes
	for _, c := range []struct{ lang, from, ret, want string }{
		{"", "nav", "/abc", "/login?from=nav&return-url=%2Fabc"},
		{"ru", "release-sub", "/abc?release_sub=1", "/ru/login?from=release-sub&return-url=%2Fru%2Fabc%3Frelease_sub%3D1"},
		{"ru", "vault", "/abc?pledge-form=true", "/ru/login?from=vault&return-url=%2Fru%2Fabc%3Fpledge-form%3Dtrue"},
		{"ru", "nav", at1024, "/ru/login?from=nav&return-url=" + url.QueryEscape("/ru"+at1024)},
		{"ru", "nav", at1024 + "a", "/ru/login?from=nav"}, // 1025: no way back beats a failed session save
		{"en", "nav", "", "/login?from=nav"},
		{"ru", "nav", "/login", "/ru/login?from=nav"},
		{"en", "nav", "/login?x=1", "/login?from=nav"},
		{"en", "nav", "/logout", "/login?from=nav"},
		{"en", "nav", "/auth/verify", "/login?from=nav"},
		{"en", "nav", "/lib", "/login?from=nav&return-url=%2Flib"},
	} {
		if got := SignInURL(c.lang, c.from, c.ret); got != c.want {
			t.Errorf("SignInURL(%q, %q, %.40q) = %.80q, want %.80q", c.lang, c.from, c.ret, got, c.want)
		}
	}
	if got := (&Helper{}).SignInURL("ru", "nav", "/abc"); got != SignInURL("ru", "nav", "/abc") {
		t.Errorf("the template helper says %q", got)
	}
}
