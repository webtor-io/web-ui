package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The try of a film is spent for good by one request, so that request goes
// through everything a page's own does: the session with its CSRF check, which
// keeps another site from sending it, the account, the claims with the terms,
// and the bucket the row keeps.
func TestFilmRouteIsBehindThePageMiddleware(t *testing.T) {
	pos := callPositions(t, "serve.go", "serve")
	film := pos["wa.RegisterFilm"]
	if film == 0 {
		t.Fatal("serve does not call wa.RegisterFilm")
	}
	for _, mw := range []string{"sess.RegisterHandler", "nsc.Middleware", "a.RegisterHandler", "uc.RegisterHandler"} {
		if p := pos[mw]; p == 0 || p > film {
			t.Errorf("wa.RegisterFilm must come after %s", mw)
		}
	}
	src, err := os.ReadFile("serve.go")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`(?s)sess\.RegisterHandler\(c, r, \[\]string\{(.*?)\}\)`).FindSubmatch(src)
	if list == nil {
		t.Fatal("no list of the paths without a CSRF check in serve.go")
	}
	prefixes := regexp.MustCompile(`"([^"]*)"`).FindAllSubmatch(list[1], -1)
	if len(prefixes) == 0 {
		t.Fatalf("no prefixes in %s", list[1])
	}
	for _, p := range prefixes {
		if strings.HasPrefix("/stream-video/film", string(p[1])) {
			t.Errorf("%s takes the CSRF check off the route", p[1])
		}
	}
}
