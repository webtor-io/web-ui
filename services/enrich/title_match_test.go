package enrich

import (
	"context"
	"errors"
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
		{"Lanternman", "Lantern-Man", false, "single word equal to the result once squashed"},
		{"Saltmarrow", "On the Saltmarrow", true, "single word only inside a longer title"},
		{"A Pescadora", "The Fisherwoman", false, "confident multi-token query — localized match kept"},
		{"Меза", "Mesa", false, "non-latin — guard skipped"},
	}
	for _, c := range cases {
		if got := IsRejectableMatch(c.query, c.result, ""); got != c.want {
			t.Errorf("IsRejectableMatch(%q, %q) = %v, want %v (%s)",
				c.query, c.result, got, c.want, c.why)
		}
	}
}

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
		if got := acceptableTitleMatch(c.query, c.result, c.original); got != c.want {
			t.Errorf("acceptableTitleMatch(%q, %q, %q) = %v, want %v (%s)",
				c.query, c.result, c.original, got, c.want, c.why)
		}
	}
	// TMDB names the original title by type.
	for key, want := range map[string]bool{"original_title": true, "original_name": true, "title": false} {
		sr := &tmdb.SearchResult{Title: "The Coast Light", Raw: map[string]any{key: "Kystlys"}}
		if got := acceptableTMDBMatch("Kystlys", sr); got != want {
			t.Errorf("acceptableTMDBMatch with %s = %v, want %v", key, got, want)
		}
	}
}

