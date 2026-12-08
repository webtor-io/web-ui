package stremio

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	proto "github.com/webtor-io/claims-provider/proto"
	"github.com/webtor-io/lazymap"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/link_resolver/common"
	"github.com/webtor-io/web-ui/services/metrics/metricstest"
)

// stubAvailability answers every availability question the same way. Unlike
// fakeAvailability it keeps no state, so EnrichStream may ask concurrently.
type stubAvailability struct {
	res *common.CheckAvailabilityResult
}

func (s stubAvailability) CheckAvailability(context.Context, uuid.UUID, *claims.Data, string, int, bool) (*common.CheckAvailabilityResult, error) {
	return s.res, nil
}

func (s stubAvailability) CheckTorrentAvailability(context.Context, *claims.Data, string, bool) (*common.CheckAvailabilityResult, error) {
	return s.res, nil
}

// serveAddon is an addon answering every /stream request with body.
func serveAddon(t *testing.T, body string) *AddonStream {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	cache := lazymap.New[*StreamsResponse](&lazymap.Config{Expire: time.Minute})
	return NewAddonStream(srv.Client(), srv.URL, cache, "", nil)
}

var resolveToken = regexp.MustCompile(`/stremio/resolve/[^"]+`)

// ownStreamsSHA256 is the digest of TestOwnStreamsAreByteIdentical's JSON as
// origin/main 45211ce answered it, before foreign streams were passed through:
// this test and torrentAddonFixture run on that commit.
const ownStreamsSHA256 = "5e9e8bf1948002b227dc626c4820468c61128c079297f82f01e1ba455c5c4cf8"

// TestOwnStreamsAreByteIdentical: the streams we serve ourselves — an addon's
// torrents without file hints, a library torrent, an indexer's torrent —
// leave /stream exactly as they did before foreign streams kept their fields.
// The resolve token carries an expiry, so it is cut before hashing.
func TestOwnStreamsAreByteIdentical(t *testing.T) {
	// The addon's torrents also carry what an addon may add to a torrent
	// about fetching it: an explicit fileIdx 0, hints and fields our types do
	// not name. None of it is ours to pass on — a torrent becomes our
	// /stremio/resolve stream. What describes the file is kept:
	// TestAddonTorrentKeepsFileHints.
	var wire struct {
		Streams []map[string]any `json:"streams"`
	}
	b, _ := json.Marshal(torrentAddonFixture())
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatal(err)
	}
	wire.Streams[0]["fileIdx"] = 0
	wire.Streams[0]["futureField"] = "dropped"
	wire.Streams[0]["proxyHeaders"] = map[string]any{"request": map[string]any{"Referer": "https://example.net/"}}
	hints := wire.Streams[0]["behaviorHints"].(map[string]any)
	hints["notWebReady"] = true
	hints["countryWhitelist"] = []string{"usa"}
	hints["proxyHeaders"] = map[string]any{"request": map[string]any{"Referer": "https://example.net/"}}
	fixture, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	library := &mockStreamService{response: &StreamsResponse{Streams: []StreamItem{{
		Name:     "Webtor.io\n1080p",
		Title:    "Film · S01E02 [1080p]",
		InfoHash: "1111111111111111111111111111111111111111",
		FileIdx:  2,
		BehaviorHints: &StreamBehaviorHints{
			Filename:   "Film.S01E02.1080p.mkv",
			BingeGroup: libraryBingeGroupPrefix + "1111111111111111111111111111111111111111",
		},
	}}}}
	indexer := &mockStreamService{response: &StreamsResponse{Streams: []StreamItem{{
		Name:           "Indexer\n720p",
		Title:          "Film S01 720p",
		InfoHash:       "2222222222222222222222222222222222222222",
		FileIdxUnknown: true,
	}}}}
	inner := NewDedupStream(NewCompositeStream([]StreamsService{library, serveAddon(t, string(fixture)), indexer}))
	avail := stubAvailability{&common.CheckAvailabilityResult{Cached: true, ServiceType: models.StreamingBackendTypeWebtor}}
	resp, err := NewEnrichStream(inner, avail, &auth.User{}, nil, "https://webtor.io", "tok", "secret").
		GetStreams(context.Background(), "series", "tt0000001:1:2")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Streams) != 4 {
		t.Fatalf("streams = %d, want 4", len(resp.Streams))
	}
	b, err = json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	b = resolveToken.ReplaceAll(b, []byte("/stremio/resolve/<jwt>"))
	sum := sha256.Sum256(b)
	if got := hex.EncodeToString(sum[:]); got != ownStreamsSHA256 {
		t.Errorf("own streams changed: sha256 %s, want %s\n%s", got, ownStreamsSHA256, b)
	}
}

