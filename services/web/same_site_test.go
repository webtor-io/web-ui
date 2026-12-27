package web

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	cs "github.com/webtor-io/common-services"
)

// Through the server as it runs (Web.Serve): the guard is the outermost
// handler, so a redirect written below gin (Web.Use, i18n's place) is held to
// the same rule, and a stream still reaches its reader event by event.
func TestRedirectsStayOnThisSite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	to := func(c *gin.Context) {
		c.Header("Location", c.Query("to"))
		c.Status(http.StatusFound)
	}
	r.GET("/raw", to)
	r.GET("/gin", func(c *gin.Context) { c.Redirect(http.StatusFound, c.Query("to")) })
	r.GET("/created", func(c *gin.Context) {
		c.Header("Location", "//example.org/x")
		c.String(http.StatusCreated, "")
	})
	release := make(chan struct{})
	r.GET("/stream", func(c *gin.Context) {
		first := true
		c.Stream(func(w io.Writer) bool { // Flush and CloseNotify
			if !first {
				<-release
			}
			_, _ = fmt.Fprintln(w, "event")
			defer func() { first = false }()
			return first
		})
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	s := &Web{host: "127.0.0.1", port: port, gs: cs.NewGracefulServer(5 * time.Second), r: r}
	s.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/below" {
				http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusMovedPermanently)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	go func() { _ = s.Serve() }()
	defer s.Close()

	site := fmt.Sprintf("http://127.0.0.1:%d", port)
	// No spare connection is left for Close to wait for.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string) *http.Response {
		t.Helper()
		for i := 0; ; i++ {
			resp, err := client.Get(site + path)
			if err == nil {
				return resp
			}
			if i == 50 {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	for loc, want := range map[string]string{
		"/lib/?sort=name":                "/lib/?sort=name",
		"/magnet:?tr=http://a//b":        "/magnet:?tr=http://a//b",
		"/a//b":                          "/a//b",
		"https://example.org/checkout//": "https://example.org/checkout//",
		"//example.org/x":                "/",
		"///example.org/x":               "/",
		`/\example.org/x`:                "/",
		`\/example.org/x`:                "/",
		"/\t/example.org/x":              "/",
		" //example.org/x":               "/", // net/http drops the space
	} {
		resp := get("/raw?to=" + url.QueryEscape(loc))
		_ = resp.Body.Close()
		if got := resp.Header.Get("Location"); got != want || resp.StatusCode != http.StatusFound {
			t.Errorf("%q: %d to %q, want %q", loc, resp.StatusCode, got, want)
		}
	}
	for _, path := range []string{"/gin", "/below"} {
		for loc, want := range map[string]string{"//example.org/x": "/", "/lib/": "/lib/", "https://example.org/x": "https://example.org/x"} {
			resp := get(path + "?to=" + url.QueryEscape(loc))
			_ = resp.Body.Close()
			if got := resp.Header.Get("Location"); got != want {
				t.Errorf("%s to %q: %q, want %q", path, loc, got, want)
			}
		}
	}
	resp := get("/created")
	_ = resp.Body.Close()
	if got := resp.Header.Get("Location"); got != "//example.org/x" {
		t.Errorf("an answer that is no redirect: Location %q was changed", got)
	}

	// Unflushed, neither the headers nor the event arrive before the second
	// event is let go.
	timer := time.AfterFunc(3*time.Second, func() {
		t.Error("the first event waits for the second: the stream is not flushed")
		close(release)
	})
	resp = get("/stream")
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	_ = resp.Body.Close()
	if err != nil || line != "event\n" {
		t.Errorf("stream: %q, %v", line, err)
	}
	if timer.Stop() {
		close(release)
	}
}
