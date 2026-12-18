package stremio

import "testing"

func stream(hash, title string) StreamItem {
	return StreamItem{InfoHash: hash, Name: "Torrentio", Title: title}
}

func hashes(streams []StreamItem) []string {
	out := make([]string, 0, len(streams))
	for _, s := range streams {
		out = append(out, s.InfoHash)
	}
	return out
}

// TestFilterStreamsByLanguageKeepsEverythingWithoutAUsableLanguage: the
// filter is exclusive, so a preference it cannot apply must switch it off
// rather than empty the list. Two ways to have no usable language, one
// answer — a code the table does not know, and a code it knows but can
// never read out of a title (the twelve rows appended in 2026-09 carry no
// TitleAliases, so Catalan matches nothing, ever).
func TestFilterStreamsByLanguageKeepsEverythingWithoutAUsableLanguage(t *testing.T) {
	streams := []StreamItem{
		stream("aa", "The.Kettles.S03E05.1080p"),
		stream("bb", "The.Kettles.S03E05\n🇷🇺 Русский"),
	}
	for _, c := range []struct {
		name string
		want *Language
	}{
		{"no preference", nil},
		{"a code the table does not know", LanguageByCode("zz")}, // nil
		{"a language with no title aliases", LanguageByCode("ca")},
		{"another one", LanguageByCode("et")},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := filterStreamsByLanguage(streams, c.want)
			if len(got) != len(streams) {
				t.Fatalf("kept %v of %v: an inapplicable setting must not empty the list",
					hashes(got), hashes(streams))
			}
		})
	}
}

// TestFilterStreamsByLanguageFiltersOnADetectableLanguage is the negative
// control for the guard above: where the language *can* be read out of a
// title, the filter still filters.
func TestFilterStreamsByLanguageFiltersOnADetectableLanguage(t *testing.T) {
	streams := []StreamItem{
		stream("aa", "The.Kettles.S03E05\n🇷🇺 Русский"),
		stream("bb", "The.Kettles.S03E05\n🇬🇧 English"),
		{InfoHash: "cc", Name: "Webtor", Title: "Anything at all",
			BehaviorHints: &StreamBehaviorHints{BingeGroup: libraryBingeGroupPrefix + "x"}},
	}
	got := hashes(filterStreamsByLanguage(streams, LanguageByCode("ru")))
	// "cc" is a Library stream: already in the viewer's Vault, so it
	// bypasses the filter whatever its title says.
	if len(got) != 2 || got[0] != "aa" || got[1] != "cc" {
		t.Fatalf("kept %v, want [aa cc]", got)
	}
}

// TestEnglishKeepsUntaggedReleases: the scene tags a release with its
// language only when it is not English, so for "en" a release with no tag
// at all is English. Anything that does carry a tag -- a language the table
// reads, Cyrillic, or a flag it cannot read -- is not untagged.
func TestEnglishKeepsUntaggedReleases(t *testing.T) {
	streams := []StreamItem{
		stream("aa", "The.Kettles.S03E05.1080p.WEB\n👤 330 💾 1.2 GB ⚙️ ThePirateBay"),
		stream("bb", "The.Kettles.S03E05\n🇬🇧 / 🇮🇹"),
		stream("cc", "The.Kettles.S03E05\n🇷🇺 Русский"),
		stream("dd", "Чайники S03E05 1080p"),
		stream("ee", "The.Kettles.S03E05.1080p\nDual Audio / 🇲🇽"),
		stream("ff", "The.Kettles.S03E05.1080p\n🇵🇹"),
		stream("gg", "The.Kettles.S03E05.iTA.1080p"),
		{InfoHash: "hh", Name: "Torrentio\n🇸🇰", Title: "The.Kettles.S03E05.1080p"},
		// Scripts the table has no row for are a tag of their own.
		stream("ii", "[Group] ザ・ボーイズ 05 [1080p]"),
		stream("jj", "The.Kettles.S03E05 더 케틀즈 1080p"),
		// Description is the protocol's successor of Title: an addon that
		// sends only it is read from it.
		{InfoHash: "kk", Name: "AddonX\n1080p", Description: "The.Kettles.S03E05.iTA\n🇮🇹"},
		{InfoHash: "ll", Name: "AddonX\n1080p", Description: "The.Kettles.S03E05.1080p.WEB"},
		// Latino has no row of the settings list, so it is no language
		// here, but it is a tag (the client table's Latino row).
		stream("mm", "The.Kettles.S03E05.1080p.LATINO.WEB-DL"),
		// A no-break space before a tag still splits it off.
		stream("nn", "The.Kettles.S03E05.1080p\u00a0ITA"),
		stream("oo", "The.Kettles.S03E05.1080p\ufeffITA"),
	}
	got := hashes(filterStreamsByLanguage(streams, LanguageByCode("en")))
	if len(got) != 3 || got[0] != "aa" || got[1] != "bb" || got[2] != "ll" {
		t.Errorf("en kept %v, want [aa bb ll]", got)
	}
	// The rule is English's alone: for any other language an untagged
	// release is not a match. "nn" is not Russian either.
	got = hashes(filterStreamsByLanguage(streams, LanguageByCode("ru")))
	if len(got) != 2 || got[0] != "cc" || got[1] != "dd" {
		t.Errorf("ru kept %v, want [cc dd]", got)
	}
}

// TestFieldsAreReadOnTheirOwn: the Cyrillic fallback runs per text, so a
// tag in Description (or Name) must not switch it off for a Cyrillic Title.
func TestFieldsAreReadOnTheirOwn(t *testing.T) {
	streams := []StreamItem{
		{InfoHash: "aa", Name: "AddonX", Title: "Чайники S03E05 1080p", Description: "Audio: ENG"},
		{InfoHash: "bb", Name: "AddonX\n🇬🇧", Title: "Чайники S03E05 1080p"},
	}
	if got := hashes(filterStreamsByLanguage(streams, LanguageByCode("ru"))); len(got) != 2 {
		t.Errorf("ru kept %v, want [aa bb]", got)
	}
}
