package stremio

import (
	"encoding/json"
	"maps"
	"strings"
)

// StreamBehaviorHints represents behavior hints specific to stream items.
// The two our code reads are typed; every other hint an addon sent rides in
// raw and goes back out as it came (see withRaw).
type StreamBehaviorHints struct {
	BingeGroup string `json:"bingeGroup,omitempty"`
	Filename   string `json:"filename,omitempty"`
	// raw is the hints object as the addon sent it, proxyHeaders cut; for a
	// torrent only videoSize and videoHash, nil without them; nil for hints
	// we build ourselves.
	raw          map[string]json.RawMessage
	proxyHeaders bool
}

func (h *StreamBehaviorHints) UnmarshalJSON(b []byte) error {
	type plain StreamBehaviorHints
	if err := json.Unmarshal(b, (*plain)(h)); err != nil {
		return err
	}
	if err := json.Unmarshal(b, &h.raw); err != nil {
		return err
	}
	h.proxyHeaders = cutProxyHeaders(h.raw)
	return nil
}

func (h StreamBehaviorHints) MarshalJSON() ([]byte, error) {
	type plain StreamBehaviorHints
	return withRaw(h.raw, plain(h))
}

// UnmarshalJSON keeps the whole stream an addon sent next to the typed
// fields, so a stream we do not serve ourselves — a link, a video id
// (ytId), a page, usenet, an archive — reaches Stremio with its subtitles,
// hints and fields no SDK names yet. A torrent becomes our own
// /stremio/resolve stream: it keeps the typed fields and what describes the
// file (subtitles, videoSize, videoHash; filename is typed), nothing about
// how to fetch it (notWebReady, countryWhitelist, proxyHeaders, the rest).
func (s *StreamItem) UnmarshalJSON(b []byte) error {
	type plain StreamItem
	if err := json.Unmarshal(b, (*plain)(s)); err != nil {
		return err
	}
	if err := json.Unmarshal(b, &s.raw); err != nil {
		return err
	}
	cut(s.raw, "behaviorHints") // the typed hints carry their own raw
	s.proxyHeaders = cutProxyHeaders(s.raw) || s.BehaviorHints != nil && s.BehaviorHints.proxyHeaders
	if s.Url == "" && s.InfoHash != "" {
		s.raw = only(s.raw, "subtitles")
		if s.BehaviorHints != nil {
			s.BehaviorHints.raw = only(s.BehaviorHints.raw, "videoSize", "videoHash")
		}
	}
	return nil
}

// only is raw cut down to keys, nil when it has none of them: without them
// a torrent is its typed fields alone, byte for byte as before.
func only(raw map[string]json.RawMessage, keys ...string) map[string]json.RawMessage {
	var out map[string]json.RawMessage
	for _, k := range keys {
		if v, ok := raw[k]; ok {
			if out == nil {
				out = map[string]json.RawMessage{}
			}
			out[k] = v
		}
	}
	return out
}

func (s StreamItem) MarshalJSON() ([]byte, error) {
	type plain StreamItem
	return withRaw(s.raw, plain(s))
}

func cutProxyHeaders(raw map[string]json.RawMessage) bool {
	// Our paid addon never tells a player which headers to send a source.
	return cut(raw, "proxyHeaders")
}

// cut drops key from an addon's object in any letter case — our typed
// decoding matches names that way too — and reports whether it was there.
func cut(raw map[string]json.RawMessage, key string) bool {
	found := false
	for k := range raw {
		if strings.EqualFold(k, key) {
			delete(raw, k)
			found = true
		}
	}
	return found
}

// withRaw is typed's JSON object with the keys it leaves out filled in from
// raw, as the addon sent them: what our types write wins. Without raw it is
// typed's JSON untouched, which keeps our own streams byte for byte.
func withRaw(raw map[string]json.RawMessage, typed any) ([]byte, error) {
	b, err := json.Marshal(typed)
	if err != nil || raw == nil {
		return b, err
	}
	m := maps.Clone(raw) // raw is shared with the addon cache
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return json.Marshal(m)
}

