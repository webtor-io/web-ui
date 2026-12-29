package i18n

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

const countWordsKey = "stremio.try.offer"

// The count of titles to try is a word, in the gender and case the phrase asks
// for, in every language; past the end of the list it is in digits. The phrase
// is a title, a line and a row's text, so it ends without a full stop.
func TestCountWordsInEveryLocale(t *testing.T) {
	h := NewHelper(New(os.DirFS("../../locales")))
	locales := localeFiles(t)
	list := func(lang string) []string { return strings.Split(locales[lang][countWordsKey+".words"], ", ") }
	listed := len(list("en"))
	if len(locales) != 12 || listed < 2 {
		t.Fatalf("%d locales, %d words in English", len(locales), listed)
	}
	for lang, msgs := range locales {
		words := list(lang)
		if len(words) != listed {
			t.Errorf("%s: %d words %q, English has %d", lang, len(words), words, listed)
			continue
		}
		for n := 1; n <= listed+1; n++ {
			got := h.Tnw(lang, countWordsKey, n)
			want := strconv.Itoa(n)
			if n <= listed {
				want = words[n-1]
			}
			if !strings.Contains(got, want) {
				t.Errorf("%s %d: %q does not say %q", lang, n, got, want)
			}
			if n <= listed && strings.ContainsAny(got, "0123456789") {
				t.Errorf("%s %d: a digit in %q", lang, n, got)
			}
			if strings.Contains(got, "{{") || strings.Contains(got, "<no value>") || strings.HasSuffix(got, ".") || strings.HasSuffix(got, "。") {
				t.Errorf("%s %d: %q", lang, n, got)
			}
		}
		for _, form := range strings.Split(msgs[countWordsKey], "|") {
			after := strings.Split(form, "{{.N}}")[1:]
			if len(after) == 0 {
				t.Errorf("%s: a form without the count: %q", lang, form)
			}
			for _, s := range after {
				if strings.HasPrefix(s, "\u00a0") == (lang == "zh") {
					t.Errorf("%s: U+00A0 follows the count everywhere but in Chinese: %q", lang, form)
				}
			}
		}
	}
}

// The word and both nouns agree, in the languages where a wrong pair is easy to
// write: "un"/"una" and "einen" by the noun, the forms after five, and 21, which
// is singular in Russian and not in Polish or Czech.
func TestCountWordsAgreeWithTheirNouns(t *testing.T) {
	h := NewHelper(New(os.DirFS("../../locales")))
	for lang, phrases := range map[string]map[int]string{
		"en": {1: "Try one movie or episode without", 2: "Try two movies or episodes without", 21: "Try 21 movies or episodes without"},
		"ru": {1: "Попробуйте один фильм или серию без", 2: "Попробуйте два фильма или серии без", 5: "Попробуйте пять фильмов или серий без", 21: "Попробуйте 21 фильм или серию без"},
		"de": {1: "Teste einen Film oder eine Folge ohne", 2: "Teste zwei Filme oder Folgen ohne"},
		"es": {1: "Prueba una película o un episodio sin", 2: "Prueba dos películas o episodios sin"},
		"fr": {1: "Essayez un film ou un épisode sans", 2: "Essayez deux films ou épisodes sans"},
		"it": {1: "Prova un film o un episodio senza", 2: "Prova due film o episodi senza"},
		"pt": {1: "Experimente um filme ou episódio sem", 2: "Experimente dois filmes ou episódios sem"},
		"pl": {1: "Obejrzyj jeden film lub odcinek bez", 2: "Obejrzyj dwa filmy lub odcinki bez", 5: "Obejrzyj pięć filmów lub odcinków bez", 21: "Obejrzyj 21 filmów lub odcinków bez"},
		"cs": {1: "Zkus jeden film nebo díl bez", 2: "Zkus dva filmy nebo díly bez", 5: "Zkus pět filmů nebo dílů bez", 21: "Zkus 21 filmů nebo dílů bez"},
		"nl": {1: "Probeer één film of aflevering zonder", 2: "Probeer twee films of afleveringen zonder"},
		"tr": {1: "bir film veya bölüm izle", 2: "iki film veya bölüm izle"},
		"zh": {1: "观看一部电影或一集剧集", 2: "观看两部电影或两集剧集"},
	} {
		for n, want := range phrases {
			if got := strings.ReplaceAll(h.Tnw(lang, countWordsKey, n), "\u00a0", " "); !strings.Contains(got, want) {
				t.Errorf("%s %d: %q, want %q", lang, n, got, want)
			}
		}
	}
}
