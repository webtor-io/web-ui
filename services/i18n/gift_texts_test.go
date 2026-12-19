package i18n

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The Friends Pass term is a whole plural phrase per unit: every locale
// renders it with the count and the plan name, and Russian picks the
// accusative form the count asks for.
func TestGiftTermPhrasesRenderInEveryLocale(t *testing.T) {
	h := NewHelper(New(os.DirFS("../../locales")))
	for _, lang := range SupportedLangs {
		for _, p := range []string{"gift.announce", "gift.title", "gift.confirm", "profile.gift.intro", "profile.gift.trial"} {
			for _, c := range []struct {
				unit string
				n    int
			}{{"weeks", 1}, {"weeks", 2}, {"weeks", 5}, {"days", 1}, {"days", 3}, {"days", 10}} {
				out := h.Tn(lang, p+"."+c.unit, c.n, "Tier", "Gold")
				if strings.Contains(out, "{{") || strings.Contains(out, "<no value>") || !strings.Contains(out, "Gold") || !strings.Contains(out, strconv.Itoa(c.n)) {
					t.Errorf("%s %s.%s %d: %q", lang, p, c.unit, c.n, out)
				}
			}
		}
	}
	for _, c := range []struct {
		key  string
		n    int
		tier string
		want string
	}{
		{"gift.title.weeks", 1, "Gold", "Вам подарили 1 неделю Gold"},
		{"gift.title.weeks", 2, "Silver", "Вам подарили 2 недели Silver"},
		{"gift.title.days", 10, "Silver", "Вам подарили 10 дней Silver"},
	} {
		if got := h.Tn("ru", c.key, c.n, "Tier", c.tier); got != c.want {
			t.Errorf("%s %d: %q, want %q", c.key, c.n, got, c.want)
		}
	}
}

// U+00A0 after every number in the Friends Pass texts: the term never breaks.
// donate.patreon.trial is the main button of the "not new" refusal on /gift.
// A digit inside a name ("S3 and devices") is not a number.
func TestGiftTextsKeepNumbersWithTheirWords(t *testing.T) {
	split := regexp.MustCompile(`(\b\d+|\{\{\.Count\}\}) \p{L}`)
	for lang, msgs := range localeFiles(t) {
		for k, v := range msgs {
			if (isGiftText(k) || k == "donate.patreon.trial") && split.MatchString(v) {
				t.Errorf("%s %s: %q", lang, k, v)
			}
		}
	}
}

func TestGiftTextsPutNoDotAfterADate(t *testing.T) {
	for lang, msgs := range localeFiles(t) {
		for k, v := range msgs {
			if isGiftText(k) && strings.Contains(v, "{{.Date}}.") {
				t.Errorf("%s %s: %q", lang, k, v)
			}
		}
	}
}

// isGiftText: the Friends Pass keys under the rules above — the site's and
// the letter before a gift ends.
func isGiftText(k string) bool {
	return strings.HasPrefix(k, "gift.") || strings.HasPrefix(k, "profile.gift.") || strings.HasPrefix(k, "email.passEnding.")
}
