package resource

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// hasClass: the class attribute value cls carries the class c.
func hasClass(cls, c string) bool {
	return strings.Contains(" "+cls+" ", " "+c+" ")
}

// The resource header on a phone (2026-12-11 audit), both headers -- the
// plain one and the enriched one:
//   - the poster keeps its 2:3 (self-start): stretched to the rows it spans,
//     object-cover cut the art to a 1:3 strip;
//   - the title takes three lines below sm, not two: a 32-character name lost
//     its last word in the ~215 px column;
//   - every action of the row is 44 px tall below sm (btn-sm is 32).
func TestHeaderOnAPhone(t *testing.T) {
	tpl := resourceTemplates(t)
	enriched := intentPage("", true)
	enriched.Movie = creditsMovie("tt1")
	poster := regexp.MustCompile(`<div class="col-\[1/2\] row-\[1/3\] sm:row-\[1/4\] ([^"]*)">`)
	h1 := regexp.MustCompile(`<h1 class="([^"]*)"`)
	actions := regexp.MustCompile(`<div class="([^"]*)">\s*<div id="pledge-button"`)
	for name, gd := range map[string]*GetData{"plain": intentPage("", true), "enriched": enriched} {
		gd.Vault = true
		main := execute(t, tpl, "main", pageContext("en", gd))
		if name == "enriched" && !strings.Contains(main, "Movie A") {
			t.Fatalf("%s: not the enriched header", name)
		}
		if m := poster.FindStringSubmatch(main); m == nil || !hasClass(m[1], "self-start") || hasClass(m[1], "self-stretch") || !hasClass(m[1], "aspect-[2/3]") {
			t.Errorf("%s: poster cell %q, want self-start and aspect-[2/3]", name, m)
		}
		if m := h1.FindStringSubmatch(main); m == nil || !hasClass(m[1], "line-clamp-2") || !hasClass(m[1], "max-sm:line-clamp-3") {
			t.Errorf("%s: h1 %q, want line-clamp-2 and max-sm:line-clamp-3", name, m)
		}
		if m := actions.FindStringSubmatch(main); m == nil || !hasClass(m[1], "max-sm:[&_.btn]:min-h-11") {
			t.Errorf("%s: action row %q, want max-sm:[&_.btn]:min-h-11", name, m)
		}
	}
}

// The watched / rate pair under the title is btn-sm below sm and btn-xs from
// it, as Discover's (StreamModal.jsx): 24 px was too small a tap on a phone.
// The partials need a signed-in viewer and enrichment to render, so the
// markup is read as it is written.
func TestWatchedRatePairOnAPhone(t *testing.T) {
	btn := regexp.MustCompile(`class="(btn [^"]*join-item[^"]*)"`)
	for _, f := range []string{"movie_button", "series_button", "rate_button"} {
		b, err := os.ReadFile("../../templates/partials/user_video_status/" + f + ".html")
		if err != nil {
			t.Fatal(err)
		}
		m := btn.FindAllStringSubmatch(string(b), -1)
		if len(m) != 2 {
			t.Fatalf("%s: %d buttons of the pair, want 2", f, len(m))
		}
		for _, c := range m {
			if !hasClass(c[1], "btn-sm") || !hasClass(c[1], "sm:btn-xs") || hasClass(c[1], "btn-xs") {
				t.Errorf("%s: %q, want btn-sm sm:btn-xs", f, c[1])
			}
		}
	}
}

// The file list's header on a phone: the path takes a row of its own and the
// archive buttons wrap under it -- beside "Select files" and "TAR [123 MB]"
// the folder was left as "/…" (2026-12-11 audit).
func TestListPathOwnRowOnAPhone(t *testing.T) {
	main := execute(t, resourceTemplates(t), "main", pageContext("en", intentPage("", true)))
	m := regexp.MustCompile(`js-list-card"[^>]*>\s*<div class="([^"]*)">\s*<div class="([^"]*)">`).FindStringSubmatch(main)
	if m == nil {
		t.Fatal("no breadcrumb row in the list card")
	}
	if !hasClass(m[1], "max-sm:flex-wrap") {
		t.Errorf("breadcrumb row %q: want max-sm:flex-wrap", m[1])
	}
	if !hasClass(m[2], "max-sm:basis-full") || !hasClass(m[2], "truncate") {
		t.Errorf("breadcrumb %q: want max-sm:basis-full (and truncate)", m[2])
	}
}