// foreignStreams is an addon answer with every kind of stream we do not
// serve ourselves, each with the fields the SDK gives it (docs/api/responses/
// stream.md), plus fields no SDK names yet. Two of them carry proxyHeaders.
const foreignStreams = `{"streams":[
{"name":"Addon\n1080p","title":"Film 1080p","url":"https://cdn.example.org/v/master.m3u8?sig=SECRETQUERY",
 "subtitles":[{"id":"s1","url":"https://example.org/s1.vtt","lang":"eng"}],
 "behaviorHints":{"bingeGroup":"addon|1080p","filename":"Film.1080p.mkv","notWebReady":true,"countryWhitelist":["usa","gbr"],
  "videoHash":"8e245d9679d31e12","videoSize":1234567890,
  "proxyHeaders":{"request":{"Referer":"https://example.net/"},"response":{"Content-Type":"video/mp4"}},
  "futureHint":{"x":[1,2]}},
 "futureField":"kept"},
{"name":"Addon\n720p","url":"http://user:pass@example.lan:8080/resolve/APIKEY123/file.mp4","behaviorHints":{"filename":"Film.720p.mp4"}},
{"name":"Addon\n1080p","url":"https://example.org/dash/manifest.mpd","infoHash":"3333333333333333333333333333333333333333","fileIdx":0},
{"name":"Trailer","ytId":"aaaaaaaaaaa"},
{"name":"Trailer","ytId":"bbbbbbbbbbb"},
{"name":"Page","externalUrl":"https://example.org/watch/1","proxyHeaders":{"request":{"Referer":"https://example.net/"}}},
{"name":"Usenet 1080p","nzbUrl":"https://example.org/f.nzb","servers":["nntps://u:p@news.example.org:563/4"],"fileIdx":0,"fileMustInclude":"/.mkv$/i"},
{"name":"Archive 1080p","rarUrls":[{"url":"https://example.org/a.part1.rar","bytes":100},{"url":"https://example.org/a.part2.rar"}],"fileIdx":1},
{"name":"Archive","zipUrls":[{"url":"https://example.org/a.zip"}]},
{"name":"Archive","7zipUrls":[{"url":"https://example.org/a.7z"}]},
{"name":"Archive","tgzUrls":[{"url":"https://example.org/a.tgz"}]},
{"name":"Archive","tarUrls":[{"url":"https://example.org/a.tar","bytes":5}]}
]}`

// withoutProxyHeaders is a stream as it must reach Stremio: as the addon
// sent it, proxyHeaders cut wherever it sat.
func withoutProxyHeaders(st map[string]any) map[string]any {
	delete(st, "proxyHeaders")
	if h, ok := st["behaviorHints"].(map[string]any); ok {
		delete(h, "proxyHeaders")
	}
	return st
}

// canonical is each stream as JSON with sorted keys, sorted: streams compared
// whatever order the pipeline put them in.
func canonical(t *testing.T, streams []map[string]any) []string {
	t.Helper()
	out := make([]string, len(streams))
	for i, st := range streams {
		b, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = string(b)
	}
	sort.Strings(out)
	return out
}

