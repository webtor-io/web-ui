package enrich

import (
	"context"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/models"
	km "github.com/webtor-io/web-ui/models/kinopoisk_unofficial"
	tm "github.com/webtor-io/web-ui/models/tmdb"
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
		for _, ct := range bothTypes {
			if got := acceptableTMDBMatch(c.query, sr, ct); got != c.want {
				t.Errorf("acceptableTMDBMatch(%q, %q, %s) = %v, want %v (%s)",
					c.query, c.result, ct, got, c.want, c.why)
			}
		}
	}
	if acceptableTMDBMatch("anything", nil, models.ContentTypeSeries) {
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
		{"Lanternman", "Lantern-Man", false, "single word equal to the result once squashed"},
		{"Saltmarrow", "On the Saltmarrow", true, "single word only inside a longer title"},
		{"A Pescadora", "The Fisherwoman", false, "confident multi-token query — localized match kept"},
		{"Меза", "Mesa", false, "non-latin — guard skipped"},
	}
	for _, c := range cases {
		for _, ct := range bothTypes {
			if got := IsRejectableMatch(c.query, c.result, "", ct); got != c.want {
				t.Errorf("IsRejectableMatch(%q, %q, %s) = %v, want %v (%s)",
					c.query, c.result, ct, got, c.want, c.why)
			}
		}
	}
}

var bothTypes = []models.ContentType{models.ContentTypeMovie, models.ContentTypeSeries}

// A single word of four or more characters is no longer a confident query
// (2026-12-21): its match is the word itself, the result's original-language
// title, or the word followed by a subtitle. In prod a folder named with one
// word over numbered files matched a film that only contains the word.
func TestSingleWordQuery(t *testing.T) {
	cases := []struct {
		query, result, original string
		want                    bool
		why                     string
	}{
		// Equal once squashed.
		{"Saltmarrow", "Saltmarrow", "", true, "same word"},
		{"saltmarrow", "The Saltmarrow", "", true, "article dropped"},
		{"Saltmarrow", "Saltmarrow 2031", "", true, "bare year dropped"},
		{"Saltmarrow7", "Saltmarrow 7", "", true, "digits inside the word"},
		{"theharbourclerk", "The Harbour Clerk", "", true, "query typed without spaces keeps its article"},
		{"skjorvik", "Skjørvik", "", true, "a stroke letter NFKD keeps whole, folded"},
		{"tarlik", "Tarlık", "", true, "dotless i folded"},
		{"Grossmarrow", "Großmarrow", "", true, "sharp s folded to two letters"},
		{"Laerkmarrow", "LÆRKMARROW", "", true, "a capital ligature folded"},
		{"Pescadóra", "Pescadora", "", true, "accented Latin folded"},

		// The original-language title explains a translation.
		{"Kystlys", "The Coast Light", "Kystlys", true, "original title equal"},
		{"Kystlys", "The Coast Light", "Kystlys - Serien", true, "original title with a subtitle"},
		{"Kystlys", "The Coast Light", "", false, "translation with no original title (OMDB)"},
		{"Kystlys", "The Coast Light", "Havlys", false, "original title is another word"},
		{"Pescadora", "The Fisherwoman", "", false, "a foreign word is judged like any other"},

		// The word with a subtitle.
		{"Saltmarrow", "Saltmarrow: Rising", "", true, "colon"},
		{"Saltmarrow", "Saltmarrow - Rising", "", true, "spaced hyphen"},
		{"Saltmarrow", "Saltmarrow – Rising", "", true, "spaced en dash"},
		{"Saltmarrow", "Saltmarrow — Rising", "", true, "spaced em dash"},
		{"Saltmarrow", "The Saltmarrow: Rising", "", true, "article before the subtitle"},
		{"Saltmarrow", "Saltmarrow 2", "", false, "a sequel number is no subtitle"},
		{"Saltmarrow", "Saltmarrow Returns", "", false, "a longer title starting with the word"},
		{"Saltmarrow", "The Saltmarrow Affair", "", false, "a longer title containing the word"},
		{"Saltmarrow", "Saltmarrow-Man", "", false, "an unspaced hyphen joins a longer word"},
		{"Saltmarrow", "Rising: Saltmarrow", "", false, "the word after the separator"},
		{"Saltmarrow", "On the Saltmarrow", "On the Saltmarrow", false, "the word inside a longer title"},

		// One to three characters keep the strict equality of before.
		{"Zib", "Zib: Rising", "", false, "three characters: no subtitle form"},
		{"Zib", "The Coast Light", "Zib", false, "three characters: no original title"},
		{"Zibo", "Zibo: Rising", "", true, "four characters: subtitle form"},
		{"Vaß", "Vaß: Rising", "", false, "three characters as typed, though ß folds to two"},

		// Out of scope, trusted as before.
		{"Labyrinthine Saltmarrow", "The Coast Light", "", true, "two words"},
		{"Salt-Marrow", "The Coast Light", "", true, "a hyphen makes two tokens"},
		{"Сольмарров", "The Coast Light", "", true, "Cyrillic word"},
		{"Saltmarrow", "Сольмарров", "", true, "Cyrillic result"},
	}
	for _, c := range cases {
		for _, ct := range bothTypes {
			checkSingleWord(t, c.query, c.result, c.original, ct, c.want, c.why)
		}
	}
	// TMDB names the original title by type.
	for key, want := range map[string]bool{"original_title": true, "original_name": true, "title": false} {
		sr := &tmdb.SearchResult{Title: "The Coast Light", Raw: map[string]any{key: "Kystlys"}}
		if got := acceptableTMDBMatch("Kystlys", sr, models.ContentTypeMovie); got != want {
			t.Errorf("acceptableTMDBMatch with %s = %v, want %v", key, got, want)
		}
	}
}

