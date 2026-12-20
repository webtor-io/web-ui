package poster_resolver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBannerCacheIDFollowsTheFile: the rendered brand banner is cached on S3
// under this ID and never expires, so a redrawn pub/webtor.jpg must land
// under a new key — or resource pages without artwork keep sharing the old
// picture.
func TestBannerCacheIDFollowsTheFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	oldBanner := write("old.jpg", "the banner as it was")
	newBanner := write("new.jpg", "the banner redrawn")
	sameAsOld := write("copy.jpg", "the banner as it was")

	a, b, c := bannerCacheID(oldBanner), bannerCacheID(newBanner), bannerCacheID(sameAsOld)
	if a == b {
		t.Errorf("a redrawn banner keeps the cache ID %q", a)
	}
	if a != c {
		t.Errorf("the same bytes give different IDs: %q and %q", a, c)
	}
	for _, id := range []string{a, b} {
		if !strings.HasPrefix(id, "default-") {
			t.Errorf("ID %q should stay under the default- prefix", id)
		}
	}
	if got := bannerCacheID(filepath.Join(dir, "missing.jpg")); got != "default" {
		t.Errorf("an unreadable banner gives %q, want the plain default", got)
	}
}

// A provider changes a title's main poster and the metadata follows: the
// rendered widths are cached on S3 by source, so the key must change with the
// poster URL, or each width stays as first drawn and the library card and the
// page show different posters (2026-12-20).
func TestPosterCacheIDFollowsTheURL(t *testing.T) {
	a := posterSource(SourceIMDbSeries, "tt1", "https://p/a.jpg", nil).CacheID
	b := posterSource(SourceIMDbSeries, "tt1", "https://p/b.jpg", nil).CacheID
	c := posterSource(SourceIMDbSeries, "tt1", "https://p/a.jpg", nil).CacheID
	if a == b {
		t.Errorf("a new poster URL kept the cache id %q", a)
	}
	if a != c {
		t.Errorf("the same poster URL got two cache ids: %q, %q", a, c)
	}
}