// runForeign takes foreignStreams through every layer /stream has: an addon,
// the composite, dedup, the resolution and language filters, enrichment, and
// the handler's JSON.
func runForeign(t *testing.T, cla *claims.Data) []byte {
	t.Helper()
	ctx := context.Background()
	resp, err := NewDedupStream(NewCompositeStream([]StreamsService{serveAddon(t, foreignStreams)})).
		GetStreams(ctx, "movie", "tt0000001")
	if err != nil {
		t.Fatal(err)
	}
	streams, err := (&PreferredStream{}).filterByPreferredResolutions(resp.Streams, defaultPrefs())
	if err != nil {
		t.Fatal(err)
	}
	streams = filterStreamsByLanguage(streams, LanguageByCode("en"))
	inner := &mockStreamService{response: &StreamsResponse{Streams: streams}}
	out, err := NewEnrichStream(inner, stubAvailability{}, &auth.User{}, cla, "https://webtor.io", "tok", "secret").
		GetStreams(ctx, "movie", "tt0000001")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestForeignStreamsPassThrough: a stream we do not serve — a link, a video
// id (ytId), a page, a usenet or archive source — survives every layer and
// reaches Stremio with every field and hint it came with, subtitles and
// fields no SDK names yet included; only proxyHeaders is cut.
func TestForeignStreamsPassThrough(t *testing.T) {
	b := runForeign(t, nil)

	var sent, got struct {
		Streams []map[string]any `json:"streams"`
	}
	if err := json.Unmarshal([]byte(foreignStreams), &sent); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	for _, st := range sent.Streams {
		withoutProxyHeaders(st)
	}
	want, have := canonical(t, sent.Streams), canonical(t, got.Streams)
	if len(have) != len(want) {
		t.Fatalf("streams = %d, want %d:\n%s", len(have), len(want), b)
	}
	for i := range want {
		if have[i] != want[i] {
			t.Errorf("stream changed:\n got %s\nwant %s", have[i], want[i])
		}
	}
}

// TestProxyHeadersNeverLeave: our paid addon does not hand a player the
// headers to send a source with, whatever kind of stream carried them and
// wherever in it they sat.
func TestProxyHeadersNeverLeave(t *testing.T) {
	if b := runForeign(t, nil); bytes.Contains(b, []byte("proxyHeaders")) || bytes.Contains(b, []byte("Referer")) {
		t.Errorf("proxyHeaders left the addon:\n%s", b)
	}
	for _, in := range []string{
		`{"url":"https://example.org/a.m3u8","behaviorHints":{"proxyHeaders":{"request":{"Referer":"https://example.net/"}}}}`,
		`{"url":"https://example.org/a.m3u8","proxyHeaders":{"request":{"Referer":"https://example.net/"}}}`,
		`{"infoHash":"3333333333333333333333333333333333333333","behaviorHints":{"proxyHeaders":{"request":{"Referer":"https://example.net/"}}}}`,
		`{"ytId":"aaaaaaaaaaa","behaviorHints":{"bingeGroup":"g","proxyHeaders":{"request":{"Referer":"https://example.net/"}}}}`,
		`{"url":"https://example.org/a.m3u8","behaviorHints":{"ProxyHeaders":{"request":{"Referer":"https://example.net/"}}}}`,
		`{"url":"https://example.org/a.m3u8","behaviorhints":{"proxyHeaders":{"request":{"Referer":"https://example.net/"}}}}`,
	} {
		var st StreamItem
		if err := json.Unmarshal([]byte(in), &st); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("proxyHeaders")) || bytes.Contains(b, []byte("Referer")) {
			t.Errorf("%s\n -> %s", in, b)
		}
	}
}

