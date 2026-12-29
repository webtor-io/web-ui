package enrich

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/webtor-io/web-ui/models"
	ac "github.com/webtor-io/web-ui/services/ai_client"
)

func TestHasFilmSigns(t *testing.T) {
	for p, want := range map[string]bool{
		"/Quiet Ferry (2001).mkv":                           true, // year in the file
		"/Quiet Ferry (2001)/feature.mkv":                   true, // year only in the folder
		"/Saltmarrow Tide S01E02.mkv":                       true,
		"/Saltmarrow Tide/Season 1/Low Water.mkv":           true, // season word
		"/Saltmarrow Tide/Episode 5/Low Water.mkv":          true,
		"/Quiet Ferry BDRip.avi":                            true, // release source only
		"/Quiet.Ferry.WEB-DL.mkv":                           true,
		"/Quiet.Ferry.TS.avi":                               true,  // a telesync
		"/Quiet Ferry.ts":                                   false, // an MPEG-TS file is none
		"/Quiet Ferry.TS":                                   false,
		"/Quiet Ferry 2001.ts":                              true,
		"/Quiet Ferry.mkv":                                  false,
		"/Harbour Archive/Quiet Ferry.mkv":                  false,
		"/Quiet Ferry 1080p x264.mkv":                       false, // resolution and codec
		"/Quiet.Ferry.23.08.22.1080p.mp4":                   false, // dated: the date gives a year too
		"/Quiet.Ferry.23.08.22/Low Water 2023.mp4":          false, // the date in another segment
		"/Low Water 2023 WEB-DL/Quiet.Ferry.23.08.22.mp4":   false,
		"/Quiet Ferry 2049/Quiet.Ferry.2049.Open.Matte.mkv": true,  // a year to come is the title's
		"/2048.cc-11.mp4":                                   false, // a site
		"/www.2048.cc Quiet Ferry.mp4":                      false,
		"/Quiet Ferry 2048x1080.mp4":                        false, // a frame size
		"/Quiet Ferry 2070k views.mp4":                      false,
		"/Quiet Ferry 2048p.mp4":                            false,
		"/IMG_2070.MOV":                                     false,
		"":                                                  false,
	} {
		if got := hasFilmSigns(p); got != want {
			t.Errorf("hasFilmSigns(%q) = %v, want %v", p, got, want)
		}
	}
}

// searchLog records the titles its mapper was asked about, and those with
// force.
type searchLog struct {
	titleAwareMapper
	searched, forced []string
}

func (m *searchLog) Map(ctx context.Context, vc *models.VideoContent, t models.ContentType, f bool) (*models.VideoMetadata, error) {
	m.searched = append(m.searched, vc.Title)
	if f {
		m.forced = append(m.forced, vc.Title)
	}
	return m.titleAwareMapper.Map(ctx, vc, t, f)
}

// fakeAI answers every fallback call with one candidate title and keeps the
// prompts; as the judge it finds every link right, and no works in a pack.
type fakeAI struct {
	ac.Client
	title   string
	prompts []string
	judged  atomic.Int32
}

func (*fakeAI) Provider() ac.Provider { return ac.Anthropic }

func (c *fakeAI) CallTool(_ context.Context, r ac.Request, tool ac.Tool) (ac.ToolResponse, error) {
	switch tool.Name {
	case "report":
		c.judged.Add(1)
		return ac.ToolResponse{Input: json.RawMessage(`{"verdict":"right"}`)}, nil
	case "report_works":
		return ac.ToolResponse{Input: json.RawMessage(`{"works":[],"skip":""}`)}, nil
	}
	c.prompts = append(c.prompts, r.Messages[0].Content)
	return ac.ToolResponse{Input: json.RawMessage(`{"candidates":[{"title":"` + c.title + `"}]}`)}, nil
}

