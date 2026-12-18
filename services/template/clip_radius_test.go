package template

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var classAttr = regexp.MustCompile(`class="([^"]*)"`)

// A box that clips on one axis only (overflow-x-clip, overflow-y-clip) has
// no radius: where either axis clips, WebKit cuts both to the rounded border,
// while Chrome cuts the one axis. So a menu meant to open past the bottom of
// such a box was cut on every iPhone and never in the Chrome it was tried in
// (the resource page's header card, 2026-12-18). The clip goes on a box
// inside the rounded one (views/resource/get.html).
func TestNoOneAxisClipOnARoundedBox(t *testing.T) {
	root := "../../templates"
	boxes := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".html" {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range classAttr.FindAllStringSubmatch(string(b), -1) {
			var clip, round bool
			for _, c := range strings.Fields(m[1]) {
				c = c[strings.LastIndex(c, ":")+1:]
				clip = clip || c == "overflow-x-clip" || c == "overflow-y-clip"
				round = round || strings.HasPrefix(c, "rounded") && !strings.HasSuffix(c, "-none")
			}
			if clip {
				boxes++
			}
			if clip && round {
				rel, _ := filepath.Rel(root, path)
				t.Errorf("%s: one axis clipped on a rounded box: %q", rel, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if boxes < 2 {
		t.Fatalf("only %d boxes clipping one axis under %s: the walk is looking in the wrong place", boxes, root)
	}
}
