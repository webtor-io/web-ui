package web

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/webtor-io/web-ui/services/platforms"
)

// platformNames joins the labels the site names by the language's
// separator; a helper without a list (LINKS off, no file, the zero Helper
// of the template tests) names none.
func TestPlatformNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "platforms.json")
	if err := os.WriteFile(path, []byte(`{"platforms":[`+
		`{"name":"example","enabled":true,"site":{"label":"Example","slug":"example-video-downloader"}},`+
		`{"name":"other","enabled":true,"site":{"label":"Other","slug":"other-video-downloader"}}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &Helper{sites: platforms.NewList(path, "webtor.example", nil)}
	if got := h.PlatformNames(", "); got != "Example, Other" {
		t.Fatalf(`PlatformNames(", ") = %q`, got)
	}
	if got := h.PlatformNames("、"); got != "Example、Other" {
		t.Fatalf(`PlatformNames("、") = %q`, got)
	}
	if got := len(h.PlatformSites()); got != 2 {
		t.Fatalf("PlatformSites: %d sites", got)
	}
	zero := &Helper{}
	if got := zero.PlatformNames(", "); got != "" {
		t.Fatalf("no list: PlatformNames = %q", got)
	}
	if got := zero.PlatformSites(); got != nil {
		t.Fatalf("no list: PlatformSites = %v", got)
	}
}