// Which rows of a torrent are searched by title, through Enrich: the
// mappers know none of the files' titles, only the AI's candidate, so a
// searched row of a public torrent ends linked through the AI.
func TestEnrichWhatIsSearched(t *testing.T) {
	const (
		aiHit = "tt9000701"
		hint  = "tt9000702"
	)
	type want struct {
		searched bool // the mappers were asked
		ai       int
		lookups  int
		linked   string // the first row's video id
	}
	searchedAI := want{true, 1, 1, aiHit}
	cases := []struct {
		name, id string
		files    []string
		resource string // GET /resource/<id>; "" is a 500, "404" a 404
		hint     string
		noAI     bool
		want     want
	}{
		{name: "clean", files: []string{"/Quiet Ferry 2001.mkv", "/Quiet Ferry.nfo"}, resource: `{}`, want: searchedAI},
		// Nothing is looked up until a call to the AI is due, the judge's too.
		{name: "a sure mapper hit", files: []string{"/Lamps of Gullhaven 2001.mkv"}, resource: `{}`, want: want{true, 0, 0, aiHit}},
		{name: "garbage title", files: []string{"/9mjau4u3wwg5rq9s 2001.mkv"}, resource: `{}`, want: want{true, 0, 0, ""}},

		// Resource gate: the marker is not in the searched file's path.
		{name: "adult sidecar", files: []string{"/Rowan Quay 2002.mkv", "/00 -XXX- 00.nfo"}, resource: `{}`},
		{name: "adult other video", files: []string{"/Osier Weir 2003.mkv", "/porn clip 2003.mkv"}, resource: `{}`},
		{name: "adult sample", files: []string{"/Alder Lock 2003.mkv", "/porn.sample.mkv"}, resource: `{}`},
		{name: "adult folder below a clean root", files: []string{"/Fen Watch/porn - season 1/E01.mkv",
			"/Fen Watch/porn - season 1/E02.mkv", "/Fen Watch/porn - season 1/E03.mkv"}, resource: `{}`},
		{name: "sport sidecar", files: []string{"/Reed Bank 2004.mkv", "/NHL.nfo"}, resource: `{}`},
		{name: "course other video", files: []string{"/Mill Race 2005.mkv", "/Udemy lesson 2005.mkv"}, resource: `{}`},
		{name: "course sample", files: []string{"/Mill Pond 2005.mkv", "/Udemy.sample.mkv"}, resource: `{}`},
		{name: "adult sidecar, hint", files: []string{"/Slack Tide 2006.mkv", "/00 -XXX- 00.nfo"}, resource: `{}`,
			hint: hint, want: want{linked: hint}},

		// Film signs.
		{name: "no signs", files: []string{"/Cold Jetty 1080p.mkv"}, resource: `{}`},
		{name: "no signs, hint", files: []string{"/Cold Pier 1080p.mkv"}, resource: `{}`, hint: hint, want: want{linked: hint}},
		// A series is judged by its first episode's whole path; the AI still
		// reads only the root.
		{name: "series signs below the root", files: []string{"/Tern Island/Season 1/Episode 1.mkv",
			"/Tern Island/Season 1/Episode 2.mkv", "/Tern Island/Season 1/Episode 3.mkv"}, resource: `{}`, want: searchedAI},

		// AI privacy: the mappers are asked all the same.
		{name: "private", files: []string{"/Grey Shoal 2007.mkv"}, resource: `{"private":true}`, want: want{true, 0, 1, ""}},
		{name: "private pack, one lookup", files: []string{"/Birch Sluice 2007.mkv", "/Hazel Sluice 2008.mkv",
			"/Maple Sluice 2009.mkv"}, resource: `{"private":true}`, want: want{true, 0, 1, ""}},
		// Mostly files without a sign: with 30% of them the AI reads the pack as
		// a whole instead (TestEnrichPackGate). The third row reuses the locked answer.
		{name: "public pack, one lookup", files: append([]string{"/Birch Culvert 2007.mkv", "/Hazel Culvert 2008.mkv",
			"/Maple Culvert 2009.mkv"}, partlySigned(0, 8)...), resource: `{}`, want: want{true, 2, 1, aiHit}},
		{name: "lookup fails", files: []string{"/Grey Spit 2007.mkv"}, want: want{true, 0, 1, ""}},
		{name: "not found", files: []string{"/Grey Bar 2007.mkv"}, resource: "404", want: want{true, 0, 1, ""}},
		{name: "upload", id: models.UploadPrefix + "0000000000000000000000000001", files: []string{"/Grey Reef 2007.mkv"},
			resource: `{}`, want: want{true, 0, 0, ""}},
		{name: "link, its own lookup serves the AI", id: "a71016d62482000000000000000000000000000a",
			files: []string{"/Grey Sound 2007.mkv"}, resource: `{}`, want: searchedAI},
		{name: "no resolver", files: []string{"/Grey Holm 2007.mkv"}, resource: `{}`, noAI: true, want: want{true, 0, 0, ""}},
	}
	files := map[string][]string{}
	resources := map[string]string{}
	for i := range cases {
		c := &cases[i]
		if c.id == "" {
			c.id = strings.Repeat("0", 38) + string("abcdef"[i/6]) + string("abcdef"[i%6])
		}
		files[c.id] = c.files
		if strings.HasPrefix(c.resource, "{") {
			c.resource = `{"id":"` + c.id + `",` + strings.TrimPrefix(c.resource, "{")
			c.resource = strings.Replace(c.resource, ",}", "}", 1)
		}
		resources[c.id] = c.resource
	}
	lookups, y2001 := 0, int16(2001)
	mapper := &searchLog{titleAwareMapper: titleAwareMapper{name: "TMDB",
		byT:  map[string]*models.VideoMetadata{"Lamps of Gullhaven": {VideoID: aiHit, Title: "Lamps of Gullhaven", Year: &y2001}},
		byID: map[string]*models.VideoMetadata{hint: {VideoID: hint, Title: "Brine Flats"}}}}
	enrich, e := enrichFixtureLookup(t, files, func(w http.ResponseWriter, id string) {
		lookups++
		switch b := resources[id]; b {
		case "":
			w.WriteHeader(http.StatusInternalServerError)
		case "404":
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = w.Write([]byte(b))
		}
	}, mapper)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ai := &fakeAI{title: "Lamps of Gullhaven"}
			e.aiResolver = &AIResolver{client: ai, pg: e.pg, maxCandidates: 3, timeout: 1 << 30}
			if c.noAI {
				e.aiResolver = nil
			}
			mapper.searched, lookups = nil, 0
			rows := enrich(c.id, c.hint) // fails on a resource in Error
			if len(rows) == 0 {
				t.Fatal("no row kept")
			}
			first := rows["series"]
			if _, ok := rows["series"]; !ok {
				first = rows[c.files[0]]
			}
			got := want{len(mapper.searched) > 0, len(ai.prompts), lookups, first}
			if got != c.want {
				t.Errorf("got %+v, want %+v (searched %q)", got, c.want, mapper.searched)
			}
			// What the AI named is a doubtful match.
			if judged := ai.judged.Load() > 0; judged != (c.want.ai > 0) {
				t.Errorf("judged %v after %d fallback calls", judged, c.want.ai)
			}
			if _, ok := rows["series"]; ok && len(ai.prompts) > 0 && !strings.Contains(ai.prompts[0], "Torrent path: Tern Island\n") {
				t.Errorf("the AI read %q, want the root folder", ai.prompts[0])
			}
		})
	}
}