// A series whose original title has a non-Latin letter takes the word as
// its romanization or translation, unless the word carries a digit or
// stands inside the result title. A film keeps the equality rule.
func TestSingleWordQuery_NonLatinOriginal(t *testing.T) {
	cases := []struct {
		query, result, original string
		series                  bool // a film is always rejected
		why                     string
	}{
		{"Kystlys", "The Coast Light", "港の灯", true, "Japanese original"},
		{"Kystlys", "The Coast Light", "Кистлис", true, "Cyrillic original"},
		{"Kystlys", "The Coast Light", "Havlýs", false, "an accented original is Latin"},
		{"Saltmarrow", "On the Saltmarrow", "塩の髄", false, "the word inside the result"},
		{"Saltmarrow", "Bigsaltmarrows", "塩の髄", false, "the word inside a longer word of the result"},
		{"Saltmarrow2", "On the Saltmarrow", "塩の髄", false, "a digit hides the word inside the result"},
		{"Kystlys3", "The Coast Light", "港の灯", false, "a digit: a part number or a tag"},
		{"Zibo", "The Coast Light", "港の灯", true, "four characters"},
		{"Zib", "The Coast Light", "港の灯", false, "three characters"},
	}
	for _, c := range cases {
		checkSingleWord(t, c.query, c.result, c.original, models.ContentTypeSeries, c.series, c.why)
		checkSingleWord(t, c.query, c.result, c.original, models.ContentTypeMovie, false, c.why)
	}
}

// checkSingleWord checks a verdict on the search path and, through
// IsRejectableMatch, the one cleanup-matches gives a stored link.
func checkSingleWord(t *testing.T, query, result, original string, ct models.ContentType, want bool, why string) {
	t.Helper()
	if got := acceptableTitleMatch(query, result, original, ct); got != want {
		t.Errorf("acceptableTitleMatch(%q, %q, %q, %s) = %v, want %v (%s)", query, result, original, ct, got, want, why)
	}
	if IsRejectableMatch(query, result, original, ct) == want {
		t.Errorf("IsRejectableMatch(%q, %q, %q, %s) = %v (%s)", query, result, original, ct, want, why)
	}
}

