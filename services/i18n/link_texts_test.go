package i18n

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

var linkKeys = []string{"home.placeholder_links", "link.title", "link.titleWait", "link.several", "link.none",
	"link.listing", "link.protected", "link.refused", "link.timeout", "link.local", "link.file", "link.cloud",
	"link.ownFile", "link.platform", "link.signed", "link.rate", "link.busy", "link.door"}

func TestLinkTextsInEveryLocale(t *testing.T) {
	locales := localeFiles(t)
	if len(locales) != 12 {
		t.Fatalf("%d locales, want 12", len(locales))
	}
	// ponytail: only en and ru are checked for "Webtor searches"; the other ten locales have no regexp yet.
	finds := map[string]*regexp.Regexp{"en": regexp.MustCompile(`(?i)\bsearch|\bfind`), "ru": regexp.MustCompile(`(?i)ищ|наход`)}
	for lang, msgs := range locales {
		for _, k := range linkKeys {
			v := msgs[k]
			if strings.TrimSpace(v) == "" || strings.Contains(v, "{{") {
				t.Errorf("%s: %s = %q", lang, k, v)
			}
			if re := finds[lang]; re != nil && re.MatchString(v) {
				t.Errorf("%s: %s says Webtor searches: %q", lang, k, v)
			}
		}
		if !strings.Contains(msgs["link.ownFile"], msgs["resource.upload"]) {
			t.Errorf("%s: link.ownFile does not name %q: %q", lang, msgs["resource.upload"], msgs["link.ownFile"])
		}
	}
	// localeFiles drops @-keys (locales_parity_test.go): read en.json as is.
	b, err := os.ReadFile("../../locales/en.json")
	if err != nil {
		t.Fatal(err)
	}
	var en map[string]any
	if err := json.Unmarshal(b, &en); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"home.placeholder_links", "link.title", "link.titleWait", "link.cloud", "link.ownFile"} {
		if s, _ := en["@"+k].(string); s == "" {
			t.Errorf("en: no @%s for translators", k)
		}
	}
}
