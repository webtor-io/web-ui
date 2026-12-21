package enrich

import (
	"testing"

	"github.com/webtor-io/web-ui/services/tmdb"
)

func TestIsWeakSearchTitle(t *testing.T) {
	cases := []struct {
		in   string
		want bool
		why  string
	}{
		// === Weak: leading-zero / empty part-numbers ===
		{"", true, "empty"},
		{"01", true, "filename part-number 01.mp4 -> 0187 Comet FP"},
		{"007", true, "leading-zero numeric"},
		{"0006", true, "leading-zero numeric"},
		{"00", true, "leading-zero numeric"},
		{"0", true, "bare zero"},
		{"  01 ", true, "trimmed leading-zero numeric"},

		// === Not weak: real titles, incl. legit numeric ===
		{"1917", false, "numeric title, no leading zero"},
		{"300", false, "numeric title"},
		{"9", false, "numeric title"},
		{"21", false, "numeric title"},
		{"2026", false, "bare year-shaped numeric, no leading zero"},
		{"Copper Kites", false, "real title"},
		{"The Lattice", false, "real title"},
		{"01 Up", false, "has a non-digit token"},
	}
	for _, c := range cases {
		if got := isWeakSearchTitle(c.in); got != c.want {
			t.Errorf("isWeakSearchTitle(%q) = %v, want %v (%s)", c.in, got, c.want, c.why)
		}
	}
}

func TestAcceptableTMDBMatch(t *testing.T) {
	cases := []struct {
		query  string
		result string
		want   bool
		why    string
	}{
		// === Reject: low-signal query + fuzzy collision (the bug) ===
		{"01", "0187 Comet", false, "numeric query, no shared token"},
		{"0006", "Six Cousins To Wed, Or Not?", false, "numeric query, no shared token"},
		{"00005", "Is There a Spare Lamp Here? huh?", false, "numeric query, no shared token"},
		{"0", "NOUGHT AND NOUGHT", false, "numeric query, no shared token"},
		{"00", "Paper Songs That Shaped the 00s", false, "numeric query, no shared token"},
		{"R", "Rookwood Vale: The Return", false, "single short query, no shared token"},
		{"v34", "Drift", false, "single short query, no shared token"},
		// A shared token is not enough for a single-token query: the
		// result must be the query, apart from articles and a year.
		{"UK", "Wedding Island UK", false, "country code cut from a root folder vs a title ending with it"},
		{"s", "The Ferryman's Lantern", false, "one letter vs a possessive 's"},
		{"Mad", "Mad Larkspur", false, "short word vs a longer title starting with it"},

		// === Accept: confident (multi-token) query — localized / aka
		// matches MUST survive even with zero token overlap ===
		{"A Pescadora", "The Fisherwoman", true, "PT->EN localized title"},
		{"La guerre des cerfs-volants", "War of the Kites", true, "FR->EN localized title"},
		{"Mayak Kapitana", "The Captain's Lighthouse", true, "RU translit -> EN"},
		{"Vecinos Ruidosos", "Lantern Yard", true, "ES->EN localized title"},
		{"Coyotero Day of the Courier", "Coyotero", true, "multi-token query trusted (confident)"},

		// === Accept: real title matches, regardless of popularity ===
		{"1917", "1917", true, "exact numeric"},
		{"300", "300", true, "exact numeric"},
		{"Up", "Up", true, "exact short title"},
		{"Zib", "The Zib", true, "short title apart from a leading article"},
		{"Zib", "Zib 2031", true, "short title apart from a year"},
		{"UK", "U.K.", true, "short title apart from punctuation"},
		{"Lattice", "The Lattice", true, "query token subset of result"},
		{"The Lattice", "The Lattice", true, "exact with article"},
		{"Night Choir", "Night Choir", true, "exact two-word"},
		{"Coyotero 2015", "Coyotero", true, "year token dropped, full coverage"},
		{"Lanternman", "Lantern-Man", true, "compound-word split (squash)"},
		{"Lanternman 2", "Lantern-Man 2", true, "compound-word split with number"},
		{"Noemie", "Noémie", true, "diacritics folded"},
		{"Flux Legacy", "FLUX: Legacy", true, "punctuation + case"},
		{"KITE E", "KITE·E", true, "interpunct normalized"},

		// === Non-Latin: gate skipped, accept as before ===
		{"Меза", "Mesa", true, "cyrillic query — gate skipped"},
		{"静かな港", "Quiet Harbor", true, "japanese query — gate skipped"},
		{"Mesa", "Меза", true, "cyrillic result — gate skipped"},
	}
	for _, c := range cases {
		sr := &tmdb.SearchResult{Title: c.result}
		if got := acceptableTMDBMatch(c.query, sr); got != c.want {
			t.Errorf("acceptableTMDBMatch(%q, %q) = %v, want %v (%s)",
				c.query, c.result, got, c.want, c.why)
		}
	}
	if acceptableTMDBMatch("anything", nil) {
		t.Errorf("acceptableTMDBMatch with nil result = true, want false")
	}
}

func TestIsRejectableMatch(t *testing.T) {
	cases := []struct {
		query  string
		result string
		want   bool
		why    string
	}{
		// The production false positive, both detection paths.
		{"01", "0187 Comet", true, "leading-zero numeric + no overlap"},
		{"0006", "Six Cousins To Wed, Or Not?", true, "leading-zero numeric"},
		{"v34", "Drift", true, "short single-token query, no overlap"},
		{"UK", "Wedding Island UK", true, "short query, result only contains it"},
		// Legit matches must be kept.
		{"1917", "1917", false, "exact numeric"},
		{"Zib", "The Zib", false, "short title apart from a leading article"},
		{"The Lattice", "The Lattice", false, "exact"},
		{"Lanternman", "Lantern-Man", false, "confident single-word query"},
		{"A Pescadora", "The Fisherwoman", false, "confident multi-token query — localized match kept"},
		{"Меза", "Mesa", false, "non-latin — guard skipped"},
	}
	for _, c := range cases {
		if got := IsRejectableMatch(c.query, c.result); got != c.want {
			t.Errorf("IsRejectableMatch(%q, %q) = %v, want %v (%s)",
				c.query, c.result, got, c.want, c.why)
		}
	}
}
