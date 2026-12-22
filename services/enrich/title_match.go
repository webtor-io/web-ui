package enrich

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/tmdb"
)

// This file guards the metadata mappers against two related failure
// shapes that produced false-positive movie matches in production
// (e.g. the adult torrent /BWA34___720_2026/01.mp4 whose parsed title
// "01" resolved to an obscure 2026 film, "0187 Comet" here, tmdb vote_count=0):
//
//   - isWeakSearchTitle (Layer 2) — a pre-filter that keeps part /
//     episode / disc numbers harvested from filenames ("01.mp4" -> "01")
//     out of the title search entirely. TMDB's fuzzy search resolves a
//     leading-zero numeric to an arbitrary obscure entry per year, so
//     "01"+2026 -> "0187 Comet", "01"+2025 -> a different junk film, etc.
//
//   - acceptableTMDBMatch (Layer 1) — a post-filter that rejects a TMDB
//     search result whose title doesn't actually resemble the query.
//     TMDB's /search returns substring / prefix fuzzy matches and the
//     mapper takes results[0] blindly; "01" prefix-matches "0187 Comet".
//
// A third shape came from folder names (2026-12-21): a single word was
// trusted as a confident query, so a one-word folder over numbered files
// matched a film that only contains the word ("On the <Word>"); on a
// 1/16 sample of prod 1,657 movie links went through a cached one-word
// query the rule below now rejects.
// A single word is now judged too (singleWordMatch), leniently enough to
// keep its subtitle forms and original-language titles, and, for a
// series, its romanizations of a non-Latin original title (2026-12-22).
//
// The acceptance test is title-similarity ONLY. Popularity / vote_count
// is deliberately NOT consulted: a legitimately rare or brand-new film
// has few or zero votes, and gating on votes would suppress those real
// matches. A real title match resolves regardless of how obscure it is.

var titleArticles = map[string]bool{"the": true, "a": true, "an": true}

// isWeakSearchTitle reports whether a parsed title is too weak to be a
// reliable TMDB search key and should be skipped before any mapper call.
//
// The only class blocked is pure-numeric titles with a leading zero —
// these are part / episode / disc numbers lifted from filenames
// ("01.mp4", "0006.mkv"), never real movie titles. Numeric titles
// ("1936", "417") never carry a leading zero, so they pass.
func isWeakSearchTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return true
	}
	for _, r := range t {
		if r < '0' || r > '9' {
			return false // contains a non-digit — not the part-number class
		}
	}
	// All digits: weak only when it carries a leading zero.
	return t[0] == '0'
}

// IsRejectableMatch reports whether a stored (parsed title → matched
// result title) metadata link would be rejected by the current
// enrichment guards. It mirrors the runtime path exactly — the
// weak-title pre-filter (searchAllMappers) plus the fuzzy-match
// post-filter (TMDB.Map) — so the cleanup command detaches precisely
// the pre-guard false positives the live pipeline would now reject and
// nothing more. resultTitle is the matched movie/series title,
// originalTitle its original-language title ("" when unknown; the cleanup
// command reads it from tmdb.info, see models.ListMovieMetadataMatches),
// ct whether the link is a movie's or a series'.
func IsRejectableMatch(parsedTitle, resultTitle, originalTitle string, ct models.ContentType) bool {
	if isWeakSearchTitle(parsedTitle) {
		return true
	}
	return !acceptableTitleMatch(parsedTitle, resultTitle, originalTitle, ct)
}

// acceptableTMDBMatch reports whether a TMDB search result is a plausible
// match for the query title. It guards against TMDB's fuzzy search
// returning an obscure unrelated entry for a weak query (the "01" ->
// "0187 Comet" collision). See the file header for why vote_count is not
// part of the decision.
//
// CRITICAL: a query of two or more tokens is trusted even when the
// matched title shares no tokens with it. That is how legitimate
// localized / alternate-title matches resolve and MUST keep resolving:
//
//	"A Pescadora"                 -> "The Fisherwoman"          (PT -> EN)
//	"La guerre des cerfs-volants" -> "War of the Kites"         (FR -> EN)
//	"Mayak Kapitana"              -> "The Captain's Lighthouse" (RU translit -> EN)
//	"Vecinos Ruidosos"            -> "Lantern Yard"             (ES -> EN)
//
// Gating these on title similarity would detach ~50% of all foreign /
// aka matches in the catalogue — the exact "don't hurt rare legit
// content" failure mode. A single token is judged: strictly when it is
// low-signal (isLowSignalQuery), by singleWordMatch otherwise.
func acceptableTMDBMatch(query string, sr *tmdb.SearchResult, ct models.ContentType) bool {
	if sr == nil {
		return false
	}
	return acceptableTitleMatch(query, sr.Title, tmdbOriginalTitle(sr.Raw), ct)
}

