package statusview

// linkTexts: the texts of each class a link source's refusal reads as --
// link-seeder's X-Link-Error, or web-ui's own "blocked" (the gate's bare 403)
// and "error". hint is the sentence (the pre-check's card, the status hint),
// reason the badge's short word after "Source unavailable ·". A class not
// here (refused, verdict, error, one of a later link-seeder) reads as
// link.unavailable with no reason: never a raw key.
var linkTexts = map[string]struct{ hint, reason string }{
	"off":         {"link.unavailable", "resource.status.sourceReason.off"},
	"unreachable": {"link.unreachable", "resource.status.sourceReason.unreachable"},
	"busy":        {"link.sourceBusy", "resource.status.sourceReason.busy"},
	"changed":     {"link.changed", "resource.status.sourceReason.changed"},
	"gone":        {"link.gone", "resource.status.sourceReason.changed"},
	"denied":      {"link.denied", "resource.status.sourceReason.denied"},
	"blocked":     {"link.blocked", "resource.status.sourceReason.blocked"},
	"no_range":    {"link.norange", "resource.status.sourceReason.norange"},
}

// LinkHintKey is the sentence for a link source's refusal class (link-seeder's
// X-Link-Error, web-ui's own "blocked"/"error"): the pre-check's card and the status hint.
func LinkHintKey(class string) string {
	if t, ok := linkTexts[class]; ok {
		return t.hint
	}
	return "link.unavailable"
}

// linkReasonKey is the badge's short reason after "Source unavailable ·"; "" for none.
func linkReasonKey(class string) string {
	return linkTexts[class].reason
}
