package template_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every link to /login names where it was clicked: ?from=<source> written in,
// or signInURL. The sign-in pages' own links (log in again) are not entry
// points and are left out. docs/analytics.md "Sign-in sources".
func TestSignInLinksNameTheirSource(t *testing.T) {
	checked := 0
	err := filepath.WalkDir("../../templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "auth" {
			return fs.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".html") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, tag := range anchorTags(string(src)) {
			if !strings.Contains(tag, "/login") {
				continue
			}
			checked++
			if !strings.Contains(tag, "?from=") {
				t.Errorf("%s: a sign-in link without from:\n%s", path, tag)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no sign-in link found: the walk checks nothing")
	}
}
