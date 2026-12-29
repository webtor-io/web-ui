package models

import (
	"regexp"
	"strings"
)

var (
	discDirRe = regexp.MustCompile(`(?i)^.*/(?:BDMV|VIDEO[_ ]TS)/`)
	// A DVD's files without their folder.
	looseDVDRe = regexp.MustCompile(`(?i)/(?:VTS_[0-9]{2}_[0-9]|VIDEO_TS)\.[^./]+$`)
)

// DiscOf returns what the paths of all streams of the unpacked disc begin with
// that the file is one of: "/<Film>/BDMV/", "/<Film>/VIDEO_TS/" or
// "/<Film>/VTS_"; empty when it is of none. A film's disc has a row for
// one of its streams (enrich.discFiles).
func DiscOf(p string) string {
	if d := discDirRe.FindString(p); d != "" {
		return d
	}
	if looseDVDRe.MatchString(p) {
		return p[:strings.LastIndex(p, "/")+1] + "VTS_"
	}
	return ""
}