// TestDedupKeepsEveryStreamWithoutInfoHash: dedup is by infohash, and a
// stream without one has nothing to be a duplicate of.
func TestDedupKeepsEveryStreamWithoutInfoHash(t *testing.T) {
	var sent StreamsResponse
	if err := json.Unmarshal([]byte(foreignStreams), &sent); err != nil {
		t.Fatal(err)
	}
	inner := &dedupMockStreamService{streams: sent.Streams}
	got, err := NewDedupStream(inner).GetStreams(context.Background(), "movie", "tt0000001")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Streams) != len(sent.Streams) {
		t.Errorf("streams = %d, want %d", len(got.Streams), len(sent.Streams))
	}
}

func paidClaims() *claims.Data {
	return &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 2, Name: "silver"}}}
}

// TestStreamKindsCounted: every stream of a /stream answer is counted once by
// kind, hls (url only), headers and paid — labels from closed sets, nothing
// of the address.
func TestStreamKindsCounted(t *testing.T) {
	series := []map[string]string{
		{"kind": "url", "hls": "true", "headers": "true", "paid": "true"},
		{"kind": "url", "hls": "false", "headers": "false", "paid": "true"},
		{"kind": "url", "hls": "true", "headers": "false", "paid": "true"},
		{"kind": "yt", "hls": "false", "headers": "false", "paid": "true"},
		{"kind": "external", "hls": "false", "headers": "true", "paid": "true"},
		{"kind": "nzb", "hls": "false", "headers": "false", "paid": "true"},
		{"kind": "archive", "hls": "false", "headers": "false", "paid": "true"},
		{"kind": "infohash", "hls": "false", "headers": "false", "paid": "true"},
		{"kind": "url", "hls": "true", "headers": "true", "paid": "false"},
	}
	want := []float64{1, 1, 1, 2, 1, 1, 5, 1, 0}
	before := make([]float64, len(series))
	for i, l := range series {
		before[i] = metricstest.Counter(t, "webui_stremio_streams_total", l)
	}

	var sent StreamsResponse
	if err := json.Unmarshal([]byte(foreignStreams), &sent); err != nil {
		t.Fatal(err)
	}
	streams := append(sent.Streams,
		StreamItem{Name: "Torrent", InfoHash: "4444444444444444444444444444444444444444"},
		StreamItem{Name: "Nothing to play"}, // no source at all: dropped, not counted
	)
	inner := &mockStreamService{response: &StreamsResponse{Streams: streams}}
	avail := stubAvailability{&common.CheckAvailabilityResult{ServiceType: models.StreamingBackendTypeWebtor}}
	out, err := NewEnrichStream(inner, avail, &auth.User{}, paidClaims(), "https://webtor.io", "tok", "secret").
		GetStreams(context.Background(), "movie", "tt0000001")
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Streams) != len(sent.Streams)+1 {
		t.Errorf("streams = %d, want %d", len(out.Streams), len(sent.Streams)+1)
	}
	for i, l := range series {
		if d := metricstest.Counter(t, "webui_stremio_streams_total", l) - before[i]; d != want[i] {
			t.Errorf("%v: +%v, want +%v", l, d, want[i])
		}
	}
}

// captureLog collects what the global logger writes during a test.
func captureLog(t *testing.T) *logtest.Hook {
	t.Helper()
	old := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(old) })
	return logtest.NewGlobal()
}

func urlStreamLines(h *logtest.Hook) []*log.Entry {
	var out []*log.Entry
	for _, e := range h.AllEntries() {
		if e.Message == "stremio url streams" {
			out = append(out, e)
		}
	}
	return out
}

