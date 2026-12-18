package template

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// eyebrow: the pill's own mark -- a large badge in capitals (the 18+ poster
// overlay is a large badge too, but not in capitals) or the landing's section
// badge template.
var eyebrow = regexp.MustCompile(`class="[^"]*\bbadge-lg\b[^"]*\buppercase\b|class="[^"]*\buppercase\b[^"]*\bbadge-lg\b|template "about_badge"`)

// A page's header starts with its H1: no badge above it (owner, 2026-12-18).
// The 22 page badges said the H1 again or its category, and each new page
// copied the last one's, so the rule is pinned here, not only in
// docs/uikit.html §3. Every H1 is checked, from the end of the one before:
// the resource page and others have one per branch. The landing
// (views/index.html) keeps its hero and section badges.
func TestPageHeaderStartsWithH1(t *testing.T) {
	root := "../../templates/views"
	headers := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".html" {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if rel == "index.html" {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rest := string(b)
		for {
			head, after, ok := strings.Cut(rest, "<h1")
			if !ok {
				break
			}
			headers++
			if m := eyebrow.FindString(head); m != "" {
				t.Errorf("views/%s: a badge above an H1 (%s)", rel, m)
			}
			_, rest, _ = strings.Cut(after, "</h1>")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if headers < 20 {
		t.Fatalf("only %d H1s under %s: the walk is looking in the wrong place", headers, root)
	}
}