// Every mapper's match is judged with the original title the mapper
// carries: searchAllMappers re-checks TMDB's results too, and its Title is
// its English-language title.
func TestSearchAllMappers_OriginalTitle(t *testing.T) {
	for _, original := range []string{"Kystlys", ""} {
		m := &fakeMapper{name: "TMDB", mapResult: &models.VideoMetadata{
			VideoID: "tt9000500", Title: "The Coast Light", OriginalTitle: original}}
		en := &Enricher{mappers: []MetadataMapper{m}}
		md, _, err := en.searchAllMappers(context.Background(), &models.VideoContent{Title: "Kystlys"}, models.ContentTypeMovie, false, &fileKey{})
		if err != nil {
			t.Fatal(err)
		}
		if (md != nil) != (original != "") {
			t.Errorf("original %q: got %+v", original, md)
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

// A rejected search result is cached with its id, not as a miss, and the
// cache-hit path judges it again on every read: a later verdict (a relaxed
// rule, or tmdb.info data that now explains the match) applies to it with
// no new search. A miss cached for a rejection never came back.
func TestTMDBMap_RejectedMatchJudgedAgain(t *testing.T) {
	result := map[string]any{"id": 9000901, "imdb_id": "tt9000901", "title": "The Harbour Clerk", "original_title": "港の書記"}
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

// Each precision rule against matches it must reject and the nearest ones
// it must keep. Years are 0 when unknown.
func TestPrecisionRule(t *testing.T) {
	movie, series := true, false
	episodeKey := fileKey{borrowed: true, episode: true} // a folder title or an AI candidate
	for _, tc := range []struct {
		name string
		c    matchCase
		want string
	}{
		{"LS: a short word, no query year", matchCase{query: "Vyr", title: "Vyr", year: 2001, movie: movie}, "LS"},
		{"LS: digits, year 2 off", matchCase{query: "4417", queryYear: 2003, title: "4417", year: 2001, movie: movie}, "LS"},
		{"LS: the year confirms", matchCase{query: "Vyr", queryYear: 2002, title: "Vyr", year: 2001, movie: movie}, ""},
		{"LS: a series is left alone", matchCase{query: "Vyr", title: "Vyr", year: 2001, movie: series}, ""},
		{"LS: a non-Latin match is out of scope", matchCase{query: "Vyr", title: "Выр", year: 2001, movie: movie}, ""},
		{"LS: two words are not low-signal", matchCase{query: "Vyr Qelto", title: "Vyr Qelto", year: 2001, movie: movie}, ""},
		{"O: OMDB for a non-Latin query", matchCase{query: "港の灯 物語", title: "Harbour Lamp Story", mapper: omdbName, movie: series}, "O"},
		{"O: TMDB for a non-Latin query", matchCase{query: "港の灯 物語", title: "Harbour Lamp Story", mapper: "TMDB", movie: movie}, ""},
		{"O: OMDB for a Latin query", matchCase{query: "Harbour Lamp Story", title: "Harbour Lamp Story", mapper: omdbName, movie: movie}, ""},
		{"EPy: a folder title for an episode", matchCase{query: "Saltmarrow Tide", title: "Saltmarrow Tide", year: 2001, mapper: "TMDB", movie: movie, key: episodeKey}, "EPy"},
		{"EPy: OMDB too", matchCase{query: "Saltmarrow Tide", title: "Saltmarrow Tide", mapper: omdbName, movie: movie, key: episodeKey}, "EPy"},
		{"EPy: the year confirms", matchCase{query: "Saltmarrow Tide", queryYear: 2001, title: "Saltmarrow Tide", year: 2001, mapper: "TMDB", movie: movie, key: episodeKey}, ""},
		{"EPy: Kinopoisk is left alone", matchCase{query: "Saltmarrow Tide", title: "Saltmarrow Tide", mapper: kpuName, movie: movie, key: episodeKey}, ""},
		{"EPy: the file's own title", matchCase{query: "Saltmarrow Tide", title: "Saltmarrow Tide", mapper: "TMDB", movie: movie, key: fileKey{episode: true}}, ""},
		{"EPy: no episode", matchCase{query: "Saltmarrow Tide", title: "Saltmarrow Tide", mapper: "TMDB", movie: movie, key: fileKey{borrowed: true}}, ""},
		{"EPy: a series", matchCase{query: "Saltmarrow Tide", title: "Saltmarrow Tide", mapper: "TMDB", movie: series, key: episodeKey}, ""},
		{"Y: a movie 5 years off", matchCase{query: "The Harbour Clerk", queryYear: 2010, title: "The Harbour Clerk", year: 2015, movie: movie}, "Y"},
		{"Y: 2 years off, another title", matchCase{query: "Kystlys Fyr", queryYear: 2010, title: "The Coast Light", year: 2008, movie: movie}, "Y"},
		{"Y: an equal title 2 years off", matchCase{query: "The Harbour Clerk", queryYear: 2010, title: "The Harbour Clerk", year: 2008, movie: movie}, ""},
		{"Y: an equal original title 2 years off", matchCase{query: "Kystlys Fyr", queryYear: 2010, title: "The Coast Light", original: "Kystlys Fyr", year: 2012, movie: movie}, ""},
		{"Y: an equal title 3 years off", matchCase{query: "The Harbour Clerk", queryYear: 2010, title: "The Harbour Clerk", year: 2013, movie: movie}, "Y"},
		{"Y: one equal word 2 years off", matchCase{query: "Saltmarrow", queryYear: 2010, title: "Saltmarrow", year: 2008, movie: movie}, "Y"},
		{"Y: 1 year off", matchCase{query: "The Harbour Clerk", queryYear: 2010, title: "The Harbour Clerk", year: 2011, movie: movie}, ""},
		{"Y: no query year", matchCase{query: "The Harbour Clerk", title: "The Harbour Clerk", year: 2015, movie: movie}, ""},
		{"Y: no match year", matchCase{query: "The Harbour Clerk", queryYear: 2010, title: "The Harbour Clerk", movie: movie}, ""},
		{"Y: a series is left alone", matchCase{query: "The Harbour Clerk", queryYear: 2010, title: "The Harbour Clerk", year: 2015, movie: series}, ""},
		{"E: more words", matchCase{query: "Saltmarrow Tide", title: "Saltmarrow Tide Rising", movie: series}, "E"},
		{"E: the query with a subtitle", matchCase{query: "Saltmarrow Tide", title: "Saltmarrow Tide: The Harbour Clerk", movie: movie}, "E"},
		{"E: the original title equals", matchCase{query: "Saltmarrow Tide", title: "Saltmarrow Tide Rising", original: "Saltmarrow Tide", movie: movie}, ""},
		{"E: an article and a year are not words", matchCase{query: "The Saltmarrow Tide 2010", title: "Saltmarrow Tide", movie: movie}, ""},
		{"E: the query is the part after the separator", matchCase{query: "Quiet Ferry", title: "Saltmarrow Tide - Quiet Ferry", movie: movie}, ""},
		{"E: the query has more words", matchCase{query: "Saltmarrow Tide Rising", title: "Saltmarrow Tide", movie: movie}, ""},
		{"E: one Latin word is singleWordMatch's", matchCase{query: "Saltmarrow", title: "Saltmarrow Tide", movie: series}, ""},
		{"E: a Latin query, a non-Latin match", matchCase{query: "Saltmarrow Tide", title: "Сольмарров берег", movie: movie}, ""},
		{"E: a non-Latin query", matchCase{query: "Сольмарров берег", title: "Сольмарров берег: фильм", movie: movie}, "E"},
		{"E: a low-signal non-Latin query", matchCase{query: "港の灯", title: "港の灯 物語", movie: movie}, ""},
	} {
		if got := precisionRule(tc.c); got != tc.want {
			t.Errorf("%s: rule %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A match a precision rule rejects is a miss for that mapper only: the
// chain goes on to the next one.
func TestSearchAllMappers_PrecisionRuleContinuesChain(t *testing.T) {
	y2001, y2015 := int16(2001), int16(2015)
	tm := &fakeMapper{name: "TMDB", mapResult: &models.VideoMetadata{VideoID: "tt9000601", Title: "Vyr", Year: &y2001}}
	kpu := &fakeMapper{name: "Kinopoisk Unofficial", mapResult: &models.VideoMetadata{VideoID: "tt9000602", Title: "Vyr", Year: &y2015}}
	en := &Enricher{mappers: []MetadataMapper{tm, kpu}}
	md, _, err := en.searchAllMappers(context.Background(), &models.VideoContent{Title: "Vyr", Year: &y2015}, models.ContentTypeMovie, false, &fileKey{})
	if err != nil {
		t.Fatal(err)
	}
	if md == nil || md.VideoID != "tt9000602" {
		t.Fatalf("got %+v, want the second mapper's match", md)
	}
}

// A match a precision rule refused was an answer, not a failure. Before the
// rules it returned at once and no later mapper was asked; now OMDB is, and
// its spent quota is an error. That error must not come back for the key:
// mapMetadata's error puts the whole resource in Error. A real miss still
// surfaces it, so --force-error retries what a mapper failed to answer.
func TestMapMetadata_RefusalIsNoMapperError(t *testing.T) {
	y2010, y2015 := int16(2010), int16(2015)
	quota := errors.New("omdb error: Request limit reached!")
	for _, tc := range []struct {
		name    string
		tmdb    *models.VideoMetadata
		wantErr bool
	}{
		{"Y refused the match", &models.VideoMetadata{VideoID: "tt9000651", Title: "The Harbour Clerk", Year: &y2015}, false},
		{"no match", nil, true},
	} {
		en := &Enricher{mappers: []MetadataMapper{&fakeMapper{name: "TMDB", mapResult: tc.tmdb},
			&fakeMapper{name: omdbName, mapErr: quota}, &fakeMapper{name: kpuName}}}
		vc := &models.VideoContent{Title: "The Harbour Clerk", Year: &y2010}
		md, _, err := en.mapMetadata(context.Background(), vc, models.ContentTypeMovie, false, "", filmPath, &resourceRun{})
		if md != nil || (err != nil) != tc.wantErr {
			t.Errorf("%s: got %+v, %v; want no match, error %v", tc.name, md, err, tc.wantErr)
		}
	}
}

// The precision rules judge a torrent file's keys only. A title lookup
// (LookupByTitleYear, the LLM recommendation titles) keeps a match each
// rule rejects for a file's own title.
func TestLookupByTitleYear_NoPrecisionRules(t *testing.T) {
	y2001, y2010, y2015 := int16(2001), int16(2010), int16(2015)
	for _, tc := range []struct {
		rule   string
		mapper string
		query  string
		year   *int16
		md     models.VideoMetadata
	}{
		{"LS", "TMDB", "Vyr", nil, models.VideoMetadata{VideoID: "tt9000611", Title: "Vyr", Year: &y2001}},
		{"O", omdbName, "港の灯 物語", nil, models.VideoMetadata{VideoID: "tt9000612", Title: "Harbour Lamp Story"}},
		{"Y", "TMDB", "The Harbour Clerk", &y2010, models.VideoMetadata{VideoID: "tt9000613", Title: "The Harbour Clerk", Year: &y2015}},
		{"E", "TMDB", "Saltmarrow: The Harbour Clerk", nil, models.VideoMetadata{VideoID: "tt9000614", Title: "Saltmarrow: The Harbour Clerk Part One"}},
	} {
		md := tc.md
		en := &Enricher{mappers: []MetadataMapper{&fakeMapper{name: tc.mapper, mapResult: &md}}}
		ctx := context.Background()
		got, err := en.LookupByTitleYear(ctx, tc.query, tc.year, models.ContentTypeMovie)
		if err != nil || got == nil || got.VideoID != md.VideoID {
			t.Errorf("%s: LookupByTitleYear = %+v, %v; want the match", tc.rule, got, err)
		}
		vc := &models.VideoContent{Title: tc.query, Year: tc.year}
		if got, _, _ := en.mapMetadata(ctx, vc, models.ContentTypeMovie, false, "", filmPath, &resourceRun{}); got != nil {
			t.Errorf("%s: a file's own title took %+v, want the rule to reject it", tc.rule, got)
		}
	}
}
