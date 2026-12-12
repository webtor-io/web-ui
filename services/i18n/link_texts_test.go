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
	"link.ownFile", "link.platform", "link.own", "link.signed", "link.rate", "link.busy", "link.door",
	"link.norange", "link.type", "link.changed", "link.blocked", "link.gone", "link.denied", "link.unreachable",
	"link.sourceBusy", "link.unavailable", "link.newVersion", "link.badge", "link.source", "link.sourceLabel",
	"link.infoTitle", "link.note", "link.noteShare", "link.reportProblem", "link.vaultOff",
	"link.vaultPledge", "link.vaultInsecure", "link.vaultCopying", "link.vaultCopied",
	"link.vaultCopiedHint", "link.vaultFailed",
	"link.clip_unavailable", "link.clip_noformat", "link.clip_broken", "link.clip_none", "link.clip_private",
	"link.severalClips", "library.links", "library.links.empty", "library.links.removeConfirm", "support.linkAccepted"}

func TestLinkTextsInEveryLocale(t *testing.T) {
	locales := localeFiles(t)
	if len(locales) != 12 {
		t.Fatalf("%d locales, want 12", len(locales))
	}
	// Webtor does not search, and a Vault copy is kept while pledges support it, never "permanent" (owner, 09.12).
	// ponytail: only en and ru are checked; the other ten locales have no regexp yet.
	banned := map[string]*regexp.Regexp{"en": regexp.MustCompile(`(?i)\bsearch|\bfind|\bpermanent`), "ru": regexp.MustCompile(`(?i)ищ|наход|постоянн`)}
	for lang, msgs := range locales {
		for _, k := range linkKeys {
			v := msgs[k]
			// link.source carries exactly one {{.Host}}, link.vaultCopied one {{.Date}}; no other text has a placeholder.
			ph := map[string]string{"link.source": "{{.Host}}", "link.vaultCopied": "{{.Date}}"}[k]
			want := 0
			if ph != "" {
				want = 1
			}
			if strings.TrimSpace(v) == "" || strings.Count(v, "{{") != want || (want == 1 && strings.Count(v, ph) != 1) {
				t.Errorf("%s: %s = %q", lang, k, v)
			}
			if re := banned[lang]; re != nil && re.MatchString(v) {
				t.Errorf("%s: %s says Webtor searches or the copy is permanent: %q", lang, k, v)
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
	for _, k := range []string{"home.placeholder_links", "link.title", "link.titleWait", "link.cloud", "link.ownFile",
		"link.badge", "link.source", "link.newVersion", "link.clip_unavailable", "link.clip_noformat", "link.clip_broken",
		"link.clip_none", "link.clip_private", "link.severalClips", "library.links", "link.vaultPledge", "link.vaultCopying", "link.vaultCopied"} {
		if s, _ := en["@"+k].(string); s == "" {
			t.Errorf("en: no @%s for translators", k)
		}
	}
	if got, _ := en["library.links"].(string); got != "links" {
		t.Errorf("en: library.links = %q, want lower case \"links\"", got)
	}
}

// The link's transfer status (services/statusview): every text in every
// locale, with exactly the placeholders its template fills.
var linkStatusKeys = map[string][]string{
	"resource.status.sourceUnavailable": nil, "resource.status.sourceReason.off": nil,
	"resource.status.sourceReason.unreachable": nil, "resource.status.sourceReason.busy": nil,
	"resource.status.sourceReason.changed": nil, "resource.status.sourceReason.denied": nil,
	"resource.status.sourceReason.blocked": nil, "resource.status.sourceReason.norange": nil,
	"resource.status.inCache": {"{{.Pct}}"}, "resource.status.chain.originCaption": nil,
	"resource.status.chain.originDown": nil, "resource.status.details.originUp": {"{{.Host}}"},
	"resource.status.details.originDown": {"{{.Host}}"}, "resource.status.details.originDownWhy": {"{{.Host}}", "{{.Reason}}"},
	"resource.status.details.linkCacheSub": nil, "resource.status.hint.sourceStalled": nil,
}

func TestLinkStatusTextsInEveryLocale(t *testing.T) {
	for lang, msgs := range localeFiles(t) {
		for k, holes := range linkStatusKeys {
			v := msgs[k]
			ok := strings.TrimSpace(v) != "" && strings.Count(v, "{{") == len(holes)
			for _, h := range holes {
				ok = ok && strings.Count(v, h) == 1
			}
			if !ok {
				t.Errorf("%s: %s = %q", lang, k, v)
			}
		}
	}
}
