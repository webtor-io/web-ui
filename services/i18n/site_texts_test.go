package i18n

import (
	"regexp"
	"slices"
	"testing"
)

// siteKeys: the texts that say what the site opens and name the platforms of
// the platform list (LINK_PLATFORMS_FILE). Names come only through
// placeholders: none is written into a locale.
var siteKeys = []string{"home.placeholder_posts", "home.accepts", "home.acceptsPosts", "home.listSeparator",
	"home.demo.torrent", "home.demo.page", "home.demo.file", "home.demo.post"}

var placeholder = regexp.MustCompile(`{{\.\w+}}`)

// Every site text in every locale, with the placeholders of the English one,
// and none says Webtor searches or finds (it is a player, not a search
// engine) or, in Russian, "стримьте" (docs/i18n.md).
func TestSiteTextsInEveryLocale(t *testing.T) {
	locales := localeFiles(t)
	if len(locales) != 12 {
		t.Fatalf("%d locales, want 12", len(locales))
	}
	holes := func(v string) []string {
		h := placeholder.FindAllString(v, -1)
		slices.Sort(h)
		return h
	}
	bans := map[string]*regexp.Regexp{
		"en": regexp.MustCompile(`(?i)\b(find|finds|search|searches)\b`),
		"ru": regexp.MustCompile(`(?i)(ищ|найд|поиск|стрим)`),
	}
	en := locales[DefaultLang]
	for lang, msgs := range locales {
		for _, k := range siteKeys {
			v := msgs[k]
			if v == "" {
				t.Errorf("%s: %s = %q", lang, k, v)
				continue
			}
			if got, want := holes(v), holes(en[k]); !slices.Equal(got, want) {
				t.Errorf("%s: %s has placeholders %v, en has %v: %q", lang, k, got, want, v)
			}
			if re := bans[lang]; re != nil && re.MatchString(v) {
				t.Errorf("%s: %s says %q: %q", lang, k, re.FindString(v), v)
			}
		}
	}
}