// TestURLStreamsLogged: one Info line per answer with url streams — counts,
// and the hosts by name only: a debrid link keeps the user's key in its path,
// a signed one its signature in the query.
func TestURLStreamsLogged(t *testing.T) {
	h := captureLog(t)
	b := runForeign(t, nil)

	lines := urlStreamLines(h)
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want 1", len(lines))
	}
	e := lines[0]
	if e.Level != log.InfoLevel {
		t.Errorf("level = %v, want info", e.Level)
	}
	for k, v := range map[string]any{"url_streams": 3, "hls": 2, "headers": 1, "hosts": "cdn.example.org,example.lan,example.org"} {
		if e.Data[k] != v {
			t.Errorf("%s = %v (%T), want %v", k, e.Data[k], e.Data[k], v)
		}
	}
	line, err := e.String()
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"SECRETQUERY", "APIKEY123", "user", "pass", "8080", "/v/", "master", "resolve"} {
		if strings.Contains(line, secret) {
			t.Errorf("log line carries %q: %s", secret, line)
		}
	}
	if !bytes.Contains(b, []byte("SECRETQUERY")) {
		t.Error("the stream itself lost its address")
	}
}

// TestURLStreamsLogCapsHosts: at most ten hosts, and no line at all for an
// answer without url streams.
func TestURLStreamsLogCapsHosts(t *testing.T) {
	h := captureLog(t)
	var streams []StreamItem
	for i := 0; i < 12; i++ {
		streams = append(streams, StreamItem{Url: fmt.Sprintf("https://h%d.example.org/x", i)})
	}
	ctx := context.Background()
	es := NewEnrichStream(&mockStreamService{response: &StreamsResponse{Streams: streams}}, stubAvailability{}, &auth.User{}, nil, "https://webtor.io", "tok", "secret")
	if _, err := es.GetStreams(ctx, "movie", "tt0000001"); err != nil {
		t.Fatal(err)
	}
	lines := urlStreamLines(h)
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want 1", len(lines))
	}
	if hosts := strings.Split(lines[0].Data["hosts"].(string), ","); len(hosts) != 10 {
		t.Errorf("hosts = %d, want 10: %v", len(hosts), hosts)
	}
	if lines[0].Data["url_streams"] != 12 {
		t.Errorf("url_streams = %v, want 12", lines[0].Data["url_streams"])
	}

	yt := NewEnrichStream(&mockStreamService{response: &StreamsResponse{Streams: []StreamItem{{YtId: "aaaaaaaaaaa"}}}}, stubAvailability{}, &auth.User{}, nil, "https://webtor.io", "tok", "secret")
	if _, err := yt.GetStreams(ctx, "movie", "tt0000001"); err != nil {
		t.Fatal(err)
	}
	if n := len(urlStreamLines(h)); n != 1 {
		t.Errorf("lines = %d after an answer without url streams, want still 1", n)
	}
}

// TestMarshalLeavesTheStreamAlone: an addon's answer is cached and shared by
// concurrent /stream requests, so writing one out must not touch what it read.
func TestMarshalLeavesTheStreamAlone(t *testing.T) {
	var sent StreamsResponse
	if err := json.Unmarshal([]byte(foreignStreams), &sent); err != nil {
		t.Fatal(err)
	}
	st := sent.Streams[0]
	stream, hints := maps.Clone(st.raw), maps.Clone(st.BehaviorHints.raw)
	if _, err := json.Marshal(sent); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st.raw, stream) || !reflect.DeepEqual(st.BehaviorHints.raw, hints) {
		t.Errorf("writing the stream out changed it:\n%v\n%v", st.raw, st.BehaviorHints.raw)
	}
}

