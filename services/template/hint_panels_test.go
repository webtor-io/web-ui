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
	for _, file := range []string{
		"partials/gift/strips.html",
		"partials/resource/release_subscribe_banner.html",
	} {
		if !strings.Contains(panelWithoutPink(t, file), panel) {
			t.Errorf("%s: no panel of the shared style", file)
		}
	}
}

// Cards that offer something in a frame of one kind (docs/uikit.html §29): not
// the cyan of a hint panel, and no pink either. A new one joins the list.
func TestOfferCardsOneStyle(t *testing.T) {
	for _, file := range []string{
		"partials/next_step/download.html", "partials/no_peers/card.html", "partials/vault/pledge-modal/card.html", "partials/action/grace_popup.html",
		"partials/profile/stremio_trial.html",
	} {
		s := panelWithoutPink(t, file)
		for _, want := range []string{`class="offer-card `, `class="offer-card-in`} {
			if !strings.Contains(s, want) {
				t.Errorf("%s: no %s", file, want)
			}
		}
		if strings.Contains(s, "bg-w-cyan/5") {
			t.Errorf("%s: the ground of a hint panel", file)
		}
	}
}

// panelWithoutPink returns the template's text, held to no pink of its own.
func panelWithoutPink(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile("../../templates/" + file)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(s, -1) {
		for _, c := range strings.Fields(m[1]) {
			switch {
			case c == "btn-pink", c == "btn-accent", c == "btn-soft",
				// The outlined ghost's hover is the site's, not the panel's.
				strings.Contains(c, "w-pink") && c != "hover:border-w-pink":
				t.Errorf("%s: pink in a panel: %s", file, c)
			}
		}
	}
	return s
}