// Every mapper's match is judged with the original title the mapper
// carries, and the type searched: searchAllMappers re-checks TMDB's results
// too, and its Title is its English-language title.
func TestSearchAllMappers_OriginalTitle(t *testing.T) {
	for _, c := range []struct {
		original string
		ct       models.ContentType
		want     bool
	}{
		{"Kystlys", models.ContentTypeMovie, true},
		{"", models.ContentTypeMovie, false},
		{"港の灯", models.ContentTypeSeries, true},
		{"港の灯", models.ContentTypeMovie, false},
	} {
		m := &fakeMapper{name: "TMDB", mapResult: &models.VideoMetadata{
			VideoID: "tt9000500", Title: "The Coast Light", OriginalTitle: c.original}}
		en := &Enricher{mappers: []MetadataMapper{m}}
		md, err := en.searchAllMappers(context.Background(), &models.VideoContent{Title: "Kystlys"}, c.ct, false)
		if err != nil {
			t.Fatal(err)
		}
		if (md != nil) != c.want {
			t.Errorf("original %q, %s: got %+v", c.original, c.ct, md)
		}
	}
	kpu := (&KinopoiskUnofficial{}).makeVideoMetadata(&km.Info{KpID: 1, Title: "The Coast Light",
		Metadata: map[string]any{"nameOriginal": "Kystlys"}})
	if kpu.OriginalTitle != "Kystlys" {
		t.Errorf("Kinopoisk OriginalTitle = %q", kpu.OriginalTitle)
	}
}