// tmdbOriginalTitle reads the original-language title off a TMDB search
// result or details payload: original_title for a film, original_name
// for a series.
func tmdbOriginalTitle(raw map[string]any) string {
	if t, _ := raw["original_title"].(string); t != "" {
		return t
	}
	t, _ := raw["original_name"].(string)
	return t
}

// acceptableTitleMatch is acceptableTMDBMatch for any mapper: title is
// the matched title, original its original-language title or "" when
// the mapper has none (OMDB), ct the type searched. Only a single word
// reads original and ct.
func acceptableTitleMatch(query, title, original string, ct models.ContentType) bool {
	// Non-Latin queries / results (CJK, Cyrillic, Arabic, ...) use
	// different matching semantics (Kinopoisk, AI fallback) and are not
	// part of the fuzzy-numeric FP class. Leave them untouched — the
	// Latin-token heuristic below doesn't translate.
	if hasNonLatinLetter(query) || hasNonLatinLetter(title) {
		return true
	}
	if !isLowSignalQuery(query) {
		if len(titleTokens(query)) > 1 {
			// Confident query — trust the mapper's match regardless of
			// how differently it's titled (localized / aka / translated).
			return true
		}
		return singleWordMatch(query, title, original, ct)
	}

	q, r := squashTitle(query), squashTitle(title)
	if q == "" || r == "" {
		// Nothing comparable (e.g. punctuation-only). Be permissive —
		// isWeakSearchTitle already blocks the pure-number class.
		return true
	}
	// The result must equal the query once both are squashed: articles,
	// bare years and punctuation dropped ("Zib" -> "The Zib", "UK" ->
	// "U.K."). Nothing short of that: a low-signal query is a single token, and
	// "the token appears somewhere in the result" let "UK" (a root folder
	// cut at the year) match "Wedding Island UK". In the prod TMDB query
	// cache 7,272 movie and 456 series rows had a 1-3 character query
	// resolved to a title it does not equal ("s" -> a title with a
	// possessive "'s"); 626 series links used them.
	return q == r
}

// isLowSignalQuery reports whether a query title is weak enough that only
// an equal TMDB match is trusted (acceptableTitleMatch).
//
// Low-signal == a single token that is either pure-numeric ("01", "9"),
// very short ("R", "v34", "Up"), or shaped like release-group salt /
// hash (isGarbageTitle). Anything with two or more tokens, or a single
// real, unusual word ("Labyrinthine", "Kaleidoscope"), is not; such a word
// is still judged, by singleWordMatch, and rootRepeatsFileTitle reads this
// predicate as "a stub, not a name".
// Note a low-signal query that genuinely matches still passes the
// alignment check ("9" -> "9", "Up" -> "Up", "Zib" -> "The Zib"); any
// other result is rejected ("01" -> "0187 Comet", "R" -> "Rookwood
// Vale", "UK" -> "Wedding Island UK").
func isLowSignalQuery(query string) bool {
	toks := titleTokens(query)
	if len(toks) == 0 {
		return true
	}
	if len(toks) >= 2 {
		return false
	}
	t := toks[0]
	allDigits := true
	for _, r := range t {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return true
	}
	if len([]rune(t)) <= 3 {
		return true
	}
	return isGarbageTitle(query)
}

// titleTokens folds a title to lowercase alphanumeric tokens: diacritics
// stripped (Noémie -> noemie), punctuation collapsed to separators.
func titleTokens(s string) []string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r):
			// Combining mark (diacritic) left over from NFKD — drop it.
			continue
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
		default:
			b.WriteByte(' ')
		}
	}
	return strings.Fields(b.String())
}

// foldLetters spells the lowercase Latin letters NFKD leaves whole, a
// stroke or a ligature rather than a combining mark, the way a title is
// typed without them ("Skjørvik" -> "skjorvik", "Tarlık" -> "tarlik").
// Only squashed titles are folded: titleTokens keeps the letters, so a
// token's length, which isLowSignalQuery reads, is the one typed ("Vaß" is
// three characters, not four).
var foldLetters = strings.NewReplacer(
	"ø", "o", "ł", "l", "ı", "i", "đ", "d", "ð", "d", "þ", "th",
	"æ", "ae", "œ", "oe", "ß", "ss",
)