// A pack logs one line per refusal, not one per file.
func TestEnrichRefusalLogsOnce(t *testing.T) {
	const (
		adultID   = "00000000000000000000000000000000000000fd"
		noSignsID = "00000000000000000000000000000000000000fe"
		privateID = "00000000000000000000000000000000000000ff"
	)
	enrich, e := enrichFixtureLookup(t, map[string][]string{
		adultID:   {"/Quiet Ferry 2001.mkv", "/Lamps of Gullhaven 2003.mkv", "/00 -XXX- 00.nfo"},
		noSignsID: {"/Harbour Shorts/Quiet Ferry.mkv", "/Harbour Shorts/Lamps of Gullhaven.mkv", "/Harbour Shorts/Brine Flats Walk.mkv"},
		privateID: {"/Quiet Ferry 2001.mkv", "/Lamps of Gullhaven 2003.mkv", "/Brine Flats Walk 2004.mkv"},
	}, func(w http.ResponseWriter, id string) {
		_, _ = w.Write([]byte(`{"id":"` + id + `","private":true}`))
	}, &countingMapper{})
	e.aiResolver = &AIResolver{client: &fakeAI{}, pg: e.pg}
	hook := logtest.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(log.LevelHooks{})
	for _, tc := range []struct {
		id, prefix, field string
		want              any
	}{
		{adultID, "no title search", "adult", true},
		{noSignsID, "no title search", "rows", 3},
		{privateID, "enrich: not a public torrent", "reason", "private"},
	} {
		hook.Reset()
		enrich(tc.id, "")
		var got []any
		for _, l := range hook.AllEntries() {
			if strings.HasPrefix(l.Message, tc.prefix) {
				got = append(got, l.Data[tc.field])
			}
		}
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%q lines with %s %v, want one with %v", tc.prefix, tc.field, got, tc.want)
		}
	}
}
