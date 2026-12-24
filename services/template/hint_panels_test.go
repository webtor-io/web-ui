package template

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Panels that suggest what to do next share one style: cyan, no pink
// (docs/uikit.html §28). A new one joins the list. The checklist, which keeps
// its old look for the control group, has a test of its own
// (services/onboarding, TestChecklistIsAHintPanel).
func TestHintPanelsOneStyle(t *testing.T) {
	const panel = "rounded-2xl border border-w-cyan/30 bg-w-cyan/5"
	class := regexp.MustCompile(`class="([^"]*)"`)
	for file, bounds := range map[string][2]string{
		"partials/next_step/download.html":                {},
		"partials/gift/strips.html":                       {},
		"partials/resource/release_subscribe_banner.html": {},
		"views/library/index.html":                        {"{{ with .Data.Guest }}", `{{ "guest_library.js" | asset }}`},
	} {
		b, err := os.ReadFile("../../templates/" + file)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if bounds[0] != "" {
			_, s, _ = strings.Cut(s, bounds[0])
			var ok bool
			if s, _, ok = strings.Cut(s, bounds[1]); !ok {
				t.Fatalf("%s: the panel is not between its marks", file)
			}
		}
		if !strings.Contains(s, panel) {
			t.Errorf("%s: no panel of the shared style", file)
		}
		for _, m := range class.FindAllStringSubmatch(s, -1) {
			for _, c := range strings.Fields(m[1]) {
				switch {
				case c == "btn-pink", c == "btn-accent", c == "btn-soft",
					// The outlined ghost's hover is the site's, not the panel's.
					strings.Contains(c, "w-pink") && c != "hover:border-w-pink":
					t.Errorf("%s: pink in a hint panel: %s", file, c)
				}
			}
		}
	}
}
