package offer

import "strings"

// DisplayTierName is a tier id as a name in copy: "silver" → "Silver" (the
// brand the Patreon tiers carry in every language).
func DisplayTierName(name string) string {
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// PassTerm is a Friends Pass term as copy says it: in weeks when days is a
// whole number of them ("2 weeks"), otherwise in days ("10 days"). unit picks
// the plural key of the phrase ("<prefix>.weeks" or "<prefix>.days"), n is
// its count.
func PassTerm(days int) (unit string, n int) {
	if days > 0 && days%7 == 0 {
		return "weeks", days / 7
	}
	return "days", days
}
