package statusview

import (
	"testing"

	"github.com/webtor-io/web-ui/services/i18n"
)

// The texts of a link source's refusal, by class: the hint (the pre-check's
// card too) and the badge's short reason, translated in every locale.
func TestLinkTexts(t *testing.T) {
	for _, c := range []struct{ class, hint, reason string }{
		{"off", "link.unavailable", "resource.status.sourceReason.off"},
		{"unreachable", "link.unreachable", "resource.status.sourceReason.unreachable"},
		{"busy", "link.sourceBusy", "resource.status.sourceReason.busy"},
		{"changed", "link.changed", "resource.status.sourceReason.changed"},
		{"gone", "link.gone", "resource.status.sourceReason.changed"},
		{"denied", "link.denied", "resource.status.sourceReason.denied"},
		{"blocked", "link.blocked", "resource.status.sourceReason.blocked"},
		{"no_range", "link.norange", "resource.status.sourceReason.norange"},
		{"refused", "link.unavailable", ""},
		{"verdict", "link.unavailable", ""},
		{"error", "link.unavailable", ""},
		// A class of a later link-seeder: readable, never a raw key.
		{"quota", "link.unavailable", ""},
	} {
		if h, r := LinkHintKey(c.class), linkReasonKey(c.class); h != c.hint || r != c.reason {
			t.Errorf("%s: %q %q, want %q %q", c.class, h, r, c.hint, c.reason)
		}
		for _, lang := range i18n.SupportedLangs {
			for _, k := range []string{c.hint, c.reason} {
				if k != "" && i18n.TranslateWithLocalizer(loc(lang), k) == k {
					t.Errorf("%s: %s untranslated", lang, k)
				}
			}
		}
	}
}
