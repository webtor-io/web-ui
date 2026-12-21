package parsetorrentname

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type Transformer interface {
	Transform(val string) (string, error)
}

type ReplaceTransformer struct {
	replacements map[string]string
	trimSuffixes []string
	trimPrefixes []string
}

func (t *ReplaceTransformer) Transform(val string) (string, error) {
	for k, v := range t.replacements {
		val = strings.Replace(val, k, v, -1)
	}
	for _, s := range t.trimSuffixes {
		val = strings.TrimSuffix(val, s)
	}
	for _, p := range t.trimPrefixes {
		val = strings.TrimPrefix(val, p)
	}
	val = strings.TrimSpace(val)
	return val, nil
}

func NewReplaceTransformer(replacements map[string]string, trimSuffixes []string, trimPrefixes []string) *ReplaceTransformer {
	return &ReplaceTransformer{
		replacements: replacements,
		trimSuffixes: trimSuffixes,
		trimPrefixes: trimPrefixes,
	}
}

var titleTransformer = NewReplaceTransformer(map[string]string{
	"_": " ",
	".": " ",
}, []string{
	"(",
	"[",
	"-",
	"--",
	"---",
}, []string{
	")",
	"]",
	"-",
	"--",
	"---",
})

// ResolutionTransformer lowercases "1080P" / "4K". A frame size becomes
// "<height>p" when that is the label its release would carry: landscape
// and no wider than 16:9 ("1920x1080", "1440x1080", "640x480"). The Stremio
// buckets (services/stremio/resolution.go) and the stream label the
// Discover client files by both speak "<height>p", so a raw "1920x1080"
// would land in "other" next to a "1080p" release. A cropped "1920x800"
// or a portrait "1080x1920" would be labelled "800p" / "1920p" — a scope
// 1080p encode passed off as 800 lines, a phone clip as more than 1080p —
// so those keep the size itself, with "×" written as "x".
type ResolutionTransformer struct{}

func (t *ResolutionTransformer) Transform(val string) (string, error) {
	val = strings.ReplaceAll(strings.ToLower(val), "×", "x")
	w, h, ok := strings.Cut(val, "x")
	if !ok {
		return val, nil
	}
	wi, _ := strconv.Atoi(w)
	hi, _ := strconv.Atoi(h)
	// w/h <= 16/9 with 1% slack, for the 854x480 and 1366/1368x768 sizes.
	if wi >= hi && wi*900 <= hi*1616 {
		return h + "p", nil
	}
	return val, nil
}

func NewResolutionTransformer() *ResolutionTransformer {
	return &ResolutionTransformer{}
}

// MapTransformer rewrites an exact-match input value through a lookup
// table; values not in the table pass through unchanged. Used for
// alias / abbreviation normalisation — e.g. the Quality field accepts
// the "BD" prefix from "BD1080p" but stores the canonical "BluRay".
//
// Lookup is CASE-INSENSITIVE: map keys must be lowercase, but inputs
// like "BLURAY"/"BluRay"/"bluray" all resolve through `lower(val)`.
// Anything not present in the table passes through unchanged so the
// transformer is safe to attach to a field even when only a subset
// of its possible values needs aliasing.
//
// Different from ReplaceTransformer (substring-replace) — Map only
// fires when the WHOLE captured content matches a key, so it can't
// accidentally rewrite a substring inside a longer field value.
type MapTransformer struct {
	m map[string]string
}

func (t *MapTransformer) Transform(val string) (string, error) {
	if v, ok := t.m[strings.ToLower(val)]; ok {
		return v, nil
	}
	return val, nil
}

// NewMapTransformer builds a MapTransformer from an alias table.
// Keys are auto-lowercased so callers may write them in any case for
// readability; the runtime lookup always lowercases the input.
func NewMapTransformer(m map[string]string) *MapTransformer {
	lower := make(map[string]string, len(m))
	for k, v := range m {
		lower[strings.ToLower(k)] = v
	}
	return &MapTransformer{m: lower}
}

// DateTransformer normalizes the matched date span to "YYYY-MM-DD".
// Accepts three input shapes (any of ` .-_` as separator):
//   - "YY MM DD"       — scene convention (year first, 2-digit YY → 20YY)
//   - "DD MM YYYY"     — European convention (4-digit year LAST)
//   - "YYYY MM DD"     — ISO-style (4-digit year FIRST)
// Returns the original value on parse failure so the Match drops via
// the empty-Content check would over-suppress; instead callers can
// detect non-normalized output by length.
type DateTransformer struct{}

var dateSplitRe = regexp.MustCompile(`[.\s_\-]+`)

func (t *DateTransformer) Transform(val string) (string, error) {
	parts := dateSplitRe.Split(strings.TrimSpace(val), -1)
	if len(parts) != 3 {
		return "", nil
	}
	for _, p := range parts {
		if _, err := strconv.Atoi(p); err != nil {
			return "", nil
		}
	}
	a, _ := strconv.Atoi(parts[0])
	b, _ := strconv.Atoi(parts[1])
	c, _ := strconv.Atoi(parts[2])
	var y, m, d int
	switch {
	case len(parts[2]) == 4:
		// DD-MM-YYYY (European convention — common inside adult-release
		// parens like "(27.02.2026)").
		y, m, d = c, b, a
	case len(parts[0]) == 4:
		// YYYY-MM-DD (ISO).
		y, m, d = a, b, c
	default:
		// YY-MM-DD (scene convention). Two-digit year assumed 20YY.
		y, m, d = 2000+a, b, c
	}
	if m < 1 || m > 12 || d < 1 || d > 31 || y < 1900 || y > 2100 {
		return "", nil
	}
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d), nil
}

func NewDateTransformer() *DateTransformer {
	return &DateTransformer{}
}