// significantTitleTokens drops leading articles and bare year tokens so
// "The Harbor" compares as {harbor} and "Harbor 2015" as {harbor}.
func significantTitleTokens(s string) []string {
	toks := titleTokens(s)
	out := make([]string, 0, len(toks))
	for _, t := range toks {
		if titleArticles[t] || isYearToken(t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// isYearToken reports whether a token is a bare 4-digit year (1900-2099).
func isYearToken(t string) bool {
	if len(t) != 4 {
		return false
	}
	for _, r := range t {
		if r < '0' || r > '9' {
			return false
		}
	}
	return t >= "1900" && t <= "2099"
}

// hasNonLatinLetter reports whether s contains a letter outside the Latin
// script (CJK, Cyrillic, Arabic, ...). Accented Latin letters (é, ü) are
// Latin-script and do NOT count — they're folded by titleTokens.
func hasNonLatinLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) {
			return true
		}
	}
	return false
}

// singleWordMatch decides a query of one word that isLowSignalQuery lets
// through ("Labyrinthine": one Latin token of 4+ characters, digits
// inside allowed): the matched title, or its original-language title, must
// be that word once squashed (squashTitle), alone or followed by a
// subtitle ("Labyrinthine: Rising", "Labyrinthine - Rising"). The original
// title is how a one-word foreign title resolves to its English one.
//
// A series is also accepted when its original title has a non-Latin
// letter (hasNonLatinLetter) and the word has no digit and does not occur
// in the squashed result title: the word then romanizes or translates the
// original ("Kystlys" for "The Coast Light", original "港の灯"), which no
// squash can compare. The exact word inside the result stays a collision
// ("On the <Word>", "<Pre><word>s"; a plural or a glued article of it gets
// through). A digit marks a part number or a tag, not a romanization, and
// would hide the word ("<Word>2" for "On the <Word>"). Squashed, not
// tokens: a token test would keep "<Pre><word>s" and, on the labelled
// pairs, 17 more false matches for 2 more legit ones. Latin,
// accented-Latin and empty originals (OMDB has none) do not qualify.
// A film keeps the equality rule: labelled samples of the movie rows the
// same test would take back read 2 legit per false one among cached
// queries but 1 per 2 among stored links, against almost no false series
// rows (docs/ai_enrichment.md).
//
// Prod 2026-12-21, cached TMDB queries of one such word: 35,312 movie and
// 5,382 series rows; the equality rule alone rejects 16,955 and 1,522 the
// old trust accepted, and the series carve-out takes back 289 of the 1,522.
// On 600 labelled pairs, the 435 in scope: false matches rejected 201 of
// 224, legit ones kept 101 of 132 (equality alone: 203 and 85). Weighted by
// the prod size of each sampled stratum, the carve-out keeps ~214 legit for
// ~27 false series rows. The legit losses left are the films the
// carve-out leaves out, translations whose original is Latin (a Spanish
// word for an English film) and words inside a longer result title, which
// squashing cannot tell from a word collision. Out of scope and trusted as
// before: a hyphenated or apostrophe word (two or more tokens; of 40 such
// labelled pairs judged as one word, 17 false ones would go but so would 8
// of the 11 legit, so the rule was not widened), and non-Latin queries or
// results.
func singleWordMatch(query, title, original string, ct models.ContentType) bool {
	q := squashTitle(query)
	for _, t := range []string{title, original, subtitleHead(title), subtitleHead(original)} {
		// The second form keeps the articles: a query typed without
		// spaces glues them on ("theharbourclerk" is "The Harbour Clerk").
		if squashTitle(t) == q || foldLetters.Replace(strings.Join(titleTokens(t), "")) == q {
			return true
		}
	}
	// A series with a non-Latin original title: the word romanizes or
	// translates it, unless it carries a digit (a tag or a part number) or
	// stands inside the result title ("On the <Word>", "<Pre><word>s").
	return ct == models.ContentTypeSeries && hasNonLatinLetter(original) &&
		strings.IndexFunc(q, unicode.IsDigit) < 0 && !strings.Contains(squashTitle(title), q)
}

// subtitleHead returns the title before its first subtitle separator, a
// colon or a spaced dash ("Labyrinthine: Rising" -> "Labyrinthine"), or ""
// when it has none: "Labyrinthine 2" and "Labyrinthine Returns" are other
// titles, not the word with a subtitle.
func subtitleHead(t string) string {
	i := -1
	for _, sep := range []string{":", " - ", " – ", " — "} {
		if j := strings.Index(t, sep); j >= 0 && (i < 0 || j < i) {
			i = j
		}
	}
	if i < 0 {
		return ""
	}
	return t[:i]
}

// squashTitle folds a title to one string with articles, bare years,
// case, diacritics, punctuation and spaces dropped ("The Lantern-Man
// 2015" -> "lanternman"). A title of only articles and years keeps them.
func squashTitle(s string) string {
	toks := significantTitleTokens(s)
	if len(toks) == 0 {
		toks = titleTokens(s)
	}
	return foldLetters.Replace(strings.Join(toks, ""))
}
