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
// keep its subtitle forms and original-language titles.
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
// command reads it from tmdb.info, see models.ListMovieMetadataMatches).
func IsRejectableMatch(parsedTitle, resultTitle, originalTitle string) bool {
	if isWeakSearchTitle(parsedTitle) {
		return true
	}
	return !acceptableTitleMatch(parsedTitle, resultTitle, originalTitle)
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
func acceptableTMDBMatch(query string, sr *tmdb.SearchResult) bool {
	if sr == nil {
		return false
	}
	return acceptableTitleMatch(query, sr.Title, tmdbOriginalTitle(sr.Raw))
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
// the mapper has none (OMDB). Only a single word reads original.
func acceptableTitleMatch(query, title, original string) bool {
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
		return singleWordMatch(query, title, original)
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
// Prod 2026-12-21, cached TMDB queries of one such word: 35,312 movie and
// 5,382 series rows; this rejects 16,955 and 1,522 the old trust accepted.
// On 600 labelled pairs, the 435 in scope: false matches rejected 203 of
// 224, legit ones kept 85 of 132. Weighted by the prod size of each
// sampled stratum, the rejected rows are ~11.5 false per legit one for
// movies but ~1.5 for series (~750 false, ~500 legit). The legit losses are
// translations and romanizations whose original title is non-Latin or
// another word ("<Word>" for a series whose original is in Japanese, a
// Spanish word for an English film): squashing cannot tell them from a
// word collision. Out of
// scope and trusted as before: a hyphenated or apostrophe word (two or
// more tokens; of 40 such labelled pairs judged as one word, 17 false ones
// would go but so would 8 of the 11 legit, so the rule was not widened),
// and non-Latin queries or results.
func singleWordMatch(query, title, original string) bool {
	q := squashTitle(query)
	for _, t := range []string{title, original, subtitleHead(title), subtitleHead(original)} {
		// The second form keeps the articles: a query typed without
		// spaces glues them on ("theharbourclerk" is "The Harbour Clerk").
		if squashTitle(t) == q || foldLetters.Replace(strings.Join(titleTokens(t), "")) == q {
			return true
		}
	}
	return false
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

// Precision rules (2026-12-22). The owner's rule for matching a torrent
// file: cut false matches as far as possible, the AI fallback picks up the
// rest at the end. Each rule rejects one mapper's match for a search key of
// a torrent file; searchAllMappers then asks the next mapper, mapMetadata
// the next key and the AI, as for any miss. A title lookup that is no
// file's (LookupByTitleYear: LLM recommendation titles) is not judged by
// them. Numbers are a 1/64 slice of prod links ×64, labelled by two judges
// who were not independent; see docs/ai_enrichment.md, "Precision first".

// fileKey marks a search key of a torrent file. borrowed: the key is not
// the file's own title but a folder title on its path or an AI candidate.
// episode: the file's stored parse (Metadata, after
// dropSharedFolderEpisodes and numberSiblings) has an episode number.
type fileKey struct {
	borrowed bool
	episode  bool
	// apart is the first match only the year speaks against (rule Y). The
	// search leaves it here for the judge.
	apart *models.VideoMetadata
}

// borrowedKey is the key a file lends to a folder title or an AI candidate.
func borrowedKey(file *models.VideoContent) *fileKey {
	return &fileKey{borrowed: true, episode: file.Metadata["episode"] != nil}
}

// matchCase is what a precision rule reads: the search key, the mapper's
// match and the key's origin. Years are 0 when unknown.
type matchCase struct {
	query, title, original string
	queryYear, year        int
	mapper                 string
	movie                  bool
	key                    fileKey
}

func newMatchCase(vc *models.VideoContent, md *models.VideoMetadata, mapper string, t models.ContentType, key fileKey) matchCase {
	year := func(y *int16) int {
		if y == nil {
			return 0
		}
		return int(*y)
	}
	return matchCase{query: vc.Title, title: md.Title, original: md.OriginalTitle, queryYear: year(vc.Year),
		year: year(md.Year), mapper: mapper, movie: t == models.ContentTypeMovie, key: key}
}

// yearConfirms: both years known and at most 1 apart.
func (c matchCase) yearConfirms() bool { return c.yearsWithin(1) }

// yearsWithin: both years known and at most n apart.
func (c matchCase) yearsWithin(n int) bool {
	d := c.queryYear - c.year
	return c.queryYear > 0 && c.year > 0 && d >= -n && d <= n
}

// namesQuery: a query of two or more words equals the match's title or
// original title once squashed (squashTitle).
func (c matchCase) namesQuery() bool {
	q := squashTitle(c.query)
	return len(titleTokens(c.query)) >= 2 && (q == squashTitle(c.title) || q == squashTitle(c.original))
}

// sure: the match needs no judge (judge.go). TMDB itself found it for the
// file's own key, two or more words that are the entry's title once
// squashed, with the year to confirm it. Of the labelled links such ones
// were right 82 of 82; a match through a borrowed key, another mapper
// (upgraded to TMDB or not), one word, a part of the name or no year is
// doubtful. A movie row can also bear a folder's title: mapMetadata.
func (c matchCase) sure() bool {
	return c.mapper == tmdbName && !c.key.borrowed && len(titleTokens(c.query)) >= 2 &&
		squashTitle(c.query) == squashTitle(c.title) && c.yearConfirms()
}

var precisionRules = []struct {
	id      string
	rejects func(c matchCase) bool
}{
	// LS: a low-signal Latin query ("4417", "Vyr", a code) for a movie needs
	// its year to confirm the match; equality alone (acceptableTitleMatch)
	// let one short word or number take whatever film carries it. Removes
	// ~19k false prod links, 0 legit seen. A series is left alone: 5 legit
	// series pairs (short titles of SxxExx packs) would have gone.
	{"LS", func(c matchCase) bool {
		return c.movie && isLowSignalQuery(c.query) && !hasNonLatinLetter(c.query) &&
			!hasNonLatinLetter(c.title) && !c.yearConfirms()
	}},
	// O: OMDB for a query with a non-Latin letter. OMDB indexes Latin
	// titles, and its first result for such a query was another work:
	// 9 false pairs, ~0.6k prod links, 0-1 legit pair.
	{"O", func(c matchCase) bool { return c.mapper == omdbName && hasNonLatinLetter(c.query) }},
	// EPy: a movie file whose stored parse has an episode number takes no
	// TMDB or OMDB match through a borrowed key (a folder title, an AI
	// candidate, fresh or locked) unless the year confirms it. Such a file
	// is an episode of a pack typed MovieMultiple, and the borrowed key
	// named its show, which found a film or special of that name: ~12k
	// false prod links beyond the other rules, 0 legit; 11 false of 173
	// labelled AI answers. The file's own key is left alone, and so is
	// Kinopoisk: it has no type and rightly answers with the series.
	// Without the year exemption 6 legit AI answers would go for good,
	// films titled by a number the parser reads as an episode.
	{"EPy", func(c matchCase) bool {
		return c.movie && c.key.borrowed && c.key.episode && c.mapper != kpuName && !c.yearConfirms()
	}},
	// Y: a movie whose year and its match's are both known and more than 1
	// apart: a remake, an extra dated by its own release, a date read as
	// the year. ~10.9k false prod links beyond the other rules, ~2.4k legit
	// lost (a festival year against the release year, a year read out of a
	// number in the title). An AI candidate is judged by its own year. A
	// series is left alone: its year is often a season's. A title of two or
	// more words equal to the match's may be 2 years off, a festival year
	// against the release date: on the slice's labelled pairs those were 5
	// legit, 0 false (6 unlabelled), while at 3 years and more Y on equal
	// titles removes 9 false, 5 legit (6 unsure, 59 unlabelled).
	{"Y", func(c matchCase) bool {
		return c.movie && c.queryYear > 0 && c.year > 0 && !c.yearConfirms() && !(c.yearsWithin(2) && c.namesQuery())
	}},
	// E: the match is the query with more words, judged on the closer of
	// its title and original title: an episode file's show name to a film
	// or special of the show ("<Show>" -> "<Show>: The Movie"), a part to
	// the whole. ~21k false prod links beyond the other rules (Latin) and
	// ~11.8k (non-Latin), ~4.8k legit lost, about half of which the AI
	// should name in full. Keeping "<Show>: <Subtitle>" for "<Show>" would
	// have kept 8 of those legit pairs and 6 false ones, and 3 more false
	// AI answers of 173. Series are judged too, at a worse ratio than
	// movies: of the pairs E removes on the slice, 7 false, 5 legit labelled
	// series pairs (77 and 16 for movies); on the holdout 5 and 3 (32, 8).
	{"E", extendsQuery},
}

// extendsQuery is rule E. In scope: a Latin query of 2 or more words with
// a Latin match (one word is singleWordMatch's) and a non-Latin query that
// is not low-signal. The match is the query with more words when the closer
// of its names holds every significant word of the query and more, unless
// the query is the part after a name's first subtitle separator
// ("<Brand> - <Part>" for "<Part>").
func extendsQuery(c matchCase) bool {
	if hasNonLatinLetter(c.query) {
		if isLowSignalQuery(c.query) {
			return false
		}
	} else if hasNonLatinLetter(c.title) || len(titleTokens(c.query)) < 2 {
		return false
	}
	q := squashTitle(c.query)
	extends := false
	for _, name := range []string{c.title, c.original} {
		covers, within := tokenCover(c.query, name)
		if tail := subtitleTail(name); within || tail != "" && squashTitle(tail) == q {
			return false
		}
		extends = extends || covers
	}
	return extends
}

// tokenCover compares the significant words of a query and a name: covers,
// the name holds every word of the query; within, the query holds every
// word of the name. Equal names do both, an empty one neither.
func tokenCover(query, name string) (covers, within bool) {
	if strings.TrimSpace(name) == "" {
		return false, false
	}
	if squashTitle(query) == squashTitle(name) {
		return true, true
	}
	set := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, t := range significantTitleTokens(s) {
			m[t] = true
		}
		return m
	}
	qs, ns := set(query), set(name)
	if len(qs) == 0 || len(ns) == 0 {
		return false, false
	}
	shared := 0
	for t := range qs {
		if ns[t] {
			shared++
		}
	}
	return shared == len(qs), shared == len(ns)
}

// subtitleTail returns the title after its first subtitle separator
// ("<Brand> - <Part>" -> "<Part>"), or "" when it has none.
func subtitleTail(t string) string {
	h := subtitleHead(t)
	if h == "" {
		return ""
	}
	return strings.TrimLeft(t[len(h):], ":-–— ")
}

// precisionRule returns the id of the first precision rule that rejects
// the match, or "".
func precisionRule(c matchCase) string {
	for _, r := range precisionRules {
		if r.rejects(c) {
			return r.id
		}
	}
	return ""
}