// TestAddonTorrentKeepsFileHints: an addon's torrent becomes our
// /stremio/resolve stream and keeps what describes its file — subtitles,
// videoSize, videoHash — and nothing about how to fetch it.
func TestAddonTorrentKeepsFileHints(t *testing.T) {
	addon := serveAddon(t, `{"streams":[{"name":"Example\n1080p","title":"Film 1080p",
 "infoHash":"4444444444444444444444444444444444444444","fileIdx":3,
 "subtitles":[{"id":"s1","url":"https://example.org/s1.srt","lang":"eng"}],
 "proxyHeaders":{"request":{"Referer":"https://example.net/"}},"futureField":"x",
 "behaviorHints":{"bingeGroup":"example|1080p","filename":"Film.1080p.mkv","videoSize":1234567890,"videoHash":"8e245d9679d31e12",
  "notWebReady":true,"countryWhitelist":["usa"],"proxyHeaders":{"request":{"Referer":"https://example.net/"}}}}]}`)
	avail := stubAvailability{&common.CheckAvailabilityResult{ServiceType: models.StreamingBackendTypeWebtor}}
	resp, err := NewEnrichStream(addon, avail, &auth.User{}, nil, "https://webtor.io", "tok", "secret").
		GetStreams(context.Background(), "movie", "tt0000001")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Streams []map[string]any `json:"streams"`
	}
	if err := json.Unmarshal(resolveToken.ReplaceAll(b, []byte("/stremio/resolve/<jwt>")), &got); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(`{"name":"[WT]\nExample\n1080p","title":"Film 1080p",
 "infoHash":"4444444444444444444444444444444444444444","fileIdx":3,"url":"https://webtor.io/token/tok/stremio/resolve/<jwt>",
 "subtitles":[{"id":"s1","url":"https://example.org/s1.srt","lang":"eng"}],
 "behaviorHints":{"bingeGroup":"example|1080p","filename":"Film.1080p.mkv","videoSize":1234567890,"videoHash":"8e245d9679d31e12"}}`), &want); err != nil {
		t.Fatal(err)
	}
	if have, w := canonical(t, got.Streams), canonical(t, []map[string]any{want}); !reflect.DeepEqual(have, w) {
		t.Errorf("addon torrent:\n got %v\nwant %v", have, w)
	}
}

// TestEmptySourcesNameNothing: a usenet or archive key names a source only
// when it holds one — null, "" or [] does not, and the stream is dropped as
// before.
func TestEmptySourcesNameNothing(t *testing.T) {
	for _, in := range []string{`{"name":"a","nzbUrl":null}`, `{"name":"b","nzbUrl":""}`, `{"name":"c","rarUrls":[]}`, `{"name":"d","zipUrls":null}`} {
		var st StreamItem
		if err := json.Unmarshal([]byte(in), &st); err != nil {
			t.Fatal(err)
		}
		if k := streamKind(&st); k != "" {
			t.Errorf("%s: kind %q, want none", in, k)
		}
		out, err := NewEnrichStream(&mockStreamService{response: &StreamsResponse{Streams: []StreamItem{st}}}, stubAvailability{}, &auth.User{}, nil, "https://webtor.io", "tok", "secret").
			GetStreams(context.Background(), "movie", "tt0000001")
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Streams) != 0 {
			t.Errorf("%s: kept, want dropped", in)
		}
	}
}

// TestPaidLabelIsClaimsPaid: paid is web-ui's claims.Paid — no claims to read
// a tier from counts as paid, the free tier does not.
func TestPaidLabelIsClaimsPaid(t *testing.T) {
	free := &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 0, Name: "free"}}}
	for _, c := range []struct {
		cla  *claims.Data
		paid string
	}{{nil, "true"}, {free, "false"}} {
		l := map[string]string{"kind": "yt", "hls": "false", "headers": "false", "paid": c.paid}
		before := metricstest.Counter(t, "webui_stremio_streams_total", l)
		es := NewEnrichStream(&mockStreamService{response: &StreamsResponse{Streams: []StreamItem{{YtId: "aaaaaaaaaaa"}}}}, stubAvailability{}, &auth.User{}, c.cla, "https://webtor.io", "tok", "secret")
		if _, err := es.GetStreams(context.Background(), "movie", "tt0000001"); err != nil {
			t.Fatal(err)
		}
		if d := metricstest.Counter(t, "webui_stremio_streams_total", l) - before; d != 1 {
			t.Errorf("claims %v: paid=%s +%v, want +1", c.cla, c.paid, d)
		}
	}
}