type StreamItem struct {
	Name          string               `json:"name,omitempty"`
	Title         string               `json:"title,omitempty"`
	InfoHash      string               `json:"infoHash,omitempty"`
	FileIdx       int                  `json:"fileIdx,omitempty"`
	Description   string               `json:"description,omitempty"`
	Url           string               `json:"url,omitempty"`
	YtId          string               `json:"ytId,omitempty"`
	ExternalUrl   string               `json:"externalUrl,omitempty"`
	BehaviorHints *StreamBehaviorHints `json:"behaviorHints,omitempty"`
	Sources       []string             `json:"sources,omitempty"`
	// FileIdxUnknown marks a stream whose source named a torrent but not a
	// file inside it — Torznab indexers, which return search results, not
	// files. FileIdx 0 is a real index for every other source, so the
	// distinction cannot be encoded in it. EnrichStream leaves the index
	// out of the playback token when this is set, and /stremio/resolve
	// picks the file then. Not serialised to Stremio.
	FileIdxUnknown bool `json:"-"`
	// Cached is set by EnrichStream when the underlying file is already
	// available in the user's Vault (or any debrid backend). Used by the
	// post-enrichment sort to surface "⚡" entries first within each
	// resolution bucket. Not serialised to Stremio.
	Cached bool `json:"-"`
	// raw is the stream as an addon sent it, behaviorHints and proxyHeaders
	// cut; for a torrent only its subtitles, nil without them; nil for
	// streams we build ourselves.
	raw map[string]json.RawMessage
	// proxyHeaders: the addon sent proxyHeaders with this stream (counted,
	// never passed on).
	proxyHeaders bool
}

type StreamsResponse struct {
	Streams []StreamItem `json:"streams"`
	// Sources and SourcesFailed count the leaf services this response drew
	// on and how many of them errored. Composites fill them in; a response
	// parsed off the wire (an addon's JSON) leaves both at zero, which the
	// aggregation reads as "one leaf, answered". They exist for the one
	// caller that must tell "found nothing" apart from "could not ask" —
	// the subscription poller's baseline decision — and are deliberately
	// kept out of the JSON.
	Sources       int `json:"-"`
	SourcesFailed int `json:"-"`
}

type MetaItem struct {
	ID          string      `json:"id"`
	Type        string      `json:"type"`
	Name        string      `json:"name"`
	Genres      []string    `json:"genres,omitempty"`
	Poster      string      `json:"poster"`
	ReleaseInfo string      `json:"releaseInfo,omitempty"`
	PosterShape string      `json:"posterShape,omitempty"`
	Videos      []VideoItem `json:"videos,omitempty"`
}

type VideoItem struct {
	Name    string `json:"name"`
	Episode int    `json:"episode"`
	Season  int    `json:"season"`
	ID      string `json:"id"`
}

type MetasResponse struct {
	Metas []MetaItem `json:"metas"`
}

type MetaResponse struct {
	Meta MetaItem `json:"meta"`
}

type CatalogItem struct {
	Type string `json:"type"`
	Id   string `json:"id"`
}

type ManifestResponse struct {
	Id            string         `json:"id"`
	Version       string         `json:"version"`
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Types         []string       `json:"types"`
	Catalogs      []CatalogItem  `json:"catalogs"`
	Resources     interface{}    `json:"resources"`
	Logo          string         `json:"logo,omitempty"`
	Background    string         `json:"background,omitempty"`
	ContactEmail  string         `json:"contactEmail,omitempty"`
	BehaviorHints *BehaviorHints `json:"behaviorHints,omitempty"`
	Config        []ConfigOption `json:"config,omitempty"`
	AddonsConfig  *AddonsConfig  `json:"stremioAddonsConfig"`
}

type AddonsConfig struct {
	Issuer    string `json:"issuer"`
	Signature string `json:"signature"`
}

type BehaviorHints struct {
	Configurable          bool `json:"configurable,omitempty"`
	ConfigurationRequired bool `json:"configurationRequired,omitempty"`
	Adult                 bool `json:"adult,omitempty"`
	NotWebReady           bool `json:"notWebReady,omitempty"`
	DeepLinking           bool `json:"deepLinking,omitempty"`
}

type ConfigOption struct {
	Key      string   `json:"key"`
	Type     string   `json:"type"`
	Label    string   `json:"label,omitempty"`
	Default  string   `json:"default,omitempty"`
	Required bool     `json:"required,omitempty"`
	Options  []string `json:"options,omitempty"`
}
