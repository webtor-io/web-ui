package stremio

import (
	"context"
	"strings"
	"unicode"

	"github.com/go-pg/pg/v10"
	"github.com/webtor-io/web-ui/services/auth"
)

// libraryBingeGroupPrefix marks streams produced by the user's own Library
// service (see services/stremio/library.go). Library streams represent
// torrents the user has already added to their Vault and must bypass the
// language filter — the user has already opted in to those titles.
const libraryBingeGroupPrefix = "webtorio|"

// LangFilterStream drops streams whose title does not advertise the user's
// preferred language (streamMatchesLanguage). Discover applies the same
// predicate to its "nothing here matches your settings" notice
// (matchesLanguage in assets/src/js/lib/discover/lang.js). When the user has
// no preference set (empty string) the filter is a no-op.
type LangFilterStream struct {
	inner StreamsService
	db    *pg.DB
	u     *auth.User
}

func NewLangFilterStream(inner StreamsService, db *pg.DB, u *auth.User) *LangFilterStream {
	return &LangFilterStream{inner: inner, db: db, u: u}
}

func (s *LangFilterStream) GetName() string {
	return "LangFilter" + s.inner.GetName()
}

func (s *LangFilterStream) GetStreams(ctx context.Context, contentType, contentID string) (*StreamsResponse, error) {
	resp, err := s.inner.GetStreams(ctx, contentType, contentID)
	if err != nil {
		return nil, err
	}
	if resp == nil || len(resp.Streams) == 0 {
		return resp, nil
	}
	settings, err := GetUserSettingsDataByClaims(ctx, s.db, s.u.ID)
	if err != nil {
		return nil, err
	}
	wantCode := strings.TrimSpace(settings.PreferredLanguage)
	if wantCode == "" {
		return resp, nil
	}
	return &StreamsResponse{Streams: filterStreamsByLanguage(resp.Streams, LanguageByCode(wantCode))}, nil
}

// filterStreamsByLanguage is the whole rule, as a function of its inputs so
// it can be tested without a database: GetStreams above only reads the
// viewer's setting.
//
// Two ways of having no usable language, one answer. `want == nil` is a
// code the table does not know; `!want.Detectable()` is a code it knows and
// can never read out of a title (the twelve rows appended in 2026-09 carry
// no TitleAliases). This filter is exclusive -- it keeps only what matches
// -- so either one would keep nothing, and the viewer would read an empty
// list as "there is nothing for this film" rather than "your setting cannot
// be applied". services/release_subscription/poller.go applies the same
// rule for the same reason: a setting we cannot read must not silence the
// list.
func filterStreamsByLanguage(streams []StreamItem, want *Language) []StreamItem {
	if want == nil || !want.Detectable() {
		return streams
	}
	filtered := make([]StreamItem, 0, len(streams))
	for _, st := range streams {
		if isLibraryStream(&st) || streamMatchesLanguage(&st, want) {
			filtered = append(filtered, st)
		}
	}
	return filtered
}

func isLibraryStream(st *StreamItem) bool {
	return st.BehaviorHints != nil && strings.HasPrefix(st.BehaviorHints.BingeGroup, libraryBingeGroupPrefix)
}

// StreamMatchesLanguage is exported because the subscription poller applies
// the same rule per subscription rather than per account — one predicate, so
// "has my language" cannot mean two different things depending on who asks.
func StreamMatchesLanguage(st *StreamItem, want *Language) bool {
	return streamMatchesLanguage(st, want)
}

func streamMatchesLanguage(st *StreamItem, want *Language) bool {
	// The user-facing text is Title, or Description, which the protocol
	// made its successor; Name too, since some addons pack the language
	// tag there. Each field is read on its own: ExtractLanguages falls back
	// to the script only when a text has no explicit tag, so a tag in one
	// field must not switch off the Cyrillic fallback in another.
	fields := [...]string{st.Title, st.Description, st.Name}
	var found []*Language
	for _, f := range fields {
		found = append(found, ExtractLanguages(f)...)
	}
	for _, l := range found {
		if l.Name == want.Name {
			return true
		}
	}
	// English is what an untagged release is in: the scene tags a release
	// with its language only when it is not English, and Torrentio prints a
	// flag line only for those. Measured 2026-12-05 on six Torrentio lists,
	// 60-75% of the releases of an English-language title carried no tag at
	// all, and an English filter that demanded one hid most of them.
	// ponytail: a dub named only in words the table lacks ("Malayalam",
	// "Dual-Lat") passes as English; add TitleAliases for it if it shows up.
	if want.Code != "en" || len(found) > 0 {
		return false
	}
	for _, f := range fields {
		if hasForeignMark(f) {
			return false
		}
	}
	return true
}

// latinoTags are the title aliases of the client table's Latino row
// (assets/src/js/lib/discover/lang.js): a release-title tag that is not a
// language of the settings list, so it has no row here. Without them a
// Latino dub would read as untagged, and so as English.
var latinoTags = map[string]bool{"latino": true, "lat": true}

// hasForeignMark reports a tag the table cannot name, which still makes a
// release tagged: a Latino tag, a flag emoji (🇵🇹, 🇲🇽, any row with no
// TitleAliases -- all flags are regional-indicator pairs) or a letter
// outside the Latin script (a title in kana, Hangul or Arabic is in that
// language whether or not the table has a row for it).
func hasForeignMark(s string) bool {
	for _, t := range splitTitle(s) {
		if latinoTags[strings.ToLower(t)] {
			return true
		}
	}
	for _, r := range s {
		if r >= 0x1F1E6 && r <= 0x1F1FF || unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) {
			return true
		}
	}
	return false
}

var _ StreamsService = (*LangFilterStream)(nil)
