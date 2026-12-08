package stremio

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/services/metrics"
)

// archiveKeys are the SDK's archive sources (stremio-addon-sdk
// docs/api/responses/stream.md).
var archiveKeys = []string{"rarUrls", "zipUrls", "7zipUrls", "tgzUrls", "tarUrls"}

// maxLoggedHosts bounds the hosts on the url-streams log line.
const maxLoggedHosts = 10

// streamKind names what a stream plays from, "" for nothing. A url wins over
// an infoHash beside it: EnrichStream passes such a stream on as it came.
func streamKind(st *StreamItem) string {
	switch {
	case st.Url != "":
		return metrics.StremioKindURL
	case st.InfoHash != "":
		return metrics.StremioKindInfoHash
	case st.YtId != "":
		return metrics.StremioKindYT
	case st.ExternalUrl != "":
		return metrics.StremioKindExternal
	case nonEmpty(st.raw["nzbUrl"], new(string)):
		return metrics.StremioKindNZB
	}
	for _, k := range archiveKeys {
		if nonEmpty(st.raw[k], new([]json.RawMessage)) {
			return metrics.StremioKindArchive
		}
	}
	return ""
}

// nonEmpty: v decodes into *dst (a string or a slice) and is not empty — a
// null, "" or [] names no source.
func nonEmpty[T ~string | ~[]json.RawMessage](v json.RawMessage, dst *T) bool {
	return json.Unmarshal(v, dst) == nil && len(*dst) > 0
}

// reportStreams counts the streams of one /stream answer by kind, as their
// sources sent them, and logs its url streams: how many, how many HLS or
// DASH, how many came with proxyHeaders, and up to ten hosts by name only —
// a debrid link keeps the user's key in its path, a signed one in its query.
func reportStreams(streams []*StreamItem, paid bool) {
	var urls, hls, headers int
	var hosts []string
	for _, st := range streams {
		kind := streamKind(st)
		isHLS := false
		if kind == metrics.StremioKindURL {
			urls++
			if u, err := url.Parse(st.Url); err == nil {
				p := strings.ToLower(u.Path)
				isHLS = strings.HasSuffix(p, ".m3u8") || strings.HasSuffix(p, ".mpd")
				if h := strings.ToLower(u.Hostname()); h != "" && len(hosts) < maxLoggedHosts && !slices.Contains(hosts, h) {
					hosts = append(hosts, h)
				}
			}
			if isHLS {
				hls++
			}
			if st.proxyHeaders {
				headers++
			}
		}
		metrics.StremioStream(kind, isHLS, st.proxyHeaders, paid)
	}
	if urls == 0 {
		return
	}
	slices.Sort(hosts)
	log.WithFields(log.Fields{
		"url_streams": urls,
		"hls":         hls,
		"headers":     headers,
		"hosts":       strings.Join(hosts, ","),
	}).Info("stremio url streams")
}