// TMDB.Map judges a single word with the original title on both paths: the
// search result's when it searches, tmdb.info's when the query is cached. A
// row cached before the rule stops resolving.
func TestTMDBMap_SingleWordOriginalTitle(t *testing.T) {
	var search map[string]any
	fake := &fakeTMDB{details: func(path string) map[string]any {
		switch {
		case strings.HasPrefix(path, "/3/search/movie?"):
			return search
		case strings.HasPrefix(path, "/3/movie/9000701?"):
			return map[string]any{"id": 9000701, "imdb_id": "tt9000701", "title": "The Coast Light", "original_title": "Kystlys"}
		}
		return nil
	}}
	s, db := tmdbOnPostgres(t, fake)
	ctx := context.Background()
	search = map[string]any{"results": []any{map[string]any{"id": 9000701, "title": "The Coast Light", "original_title": "Kystlys"}}}
	for _, pass := range []string{"searched", "cached"} {
		md, err := s.Map(ctx, &models.VideoContent{Title: "Kystlys"}, models.ContentTypeMovie, false)
		if err != nil {
			t.Fatal(err)
		}
		if md == nil || md.OriginalTitle != "Kystlys" {
			t.Errorf("%s: got %+v", pass, md)
		}
	}
	if n := len(fake.calls()); n != 2 {
		t.Errorf("TMDB calls %v, want one search and one details", fake.calls())
	}

	search = map[string]any{"results": []any{map[string]any{"id": 9000702, "title": "On the Saltmarrow", "original_title": "On the Saltmarrow"}}}
	if md, err := s.Map(ctx, &models.VideoContent{Title: "Saltmarrow"}, models.ContentTypeMovie, false); err != nil || md != nil {
		t.Errorf("Saltmarrow: got %+v, %v", md, err)
	}

	id := 9000703
	if _, err := tm.UpsertInfo(ctx, db, id, tm.TmdbTypeMovie, map[string]any{"title": "Quiet Harbor", "original_title": "Quiet Harbor"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tm.InsertQueryIgnoreConflict(ctx, db, "Layout", nil, tm.TmdbTypeMovie, &id); err != nil {
		t.Fatal(err)
	}
	if md, err := s.Map(ctx, &models.VideoContent{Title: "Layout"}, models.ContentTypeMovie, false); err != nil || md != nil {
		t.Errorf("cached Layout: got %+v, %v", md, err)
	}
}

// TMDB.Map passes the type searched to the title guard on both paths: the
// non-Latin original takes a series' match back, searched and cached, and
// leaves a film's rejected.
func TestTMDBMap_NonLatinOriginalSeriesOnly(t *testing.T) {
	movie := map[string]any{"id": 9000801, "imdb_id": "tt9000801", "title": "The Coast Light", "original_title": "港の灯"}
	series := map[string]any{"id": 9000802, "imdb_id": "tt9000802", "name": "The Coast Light", "original_name": "港の灯"}
	fake := &fakeTMDB{details: func(path string) map[string]any {
		switch {
		case strings.HasPrefix(path, "/3/search/movie?"):
			return map[string]any{"results": []any{movie}}
		case strings.HasPrefix(path, "/3/search/tv?"):
			return map[string]any{"results": []any{series}}
		case strings.HasPrefix(path, "/3/movie/9000801?"):
			return movie
		case strings.HasPrefix(path, "/3/tv/9000802?"):
			return series
		}
		return nil
	}}
	s, _ := tmdbOnPostgres(t, fake)
	ctx := context.Background()
	for _, pass := range []string{"searched", "cached"} {
		for ct, want := range map[models.ContentType]string{models.ContentTypeMovie: "", models.ContentTypeSeries: "tt9000802"} {
			md, err := s.Map(ctx, &models.VideoContent{Title: "Kystlys"}, ct, false)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			if md != nil {
				got = md.VideoID
			}
			if got != want {
				t.Errorf("%s %s: got %q, want %q", pass, ct, got, want)
			}
		}
	}
}

// A rejected search result is cached with its id, not as a miss, and the
// cache-hit path judges it again on every read: a later verdict (a relaxed
// rule, or tmdb.info data that now explains the match) applies to it with
// no new search. A miss cached for a rejection never came back.
func TestTMDBMap_RejectedMatchJudgedAgain(t *testing.T) {
	result := map[string]any{"id": 9000901, "imdb_id": "tt9000901", "title": "The Harbour Clerk", "original_title": "Hamnskrivaren"}
	fake := &fakeTMDB{details: func(path string) map[string]any {
		switch {
		case strings.HasPrefix(path, "/3/search/movie?"):
			return map[string]any{"results": []any{result}}
		case strings.HasPrefix(path, "/3/movie/9000901?"):
			return result
		}
		return nil
	}}
	s, db := tmdbOnPostgres(t, fake)
	ctx := context.Background()
	vc := &models.VideoContent{Title: "Havlys"}
	for _, pass := range []string{"searched", "cached"} {
		if md, err := s.Map(ctx, vc, models.ContentTypeMovie, false); err != nil || md != nil {
			t.Fatalf("%s: got %+v, %v", pass, md, err)
		}
	}
	if _, err := tm.UpsertInfo(ctx, db, 9000901, tm.TmdbTypeMovie, map[string]any{
		"imdb_id": "tt9000901", "title": "The Harbour Clerk", "original_title": "Havlys"}); err != nil {
		t.Fatal(err)
	}
	if md, err := s.Map(ctx, vc, models.ContentTypeMovie, false); err != nil || md == nil || md.VideoID != "tt9000901" {
		t.Errorf("judged again: got %+v, %v", md, err)
	}
	searches := 0
	for _, c := range fake.calls() {
		if strings.HasPrefix(c, "/3/search/") {
			searches++
		}
	}
	if searches != 1 {
		t.Errorf("TMDB calls %v, want one search", fake.calls())
	}
}

// A low-signal query's rejected result is cached as a miss, as before the
// one-word rule: its id never reaches tmdb.info.
func TestTMDBMap_LowSignalRejectionStaysMiss(t *testing.T) {
	fake := &fakeTMDB{details: func(path string) map[string]any {
		if strings.HasPrefix(path, "/3/search/movie?") {
			return map[string]any{"results": []any{map[string]any{"id": 9000903, "title": "Rising Zib"}}}
		}
		return map[string]any{"id": 9000903, "imdb_id": "tt9000903", "title": "Rising Zib"}
	}}
	s, db := tmdbOnPostgres(t, fake)
	ctx := context.Background()
	vc := &models.VideoContent{Title: "Zib"}
	for _, pass := range []string{"searched", "cached"} {
		if md, err := s.Map(ctx, vc, models.ContentTypeMovie, false); err != nil || md != nil {
			t.Fatalf("%s: got %+v, %v", pass, md, err)
		}
	}
	q, err := tm.GetQuery(ctx, db, "Zib", nil, tm.TmdbTypeMovie)
	if err != nil || q == nil || q.TmdbID != nil {
		t.Fatalf("cached query %+v, %v: want a miss", q, err)
	}
	for _, c := range fake.calls() {
		if strings.HasPrefix(c, "/3/movie/") {
			t.Errorf("details fetched for a low-signal rejection: %v", fake.calls())
		}
	}
}
