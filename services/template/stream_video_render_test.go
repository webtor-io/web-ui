// This file is package template_test (not template) on purpose: it binds
// the real handlers/action.Helper methods (in particular GetSubtitles) into
// the FuncMap, and handlers/action imports services/template — so a file
// that needs both must live in the external test package to avoid an
// import cycle.
package template_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"regexp"
	"strconv"
	"strings"
	"testing"

	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/handlers/action"
	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/stremio"
	"github.com/webtor-io/web-ui/services/uploads"
)

// TestStreamVideoRenders is the render guard called for in the
// subtitle-translate-webui rulings (R-D): getSubtitles is bound into the
// template FuncMap by reflection (services/template.Manager.WithHelper), so
// a wrong arity on action.Helper.GetSubtitles — e.g. this task's new
// trailing SubtitleOpts parameter landing on the Go side without the
// matching argument in the template call — type-checks fine and only blows
// up when the view is actually parsed/rendered. Modelled on
// user_subtitles_partial_render_test.go: parse the real template with a
// FuncMap of stubs for everything unrelated to this task, plus the real
// action.Helper methods so a broken getSubtitles call goes red here instead
// of only at server startup (tm.Init()) or in production.
//
// Coverage note: this exercises the "main" define of stream_video.html end
// to end (attributes, both dialogs' subtitle/audio loops, the two
// getSubtitles call sites) with a minimal StreamContent — MediaProbe nil,
// no OpenSubtitles/ExportTag/UserSubtitles/ext tracks, UserSubtitlesEnabled
// false so the my-subtitles partial (and its userSubtitleView/withContext
// call) is not entered. It does NOT cover: the my-subtitles branch's own
// markup (that partial has its own render test), the actual HTML the
// Forced/Locked/Badge fields produce (Task 5 adds that markup — nothing in
// this template reads them yet), or i18n string content (t/tp/tpHTML are
// echo stubs here).
func TestStreamVideoRenders(t *testing.T) {
	helper := action.NewHelper()

	echo := func(lang, key string) string { return key }
	echoVariadic := func(lang, key string, args ...interface{}) string { return key }
	echoHTML := func(lang, key string, args ...interface{}) template.HTML { return template.HTML(key) }

	funcs := template.FuncMap{
		// Real handlers/action.Helper methods -- this is the point of the
		// test: they must accept exactly the arguments the template passes.
		"getSubtitles":       helper.GetSubtitles,
		"getAudioTracks":     helper.GetAudioTracks,
		"hasControls":        helper.HasControls,
		"getDurationSec":     helper.GetDurationSec,
		"userSubtitleView":   helper.UserSubtitleView,
		"subtitleLangGroups": helper.SubtitleLangGroups,
		"stremioLanguages":   func() []stremio.Language { return stremio.Languages },
		"originCode":         helper.OriginCode,
		"originCodeForBadge": helper.OriginCodeForBadge,
		"originKey":          helper.OriginKey,
		"originHintKey":      helper.OriginHintKey,
		"propertyTags":       helper.PropertyTags,
		"audioSuffix":        helper.AudioSuffix,
		"langDisplay":        stremio.NewHelper().LangDisplay,
		"langDisplayIn":      stremio.NewHelper().LangDisplayIn,

		// Stubs for the web.Helper-bound funcs this view also needs, same
		// spirit as about_render_test.go / user_subtitles_partial_render_test.go:
		// only funcs the template manager actually registers belong here.
		"domain":      func() string { return "https://example.com" },
		"langPath":    func(lang, p string) string { return p },
		"json":        func(v interface{}) template.JS { return template.JS("{}") },
		"asset":       func(p string) template.HTML { return template.HTML(p) },
		"hasAuth":     func(interface{}) bool { return false },
		"promoOffer":  func() *offer.Offer { return nil },
		"trialURL":    offer.TrialURL,
		"tn":          func(lang, key string, n int, args ...any) string { return key },
		"withContext": func(ctx, data interface{}) interface{} { return map[string]interface{}{"Ctx": ctx, "Data": data} },
		"t":           echo,
		"tp":          echoVariadic,
		"tpHTML":      echoHTML,
		"uploadOwned": uploads.Owned,

		"embedEnabled": func() bool { return true },
	}

	tpl, err := template.New("stream_video.html").Funcs(funcs).
		ParseFiles("../../templates/views/action/stream_video.html")
	if err != nil {
		t.Fatalf("failed to parse stream_video.html: %v", err)
	}
	// user_subtitles_view is only reached when UserSubtitlesEnabled is true
	// (not the case below), but html/template's escaper walks every branch
	// of the parse tree up front, so the named template must exist for
	// *parsing* to succeed regardless of which branch runs.
	if _, err := tpl.Parse(`{{ define "user_subtitles_view" }}<!--stub-->{{ end }}{{ define "grace/offer" }}{{ end }}`); err != nil {
		t.Fatalf("failed to define user_subtitles_view stub: %v", err)
	}

	data := &scripts.StreamContent{
		ExportTag:            &ra.ExportTag{},
		Resource:             &ra.ResourceResponse{MagnetURI: "magnet:?xt=urn:btih:13579bdf02468ace13579bdf02468ace13579bdf"}, // a torrent's: an upload has no magnet and no #embed
		Item:                 &ra.ListItem{PathStr: "movie.mkv"},
		Title:                "Movie",
		MediaProbe:           nil,
		OpenSubtitles:        nil,
		UserSubtitles:        nil,
		UserSubtitlesEnabled: false,
		EIURL:                "http://ei.example.com",
		VideoStreamUserData:  &models.VideoStreamUserData{ResourceID: "res", ItemID: "item"},
		Settings:             &models.StreamSettings{},
		ExternalData:         &models.ExternalData{},
		DomainSettings:       nil,
		TranscoderSession:    nil,
		SubtitleOpts:         models.SubtitleOpts{},
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]interface{}{
		"Data": data,
		"Lang": "en",
		"User": nil,
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	if buf.Len() == 0 {
		t.Fatal("rendered stream_video.html is empty")
	}

	// Every player dialog closes on a click outside its box (owner,
	// 2026-09-15). DaisyUI does that with one .modal-backdrop form as the
	// dialog's last child: it stretches across the same grid cell as the
	// .modal-box behind it (z-index -1), and its submit button closes the
	// dialog through method="dialog". Two of them in one dialog would put a
	// second full-size button over the box; none leaves the dialog
	// closable only by its own button.
	html := buf.String()
	parts := strings.Split(html, "<dialog")
	if len(parts) != 3 {
		t.Fatalf("expected 2 dialogs in stream_video.html, got %d", len(parts)-1)
	}
	for _, d := range parts[1:] {
		end := strings.Index(d, "</dialog>")
		if end < 0 {
			t.Fatalf("unterminated dialog: %.80s", d)
		}
		body := d[:end]
		id := body[:strings.Index(body, ">")]
		if n := strings.Count(body, `class="modal-backdrop"`); n != 1 {
			t.Errorf("dialog %s has %d .modal-backdrop forms, want exactly 1", id, n)
		}
		// Last child: the backdrop is stacked behind the box, and markup
		// order is what puts the box's own controls on top of it.
		if at := strings.LastIndex(body, `class="modal-backdrop"`); at >= 0 && strings.Contains(body[at:], "modal-box") {
			t.Errorf("dialog %s renders the backdrop before its box", id)
		}
	}

	// data-subtitles-not-ready is the whole of what the 2b addendum buys:
	// the OpenSubtitles lookup never finished, the render is cached for
	// ten minutes anyway, and this attribute is what lets
	// subtitle-resolved tell "this file has no subtitles" from "nobody got
	// to look". It is rendered only when the flag is set, so both
	// directions are asserted -- an attribute that is always there
	// measures nothing.
	if strings.Contains(html, "data-subtitles-not-ready") {
		t.Error("the attribute must not render for an ordinary lookup")
	}
	data.SubtitlesNotReady = true
	var notReady bytes.Buffer
	if err := tpl.ExecuteTemplate(&notReady, "main", map[string]interface{}{
		"Data": data,
		"Lang": "en",
		"User": nil,
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	if !strings.Contains(notReady.String(), `data-subtitles-not-ready="true"`) {
		t.Error(`SubtitlesNotReady must reach the picker as data-subtitles-not-ready="true"`)
	}

	// data-video-codecs carries the source's video codecs to the
	// codec-support event (lib/player/codec-support.js), which is how that
	// event tells the viewers the transcoder re-encodes for (HEVC, AV1) from
	// the rest. Absent without a probe -- "unknown", not "no video" -- and
	// every video stream in order when there is one, a cover picture
	// included (the client skips it).
	if strings.Contains(html, "data-video-codecs") {
		t.Error("data-video-codecs must not render without a media probe")
	}
	var mp api.MediaProbe
	if err := json.Unmarshal([]byte(`{"streams":[
		{"codec_type":"video","codec_name":"hevc","width":1920,"height":1080},
		{"codec_type":"audio","codec_name":"eac3","tags":{"language":"eng"}},
		{"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"eng"}},
		{"codec_type":"video","codec_name":"mjpeg"}
	]}`), &mp); err != nil {
		t.Fatalf("failed to build MediaProbe fixture: %v", err)
	}
	data.MediaProbe = &mp
	var probed bytes.Buffer
	if err := tpl.ExecuteTemplate(&probed, "main", map[string]interface{}{
		"Data": data,
		"Lang": "en",
		"User": nil,
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	if out := probed.String(); !strings.Contains(out, `data-video-codecs="hevc mjpeg "`) {
		tag := out[strings.Index(out, "<video"):]
		t.Errorf(`the probe's video streams must reach the player as data-video-codecs="hevc mjpeg ", got %q`,
			tag[:strings.Index(tag, ">")+1])
	}

	// The stream job's word on the file against the viewer's cap reaches
	// the player element, where the transfer status reads it
	// (lib/playerActivity.js fitsCap / overCap): over the cap -- the stream
	// box as soon as it is due; under it -- no line while it plays. Neither
	// attribute without its flag: an unknown bitrate is neither.
	player := func(sc *scripts.StreamContent) string {
		t.Helper()
		var b bytes.Buffer
		if err := tpl.ExecuteTemplate(&b, "main", map[string]interface{}{"Data": sc, "Lang": "en", "User": nil}); err != nil {
			t.Fatalf("failed to render stream_video.html: %v", err)
		}
		s := b.String()
		i := strings.Index(s, `<video class="player"`)
		if i < 0 {
			t.Fatal("no player element")
		}
		return s[i : i+strings.Index(s[i:], ">")]
	}
	if tag := player(data); strings.Contains(tag, "data-status-over-cap") || strings.Contains(tag, "data-status-fits-cap") {
		t.Errorf("bitrate unknown, yet marked: %s", tag)
	}
	data.StatusOverCap = true
	if tag := player(data); !strings.Contains(tag, " data-status-over-cap") || strings.Contains(tag, "data-status-fits-cap") {
		t.Errorf("over the cap, not marked so: %s", tag)
	}
	data.StatusOverCap, data.StatusFitsCap = false, true
	if tag := player(data); strings.Contains(tag, "data-status-over-cap") || !strings.Contains(tag, " data-status-fits-cap") {
		t.Errorf("under the cap, not marked so: %s", tag)
	}
	// "Watch as is" on the slow-download modal is an answered offer.
	if tag := player(data); strings.Contains(tag, "data-offer-answered") {
		t.Errorf("no force-slow run, yet marked answered: %s", tag)
	}
	data.StatusAnswered = true
	if tag := player(data); !strings.Contains(tag, ` data-offer-answered="continue-slow"`) {
		t.Errorf("force-slow run, not marked answered: %s", tag)
	}

	// The session's route reaches the player only where it is known: no
	// session, or a transcoder that predates routes, leaves the tag as it
	// was; the passthrough-only attributes and the declaration only where
	// they are set.
	routeAttrs := []string{"data-video-route", "data-route-reason", "data-video-class", "data-frag-load-ms", "data-decode", "data-item-id", "data-audio-class"}
	noneOf := func(tag string, names ...string) {
		t.Helper()
		for _, n := range names {
			if strings.Contains(tag, n) {
				t.Errorf("%s rendered where it is not known: %s", n, tag)
			}
		}
	}
	noneOf(player(data), routeAttrs...)
	data.TranscoderSession = &api.TranscoderSession{ID: "s1", Duration: 10}
	noneOf(player(data), routeAttrs...)
	data.TranscoderSession = &api.TranscoderSession{ID: "s1", Duration: 10, VideoRoute: "reencode", RouteReason: "no_declaration"}
	tag := player(data)
	if !strings.Contains(tag, ` data-video-route="reencode" data-route-reason="no_declaration"`) {
		t.Errorf("old route not marked: %s", tag)
	}
	noneOf(tag, "data-video-class", "data-frag-load-ms", "data-decode", "data-item-id", "data-audio-class")
	// A start that declared video only on the old route: its declaration,
	// no restart of the player's own.
	data.VideoStreamUserData.Decode = "hevc8,hdr-pq"
	tag = player(data)
	if !strings.Contains(tag, ` data-decode="hevc8,hdr-pq"`) {
		t.Errorf("old route, video declared: no declaration: %s", tag)
	}
	noneOf(tag, "data-video-class", "data-frag-load-ms", "data-item-id", "data-audio-class")
	// Multichannel audio declared on the old route: the audio the
	// transcoder made, and the file, for the player's own restart
	// (lib/player/passthrough.js createAudioGuard).
	data.VideoStreamUserData.Decode = "hevc8,hdr-pq,aac51"
	data.AudioClass = "aac51"
	tag = player(data)
	for _, want := range []string{` data-audio-class="aac51"`, ` data-item-id="item"`, ` data-decode="hevc8,hdr-pq,aac51"`} {
		if !strings.Contains(tag, want) {
			t.Errorf("old route, audio declared: %s missing: %s", want, tag)
		}
	}
	noneOf(tag, "data-video-class", "data-frag-load-ms")
	data.AudioClass = ""
	data.VideoStreamUserData.Decode = ""
	data.TranscoderSession = &api.TranscoderSession{ID: "s1", Duration: 10, VideoRoute: "passthrough", RouteReason: "ok"}
	data.VideoClass, data.FragLoadMs = "hevc10-2160", 160000
	data.VideoStreamUserData.Decode = "hevc8,hevc10,hevc8-2160,hevc10-2160,hdr-pq"
	tag = player(data)
	for _, want := range []string{` data-video-route="passthrough"`, ` data-route-reason="ok"`, ` data-video-class="hevc10-2160"`,
		` data-frag-load-ms="160000"`, ` data-decode="hevc8,hevc10,hevc8-2160,hevc10-2160,hdr-pq"`, ` data-item-id="item"`} {
		if !strings.Contains(tag, want) {
			t.Errorf("passthrough: %s missing: %s", want, tag)
		}
	}
}

// TestStreamVideoRendersTranslateBadgesAndCTA is Task 5's render guard: a
// fixture that makes handlers/action.Helper.GetSubtitles actually produce a
// Forced item, a Locked Translated item (with a non-empty SourceBadge), and
// checks that the template renders the data-rank/data-source-badge
// attributes, the lock, and the always-present (hidden) translate-cta card
// for those shapes -- none of which the base TestStreamVideoRenders fixture
// above exercises (it has no subtitles at all).
//
// Fixture: one audio track (eng) + two embedded subtitle streams (a plain
// English one and a "Forced (English)" one) + one ExportTag sidecar track in
// English, with SubtitleOpts{PreferredLang: "pt", Translate: true, Paid:
// false}. No human track exists in Portuguese, so the ladder adds a locked
// AI item translated from the English sidecar (mirrors
// handlers/action.TestLadderLockedForFree, which asserts the same opts
// produce Locked=true/Src=""/Default=true on the Go side).
func TestStreamVideoRendersTranslateBadgesAndCTA(t *testing.T) {
	helper := action.NewHelper()

	echo := func(lang, key string) string { return key }
	echoVariadic := func(lang, key string, args ...interface{}) string { return key }
	echoHTML := func(lang, key string, args ...interface{}) template.HTML { return template.HTML(key) }

	funcs := template.FuncMap{
		"getSubtitles":       helper.GetSubtitles,
		"getAudioTracks":     helper.GetAudioTracks,
		"hasControls":        helper.HasControls,
		"getDurationSec":     helper.GetDurationSec,
		"userSubtitleView":   helper.UserSubtitleView,
		"subtitleLangGroups": helper.SubtitleLangGroups,
		"stremioLanguages":   func() []stremio.Language { return stremio.Languages },
		"originCode":         helper.OriginCode,
		"originCodeForBadge": helper.OriginCodeForBadge,
		"originKey":          helper.OriginKey,
		"originHintKey":      helper.OriginHintKey,
		"propertyTags":       helper.PropertyTags,
		"audioSuffix":        helper.AudioSuffix,
		"langDisplay":        stremio.NewHelper().LangDisplay,
		"langDisplayIn":      stremio.NewHelper().LangDisplayIn,

		"domain":      func() string { return "https://example.com" },
		"langPath":    func(lang, p string) string { return p },
		"json":        func(v interface{}) template.JS { return template.JS("{}") },
		"asset":       func(p string) template.HTML { return template.HTML(p) },
		"hasAuth":     func(interface{}) bool { return false },
		"promoOffer":  func() *offer.Offer { return nil },
		"trialURL":    offer.TrialURL,
		"tn":          func(lang, key string, n int, args ...any) string { return key },
		"withContext": func(ctx, data interface{}) interface{} { return map[string]interface{}{"Ctx": ctx, "Data": data} },
		"t":           echo,
		"tp":          echoVariadic,
		"tpHTML":      echoHTML,
		"uploadOwned": uploads.Owned,

		"embedEnabled": func() bool { return true },
	}

	tpl, err := template.New("stream_video.html").Funcs(funcs).
		ParseFiles("../../templates/views/action/stream_video.html")
	if err != nil {
		t.Fatalf("failed to parse stream_video.html: %v", err)
	}
	if _, err := tpl.Parse(`{{ define "user_subtitles_view" }}<!--stub-->{{ end }}{{ define "grace/offer" }}{{ end }}`); err != nil {
		t.Fatalf("failed to define user_subtitles_view stub: %v", err)
	}

	var mp api.MediaProbe
	if err := json.Unmarshal([]byte(`{"streams":[
		{"codec_type":"audio","codec_name":"aac","tags":{"language":"eng"}},
		{"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"eng","title":"English"}},
		{"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"eng","title":"Forced (English)"}}
	]}`), &mp); err != nil {
		t.Fatalf("failed to build MediaProbe fixture: %v", err)
	}

	data := &scripts.StreamContent{
		ExportTag: &ra.ExportTag{Tracks: []ra.ExportTrack{
			{Src: "https://x/sc-en.vtt", SrcLang: "en", Label: "Movie.srt", Kind: "subtitles"},
		}},
		Resource:             &ra.ResourceResponse{},
		Item:                 &ra.ListItem{PathStr: "movie.mkv"},
		Title:                "Movie",
		MediaProbe:           &mp,
		OpenSubtitles:        nil,
		UserSubtitles:        nil,
		UserSubtitlesEnabled: false,
		EIURL:                "http://ei.example.com",
		VideoStreamUserData:  &models.VideoStreamUserData{ResourceID: "res", ItemID: "item"},
		Settings:             &models.StreamSettings{},
		ExternalData:         &models.ExternalData{},
		DomainSettings:       nil,
		TranscoderSession:    nil,
		SubtitleOpts:         models.SubtitleOpts{PreferredLang: "pt", Translate: true, Paid: false},
	}

	// Sanity-check the fixture actually produces the three shapes this test
	// means to exercise, so a change to the ladder that silently stops
	// producing them fails here with a clear message instead of a passing
	// render test that no longer covers anything.
	items := helper.GetSubtitles(data.VideoStreamUserData, data.MediaProbe, data.ExportTag, data.OpenSubtitles, data.ExternalData, data.UserSubtitles, data.SubtitleOpts)
	var forcedOK, translatedOK bool
	for _, it := range items {
		if it.Forced && it.Badge == "forced" {
			forcedOK = true
		}
		if it.Provider == "Translated" {
			if !it.Locked || it.Src != "" || it.SourceBadge == "" || it.Rank != 5 {
				t.Fatalf("fixture's Translated item does not have the expected shape: %+v", it)
			}
			translatedOK = true
		}
	}
	if !forcedOK {
		t.Fatal("fixture did not produce a Forced item -- test no longer covers the forced/locked/rank markup")
	}
	if !translatedOK {
		t.Fatal("fixture did not produce a Translated item -- test no longer covers the AI/lock/CTA markup")
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]interface{}{
		"Data": data,
		"Lang": "en",
		"User": nil,
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	html := buf.String()

	for _, want := range []string{
		`data-rank="5"`,               // Translated item's ladder rank
		`data-source-badge="sidecar"`, // AI item translated from the ExportTag sidecar track
		`data-badge="forced"`,         // the embedded "Forced (English)" track
		`data-forced="true"`,
		`data-locked="true"`,
		`aria-disabled="true"`, // a locked chip is not activatable
		`id="translate-cta"`,   // the CTA card
		`action.stream.translate.locked`,
		`action.stream.translate.cta`,
		`action.stream.locked.aria`, // the lock is an icon plus this sr-only text
		// I3: a locked translation is an upsell, not an action on offer, so
		// its chip is unchanged — the language name, not the verb.
		`title="Portuguese · AI">Portuguese · AI<`,
		// ...and the ladder would have offered it (foreign audio, nothing in
		// Portuguese), so the player may pitch it on screen: the mark, and
		// the sentence the pill shows.
		`data-upsell="true"`,
		`data-offer-label="action.stream.translate.action`,
		// The redesign's own contract: one flat container for the tracks, a
		// language row above it, and the codes the chips are read by.
		`id="subtitle-tracks"`,
		`id="subtitle-langs"`,
		`id="subtitle-none"`,
		`id="lang-chip-template"`,
		`class="lang lang-chip`,
		`class="subtitle track-chip`,
		`aria-pressed="true"`, // the expanded language chip
		// title= is what tells a chip's origin badge from the legend line,
		// which renders the same codes with no title at all.
		`title="action.stream.origin.em">EM<`,
		`title="action.stream.origin.in">IN<`,
		`title="action.stream.origin.ai">AI<`,
		`class="tr-progress`,
		`class="tr-spinner`,
		`data-lang="en"`,
		// The switch that replaced the Off chip. In this fixture the AI item
		// is locked and nothing matches Accept-Language, so the ladder lands
		// on "None": the switch renders off, both rows are muted, and the
		// track the switch would turn on carries data-suggested.
		`id="subtitles-toggle"`,
		// The group holds the switch and the language filter, so its name
		// covers both (M10).
		`aria-label="action.stream.subtitleControls"`,
		`class="toggle toggle-soft">`,
		`data-subtitles-off="true"`,
		`class="lang-row flex flex-wrap items-center gap-1.5 picker-off"`,
		`id="subtitle-tracks" class="flex flex-wrap gap-1.5 sm:min-w-0 sm:max-w-full picker-off"`,
		`data-suggested="true"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered stream_video.html missing %q", want)
		}
	}

	// The sub-views the redesign replaced, and the roles ruling R2 replaced:
	// the language row is a filter (role="group" + aria-pressed), not a
	// tablist, and the Off chip is a chip of the track row rather than an
	// aria-owns reference from the language row.
	for _, gone := range []string{
		`id="embedded"`, `id="opensubtitles"`, `label for="opensubtitles"`, `label for="my-subtitles"`,
		`aria-owns=`, `role="tab"`, `aria-selected=`, `🔒`,
		// The locked chip carries neither the offer's outline nor its verb
		// as something drawn: the verb spans are not rendered. The sentence
		// itself does travel, in data-offer-label, for the player's
		// on-screen upsell (asserted above).
		`chip-offered`, `data-offered`, `class="ai-action`,
		// The Off chip and its label: the switch on the heading replaced
		// both, and action.stream.off was dropped from every locale.
		`action.stream.off`,
	} {
		if strings.Contains(html, gone) {
			t.Errorf("rendered stream_video.html still contains the removed markup %q", gone)
		}
	}

	tracksAt := strings.Index(html, `id="subtitle-tracks"`)
	if tracksAt < 0 {
		t.Fatal("no #subtitle-tracks container")
	}
	ctaAt := strings.Index(html, `id="translate-cta"`)
	if ctaAt < tracksAt {
		t.Fatal("the CTA card no longer follows the track row")
	}
	tracks := html[tracksAt:ctaAt]
	// hls-manager.remapTrackGroup assigns data-mp-id by DOM order when the
	// counts match, so the embedded chips must appear in GetSubtitles order.
	// Scoped to the track row on purpose: the audio chips above carry
	// mp-ids too, and an unscoped search would pass on those alone.
	if a, b := strings.Index(tracks, `data-mp-id="0"`), strings.Index(tracks, `data-mp-id="1"`); a < 0 || b < 0 || a > b {
		t.Errorf("embedded subtitle chips are out of GetSubtitles order (mp-0 at %d, mp-1 at %d)", a, b)
	}

	// startTag returns the <button …> opening tag of the chip carrying the
	// given attribute, without its closing ">". Searching the whole element
	// for "hidden" would prove nothing: chip-check, tr-progress, the "+N"
	// button and the CTA card all carry it.
	// Scoped to the track row: the audio chips above reuse the same
	// data-id values ("mp-0"), so an unscoped search would read the wrong
	// element and pass for the wrong reason.
	startTag := func(needle string) string {
		at := strings.Index(tracks, needle)
		if at < 0 {
			t.Fatalf("no chip with %s in the track row:\n%s", needle, tracks)
		}
		open := strings.LastIndex(tracks[:at], "<button")
		end := strings.Index(tracks[at:], ">")
		if open < 0 || end < 0 {
			t.Fatalf("could not isolate the start tag of %s", needle)
		}
		return tracks[open : at+end]
	}

	// The language filter runs server-side (R4): the expanded language is
	// Portuguese (the AI track is the default), so the three English chips
	// are collapsed and the Portuguese one is not.
	if tag := startTag(`data-id="mp-0"`); !strings.Contains(tag, " hidden") {
		t.Errorf("an English chip is not collapsed while Portuguese is expanded:\n%s", tag)
	}
	if tag := startTag(`data-id="et-1"`); !strings.Contains(tag, " hidden") {
		t.Errorf("the sidecar chip is not collapsed while Portuguese is expanded:\n%s", tag)
	}
	if tag := startTag(`data-id="tr-pt"`); strings.Contains(tag, " hidden") {
		t.Errorf("the expanded language's chip is collapsed:\n%s", tag)
	}
	// ...but the "None" item is not a language either, and since the toggle
	// replaced its chip it is a hidden state carrier at the head of the
	// track row: the player still activates it by id, the viewer never
	// sees it, and the language row holds languages only.
	langsAt := strings.Index(html, `id="subtitle-langs"`)
	if langsAt < 0 || langsAt > tracksAt {
		t.Fatalf("no language row before the track row (langs at %d, tracks at %d)", langsAt, tracksAt)
	}
	langs := html[langsAt:tracksAt]
	if strings.Contains(langs, `data-id="none"`) {
		t.Errorf("the None item is back in the language row:\n%s", langs)
	}
	// The switch sits by the heading it switches (owner, 2026-09-19; it led
	// the language row since 2026-09-16). Two things must hold wherever it
	// lives: it comes before the language row, and it is outside everything
	// that dims -- a control at half opacity is the one thing that must stay
	// legible while subtitles are off.
	if strings.Contains(langs, `id="subtitles-toggle"`) {
		t.Errorf("the switch is still in the language row:\n%s", langs)
	}
	toggleAt := strings.Index(html, `id="subtitles-toggle"`)
	if toggleAt < 0 || toggleAt > langsAt {
		t.Fatalf("the switch must come before the language row (toggle at %d, langs at %d)", toggleAt, langsAt)
	}
	heading := html[strings.LastIndex(html[:toggleAt], `<h3`):langsAt]
	if !strings.Contains(heading, "action.stream.subtitles") {
		t.Errorf("the switch is not on the Subtitles heading line:\n%s", heading)
	}
	if strings.Contains(heading, "picker-off") {
		t.Errorf("the heading line must not dim: the switch lives on it:\n%s", heading)
	}
	offAt := strings.Index(tracks, `id="subtitle-none"`)
	if offAt < 0 {
		t.Fatalf("the None carrier is not in the track row:\n%s", tracks)
	}
	if first := strings.Index(tracks, "<button"); first < 0 || first != strings.LastIndex(tracks[:offAt], "<button") {
		t.Errorf("the None carrier is not the first element of #subtitle-tracks (first button at %d, carrier at %d)", first, offAt)
	}
	if tag := startTag(`id="subtitle-none"`); !strings.Contains(tag, " hidden") || !strings.Contains(tag, `aria-hidden="true"`) {
		t.Errorf("the None carrier is not hidden from view and from readers:\n%s", tag)
	}

	// The AI item is locked for this free viewer, so it is not even offered
	// (a locked chip cannot be turned on at all). The suggestion falls to a
	// real track, and that one does wear the muted "what comes back" look,
	// ARIA included — a chip drawn as chosen and announced as unchosen is
	// the worst of both.
	if tag := startTag(`data-suggested="true"`); !strings.Contains(tag, `aria-checked="true"`) || !strings.Contains(tag, "track-chip-active") {
		t.Errorf("the suggested chip is not marked as the chosen one while muted:\n%s", tag)
	}
	if strings.Contains(startTag(`data-id="tr-pt"`), `data-suggested`) {
		t.Error("a locked translation must not be offered")
	}
	if n := strings.Count(tracks, `aria-checked="true"`); n != 1 {
		t.Errorf("exactly one chip may be aria-checked in the track row, got %d", n)
	}
	// The hint belongs to the state where the ONLY thing in the viewer's
	// language is a translation; here the offer is a real track, so it stays
	// hidden.
	if hintAt := strings.Index(html, `id="subtitle-hint"`); hintAt < 0 {
		t.Error("no #subtitle-hint element")
	} else if !strings.Contains(html[hintAt:hintAt+strings.Index(html[hintAt:], ">")], "hidden") {
		t.Error("the translation hint is shown where a real track is offered")
	}

	// The "+N" disclosure's whole label lives in .more-count, because
	// track-picker.js rewrites that span's text on every refresh. A literal
	// "+" left outside it would survive the rewrite and read "++3".
	moreAt := strings.Index(html, `id="subtitle-lang-more"`)
	if moreAt < 0 {
		t.Fatal("no #subtitle-lang-more button")
	}
	moreEnd := strings.Index(html[moreAt:], "</button>") + moreAt
	if inner := html[moreAt+strings.Index(html[moreAt:], ">")+1 : moreEnd]; inner != `<span class="more-count">+0</span>` {
		// Task 3 rewrites .more-count wholesale, so the "+" belongs inside it.
		t.Errorf("the +N button must render its whole label inside .more-count, got %q", inner)
	}

	// The grace popup too (its ×), and then every stroked icon of the
	// render is drawn with a 2 px line where it is 16 px or less.
	data.GraceDurationSec = 4
	var graced bytes.Buffer
	if err := tpl.ExecuteTemplate(&graced, "main", map[string]interface{}{"Data": data, "Lang": "en", "User": nil}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	assertIconLines(t, graced.String())
}

var (
	svgRe   = regexp.MustCompile(`(?s)<svg\b([^>]*)>(.*?)</svg>`)
	sizeRe  = regexp.MustCompile(`(?:^|\s)(?:w|size)-(\d+(?:\.\d+)?)(?:\s|$)`)
	strokeR = regexp.MustCompile(`stroke-width="([\d.]+)"`)
	shapeRe = regexp.MustCompile(`<(\w+)`)
)

// assertIconLines: owner, 2026-12-12 -- an icon of 16 px or less is drawn
// with a 2 px line at the size it is drawn at (stroke-width of the 24
// viewBox x px / 24). At 14 px the chips' check (3) drew 1.75 px and the
// locked chip's lock (2) 1.17; at 16 px the grace popup's × (2) 1.33. The
// size is the svg's Tailwind w-N / size-N class (no CSS rule sizes these);
// a stroked icon without one is an error -- its line cannot be checked.
// The render must hold the three kinds: the check, the lock, the ×.
func assertIconLines(t *testing.T, html string) {
	t.Helper()
	shapes := map[string]bool{}
	for _, m := range svgRe.FindAllStringSubmatch(html, -1) {
		attrs, body := m[1], m[2]
		widths := strokeR.FindAllStringSubmatch(attrs+body, -1)
		if len(widths) == 0 {
			continue
		}
		cls := ""
		if i := strings.Index(attrs, `class="`); i >= 0 {
			cls = attrs[i+7 : i+7+strings.Index(attrs[i+7:], `"`)]
		}
		size := sizeRe.FindStringSubmatch(cls)
		if size == nil || !strings.Contains(attrs, `viewBox="0 0 24 24"`) {
			t.Errorf("a stroked icon of no known size or viewBox: <svg%s>", attrs)
			continue
		}
		px, _ := strconv.ParseFloat(size[1], 64)
		px *= 4
		shape := shapeRe.FindStringSubmatch(body)[1]
		shapes[shape] = true
		if px > 16 {
			continue
		}
		for _, w := range widths {
			sw, _ := strconv.ParseFloat(w[1], 64)
			if line := sw * px / 24; line < 2 {
				t.Errorf("a %s icon of %g px drawn with %.2f px (stroke-width %s): want 2 px", shape, px, line, w[1])
			}
		}
	}
	for _, want := range []string{"polyline", "rect", "path"} {
		if !shapes[want] {
			t.Errorf("no stroked %s icon in the render: the guard covers less than it says (%v)", want, shapes)
		}
	}
}

// TestStreamVideoRendersMySubtitlesTab executes the one call site the two
// tests above never reach: `userSubtitleView` inside the
// `{{ if and (not .DomainSettings) .UserSubtitlesEnabled }}` branch. Both of
// them set UserSubtitlesEnabled false, so the branch is parsed but never
// run — and that helper is bound by reflection like getSubtitles, so its
// arity (the ladder-result argument added for the Default/Saved copy) is
// only checked when the branch actually executes. A missing argument there
// type-checks fine and blows up at tm.Init() or in production.
//
// The real partial is stubbed the same way the other two tests stub it: the
// markup it produces has its own render test
// (user_subtitles_partial_render_test.go). What is under test here is the
// call, and that the ladder marks the upload it should — asserted directly
// on the helper's output, since the stub swallows the rendered row.
func TestStreamVideoRendersMySubtitlesTab(t *testing.T) {
	helper := action.NewHelper()

	echo := func(lang, key string) string { return key }
	echoVariadic := func(lang, key string, args ...interface{}) string { return key }
	echoHTML := func(lang, key string, args ...interface{}) template.HTML { return template.HTML(key) }

	funcs := template.FuncMap{
		"getSubtitles":       helper.GetSubtitles,
		"getAudioTracks":     helper.GetAudioTracks,
		"hasControls":        helper.HasControls,
		"getDurationSec":     helper.GetDurationSec,
		"userSubtitleView":   helper.UserSubtitleView,
		"subtitleLangGroups": helper.SubtitleLangGroups,
		"stremioLanguages":   func() []stremio.Language { return stremio.Languages },
		"originCode":         helper.OriginCode,
		"originCodeForBadge": helper.OriginCodeForBadge,
		"originKey":          helper.OriginKey,
		"originHintKey":      helper.OriginHintKey,
		"propertyTags":       helper.PropertyTags,
		"audioSuffix":        helper.AudioSuffix,
		"langDisplay":        stremio.NewHelper().LangDisplay,
		"langDisplayIn":      stremio.NewHelper().LangDisplayIn,

		"domain":      func() string { return "https://example.com" },
		"langPath":    func(lang, p string) string { return p },
		"json":        func(v interface{}) template.JS { return template.JS("{}") },
		"asset":       func(p string) template.HTML { return template.HTML(p) },
		"hasAuth":     func(interface{}) bool { return true },
		"promoOffer":  func() *offer.Offer { return nil },
		"trialURL":    offer.TrialURL,
		"tn":          func(lang, key string, n int, args ...any) string { return key },
		"withContext": func(ctx, data interface{}) interface{} { return map[string]interface{}{"Ctx": ctx, "Data": data} },
		"t":           echo,
		"tp":          echoVariadic,
		"tpHTML":      echoHTML,
		"uploadOwned": uploads.Owned,

		"embedEnabled": func() bool { return true },
	}

	tpl, err := template.New("stream_video.html").Funcs(funcs).
		ParseFiles("../../templates/views/action/stream_video.html")
	if err != nil {
		t.Fatalf("failed to parse stream_video.html: %v", err)
	}
	// The stub records that the branch was entered, so a template change
	// that quietly stops rendering the tab cannot leave this test passing
	// while covering nothing. An element, not an HTML comment: html/template
	// strips comments from its output, so a comment marker would never show
	// up however well the branch ran.
	if _, err := tpl.Parse(`{{ define "user_subtitles_view" }}<span data-stub="my-subtitles"></span>{{ end }}{{ define "grace/offer" }}{{ end }}`); err != nil {
		t.Fatalf("failed to define user_subtitles_view stub: %v", err)
	}

	userSubs := []models.UserSubtitleTrack{
		{ID: "us-1", Label: "movie.pt.srt", OriginalName: "movie.pt.srt", SrcLang: "pt", Src: "https://x.test/ext/abc/movie.srt~vtt/movie.vtt", Format: "srt", Size: 1024, DeleteURL: "/user-subtitle/delete/1"},
	}
	data := &scripts.StreamContent{
		ExportTag:            &ra.ExportTag{},
		Resource:             &ra.ResourceResponse{},
		Item:                 &ra.ListItem{PathStr: "movie.mkv"},
		Title:                "Movie",
		MediaProbe:           nil,
		OpenSubtitles:        nil,
		UserSubtitles:        userSubs,
		UserSubtitlesEnabled: true,
		EIURL:                "http://ei.example.com",
		VideoStreamUserData:  &models.VideoStreamUserData{ResourceID: "res", ItemID: "item", SubtitleID: "us-1"},
		Settings:             &models.StreamSettings{},
		ExternalData:         &models.ExternalData{},
		DomainSettings:       nil,
		TranscoderSession:    nil,
		SubtitleOpts:         models.SubtitleOpts{PreferredLang: "pt", Translate: true, Paid: true},
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]interface{}{
		"Data": data,
		"Lang": "en",
		"User": struct{}{},
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	if !strings.Contains(buf.String(), `data-stub="my-subtitles"`) {
		t.Fatalf("the my-subtitles branch was not entered, so userSubtitleView never ran:\n%s", buf.String())
	}

	// The seam the new argument exists for: the viewer's saved choice is
	// one of their own uploads, and the view model carries that across.
	items := helper.GetSubtitles(data.VideoStreamUserData, data.MediaProbe, data.ExportTag, data.OpenSubtitles, data.ExternalData, data.UserSubtitles, data.SubtitleOpts)
	v := helper.UserSubtitleView(data.VideoStreamUserData.ResourceID, data.Item.PathStr, data.EIURL, data.UserSubtitles, items, "pt")
	if len(v.UserSubtitles) != 1 || !v.UserSubtitles[0].Default || !v.UserSubtitles[0].Saved {
		t.Fatalf("the saved upload must reach the partial marked: %+v", v.UserSubtitles)
	}
}

// elementHTML returns the markup of the element whose opening tag starts at
// `open`, by balancing <div>…</div> from there. Enough for this file: the
// containers it is asked about hold buttons and forms, never a stray
// unclosed div, and it answers the one question a substring search cannot —
// whether an element is INSIDE another or merely after it.
func elementHTML(html, open string) string {
	start := strings.Index(html, open)
	if start < 0 {
		return ""
	}
	depth := 0
	for i := start; i < len(html); i++ {
		if strings.HasPrefix(html[i:], "<div") {
			depth++
		} else if strings.HasPrefix(html[i:], "</div>") {
			depth--
			if depth == 0 {
				return html[start : i+len("</div>")]
			}
		}
	}
	return ""
}

// TestStreamVideoRendersUploadChipsInsideTheTrackRow is the one case that
// renders the real user_subtitles_view partial inside the dialog instead of
// stubbing it. It pins the a11y split (ruling R8):
//
//   - the MY chip is a radio and lives INSIDE #subtitle-tracks, grouped by
//     its language with every other track. On this render it comes from the
//     dialog's own loop, which is what keeps a page whose JS never ran
//     correct;
//   - the uploads disclosure and its panel — a button and, when open, two
//     kinds of form — live OUTSIDE it, in the #my-subtitles wrapper that
//     follows the row. A role="radiogroup" contains radios and nothing else;
//   - each upload is rendered exactly once: the partial emits no chips on
//     this render (RenderChips is false) precisely because the loop did.
func TestStreamVideoRendersUploadChipsInsideTheTrackRow(t *testing.T) {
	helper := action.NewHelper()

	echo := func(lang, key string) string { return key }
	echoVariadic := func(lang, key string, args ...interface{}) string { return key }
	echoHTML := func(lang, key string, args ...interface{}) template.HTML { return template.HTML(key) }

	funcs := template.FuncMap{
		"getSubtitles":       helper.GetSubtitles,
		"getAudioTracks":     helper.GetAudioTracks,
		"hasControls":        helper.HasControls,
		"getDurationSec":     helper.GetDurationSec,
		"userSubtitleView":   helper.UserSubtitleView,
		"subtitleLangGroups": helper.SubtitleLangGroups,
		"stremioLanguages":   func() []stremio.Language { return stremio.Languages },
		"originCode":         helper.OriginCode,
		"originCodeForBadge": helper.OriginCodeForBadge,
		"originKey":          helper.OriginKey,
		"originHintKey":      helper.OriginHintKey,
		"propertyTags":       helper.PropertyTags,
		"audioSuffix":        helper.AudioSuffix,
		"langDisplay":        stremio.NewHelper().LangDisplay,
		"langDisplayIn":      stremio.NewHelper().LangDisplayIn,

		"domain":        func() string { return "https://example.com" },
		"langPath":      func(lang, p string) string { return p },
		"json":          func(v interface{}) template.JS { return template.JS("{}") },
		"asset":         func(p string) template.HTML { return template.HTML(p) },
		"hasAuth":       func(interface{}) bool { return true },
		"promoOffer":    func() *offer.Offer { return nil },
		"trialURL":      offer.TrialURL,
		"tn":            func(lang, key string, n int, args ...any) string { return key },
		"bitsForHumans": func(int64) string { return "1 KB" },
		"withContext":   func(ctx, data interface{}) interface{} { return map[string]interface{}{"Ctx": ctx, "Data": data} },
		"t":             echo,
		"tp":            echoVariadic,
		"tpHTML":        echoHTML,
		"uploadOwned":   uploads.Owned,

		"embedEnabled": func() bool { return true },
	}

	tpl, err := template.New("stream_video.html").Funcs(funcs).ParseFiles(
		"../../templates/views/action/stream_video.html",
		"../../templates/partials/action/user_subtitles.html",
	)
	if err != nil {
		t.Fatalf("failed to parse templates: %v", err)
	}
	template.Must(tpl.Parse(`{{ define "grace/offer" }}{{ end }}`))

	userSubs := []models.UserSubtitleTrack{
		{ID: "us-1", Label: "movie.pt.srt", OriginalName: "movie.pt.srt", SrcLang: "pt", Src: "https://x.test/movie.vtt", Format: "srt", Size: 1024, DeleteURL: "/user-subtitle/delete/1"},
	}
	data := &scripts.StreamContent{
		ExportTag:            &ra.ExportTag{},
		Resource:             &ra.ResourceResponse{},
		Item:                 &ra.ListItem{PathStr: "movie.mkv"},
		Title:                "Movie",
		MediaProbe:           nil,
		UserSubtitles:        userSubs,
		UserSubtitlesEnabled: true,
		EIURL:                "http://ei.example.com",
		VideoStreamUserData:  &models.VideoStreamUserData{ResourceID: "res", ItemID: "item", SubtitleID: "us-1"},
		Settings:             &models.StreamSettings{},
		ExternalData:         &models.ExternalData{},
		SubtitleOpts:         models.SubtitleOpts{PreferredLang: "pt", Translate: true, Paid: true},
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]interface{}{
		"Data": data,
		"Lang": "en",
		"User": struct{}{},
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	html := buf.String()

	// Rendered once, by the dialog's own loop — not once there and once by
	// the partial.
	if n := strings.Count(html, `data-id="us-1"`); n != 1 {
		t.Errorf("the upload must be rendered exactly once, got %d:\n%s", n, html)
	}
	if !strings.Contains(html, `data-provider="UserSubtitle"`) {
		t.Fatal("the upload's chip was not rendered at all")
	}

	row := elementHTML(html, `<div id="subtitle-tracks"`)
	wrap := elementHTML(html, `<div id="my-subtitles"`)
	if row == "" || wrap == "" {
		t.Fatalf("the dialog is missing its track row or its uploads wrapper:\n%s", html)
	}
	// The radio belongs to the radiogroup.
	if !strings.Contains(row, `data-id="us-1"`) || !strings.Contains(row, `data-provider="UserSubtitle"`) {
		t.Errorf("the MY chip is not inside #subtitle-tracks:\n%s", row)
	}
	// Everything that is not a radio belongs outside it. This is the wart
	// the fix removes: the radiogroup used to contain the disclosure and,
	// once open, an upload form and one delete form per file.
	for _, unwanted := range []string{`id="my-uploads-toggle"`, `id="my-uploads-panel"`, "<form", `id="my-upload-chips"`} {
		if strings.Contains(row, unwanted) {
			t.Errorf("#subtitle-tracks[role=radiogroup] must hold radios only, found %q:\n%s", unwanted, row)
		}
	}
	// ...and they are in the wrapper that follows it, which is still the
	// single async swap target every form in it posts to.
	for _, want := range []string{`id="my-uploads-toggle"`, `id="my-uploads-panel"`, `action="/user-subtitle/delete/1"`, `data-async-target="#my-subtitles"`} {
		if !strings.Contains(wrap, want) {
			t.Errorf("#my-subtitles is missing %q:\n%s", want, wrap)
		}
	}
	// No second copy of the chips: #my-upload-chips is the async reload's
	// marker and must not appear on a page render, or the client would read
	// this render as "the viewer's complete upload list" and reconcile the
	// row against it.
	if strings.Contains(html, `id="my-upload-chips"`) {
		t.Errorf("the initial render must not carry the async chips marker:\n%s", wrap)
	}
	if strings.Contains(wrap, `class="subtitle`) {
		t.Errorf("the partial rendered chips on the initial render too:\n%s", wrap)
	}
}

// TestStreamVideoSubtitlesToggleFollowsTheDefault is the other half of the
// switch's contract: the fixture above renders it off (the ladder lands on
// "None"), this one renders it on. Same tracks, one difference — the viewer
// pays, so the AI translation is activatable and becomes the default.
//
// What it pins: the checkbox is checked exactly when something other than
// "None" is the default, the dialog says so in data-subtitles-off, neither
// row is muted, and nothing carries data-suggested — with subtitles on,
// data-default already answers "what is playing" and a second answer would
// let the picker restore something else.
func TestStreamVideoSubtitlesToggleFollowsTheDefault(t *testing.T) {
	helper := action.NewHelper()

	echo := func(lang, key string) string { return key }
	echoVariadic := func(lang, key string, args ...interface{}) string { return key }
	echoHTML := func(lang, key string, args ...interface{}) template.HTML { return template.HTML(key) }

	funcs := template.FuncMap{
		"getSubtitles":       helper.GetSubtitles,
		"getAudioTracks":     helper.GetAudioTracks,
		"hasControls":        helper.HasControls,
		"getDurationSec":     helper.GetDurationSec,
		"userSubtitleView":   helper.UserSubtitleView,
		"subtitleLangGroups": helper.SubtitleLangGroups,
		"stremioLanguages":   func() []stremio.Language { return stremio.Languages },
		"originCode":         helper.OriginCode,
		"originCodeForBadge": helper.OriginCodeForBadge,
		"originKey":          helper.OriginKey,
		"originHintKey":      helper.OriginHintKey,
		"propertyTags":       helper.PropertyTags,
		"audioSuffix":        helper.AudioSuffix,
		"langDisplay":        stremio.NewHelper().LangDisplay,
		"langDisplayIn":      stremio.NewHelper().LangDisplayIn,

		"domain":      func() string { return "https://example.com" },
		"langPath":    func(lang, p string) string { return p },
		"json":        func(v interface{}) template.JS { return template.JS("{}") },
		"asset":       func(p string) template.HTML { return template.HTML(p) },
		"hasAuth":     func(interface{}) bool { return false },
		"promoOffer":  func() *offer.Offer { return nil },
		"trialURL":    offer.TrialURL,
		"tn":          func(lang, key string, n int, args ...any) string { return key },
		"withContext": func(ctx, data interface{}) interface{} { return map[string]interface{}{"Ctx": ctx, "Data": data} },
		"t":           echo,
		"tp":          echoVariadic,
		"tpHTML":      echoHTML,
		"uploadOwned": uploads.Owned,

		"embedEnabled": func() bool { return true },
	}

	tpl, err := template.New("stream_video.html").Funcs(funcs).
		ParseFiles("../../templates/views/action/stream_video.html")
	if err != nil {
		t.Fatalf("failed to parse stream_video.html: %v", err)
	}
	if _, err := tpl.Parse(`{{ define "user_subtitles_view" }}<!--stub-->{{ end }}{{ define "grace/offer" }}{{ end }}`); err != nil {
		t.Fatalf("failed to define user_subtitles_view stub: %v", err)
	}

	// Japanese audio, English viewer, an English track in the file: the
	// ladder turns that track on, which is the "subtitles are on" state this
	// test is about. (It used to rely on the AI item being the default —
	// since 2026-09-16 a translation is never turned on by the server, so
	// the fixture asks for a language the file actually has.)
	var mp api.MediaProbe
	if err := json.Unmarshal([]byte(`{"streams":[
		{"codec_type":"audio","codec_name":"aac","tags":{"language":"jpn"}},
		{"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"eng","title":"English"}}
	]}`), &mp); err != nil {
		t.Fatalf("failed to build MediaProbe fixture: %v", err)
	}

	data := &scripts.StreamContent{
		ExportTag: &ra.ExportTag{Tracks: []ra.ExportTrack{
			{Src: "https://x/sc-en.vtt", SrcLang: "en", Label: "Movie.srt", Kind: "subtitles"},
		}},
		Resource:            &ra.ResourceResponse{},
		Item:                &ra.ListItem{PathStr: "movie.mkv"},
		Title:               "Movie",
		MediaProbe:          &mp,
		EIURL:               "http://ei.example.com",
		VideoStreamUserData: &models.VideoStreamUserData{ResourceID: "res", ItemID: "item"},
		Settings:            &models.StreamSettings{},
		ExternalData:        &models.ExternalData{},
		SubtitleOpts:        models.SubtitleOpts{PreferredLang: "en", Translate: true, Paid: true},
	}

	// Sanity-check the fixture: the point of this test is the "on" state,
	// and a ladder change that made "None" the default here would leave it
	// silently asserting the same thing as the test above.
	items := helper.GetSubtitles(data.VideoStreamUserData, data.MediaProbe, data.ExportTag, data.OpenSubtitles, data.ExternalData, data.UserSubtitles, data.SubtitleOpts)
	def := ""
	for _, it := range items {
		if it.Default {
			def = it.ID
		}
	}
	if def == "" || def == "none" {
		t.Fatalf("fixture no longer has a track selected (default=%q) -- the test would cover the off state twice", def)
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]interface{}{
		"Data": data,
		"Lang": "en",
		"User": nil,
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	html := buf.String()

	for _, want := range []string{
		`class="toggle toggle-soft" checked`,
		`data-subtitles-off="false"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered stream_video.html missing %q", want)
		}
	}
	for _, gone := range []string{
		` picker-off"`,
		`data-suggested="true"`,
	} {
		if strings.Contains(html, gone) {
			t.Errorf("subtitles are on, but the render still contains %q", gone)
		}
	}
}

// TestStreamVideoRendersASuggestedUpload is the one path the tests above
// stub out: the dialog with UserSubtitlesEnabled, rendering the REAL
// uploads partial, with the ladder's suggestion landing on an upload.
//
// That combination is the common one, not a corner: an upload is rank 0, so
// whenever the viewer has subtitles off and has ever uploaded a file in
// their language, the track the switch would turn on is that file — and its
// chip comes from a different template, fed by a different view model. The
// marker has to survive that hop, which is what this asserts end to end
// (helper → UserSubtitleView → partial → markup).
func TestStreamVideoRendersASuggestedUpload(t *testing.T) {
	helper := action.NewHelper()

	echo := func(lang, key string) string { return key }
	echoVariadic := func(lang, key string, args ...interface{}) string { return key }
	echoHTML := func(lang, key string, args ...interface{}) template.HTML { return template.HTML(key) }

	funcs := template.FuncMap{
		"getSubtitles":       helper.GetSubtitles,
		"getAudioTracks":     helper.GetAudioTracks,
		"hasControls":        helper.HasControls,
		"getDurationSec":     helper.GetDurationSec,
		"userSubtitleView":   helper.UserSubtitleView,
		"subtitleLangGroups": helper.SubtitleLangGroups,
		"stremioLanguages":   func() []stremio.Language { return stremio.Languages },
		"originCode":         helper.OriginCode,
		"originCodeForBadge": helper.OriginCodeForBadge,
		"originKey":          helper.OriginKey,
		"originHintKey":      helper.OriginHintKey,
		"propertyTags":       helper.PropertyTags,
		"audioSuffix":        helper.AudioSuffix,
		"langDisplay":        stremio.NewHelper().LangDisplay,
		"langDisplayIn":      stremio.NewHelper().LangDisplayIn,

		"domain":        func() string { return "https://example.com" },
		"langPath":      func(lang, p string) string { return p },
		"json":          func(v interface{}) template.JS { return template.JS("{}") },
		"asset":         func(p string) template.HTML { return template.HTML(p) },
		"bitsForHumans": func(int64) string { return "1 KB" },
		// The uploads partial renders its chips only for a signed-in viewer.
		"hasAuth":     func(interface{}) bool { return true },
		"promoOffer":  func() *offer.Offer { return nil },
		"trialURL":    offer.TrialURL,
		"tn":          func(lang, key string, n int, args ...any) string { return key },
		"withContext": func(ctx, data interface{}) interface{} { return map[string]interface{}{"Ctx": ctx, "Data": data} },
		"t":           echo,
		"tp":          echoVariadic,
		"tpHTML":      echoHTML,
		"uploadOwned": uploads.Owned,

		"embedEnabled": func() bool { return true },
	}

	// The real partial this time, not the stub: its markup is what is under
	// test.
	tpl, err := template.New("stream_video.html").Funcs(funcs).
		ParseFiles("../../templates/views/action/stream_video.html", "../../templates/partials/action/user_subtitles.html")
	if err != nil {
		t.Fatalf("failed to parse templates: %v", err)
	}
	template.Must(tpl.Parse(`{{ define "grace/offer" }}{{ end }}`))

	// Japanese audio, English preference, one English upload and one English
	// sidecar: the ladder prefers the upload (rank 0 beats rank 2), and the
	// viewer has subtitles off, so that upload is the suggestion.
	var mp api.MediaProbe
	if err := json.Unmarshal([]byte(`{"streams":[{"codec_type":"audio","codec_name":"aac","tags":{"language":"jpn"}}]}`), &mp); err != nil {
		t.Fatalf("failed to build MediaProbe fixture: %v", err)
	}
	data := &scripts.StreamContent{
		ExportTag: &ra.ExportTag{Tracks: []ra.ExportTrack{
			{Src: "https://x/sc-en.vtt", SrcLang: "en", Label: "Movie.srt", Kind: "subtitles"},
		}},
		Resource:             &ra.ResourceResponse{},
		Item:                 &ra.ListItem{PathStr: "movie.mkv"},
		Title:                "Movie",
		MediaProbe:           &mp,
		UserSubtitles:        []models.UserSubtitleTrack{{ID: "us-1", OriginalName: "mine.en.srt", Format: "srt", Size: 10, Src: "https://x/mine.vtt", DeleteURL: "/d/1", SrcLang: "en"}},
		UserSubtitlesEnabled: true,
		EIURL:                "http://ei.example.com",
		VideoStreamUserData:  &models.VideoStreamUserData{ResourceID: "res", ItemID: "item", SubtitleID: "none"},
		Settings:             &models.StreamSettings{},
		ExternalData:         &models.ExternalData{},
		SubtitleOpts:         models.SubtitleOpts{PreferredLang: "en"},
	}

	// Fixture guard: the suggestion must actually be the upload, or this
	// test would pass while covering the sidecar chip the dialog renders
	// itself.
	items := helper.GetSubtitles(data.VideoStreamUserData, data.MediaProbe, data.ExportTag, data.OpenSubtitles, data.ExternalData, data.UserSubtitles, data.SubtitleOpts)
	for _, it := range items {
		if it.Suggested && it.ID != "us-1" {
			t.Fatalf("the fixture suggests %s, not the upload -- the partial hop is no longer covered", it.ID)
		}
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]interface{}{
		"Data": data,
		"Lang": "en",
		"User": struct{}{},
		"CSRF": "csrf",
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	html := buf.String()

	at := strings.Index(html, `data-id="us-1"`)
	if at < 0 {
		t.Fatalf("the upload's chip was not rendered:\n%s", html)
	}
	chip := html[strings.LastIndex(html[:at], "<button"):]
	chip = chip[:strings.Index(chip, "</button>")]
	for _, want := range []string{`data-suggested="true"`, `aria-checked="true"`, "track-chip-active", `aria-disabled="true"`} {
		if !strings.Contains(chip, want) {
			t.Errorf("the suggested upload is missing %q:\n%s", want, chip)
		}
	}
	// One suggestion in the whole dialog: the sidecar must not carry it too.
	if n := strings.Count(html, `data-suggested="true"`); n != 1 {
		t.Errorf("expected exactly one suggested chip in the dialog, got %d", n)
	}
	if !strings.Contains(html, `data-subtitles-off="true"`) {
		t.Error("the switch must render off for a saved 'none'")
	}
}

// TestStreamVideoRendersTheTranslationOffer is the 2026-09-16 state: the
// viewer's language has nothing but an AI translation, and the server will
// not start one. The list opens with subtitles off, the AI chip reads as a
// verb ("Translate to Portuguese"), it is outlined rather than filled, and
// the hint under the row explains why nothing plays.
func TestStreamVideoRendersTheTranslationOffer(t *testing.T) {
	helper := action.NewHelper()

	echo := func(lang, key string) string { return key }
	// tp is what the two new sentences go through; echo the key plus the
	// substituted value so the test can tell them apart and prove the
	// language name reaches them.
	echoVariadic := func(lang, key string, args ...interface{}) string {
		out := key
		for i := 1; i < len(args); i += 2 {
			out += ":" + fmt.Sprint(args[i])
		}
		return out
	}
	echoHTML := func(lang, key string, args ...interface{}) template.HTML { return template.HTML(key) }

	funcs := template.FuncMap{
		"getSubtitles":       helper.GetSubtitles,
		"getAudioTracks":     helper.GetAudioTracks,
		"hasControls":        helper.HasControls,
		"getDurationSec":     helper.GetDurationSec,
		"userSubtitleView":   helper.UserSubtitleView,
		"subtitleLangGroups": helper.SubtitleLangGroups,
		"stremioLanguages":   func() []stremio.Language { return stremio.Languages },
		"originCode":         helper.OriginCode,
		"originCodeForBadge": helper.OriginCodeForBadge,
		"originKey":          helper.OriginKey,
		"originHintKey":      helper.OriginHintKey,
		"propertyTags":       helper.PropertyTags,
		"audioSuffix":        helper.AudioSuffix,
		"langDisplay":        stremio.NewHelper().LangDisplay,
		"langDisplayIn":      stremio.NewHelper().LangDisplayIn,

		"domain":      func() string { return "https://example.com" },
		"langPath":    func(lang, p string) string { return p },
		"json":        func(v interface{}) template.JS { return template.JS("{}") },
		"asset":       func(p string) template.HTML { return template.HTML(p) },
		"hasAuth":     func(interface{}) bool { return false },
		"promoOffer":  func() *offer.Offer { return nil },
		"trialURL":    offer.TrialURL,
		"tn":          func(lang, key string, n int, args ...any) string { return key },
		"withContext": func(ctx, data interface{}) interface{} { return map[string]interface{}{"Ctx": ctx, "Data": data} },
		"t":           echo,
		"tp":          echoVariadic,
		"tpHTML":      echoHTML,
		"uploadOwned": uploads.Owned,

		"embedEnabled": func() bool { return true },
	}

	tpl, err := template.New("stream_video.html").Funcs(funcs).
		ParseFiles("../../templates/views/action/stream_video.html")
	if err != nil {
		t.Fatalf("failed to parse stream_video.html: %v", err)
	}
	if _, err := tpl.Parse(`{{ define "user_subtitles_view" }}<!--stub-->{{ end }}{{ define "grace/offer" }}{{ end }}`); err != nil {
		t.Fatalf("failed to define user_subtitles_view stub: %v", err)
	}

	// Japanese audio, Japanese sidecar (the translation source), Portuguese
	// viewer, paying: the only thing in Portuguese is the AI item.
	var mp api.MediaProbe
	if err := json.Unmarshal([]byte(`{"streams":[{"codec_type":"audio","codec_name":"aac","tags":{"language":"jpn"}}]}`), &mp); err != nil {
		t.Fatalf("failed to build MediaProbe fixture: %v", err)
	}
	data := &scripts.StreamContent{
		ExportTag: &ra.ExportTag{Tracks: []ra.ExportTrack{
			{Src: "https://x/sc-ja.vtt", SrcLang: "ja", Label: "Movie.ja.srt", Kind: "subtitles"},
		}},
		Resource:            &ra.ResourceResponse{},
		Item:                &ra.ListItem{PathStr: "movie.mkv"},
		Title:               "Movie",
		MediaProbe:          &mp,
		EIURL:               "http://ei.example.com",
		VideoStreamUserData: &models.VideoStreamUserData{ResourceID: "res", ItemID: "item"},
		Settings:            &models.StreamSettings{},
		ExternalData:        &models.ExternalData{},
		SubtitleOpts:        models.SubtitleOpts{PreferredLang: "pt", Translate: true, Paid: true},
	}

	items := helper.GetSubtitles(data.VideoStreamUserData, data.MediaProbe, data.ExportTag, data.OpenSubtitles, data.ExternalData, data.UserSubtitles, data.SubtitleOpts)
	tr, ok := byIDTest(items)["tr-pt"]
	if !ok || tr.Locked || !tr.Offered || tr.Default || tr.Suggested {
		t.Fatalf("fixture must offer an unlocked, unselected AI item, got %+v", tr)
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]interface{}{
		"Data": data,
		"Lang": "en",
		"User": nil,
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	html := buf.String()

	at := strings.Index(html, `data-id="tr-pt"`)
	if at < 0 {
		t.Fatalf("the AI chip was not rendered:\n%s", html)
	}
	chip := html[strings.LastIndex(html[:at], "<button"):]
	chip = chip[:strings.Index(chip, "</button>")]

	// An offer: outlined, not filled, and not announced as chosen.
	for _, want := range []string{
		"chip-offered",
		`data-offered="true"`,
		`aria-checked="false"`,
		// The verb state is what shows; the track-name state is hidden.
		`class="ai-action" aria-hidden="true">✦`,
		"action.stream.translate.action:Portuguese",
		`class="ai-label `,
	} {
		if !strings.Contains(chip, want) {
			t.Errorf("the AI chip is missing %q:\n%s", want, chip)
		}
	}
	if strings.Contains(chip, "track-chip-active") || strings.Contains(chip, `data-suggested`) {
		t.Errorf("a translation is never drawn as the chosen track, nor as what the switch restores:\n%s", chip)
	}
	// Both .ai-label spans (the name and the "· from IN" suffix) start
	// hidden, both .ai-action spans visible.
	if n := strings.Count(chip, `class="ai-label`); n != 2 {
		t.Errorf("expected two .ai-label spans (name + source suffix), got %d:\n%s", n, chip)
	}
	// " hidden" with the leading space: the bare attribute, never the
	// aria-hidden on the glyph.
	for _, seg := range strings.Split(chip, `class="ai-label`)[1:] {
		if !strings.Contains(seg[:strings.Index(seg, ">")], " hidden") {
			t.Errorf("an .ai-label span is visible while the translation is idle:\n%s", chip)
		}
	}
	for _, seg := range strings.Split(chip, `class="ai-action`)[1:] {
		if strings.Contains(seg[:strings.Index(seg, ">")], " hidden") {
			t.Errorf("an .ai-action span is hidden while the translation is idle:\n%s", chip)
		}
	}

	// Subtitles are off and the switch has the Japanese sidecar to restore —
	// which changes nothing about the hint: it explains the pending offer,
	// not what the switch would do.
	if !strings.Contains(html, `data-subtitles-off="true"`) {
		t.Error("the switch must render off: the ladder's answer was the translation")
	}
	if s := suggestedInHTML(html); s == "" {
		t.Error("the switch must still have something to restore here")
	}
	hintAt := strings.Index(html, `id="subtitle-hint"`)
	if hintAt < 0 {
		t.Fatal("no #subtitle-hint element")
	}
	hint := html[hintAt : hintAt+strings.Index(html[hintAt:], "</p>")]
	if strings.Contains(hint[:strings.Index(hint, ">")], "hidden") {
		t.Errorf("the hint must stand while the offer is pending:\n%s", hint)
	}
	if !strings.Contains(hint, "action.stream.translate.hint:Portuguese") {
		t.Errorf("the hint must name the viewer's language:\n%s", hint)
	}
	// It belongs under the track row, where the missing subtitles would be.
	if tracksAt := strings.Index(html, `id="subtitle-tracks"`); tracksAt < 0 || hintAt < tracksAt {
		t.Error("the hint must follow the track row")
	}
}

// suggestedInHTML returns the data-id of the chip the switch would restore.
func suggestedInHTML(html string) string {
	at := strings.Index(html, `data-suggested="true"`)
	if at < 0 {
		return ""
	}
	open := strings.LastIndex(html[:at], "<button")
	tag := html[open : at+strings.Index(html[at:], ">")]
	idAt := strings.Index(tag, `data-id="`)
	if idAt < 0 {
		return ""
	}
	rest := tag[idAt+len(`data-id="`):]
	return rest[:strings.Index(rest, `"`)]
}

// byIDTest is byID from handlers/action's own tests, which this package
// cannot import.
func byIDTest(items []action.ListItem) map[string]action.ListItem {
	m := map[string]action.ListItem{}
	for _, it := range items {
		m[it.ID] = it
	}
	return m
}

// TestStreamVideoOfferAndRestoreAreTwoChips is the split in markup (owner
// review, 2026-09-16): Japanese audio, a forced Portuguese sidecar and a
// Japanese one to translate from. The ladder will not turn a forced track on
// when the audio is foreign, so subtitles are off — and the two questions
// land on two different chips: the translation is what the viewer may
// START, the forced track is what the switch would BRING BACK.
func TestStreamVideoOfferAndRestoreAreTwoChips(t *testing.T) {
	helper := action.NewHelper()

	echo := func(lang, key string) string { return key }
	echoVariadic := func(lang, key string, args ...interface{}) string {
		out := key
		for i := 1; i < len(args); i += 2 {
			out += ":" + fmt.Sprint(args[i])
		}
		return out
	}
	echoHTML := func(lang, key string, args ...interface{}) template.HTML { return template.HTML(key) }

	funcs := template.FuncMap{
		"getSubtitles":       helper.GetSubtitles,
		"getAudioTracks":     helper.GetAudioTracks,
		"hasControls":        helper.HasControls,
		"getDurationSec":     helper.GetDurationSec,
		"userSubtitleView":   helper.UserSubtitleView,
		"subtitleLangGroups": helper.SubtitleLangGroups,
		"stremioLanguages":   func() []stremio.Language { return stremio.Languages },
		"originCode":         helper.OriginCode,
		"originCodeForBadge": helper.OriginCodeForBadge,
		"originKey":          helper.OriginKey,
		"originHintKey":      helper.OriginHintKey,
		"propertyTags":       helper.PropertyTags,
		"audioSuffix":        helper.AudioSuffix,
		"langDisplay":        stremio.NewHelper().LangDisplay,
		"langDisplayIn":      stremio.NewHelper().LangDisplayIn,

		"domain":      func() string { return "https://example.com" },
		"langPath":    func(lang, p string) string { return p },
		"json":        func(v interface{}) template.JS { return template.JS("{}") },
		"asset":       func(p string) template.HTML { return template.HTML(p) },
		"hasAuth":     func(interface{}) bool { return false },
		"promoOffer":  func() *offer.Offer { return nil },
		"trialURL":    offer.TrialURL,
		"tn":          func(lang, key string, n int, args ...any) string { return key },
		"withContext": func(ctx, data interface{}) interface{} { return map[string]interface{}{"Ctx": ctx, "Data": data} },
		"t":           echo,
		"tp":          echoVariadic,
		"tpHTML":      echoHTML,
		"uploadOwned": uploads.Owned,

		"embedEnabled": func() bool { return true },
	}

	tpl, err := template.New("stream_video.html").Funcs(funcs).
		ParseFiles("../../templates/views/action/stream_video.html")
	if err != nil {
		t.Fatalf("failed to parse stream_video.html: %v", err)
	}
	if _, err := tpl.Parse(`{{ define "user_subtitles_view" }}<!--stub-->{{ end }}{{ define "grace/offer" }}{{ end }}`); err != nil {
		t.Fatalf("failed to define user_subtitles_view stub: %v", err)
	}

	var mp api.MediaProbe
	if err := json.Unmarshal([]byte(`{"streams":[{"codec_type":"audio","codec_name":"aac","tags":{"language":"jpn"}}]}`), &mp); err != nil {
		t.Fatalf("failed to build MediaProbe fixture: %v", err)
	}
	// The source is Japanese, not English: since 2026-09-28 an English track
	// plays beside an offer (offeredDefault) and subtitles would not be off.
	// The user data is production's (NewVideoStreamUserData: English
	// fallback), so that is a real answer, not an unset one.
	data := &scripts.StreamContent{
		ExportTag: &ra.ExportTag{Tracks: []ra.ExportTrack{
			{Src: "https://x/sc-ja.vtt", SrcLang: "ja", Label: "Movie.ja.srt", Kind: "subtitles"},
			{Src: "https://x/sc-pt.vtt", SrcLang: "pt", Label: "Movie.pt.forced.srt", Kind: "subtitles"},
		}},
		Resource:            &ra.ResourceResponse{},
		Item:                &ra.ListItem{PathStr: "movie.mkv"},
		Title:               "Movie",
		MediaProbe:          &mp,
		EIURL:               "http://ei.example.com",
		VideoStreamUserData: models.NewVideoStreamUserData("res", "item", &models.StreamSettings{}),
		Settings:            &models.StreamSettings{},
		ExternalData:        &models.ExternalData{},
		SubtitleOpts:        models.SubtitleOpts{PreferredLang: "pt", Translate: true, Paid: true},
	}

	items := helper.GetSubtitles(data.VideoStreamUserData, data.MediaProbe, data.ExportTag, data.OpenSubtitles, data.ExternalData, data.UserSubtitles, data.SubtitleOpts)
	by := byIDTest(items)
	if tr := by["tr-pt"]; !tr.Offered || tr.Suggested {
		t.Fatalf("fixture: the AI item must be the offer and nothing else, got %+v", tr)
	}
	if f := by["et-2"]; !f.Forced || !f.Suggested || f.Offered {
		t.Fatalf("fixture: the forced pt track must be what the switch restores, got %+v", f)
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]interface{}{
		"Data": data, "Lang": "en", "User": nil,
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	html := buf.String()

	chipOf := func(id string) string {
		at := strings.Index(html, `data-id="`+id+`"`)
		if at < 0 {
			t.Fatalf("no chip %s:\n%s", id, html)
		}
		c := html[strings.LastIndex(html[:at], "<button"):]
		return c[:strings.Index(c, "</button>")]
	}

	ai := chipOf("tr-pt")
	for _, want := range []string{`data-offered="true"`, "chip-offered", "action.stream.translate.action:Portuguese"} {
		if !strings.Contains(ai, want) {
			t.Errorf("the AI chip is missing %q:\n%s", want, ai)
		}
	}
	if strings.Contains(ai, "data-suggested") || strings.Contains(ai, "track-chip-active") {
		t.Errorf("the AI chip must not claim the switch's slot:\n%s", ai)
	}

	forced := chipOf("et-2")
	for _, want := range []string{`data-suggested="true"`, "track-chip-active", `aria-checked="true"`} {
		if !strings.Contains(forced, want) {
			t.Errorf("the forced chip is missing %q:\n%s", want, forced)
		}
	}
	if strings.Contains(forced, "data-offered") || strings.Contains(forced, "chip-offered") {
		t.Errorf("only a translation is ever offered:\n%s", forced)
	}

	// Subtitles are off and the forced track is what the switch would
	// restore. The offer stands, but the hint does not: "no subtitles in
	// Portuguese yet" is false with a Portuguese sidecar one chip away.
	if !strings.Contains(html, `data-subtitles-off="true"`) {
		t.Error("the switch must render off")
	}
	hintAt := strings.Index(html, `id="subtitle-hint"`)
	if hintAt < 0 {
		t.Fatal("no #subtitle-hint element")
	}
	if !strings.Contains(html[hintAt:hintAt+strings.Index(html[hintAt:], ">")], "hidden") {
		t.Error("the hint must keep quiet when that language does have a track")
	}
}

// TestStreamVideoRendersASavedTranslationAsPlaying: the viewer chose the
// translation in an earlier session, so this page is playing it. The chip
// must read as a track — name, source suffix, progress span — with no
// offer markup on it, and the hint that explains an offer must be gone
// too. (The run itself is restored by Player.jsx at mount; that half lives
// in track-picker's tests.)
func TestStreamVideoRendersASavedTranslationAsPlaying(t *testing.T) {
	helper := action.NewHelper()

	echo := func(lang, key string) string { return key }
	echoVariadic := func(lang, key string, args ...interface{}) string {
		out := key
		for i := 1; i < len(args); i += 2 {
			out += ":" + fmt.Sprint(args[i])
		}
		return out
	}
	echoHTML := func(lang, key string, args ...interface{}) template.HTML { return template.HTML(key) }

	funcs := template.FuncMap{
		"getSubtitles":       helper.GetSubtitles,
		"getAudioTracks":     helper.GetAudioTracks,
		"hasControls":        helper.HasControls,
		"getDurationSec":     helper.GetDurationSec,
		"userSubtitleView":   helper.UserSubtitleView,
		"subtitleLangGroups": helper.SubtitleLangGroups,
		"stremioLanguages":   func() []stremio.Language { return stremio.Languages },
		"originCode":         helper.OriginCode,
		"originCodeForBadge": helper.OriginCodeForBadge,
		"originKey":          helper.OriginKey,
		"originHintKey":      helper.OriginHintKey,
		"propertyTags":       helper.PropertyTags,
		"audioSuffix":        helper.AudioSuffix,
		"langDisplay":        stremio.NewHelper().LangDisplay,
		"langDisplayIn":      stremio.NewHelper().LangDisplayIn,

		"domain":      func() string { return "https://example.com" },
		"langPath":    func(lang, p string) string { return p },
		"json":        func(v interface{}) template.JS { return template.JS("{}") },
		"asset":       func(p string) template.HTML { return template.HTML(p) },
		"hasAuth":     func(interface{}) bool { return false },
		"promoOffer":  func() *offer.Offer { return nil },
		"trialURL":    offer.TrialURL,
		"tn":          func(lang, key string, n int, args ...any) string { return key },
		"withContext": func(ctx, data interface{}) interface{} { return map[string]interface{}{"Ctx": ctx, "Data": data} },
		"t":           echo,
		"tp":          echoVariadic,
		"tpHTML":      echoHTML,
		"uploadOwned": uploads.Owned,

		"embedEnabled": func() bool { return true },
	}

	tpl, err := template.New("stream_video.html").Funcs(funcs).
		ParseFiles("../../templates/views/action/stream_video.html")
	if err != nil {
		t.Fatalf("failed to parse stream_video.html: %v", err)
	}
	if _, err := tpl.Parse(`{{ define "user_subtitles_view" }}<!--stub-->{{ end }}{{ define "grace/offer" }}{{ end }}`); err != nil {
		t.Fatalf("failed to define user_subtitles_view stub: %v", err)
	}

	var mp api.MediaProbe
	if err := json.Unmarshal([]byte(`{"streams":[{"codec_type":"audio","codec_name":"aac","tags":{"language":"jpn"}}]}`), &mp); err != nil {
		t.Fatalf("failed to build MediaProbe fixture: %v", err)
	}
	data := &scripts.StreamContent{
		ExportTag: &ra.ExportTag{Tracks: []ra.ExportTrack{
			{Src: "https://x/sc-en.vtt", SrcLang: "en", Label: "Movie.en.srt", Kind: "subtitles"},
		}},
		Resource:            &ra.ResourceResponse{},
		Item:                &ra.ListItem{PathStr: "movie.mkv"},
		Title:               "Movie",
		MediaProbe:          &mp,
		EIURL:               "http://ei.example.com",
		VideoStreamUserData: &models.VideoStreamUserData{ResourceID: "res", ItemID: "item", SubtitleID: "tr-pt"},
		Settings:            &models.StreamSettings{},
		ExternalData:        &models.ExternalData{},
		SubtitleOpts:        models.SubtitleOpts{PreferredLang: "pt", Translate: true, Paid: true},
	}

	items := helper.GetSubtitles(data.VideoStreamUserData, data.MediaProbe, data.ExportTag, data.OpenSubtitles, data.ExternalData, data.UserSubtitles, data.SubtitleOpts)
	if tr := byIDTest(items)["tr-pt"]; !tr.Default || !tr.Saved || tr.Offered {
		t.Fatalf("fixture: the saved translation must be playing and not offered, got %+v", tr)
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]interface{}{
		"Data": data, "Lang": "en", "User": nil,
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	html := buf.String()

	at := strings.Index(html, `data-id="tr-pt"`)
	if at < 0 {
		t.Fatalf("the AI chip was not rendered:\n%s", html)
	}
	chip := html[strings.LastIndex(html[:at], "<button"):]
	chip = chip[:strings.Index(chip, "</button>")]

	for _, want := range []string{`data-default="true"`, `data-saved="true"`, "track-chip-active", `title="Portuguese · AI"`} {
		if !strings.Contains(chip, want) {
			t.Errorf("the playing translation is missing %q:\n%s", want, chip)
		}
	}
	for _, gone := range []string{`data-offered`, "chip-offered", "action.stream.translate.action", "ai-action"} {
		if strings.Contains(chip, gone) {
			t.Errorf("what is playing must carry no offer markup (%q):\n%s", gone, chip)
		}
	}
	// Nothing pending, nothing to explain.
	hintAt := strings.Index(html, `id="subtitle-hint"`)
	if hintAt < 0 {
		t.Fatal("no #subtitle-hint element")
	}
	if !strings.Contains(html[hintAt:hintAt+strings.Index(html[hintAt:], ">")], "hidden") {
		t.Error("the hint must be hidden when no offer is pending")
	}
	if !strings.Contains(html, `data-subtitles-off="false"`) {
		t.Error("subtitles are on: the saved translation is what is playing")
	}
}

// TestStreamVideoRendersEnglishBesideTheOffer is the owner's rule of
// 2026-09-28 in markup: an English film, nothing human in Portuguese, a
// paying viewer. The English track plays -- chip active, switch on -- and
// the translation is still an offer the dialog explains: the hint stands,
// because English is not Portuguese (the rival rule looks at the offer's
// own language), and the AI chip keeps its verb shape.
func TestStreamVideoRendersEnglishBesideTheOffer(t *testing.T) {
	helper := action.NewHelper()

	echo := func(lang, key string) string { return key }
	echoVariadic := func(lang, key string, args ...interface{}) string {
		out := key
		for i := 1; i < len(args); i += 2 {
			out += ":" + fmt.Sprint(args[i])
		}
		return out
	}
	echoHTML := func(lang, key string, args ...interface{}) template.HTML { return template.HTML(key) }

	funcs := template.FuncMap{
		"getSubtitles":       helper.GetSubtitles,
		"getAudioTracks":     helper.GetAudioTracks,
		"hasControls":        helper.HasControls,
		"getDurationSec":     helper.GetDurationSec,
		"userSubtitleView":   helper.UserSubtitleView,
		"subtitleLangGroups": helper.SubtitleLangGroups,
		"stremioLanguages":   func() []stremio.Language { return stremio.Languages },
		"originCode":         helper.OriginCode,
		"originCodeForBadge": helper.OriginCodeForBadge,
		"originKey":          helper.OriginKey,
		"originHintKey":      helper.OriginHintKey,
		"propertyTags":       helper.PropertyTags,
		"audioSuffix":        helper.AudioSuffix,
		"langDisplay":        stremio.NewHelper().LangDisplay,
		"langDisplayIn":      stremio.NewHelper().LangDisplayIn,

		"domain":      func() string { return "https://example.com" },
		"langPath":    func(lang, p string) string { return p },
		"json":        func(v interface{}) template.JS { return template.JS("{}") },
		"asset":       func(p string) template.HTML { return template.HTML(p) },
		"hasAuth":     func(interface{}) bool { return false },
		"promoOffer":  func() *offer.Offer { return nil },
		"trialURL":    offer.TrialURL,
		"tn":          func(lang, key string, n int, args ...any) string { return key },
		"withContext": func(ctx, data interface{}) interface{} { return map[string]interface{}{"Ctx": ctx, "Data": data} },
		"t":           echo,
		"tp":          echoVariadic,
		"tpHTML":      echoHTML,
		"uploadOwned": uploads.Owned,

		"embedEnabled": func() bool { return true },
	}

	tpl, err := template.New("stream_video.html").Funcs(funcs).
		ParseFiles("../../templates/views/action/stream_video.html")
	if err != nil {
		t.Fatalf("failed to parse stream_video.html: %v", err)
	}
	if _, err := tpl.Parse(`{{ define "user_subtitles_view" }}<!--stub-->{{ end }}{{ define "grace/offer" }}{{ end }}`); err != nil {
		t.Fatalf("failed to define user_subtitles_view stub: %v", err)
	}

	var mp api.MediaProbe
	// Plus an embedded stream with no language tag (a Matroska "und"
	// track): labelled English, rank 1, and still not what plays -- the
	// markup carries data-lang-guessed so the client rule skips it too.
	if err := json.Unmarshal([]byte(`{"streams":[{"codec_type":"audio","codec_name":"aac","tags":{"language":"eng"}},{"codec_type":"subtitle","codec_name":"subrip","tags":{"title":"Español"}}]}`), &mp); err != nil {
		t.Fatalf("failed to build MediaProbe fixture: %v", err)
	}
	data := &scripts.StreamContent{
		ExportTag: &ra.ExportTag{Tracks: []ra.ExportTrack{
			{Src: "https://x/sc-en.vtt", SrcLang: "en", Label: "Movie.en.srt", Kind: "subtitles"},
		}},
		Resource:            &ra.ResourceResponse{},
		Item:                &ra.ListItem{PathStr: "movie.mkv"},
		Title:               "Movie",
		MediaProbe:          &mp,
		EIURL:               "http://ei.example.com",
		VideoStreamUserData: models.NewVideoStreamUserData("res", "item", &models.StreamSettings{}),
		Settings:            &models.StreamSettings{},
		ExternalData:        &models.ExternalData{},
		SubtitleOpts:        models.SubtitleOpts{PreferredLang: "pt", Translate: true, Paid: true},
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]interface{}{
		"Data": data, "Lang": "en", "User": nil,
	}); err != nil {
		t.Fatalf("failed to render stream_video.html: %v", err)
	}
	html := buf.String()

	chipOf := func(id string) string {
		at := strings.Index(html, `data-id="`+id+`"`)
		if at < 0 {
			t.Fatalf("no chip %s:\n%s", id, html)
		}
		c := html[strings.LastIndex(html[:at], "<button"):]
		return c[:strings.Index(c, "</button>")]
	}

	en := chipOf("et-1")
	for _, want := range []string{`data-default="true"`, "track-chip-active", `aria-checked="true"`} {
		if !strings.Contains(en, want) {
			t.Errorf("the English chip is missing %q:\n%s", want, en)
		}
	}
	if strings.Contains(en, "data-saved") {
		t.Errorf("the ladder's pick must not render as the viewer's choice:\n%s", en)
	}
	// chipOf finds the first data-id, and the audio row renders before the
	// subtitle row with ids of its own ("mp-0" is the audio stream too).
	subAt := strings.Index(html, `id="subtitle-tracks"`)
	undAt := strings.Index(html[subAt:], `data-id="mp-0"`)
	if subAt < 0 || undAt < 0 {
		t.Fatalf("no subtitle chip mp-0:\n%s", html)
	}
	und := html[subAt+strings.LastIndex(html[subAt:subAt+undAt], "<button"):]
	und = und[:strings.Index(und, "</button>")]
	if !strings.Contains(und, `data-lang-guessed="true"`) || strings.Contains(und, `data-default="true"`) {
		t.Errorf("the untagged embedded chip must carry data-lang-guessed and not play:\n%s", und)
	}
	ai := chipOf("tr-pt")
	for _, want := range []string{`data-offered="true"`, "chip-offered", "action.stream.translate.action:Portuguese"} {
		if !strings.Contains(ai, want) {
			t.Errorf("the AI chip is missing %q:\n%s", want, ai)
		}
	}
	if !strings.Contains(html, `data-subtitles-off="false"`) {
		t.Error("the switch must render on: English is playing")
	}
	hintAt := strings.Index(html, `id="subtitle-hint"`)
	if hintAt < 0 {
		t.Fatal("no #subtitle-hint element")
	}
	hint := html[hintAt : hintAt+strings.Index(html[hintAt:], "</p>")]
	if strings.Contains(hint[:strings.Index(hint, ">")], "hidden") {
		t.Errorf("the hint must stand: there is still nothing in Portuguese:\n%s", hint)
	}
}
