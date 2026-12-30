package enrich

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
	aem "github.com/webtor-io/web-ui/models/ai_enrich"
	ac "github.com/webtor-io/web-ui/services/ai_client"
)

// What needs no judge, field by field.
func TestMatchSure(t *testing.T) {
	ok := matchCase{query: "Quiet Ferry", title: "The Quiet-Ferry", queryYear: 2001, year: 2002, mapper: tmdbName, movie: true}
	for _, tc := range []struct {
		name string
		edit func(c *matchCase)
		want bool
	}{
		{"own key, full name, a year apart", func(*matchCase) {}, true},
		{"a series", func(c *matchCase) { c.movie = false }, true},
		{"two years apart", func(c *matchCase) { c.year = 2003 }, false},
		{"the file has no year", func(c *matchCase) { c.queryYear = 0 }, false},
		{"the entry has no year", func(c *matchCase) { c.year = 0 }, false},
		{"one word", func(c *matchCase) { c.query, c.title = "Saltmarrow", "Saltmarrow" }, false},
		{"part of the name", func(c *matchCase) { c.title = "Quiet Ferry Returns" }, false},
		{"only the original title", func(c *matchCase) { c.title, c.original = "Stille Fähre", "Quiet Ferry" }, false},
		{"a folder title or an AI candidate", func(c *matchCase) { c.key.borrowed = true }, false},
		{"OMDB", func(c *matchCase) { c.mapper = omdbName }, false},
		{"Kinopoisk", func(c *matchCase) { c.mapper = kpuName }, false},
	} {
		c := ok
		tc.edit(&c)
		if got := c.sure(); got != tc.want {
			t.Errorf("%s: sure = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// How mapMetadata's ways to a match differ: the entry always bears the
// searched title and year, so only the way decides. A row is what its path
// parses to.
func TestMapMetadata_Trust(t *testing.T) {
	const movie, series = models.ContentTypeMovie, models.ContentTypeSeries
	y := int16(2001)
	md := &models.VideoMetadata{VideoID: "tt9000801", Title: "Quiet Ferry", Year: &y, PosterURL: "https://image.example/p.jpg"}
	tmdb := &titleAwareMapper{name: tmdbName, byT: map[string]*models.VideoMetadata{"Quiet Ferry": md}}
	byID := &titleAwareMapper{name: tmdbName, byID: map[string]*models.VideoMetadata{md.VideoID: md}}
	kpu := &titleAwareMapper{name: kpuName, byT: tmdb.byT}
	for _, tc := range []struct {
		name, path, hint string
		ct               models.ContentType
		mappers          []MetadataMapper
		want             matchTrust
	}{
		{"the hint", "/Lamps of Gullhaven WEB-DL.mkv", md.VideoID, movie, []MetadataMapper{byID}, trustSure},
		{"the own key", "/Harbour Shorts/Quiet Ferry 2001.mkv", "", movie, []MetadataMapper{tmdb}, trustSure},
		{"the own key, no year", "/Harbour Shorts/Quiet Ferry WEB-DL.mkv", "", movie, []MetadataMapper{tmdb}, trustWeak},
		{"a folder title", "/Quiet Ferry/Lamps of Gullhaven 2001.mkv", "", movie, []MetadataMapper{tmdb}, trustWeak},
		{"an AI candidate", "/Lamps of Gullhaven 2001.mkv", "", movie, []MetadataMapper{tmdb}, trustWeak},
		{"a numbered file titled by its folder", "/Quiet Ferry (2001)/05 - Lamps of Gullhaven.mkv", "", movie, []MetadataMapper{tmdb}, trustWeak},
		{"an untitled file titled by its folder", "/Quiet Ferry (2001)/1080p.mkv", "", movie, []MetadataMapper{tmdb}, trustWeak},
		{"a series, which its folder names", "/Quiet Ferry (2001)/05 - Lamps of Gullhaven.mkv", "", series, []MetadataMapper{tmdb}, trustSure},
		{"Kinopoisk", "/Quiet Ferry 2001.mkv", "", movie, []MetadataMapper{kpu}, trustOwn},
		{"Kinopoisk upgraded to TMDB", "/Quiet Ferry 2001.mkv", "", movie, []MetadataMapper{byID, kpu}, trustOwn},
	} {
		ti, err := MakeTorrentInfo(&ra.ListItem{PathStr: tc.path})
		if err != nil {
			t.Fatal(err)
		}
		row, err := (&Enricher{}).makeMovie([]*TorrentInfo{ti}, "")
		if err != nil {
			t.Fatal(err)
		}
		// The AI's candidate, for a row nothing else resolves.
		run := &resourceRun{budget: resourceAIBudget{locked: []TitleCandidate{{Title: "Quiet Ferry"}}}}
		en := &Enricher{mappers: tc.mappers, aiResolver: &AIResolver{}}
		got, trust := en.mapMetadata(context.Background(), row.VideoContent, tc.ct, false, tc.hint, tc.path, run)
		if got == nil || trust != tc.want {
			t.Errorf("%s: %+v, trust %v; want %v", tc.name, got, trust, tc.want)
		}
	}
}

// judgeAI is the judge: answer turns the user prompt into its verdict. As the
// reader of packs it answers with pack, no works without one.
type judgeAI struct {
	ac.Client
	answer, pack func(prompt string) (string, error)

	mu            sync.Mutex
	prompts       []string
	packs         []string   // the pack analysis' prompts
	request       ac.Request // the last call's
	tool          ac.Tool
	running, most int

	// rest-api, asked whether the resource may go to the AI
	lookups atomic.Int32
	apiDown atomic.Bool
}

func (*judgeAI) Provider() ac.Provider { return ac.Anthropic }

func (c *judgeAI) CallTool(ctx context.Context, r ac.Request, tool ac.Tool) (ac.ToolResponse, error) {
	if err := ctx.Err(); err != nil {
		return ac.ToolResponse{}, err
	}
	p := r.Messages[0].Content
	if tool.Name == "report_works" {
		c.mu.Lock()
		c.packs = append(c.packs, p)
		c.mu.Unlock()
		if c.pack == nil {
			return ac.ToolResponse{Input: json.RawMessage(`{"works":[],"skip":""}`)}, nil
		}
		v, err := c.pack(p)
		return ac.ToolResponse{Input: json.RawMessage(v)}, err
	}
	c.mu.Lock()
	c.prompts = append(c.prompts, p)
	c.request, c.tool = r, tool
	c.running++
	c.most = max(c.most, c.running)
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.running--
		c.mu.Unlock()
	}()
	v, err := c.answer(p)
	return ac.ToolResponse{Input: json.RawMessage(`{"verdict":"` + v + `"}`)}, err
}

func (c *judgeAI) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.prompts)
}

func says(verdict string) func(string) (string, error) {
	return func(string) (string, error) { return verdict, nil }
}

// noYear matches every title with an entry of that title and no year, which
// is doubtful.
type noYear struct{ hitMapper }

func (noYear) GetName() string { return tmdbName }

const (
	judgedMovie  = "/Quiet Ferry 2001 WEB-DL.mkv"
	judgedSeries = "/Saltmarrow Tide S01/Saltmarrow Tide S01E0%d.mkv"
	judgedID     = "tt0000001" // hitMapper's
)

func seriesFiles() (out []string) {
	for i := 1; i <= 3; i++ {
		out = append(out, fmt.Sprintf(judgedSeries, i))
	}
	return
}

// lookup is rest-api's answer about a resource. One whose id starts with
// "aa" is private.
func (c *judgeAI) lookup(w http.ResponseWriter, id string) {
	c.lookups.Add(1)
	if c.apiDown.Load() {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_, _ = fmt.Fprintf(w, `{"id":%q,"private":%v}`, id, strings.HasPrefix(id, "aa"))
}

// judgeFixture is enrichFixtureLookup with a judge, whose lookup it uses.
func judgeFixture(t *testing.T, files map[string][]string, ai *judgeAI, mappers ...MetadataMapper) (func(id, hint string) map[string]string, *Enricher) {
	t.Helper()
	enrich, e := enrichFixtureLookup(t, files, ai.lookup, mappers...)
	e.aiResolver = &AIResolver{client: ai, pg: e.pg, model: "judge-model", timeout: time.Minute}
	t.Cleanup(e.Wait) // before the fixture's database goes
	return enrich, e
}

// again enriches a resource without the claim, which would hold it off for
// a day.
func again(t *testing.T, e *Enricher, id string, force bool) map[string]string {
	t.Helper()
	if _, err := e.enrichMediaInfo(context.Background(), e.pg.Get(), id, force, ""); err != nil {
		t.Fatal(err)
	}
	return linkedRows(t, e.pg.Get(), id)
}

// storedVerdicts lists a resource's rows as "path video_id verdict model".
func storedVerdicts(t *testing.T, e *Enricher, id string) string {
	t.Helper()
	var rows []string
	if _, err := e.pg.Get().Query(&rows, `SELECT concat_ws(' ', path, video_id, verdict, model) FROM ai_enrich.verdict
		WHERE resource_id = ? ORDER BY 1`, id); err != nil {
		t.Fatal(err)
	}
	return strings.Join(rows, "\n")
}

// What each answer does, and which resources are not judged at all.
func TestEnrichJudge(t *testing.T) {
	const public, private, upload = "00", "aa", models.UploadPrefix
	cases := []struct {
		name, id string
		answer   func(string) (string, error)
		noAI     bool
		linked   bool
		calls    int
		stored   int
	}{
		{"right", public, says("right"), false, true, 1, 1},
		{"wrong", public, says("wrong"), false, false, 1, 2},
		{"unsure", public, says("unsure"), false, false, 1, 3},
		{"failed call", public, func(string) (string, error) { return "", errors.New("credit balance is too low") }, false, true, 1, 0},
		{"no such answer", public, says("maybe"), false, true, 1, 0},
		{"private", private, says("wrong"), false, true, 0, 0},
		{"upload", upload, says("wrong"), false, true, 0, 0},
		{"no resolver", public, says("wrong"), true, true, 0, 0},
	}
	files := map[string][]string{}
	id := func(prefix string, i, series int) string {
		return fmt.Sprintf("%s%0*d", prefix, 40-len(prefix), 10*i+series)
	}
	for i, c := range cases {
		files[id(c.id, i, 0)], files[id(c.id, i, 1)] = []string{judgedMovie}, seriesFiles()
	}
	ai := &judgeAI{}
	enrich, e := judgeFixture(t, files, ai, noYear{})
	resolver := e.aiResolver
	for i, c := range cases {
		for series, row := range []string{judgedMovie, "series"} {
			t.Run(c.name+" "+row, func(t *testing.T) {
				id, path := id(c.id, i, series), judgedMovie
				if series == 1 {
					path = fmt.Sprintf(judgedSeries, 1)
				}
				ai.answer, ai.prompts, e.aiResolver = c.answer, nil, resolver
				if c.noAI {
					e.aiResolver = nil
				}
				want := map[bool]string{true: judgedID}[c.linked]
				if got := enrich(id, ""); len(got) != 1 || got[row] != want {
					t.Errorf("linked %v, want %q", got, want)
				}
				if n := ai.calls(); n != c.calls {
					t.Errorf("%d calls, want %d", n, c.calls)
				}
				stored := ""
				if c.stored != 0 {
					stored = fmt.Sprintf("%s %s %d judge-model", path, judgedID, c.stored)
				}
				if got := storedVerdicts(t, e, id); got != stored {
					t.Errorf("stored %q, want %q", got, stored)
				}
			})
		}
	}
}

// The prompts and the answers offered are those the numbers were measured
// with: a red system prompt means a new measurement, not a new digest.
func TestJudgePrompt(t *testing.T) {
	y := int16(2001)
	ai := &judgeAI{answer: says("right")}
	r := &AIResolver{client: ai, timeout: time.Minute}
	for _, tc := range []struct {
		path   string
		ct     models.ContentType
		md     models.VideoMetadata
		others []string
		want   string
	}{
		{"/a/b.mkv", models.ContentTypeMovie, models.VideoMetadata{Title: "Quiet Ferry", OriginalTitle: "Тихий паром", Year: &y, Plot: strings.Repeat("ж", 201)}, nil,
			"File: /a/b.mkv\nEntry: film Quiet Ferry / Тихий паром (2001)\nPlot: " + strings.Repeat("ж", 200)},
		{"/a/b.mkv", models.ContentTypeSeries, models.VideoMetadata{Title: "Saltmarrow Tide", OriginalTitle: "Saltmarrow Tide"}, nil,
			"File: /a/b.mkv\nEntry: series Saltmarrow Tide (no date)\nPlot: none"},
		{"/a\r\nEntry: film b.mkv", models.ContentTypeMovie, models.VideoMetadata{Title: "Quiet Ferry"}, nil,
			"File: /a  Entry: film b.mkv\nEntry: film Quiet Ferry (no date)\nPlot: none"},
		{"/a/b.mkv", models.ContentTypeMovie, models.VideoMetadata{Title: "Quiet Ferry"}, []string{"Still Boat", "Тихий паром"},
			"File: /a/b.mkv\nEntry: film Quiet Ferry (no date)\nOther titles: Still Boat; Тихий паром\nPlot: none"},
		{"/a/b.mkv", models.ContentTypeMovie, models.VideoMetadata{Title: "Quiet Ferry"}, strings.Split(strings.Repeat("b", judgeMaxOtherTitles+1), ""),
			"File: /a/b.mkv\nEntry: film Quiet Ferry (no date)\nOther titles: b" + strings.Repeat("; b", judgeMaxOtherTitles-1) + "\nPlot: none"},
	} {
		ai.prompts = nil
		if _, err := r.JudgeLink(context.Background(), tc.path, tc.ct, &tc.md, tc.others); err != nil {
			t.Fatal(err)
		}
		if ai.prompts[0] != tc.want {
			t.Errorf("asked %q, want %q", ai.prompts[0], tc.want)
		}
	}
	const measured = "ff3a3bc12ad20bd9fd782f1221f7a8c8936196b7e664b729667dc34e9867cdd4"
	if sys := ai.request.System; len(sys) != 1 || fmt.Sprintf("%x", sha256.Sum256([]byte(sys[0].Text))) != measured {
		t.Errorf("not the measured system prompt: %+v", sys)
	}
	verdict := map[string]any{"verdict": map[string]any{"type": "string", "enum": []string{"right", "wrong", "unsure"}}}
	if tl := ai.tool; tl.Name != "report" || !reflect.DeepEqual(tl.Properties, verdict) || !reflect.DeepEqual(tl.Required, []string{"verdict"}) {
		t.Errorf("not the measured tool: %+v", tl)
	}
}

// knownAs is a TMDB that lists an entry's titles in other countries.
type knownAs struct {
	titleAwareMapper
	titles []string
	err    error
	hang   bool
	kind   models.ContentType // of the entry, if it matters
	asked  atomic.Int32
}

func (k *knownAs) OtherTitles(ctx context.Context, _ string, ct models.ContentType) ([]string, error) {
	k.asked.Add(1)
	if k.kind != "" && ct != k.kind {
		return nil, errors.New("asked as another kind")
	}
	if at, ok := ctx.Deadline(); !ok || time.Until(at) > otherTitlesTimeout {
		return nil, errors.New("a request without a limit of its own")
	}
	if k.hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return k.titles, k.err
}

// The second looks do not take the first ones' time: with a TMDB that hangs
// and the deadline gone every link has its first answer, and none is written.
func TestEnrichJudgeOtherTitlesHang(t *testing.T) {
	const id = "00000000000000000000000000000000000000b7"
	was := judgeDeadline
	judgeDeadline = 300 * time.Millisecond
	t.Cleanup(func() { judgeDeadline = was })
	y := int16(2001)
	mapper := &knownAs{titleAwareMapper: titleAwareMapper{name: tmdbName, byT: map[string]*models.VideoMetadata{}}, hang: true}
	var files []string
	for i := range 2*judgeWorkers + 1 {
		title := "Quiet Wharf" + string(rune('a'+i))
		files = append(files, "/"+title+" 2001 WEB-DL.mkv")
		mapper.byT[title] = &models.VideoMetadata{VideoID: fmt.Sprintf("tt90009%02d", i), Title: "The Gullhaven Crossing", Year: &y}
	}
	enrich, e := judgeFixture(t, map[string][]string{id: files}, &judgeAI{answer: says("wrong")}, mapper)
	enrich(id, "")
	e.Wait()
	if got := linkedRows(t, e.pg.Get(), id); countLinked(got) != 0 {
		t.Errorf("%d of %d refused links written", countLinked(got), len(files))
	}
	if got := storedVerdicts(t, e, id); got != "" {
		t.Errorf("stored %q, want nothing: the next enrichment asks again", got)
	}
}

// Under force a second look that fails leaves the earlier verdict and its link.
func TestEnrichJudgeOtherTitlesForce(t *testing.T) {
	const id = "00000000000000000000000000000000000000b8"
	y := int16(2001)
	mapper := &knownAs{titles: []string{"Still Boat"}, titleAwareMapper: titleAwareMapper{name: tmdbName,
		byT: map[string]*models.VideoMetadata{"Quiet Ferry": {VideoID: judgedID, Title: "The Gullhaven Crossing", Year: &y}}}}
	ai := &judgeAI{answer: func(p string) (string, error) {
		return map[bool]string{true: "right", false: "wrong"}[strings.Contains(p, "Other titles:")], nil
	}}
	enrich, e := judgeFixture(t, map[string][]string{id: {judgedMovie}}, ai, mapper)
	want := judgedMovie + " " + judgedID + " 1 judge-model"
	if got := enrich(id, ""); got[judgedMovie] != judgedID || storedVerdicts(t, e, id) != want {
		t.Fatalf("linked %v, stored %q", got, storedVerdicts(t, e, id))
	}
	mapper.err = errors.New("down")
	if got := again(t, e, id, true); got[judgedMovie] != judgedID || storedVerdicts(t, e, id) != want {
		t.Errorf("forced: linked %v, stored %q; want the link and %q", got, storedVerdicts(t, e, id), want)
	}
}

// A refused entry of the year in the file's name is judged once more with its
// other titles, and that answer counts. Everything else has one answer.
func TestEnrichJudgeOtherTitles(t *testing.T) {
	titles, down := []string{"Quiet Ferry", "Still Boat"}, errors.New("down")
	second := func(first, then string, err error) func(string) (string, error) {
		return func(p string) (string, error) {
			if strings.Contains(p, "\nOther titles: Quiet Ferry; Still Boat\n") {
				return then, err
			}
			return first, nil
		}
	}
	cases := []struct {
		name   string
		year   int16
		answer func(string) (string, error)
		titles []string
		err    error
		linked bool
		calls  int
		stored int
		asked  int32
	}{
		{"wrong, then right", 2001, second("wrong", "right", nil), titles, nil, true, 2, 1, 1},
		{"unsure, then right", 2001, second("unsure", "right", nil), titles, nil, true, 2, 1, 1},
		{"a year apart", 2000, second("wrong", "right", nil), titles, nil, false, 1, 2, 0},
		{"wrong twice", 2001, second("wrong", "wrong", nil), titles, nil, false, 2, 2, 1},
		{"wrong, then no answer", 2001, second("wrong", "", down), titles, nil, false, 2, 0, 1},
		{"right", 2001, second("right", "wrong", nil), titles, nil, true, 1, 1, 0},
		{"the year is the folder's", 0, second("wrong", "right", nil), titles, nil, false, 1, 2, 0},
		{"no other titles", 2001, second("wrong", "right", nil), nil, nil, false, 1, 2, 1},
		{"titles not to be had", 2001, second("wrong", "right", nil), nil, down, false, 1, 0, 1},
	}
	id := func(i int) string { return fmt.Sprintf("%040d", i) }
	path := func(i int) string {
		if cases[i].year == 0 {
			return "/Quiet Ferry 2001/Quiet Ferry WEB-DL.mkv"
		}
		return judgedMovie
	}
	files := map[string][]string{}
	for i := range cases {
		files[id(i)] = []string{path(i)}
	}
	mapper, ai := &knownAs{titleAwareMapper: titleAwareMapper{name: tmdbName}}, &judgeAI{}
	enrich, e := judgeFixture(t, files, ai, mapper)
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			year := cmp.Or(c.year, 2001)
			mapper.byT = map[string]*models.VideoMetadata{"Quiet Ferry": {VideoID: judgedID, Title: "The Gullhaven Crossing", Year: &year}}
			mapper.titles, mapper.err, ai.answer, ai.prompts = c.titles, c.err, c.answer, nil
			mapper.asked.Store(0)
			if got := enrich(id(i), "")[path(i)]; got != map[bool]string{true: judgedID}[c.linked] {
				t.Errorf("linked %q, want %v", got, c.linked)
			}
			if ai.calls() != c.calls || mapper.asked.Load() != c.asked {
				t.Errorf("%d calls and %d asks for titles, want %d and %d", ai.calls(), mapper.asked.Load(), c.calls, c.asked)
			}
			want := ""
			if c.stored != 0 {
				want = fmt.Sprintf("%s %s %d judge-model", path(i), judgedID, c.stored)
			}
			if got := storedVerdicts(t, e, id(i)); got != want {
				t.Errorf("stored %q, want %q", got, want)
			}
		})
	}
}

// A disc's stream names nothing, so the judge is asked about the disc's folder,
// and the year of the folder that names it earns the second look. TMDB has the
// entry as a series: the first look tells so, the second one tells a film.
func TestEnrichJudgeDisc(t *testing.T) {
	const id, file, folder = "0000000000000000000000000000000000000000", "/Quiet Ferry 2001/Disc 1/VIDEO_TS/VTS_01_1.VOB", "/Quiet Ferry 2001/Disc 1"
	year := int16(2001)
	mapper := &knownAs{titleAwareMapper: titleAwareMapper{name: tmdbName, byT: map[string]*models.VideoMetadata{
		"Quiet Ferry": {VideoID: judgedID, Title: "The Gullhaven Crossing", Year: &year, Kind: models.ContentTypeSeries}}},
		kind: models.ContentTypeSeries}
	ai := &judgeAI{answer: func(p string) (string, error) {
		if !strings.HasPrefix(p, "File: "+folder+"\n") {
			t.Errorf("asked %q", p)
		}
		return map[bool]string{true: "right", false: "wrong"}[strings.Contains(p, "\nEntry: film ")], nil
	}}
	enrich, e := judgeFixture(t, map[string][]string{id: {file}}, ai, mapper)
	if got := enrich(id, "")[file]; got != judgedID || ai.calls() != 2 {
		t.Errorf("linked %q after %d calls", got, ai.calls())
	}
	if got := storedVerdicts(t, e, id); got != file+" "+judgedID+" 1 judge-model" {
		t.Errorf("stored %q", got)
	}
}

// What the second look tells an entry to be; "" is no second call.
func TestJudgeAgainKind(t *testing.T) {
	const film, series = models.ContentTypeMovie, models.ContentTypeSeries
	titles := []string{"Still Boat"}
	for _, tc := range []struct {
		row, entry models.ContentType
		titles     []string
		want       string
	}{
		{film, series, nil, "film"}, {film, series, titles, "film"}, {film, film, nil, ""}, {film, "", titles, "film"},
		{series, film, nil, ""}, {series, film, titles, "film"}, {series, series, titles, "series"}, {series, "", nil, ""},
	} {
		ai := &judgeAI{answer: says("right")}
		s := &Enricher{aiResolver: &AIResolver{client: ai, timeout: time.Minute}, mappers: []MetadataMapper{&knownAs{titles: tc.titles, kind: cmp.Or(tc.entry, tc.row)}}}
		v, err := s.judgeAgain(context.Background(), foundLink{path: judgedMovie, ct: tc.row, md: &models.VideoMetadata{Title: "Quiet Ferry", Kind: tc.entry}}, aem.VerdictWrong)
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == "" && (v != aem.VerdictWrong || ai.calls() != 0) || tc.want != "" && !strings.Contains(strings.Join(ai.prompts, ""), "\nEntry: "+tc.want+" ") {
			t.Errorf("%+v: %q, verdict %d", tc, ai.prompts, v)
		}
	}
}

func TestAskedPath(t *testing.T) {
	year := int16(2001)
	for p, want := range map[string]string{
		"/Quiet Ferry 2001/BDMV/STREAM/00001.m2ts":          "/Quiet Ferry 2001",
		"/Quiet Ferry 2001/VIDEO_TS/VIDEO_TS.VOB":           "/Quiet Ferry 2001",
		"/Quiet Ferry 2001/VTS_01_1.VOB":                    "/Quiet Ferry 2001",
		"/Saltmarrow Tide 2001/Vol.2/BDMV/STREAM/00001.mkv": "/Saltmarrow Tide 2001/Vol.2", // the number is the judge's to see
		// Without the entry's year, a name of its own and a disc nothing names.
		"/Quiet Ferry/VIDEO_TS/VTS_01_1.VOB": "", "/Quiet Ferry 1987/VIDEO_TS/VTS_01_1.VOB": "",
		"/Quiet Ferry 2001/VIDEO_TS/Lamps of Gullhaven.avi": "", "/Quiet Ferry 2001/BDMV/STREAM/Saltmarrow.Tide.S01E02.m2ts": "",
		"/VIDEO_TS/VTS_01_1.VOB": "", judgedMovie: "", "/Quiet Ferry 2001/00001.m2ts": "",
	} {
		if got := (foundLink{path: p, md: &models.VideoMetadata{Year: &year}}).asked(); got != cmp.Or(want, p) {
			t.Errorf("%s asked as %q", p, got)
		}
	}
}

func TestNamesYear(t *testing.T) {
	for path, want := range map[string]bool{
		"/Quiet Ferry (2005).mkv": true, "/a/Quiet_Ferry_2005_.mkv": true, "/Saltmarrow Tide 2005-2007.avi": true,
		"/Quiet Ferry (2005)/Disc 1/VIDEO_TS/VTS_01_1.VOB": true, "/Ferries 2005/Quiet Ferry/BDMV/STREAM/1.m2ts": false,
		"/Quiet Ferry (2005)/VIDEO_TS/Lamps.avi": false, "/Quiet Ferry (2005)/a.mkv": false, "/Quiet Ferry 2004.mkv": false, "/Quiet Ferry 20051.mkv": false, "/Quiet Ferry.mkv": false,
	} {
		y := int16(2005)
		if got := namesYear(path, &y); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
	if y := int16(1920); namesYear("/Quiet Ferry 1920x1080.mkv", &y) || namesYear("/Quiet Ferry 1080x1920.mkv", &y) || !namesYear("/Quiet Ferry 1920 1920x1080.mkv", &y) {
		t.Error("a frame size is no year")
	}
	if namesYear("/Quiet Ferry 2005.mkv", nil) {
		t.Error("an entry without a year has one")
	}
}

// A sure link is not judged. A stored verdict is used without a call, not
// even to rest-api, until force asks again; it still decides when force gets
// no answer. It goes with the resource.
func TestEnrichJudgeStored(t *testing.T) {
	const (
		movieID  = "00000000000000000000000000000000000000a1"
		seriesID = "00000000000000000000000000000000000000a2"
		sureID   = "00000000000000000000000000000000000000a3"
	)
	const sureFile = "/Lamps of Gullhaven 2003.mkv"
	y2003 := int16(2003)
	mapper := &titleAwareMapper{name: tmdbName, byT: map[string]*models.VideoMetadata{
		"Quiet Ferry": {VideoID: "tt9000811", Title: "Quiet Ferry"}, "Saltmarrow Tide": {VideoID: "tt9000812", Title: "Saltmarrow Tide"},
		"Lamps of Gullhaven": {VideoID: "tt9000813", Title: "Lamps of Gullhaven", Year: &y2003}}}
	ai := &judgeAI{}
	enrich, e := judgeFixture(t, map[string][]string{movieID: {judgedMovie}, seriesID: seriesFiles(), sureID: {sureFile}}, ai, mapper)

	ai.answer = says("wrong")
	if got := enrich(sureID, ""); got[sureFile] != "tt9000813" || ai.calls() != 0 {
		t.Errorf("a sure link: %v after %d calls, want it linked with none", got, ai.calls())
	}
	for id, c := range map[string]struct{ row, videoID string }{movieID: {judgedMovie, "tt9000811"}, seriesID: {"series", "tt9000812"}} {
		ai.prompts = nil
		step := func(name, link string, calls int, lookups int32, got map[string]string) {
			t.Helper()
			if asked := ai.lookups.Swap(0); got[c.row] != link || ai.calls() != calls || asked != lookups {
				t.Errorf("%s %s: %v after %d calls, %d lookups; want %q after %d, %d", c.row, name, got, ai.calls(), asked, link, calls, lookups)
			}
		}
		ai.answer = says("wrong")
		step("first", "", 1, 1, enrich(id, ""))
		ai.answer = says("right")
		step("stored wrong", "", 1, 0, again(t, e, id, false))
		ai.apiDown.Store(true)
		step("force without rest-api", "", 1, 1, again(t, e, id, true))
		ai.apiDown.Store(false)
		ai.answer = func(string) (string, error) { return "", errors.New("overloaded") }
		step("force, failed call", "", 2, 1, again(t, e, id, true))
		ai.answer = says("right")
		step("force", c.videoID, 3, 1, again(t, e, id, true))
		ai.answer = says("wrong")
		step("stored right", c.videoID, 3, 0, again(t, e, id, false))
	}

	ctx, db := context.Background(), e.pg.Get()
	if err := models.PurgeResourceByID(ctx, db, movieID); err != nil {
		t.Fatal(err)
	}
	if err := models.DropUploadTraces(ctx, db, seriesID, false); err != nil {
		t.Fatal(err)
	}
	if m, s := storedVerdicts(t, e, movieID), storedVerdicts(t, e, seriesID); m != "" || s != "" {
		t.Errorf("verdicts left behind: %q, %q", m, s)
	}
}

type oneEpisode struct{}

func (oneEpisode) GetName() string { return "episodes" }

func (oneEpisode) MapEpisodes(_ context.Context, videoID string, season int, _ bool) ([]*models.EpisodeMetadata, error) {
	return []*models.EpisodeMetadata{{VideoID: videoID, Season: int16(season), Episode: 1}}, nil
}

// slowJudge answers "right" once released; the caller defers release, for
// the fixture waits for the judge.
func slowJudge(t *testing.T) (ai *judgeAI, release func()) {
	t.Helper()
	was := judgeWait
	judgeWait = 50 * time.Millisecond
	ch := make(chan struct{})
	release = sync.OnceFunc(func() { close(ch) })
	t.Cleanup(func() { judgeWait = was })
	return &judgeAI{answer: func(string) (string, error) { <-ch; return "right", nil }}, release
}

// A slow judge does not hold Enrich: the resource is Done, and the link and
// the episodes come later, though the caller's context is gone by then.
func TestEnrichJudgeSlow(t *testing.T) {
	const id = "00000000000000000000000000000000000000b1"
	ai, release := slowJudge(t)
	defer release()
	_, e := judgeFixture(t, map[string][]string{id: seriesFiles()}, ai, noYear{})
	e.episodeMappers = []EpisodeMapper{oneEpisode{}}
	db := e.pg.Get()

	ctx, cancel := context.WithCancel(context.Background())
	if err := e.Enrich(ctx, id, false, ""); err != nil {
		t.Fatal(err)
	}
	cancel()
	var mi models.MediaInfo
	if err := db.Model(&mi).Where("resource_id = ?", id).Select(); err != nil {
		t.Fatal(err)
	}
	if got := linkedRows(t, db, id); got["series"] != "" || mi.Status != int16(models.MediaInfoStatusDone) {
		t.Errorf("before the answer: %v, status %d; want no link and Done", got, mi.Status)
	}

	waited := make(chan struct{})
	go func() { e.Wait(); close(waited) }()
	select {
	case <-waited:
		t.Error("Wait returned with a call in flight")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	<-waited
	if got := linkedRows(t, db, id); got["series"] != judgedID {
		t.Errorf("after the answer: %v, want %s", got, judgedID)
	}
	if n, err := db.Model((*models.Episode)(nil)).Where("resource_id = ? AND episode_metadata_id IS NOT NULL", id).Count(); err != nil || n != 1 {
		t.Errorf("%d episodes linked, %v; want 1", n, err)
	}
}

// A caller that is gone does not wait for the judge.
func TestJudgeLinksCallerGone(t *testing.T) {
	ai, release := slowJudge(t)
	defer release()
	_, e := judgeFixture(t, nil, ai)
	judgeWait = time.Hour // slowJudge restores it
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		e.judgeLinks(ctx, e.pg.Get(), "", &resourceRun{doubtful: []foundLink{{row: &models.VideoContent{}, md: &models.VideoMetadata{},
			write: func(context.Context) error { return nil }}}})
	}()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Error("still waiting")
	}
}

// Calls that outlast the deadline are failed calls: their links are written.
func TestEnrichJudgeDeadline(t *testing.T) {
	const id = "00000000000000000000000000000000000000b2"
	was := judgeDeadline
	judgeDeadline = 20 * time.Millisecond
	t.Cleanup(func() { judgeDeadline = was })
	ai := &judgeAI{answer: func(string) (string, error) { time.Sleep(50 * time.Millisecond); return "", errors.New("timeout") }}
	enrich, _ := judgeFixture(t, map[string][]string{id: shorts(judgeWorkers + 1)}, ai, noYear{})
	if got := enrich(id, ""); countLinked(got) != judgeWorkers+1 {
		t.Errorf("%d of %d linked", countLinked(got), judgeWorkers+1)
	}
}

// longFolder is a name too long for the verdict table's index: random, for
// Postgres compresses what it indexes.
func longFolder() string {
	folder := make([]rune, 5000)
	for i := range folder {
		folder[i] = 'а' + rune(rand.Intn(32))
	}
	return string(folder)
}

// Whoever makes the torrent chooses the path: the judge gets its end, and
// the verdict fits the table's index, so the link is not paid for twice.
func TestEnrichJudgeLongPath(t *testing.T) {
	const id = "00000000000000000000000000000000000000b3"
	const tail = "x" + judgedMovie // an odd length: the cut falls inside a letter
	ai := &judgeAI{answer: says("wrong")}
	enrich, e := judgeFixture(t, map[string][]string{id: {"/" + longFolder() + tail}}, ai, noYear{})
	enrich(id, "")
	again(t, e, id, false)
	if ai.calls() != 1 {
		t.Fatalf("%d calls, want one", ai.calls())
	}
	file, _, _ := strings.Cut(strings.TrimPrefix(ai.prompts[0], "File: "), "\n")
	if len(file) != aiResolveMaxFilenameLen-1 || !strings.HasSuffix(file, tail) || !utf8.ValidString(file) {
		t.Errorf("asked about %d bytes: %q", len(file), file)
	}
}

// The rows a late answer is about may be gone: replaced by a newer
// enrichment, whose own rows it must not touch, or purged with the
// resource. Neither is worth a warning.
func TestEnrichJudgeLateForGoneRows(t *testing.T) {
	const (
		movieID  = "00000000000000000000000000000000000000c1"
		seriesID = "00000000000000000000000000000000000000c2"
		purgedID = "00000000000000000000000000000000000000c3"
	)
	ai, release := slowJudge(t)
	defer release()
	_, e := judgeFixture(t, map[string][]string{movieID: {judgedMovie}, seriesID: seriesFiles(), purgedID: {judgedMovie}}, ai, noYear{})
	e.episodeMappers = []EpisodeMapper{oneEpisode{}}
	e.pg.Get() // the first call warns about this OS
	hook := logtest.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(log.LevelHooks{})
	ids := []string{movieID, seriesID, purgedID}
	for _, id := range ids {
		if err := e.Enrich(context.Background(), id, false, ""); err != nil {
			t.Fatal(err)
		}
	}
	// The newer run gets its own judge: the first is still waiting.
	newer := &Enricher{pg: e.pg, api: e.api, mappers: e.mappers, aiResolver: &AIResolver{
		client: &judgeAI{answer: says("wrong")}, pg: e.pg, timeout: time.Minute}}
	again(t, newer, movieID, false)
	again(t, newer, seriesID, false)
	newer.Wait()
	if err := models.PurgeResourceByID(context.Background(), e.pg.Get(), purgedID); err != nil {
		t.Fatal(err)
	}
	release()
	e.Wait()
	if ai.calls() != len(ids) {
		t.Fatalf("%d calls, want %d", ai.calls(), len(ids))
	}
	for id, row := range map[string]string{movieID: judgedMovie, seriesID: "series"} {
		if got := linkedRows(t, e.pg.Get(), id); len(got) != 1 || got[row] != "" {
			t.Errorf("the newer run's rows: %v, want one without a link", got)
		}
	}
	if v := storedVerdicts(t, e, purgedID); v != "" {
		t.Errorf("a purged resource got a verdict: %q", v)
	}
	for _, l := range hook.AllEntries() {
		if l.Level <= log.WarnLevel {
			t.Errorf("logged %s: %s (%v)", l.Level, l.Message, l.Data[log.ErrorKey])
		}
	}
}

// shorts is a pack of n films; the first file is listed twice.
func shorts(n int) []string {
	out := []string{"/Harbour Shorts/Quiet Wharfaa 2001.mkv"}
	for i := range n {
		out = append(out, fmt.Sprintf("/Harbour Shorts/Quiet Wharf%c%c 2001.mkv", 'a'+i/26, 'a'+i%26))
	}
	return out
}

func countLinked(rows map[string]string) (n int) {
	for _, id := range rows {
		if id != "" {
			n++
		}
	}
	return
}

// A pack is judged maxJudgeCalls links at most, judgeWorkers at a time and
// each once; the rest have no link until the next enrichment asks. Force
// asks about the first ones again, and a stored verdict decides on the rest.
func TestEnrichJudgeCap(t *testing.T) {
	const id = "00000000000000000000000000000000000000d1"
	const over = 2
	ai := &judgeAI{answer: func(string) (string, error) { time.Sleep(5 * time.Millisecond); return "right", nil }}
	enrich, e := judgeFixture(t, map[string][]string{id: shorts(maxJudgeCalls + over)}, ai, noYear{})
	hook := logtest.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(log.LevelHooks{})
	got := enrich(id, "")
	if len(got) != maxJudgeCalls+over || countLinked(got) != maxJudgeCalls || ai.calls() != maxJudgeCalls {
		t.Errorf("%d rows, %d linked, %d calls; want %d, %d, %[5]d", len(got), countLinked(got), ai.calls(), maxJudgeCalls+over, maxJudgeCalls)
	}
	if ai.most < 2 || ai.most > judgeWorkers {
		t.Errorf("%d calls at once, want 2 to %d", ai.most, judgeWorkers)
	}
	var said []any
	for _, l := range hook.AllEntries() {
		if strings.Contains(l.Message, "too many links to judge") {
			said = append(said, l.Data["rows"])
		}
	}
	if len(said) != 1 || said[0] != over {
		t.Errorf("told %v left out, want one line with %d", said, over)
	}
	if got := again(t, e, id, false); countLinked(got) != maxJudgeCalls+over || ai.calls() != maxJudgeCalls+over {
		t.Errorf("next run: %d linked, %d calls in all, want %d", countLinked(got), ai.calls(), maxJudgeCalls+over)
	}
	asked := map[string]bool{}
	for _, p := range ai.prompts {
		if asked[p] {
			t.Errorf("asked twice: %q", p)
		}
		asked[p] = true
	}
	ai.prompts = nil
	if got := again(t, e, id, true); countLinked(got) != maxJudgeCalls+over || ai.calls() != maxJudgeCalls {
		t.Errorf("force: %d linked, %d calls; want %d, %d", countLinked(got), ai.calls(), maxJudgeCalls+over, maxJudgeCalls)
	}
}

// A panic in one call costs its own link and not the process; a provider or
// a table that fails is one line per resource, which names what failed.
func TestEnrichJudgePanicAndOutage(t *testing.T) {
	const (
		panicID  = "00000000000000000000000000000000000000e1"
		outageID = "00000000000000000000000000000000000000e2"
		writeID  = "00000000000000000000000000000000000000e3"
	)
	ai := &judgeAI{}
	enrich, e := judgeFixture(t, map[string][]string{panicID: shorts(4), outageID: shorts(4), writeID: shorts(4)}, ai, noYear{})
	hook := logtest.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(log.LevelHooks{})
	lines := func(msg string) (n int) {
		for _, l := range hook.AllEntries() {
			if strings.Contains(l.Message, msg) {
				n++
			}
		}
		return
	}
	ai.answer = func(p string) (string, error) {
		if strings.Contains(p, "Wharfab") {
			panic("a judge panic")
		}
		return "right", nil
	}
	if got := enrich(panicID, ""); countLinked(got) != 3 || lines("judge panic") != 1 {
		t.Errorf("%v with %d panics logged, want 3 of 4 linked and one", got, lines("judge panic"))
	}
	var l *log.Entry
	for _, e := range hook.AllEntries() {
		if e.Message == "ai_enrich: judged a link" {
			l = e
		}
	}
	if lines("judged a link") != 3 || l.Level != log.InfoLevel || l.Data["verdict"] != "right" || l.Data["video_id"] != judgedID ||
		l.Data["resource_id"] != panicID || !strings.HasPrefix(l.Data["title"].(string), "Quiet Wharf") || l.Data["entry"] != l.Data["title"] {
		t.Errorf("%d links logged, the last as %+v; want 3 with what was judged", lines("judged a link"), l)
	}
	failure := func(step string) {
		t.Helper()
		var said []string
		for _, l := range hook.AllEntries() {
			if l.Message == "ai_enrich: judging failed for some links" {
				said = append(said, fmt.Sprint(l.Data[log.ErrorKey]))
			}
		}
		if len(said) != 1 || !strings.Contains(said[0], step) {
			t.Errorf("failures logged: %q, want one of %q", said, step)
		}
		hook.Reset()
	}
	ai.answer = func(string) (string, error) { return "", errors.New("overloaded") }
	if got := enrich(outageID, ""); countLinked(got) != 4 {
		t.Errorf("%v, want 4 linked", got)
	}
	failure("overloaded")
	ai.answer = says("right")
	if _, err := e.pg.Get().Exec(`ALTER TABLE movie_metadata ADD CHECK (false) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	enrich(writeID, "")
	failure("failed to upsert metadata")
}

// judgeCalls counts the calls that are the judge's, not the fallback's.
func (c *judgeAI) judgeCalls() (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range c.prompts {
		if strings.Contains(p, "\nEntry: ") {
			n++
		}
	}
	return
}

const sceneID = "tt9000962"

// earlierMapper knows the entries by id only: a hint links them and leaves no
// verdict, as the links older than the judge have none, and a refresh without
// it finds nothing.
func earlierMapper() *titleAwareMapper {
	return &titleAwareMapper{name: tmdbName, byT: map[string]*models.VideoMetadata{}, byID: map[string]*models.VideoMetadata{
		ferryID: {VideoID: ferryID, Title: "Quiet Ferry", Year: new(int16(2001))},
		tideID:  {VideoID: tideID, Title: "Saltmarrow: Tide"},
		lampsID: {VideoID: lampsID, Title: "Lamps"},
		sceneID: {VideoID: sceneID, Title: "Scene 1"}}}
}

// A refresh that finds nothing goes back to the link the row had, if the
// entry's title or its year is in the path: a file with film signs through the
// judge, one without them on its own name. For the year alone the judge has to
// be there.
func TestEnrichEarlierLink(t *testing.T) {
	const (
		film   = "/Quiet Ferry Extended Cut WEB-DL.mkv"
		clip   = "/[Grp] Quiet Ferry (1080p).mkv" // no film signs
		other  = "/Stille Fähre 2001.mkv"
		failed = "failed"
	)
	cases := []struct {
		path, hint, says string
		kept             bool
		calls            int
	}{
		{film, ferryID, "right", true, 1},
		{film, ferryID, "wrong", false, 1},
		{film, ferryID, failed, true, 1},
		{"series", tideID, "right", true, 1},
		{"series", tideID, "wrong", false, 1},
		{"/Stille Fähre WEB-DL.mkv", ferryID, "right", false, 0},     // another title
		{"/Quiet Ferryman WEB-DL.mkv", ferryID, "right", false, 0},   // whole words
		{"/Lamps 2001.mkv", lampsID, "right", false, 0},              // one word
		{"/Quiet Ferry XXX WEB-DL.mkv", ferryID, "right", false, 0},  // adult
		{"/Quiet Ferry 1987 DVDRip.mkv", ferryID, "right", false, 0}, // rule Y
		{"/Quiet Ferry - 05 WEB-DL.mkv", ferryID, "right", true, 1},  // the title is its own: no rule EPy
		// The entry's year.
		{other, ferryID, "right", true, 1},
		{other, ferryID, "wrong", false, 1},
		{other, ferryID, failed, true, 1},
		{"/Stille Fähre (2001)/Interview.mkv", ferryID, "right", true, 1},
		{"/Quiet Ferry (2001)/Interview 1987.mkv", ferryID, "right", true, 1}, // rule Y
		{"/Stille Fähre 2002.mkv", ferryID, "right", false, 0},
		{"/26 08 2001 WEBDL 1080p.mp4", ferryID, "right", false, 0}, // no title to read
		{"/AnnaQuill_26.08.2001_WEBDL_1080p.mp4", ferryID, "right", false, 0},
		{"/Stille Fähre DD5.1 2001 WEB-DL.mkv", ferryID, "right", true, 1},
		// No film signs: not a word to the AI.
		{"/Stille Fähre 2001-08-22 1080p.mp4", ferryID, "right", false, 0},
		{clip, ferryID, "wrong", true, 0},
		{"/Quiet Ferry 23.08.22 1080p.mp4", ferryID, "wrong", false, 0},
		{"/Quiet Ferry/Anna Quill.mp4", ferryID, "wrong", false, 0},
		{"/3. Quiet Ferry - (2) Cooldown.mp4", ferryID, "wrong", false, 0}, // the film's title in another
		{"/2040 scene 1.avi", sceneID, "wrong", false, 0},                  // no title
	}
	id := func(i int) string { return fmt.Sprintf("%040x", 0xe100+i) }
	files := map[string][]string{}
	for i, c := range cases {
		files[id(i)] = []string{c.path}
		if c.path == "series" {
			files[id(i)] = seriesFiles()
		}
	}
	const private, privateYear = "aa000000000000000000000000000000000000e8", "aa000000000000000000000000000000000000f2"
	files[private], files[privateYear] = []string{film}, []string{other}
	ai := &judgeAI{}
	enrich, e := judgeFixture(t, files, ai, earlierMapper())
	for i, c := range cases {
		ai.prompts = nil
		if got := enrich(id(i), c.hint); got[c.path] != c.hint || ai.calls() != 0 {
			t.Fatalf("%s by hint: %v after %d calls", c.path, got, ai.calls())
		}
		ai.answer = says(c.says)
		if c.says == failed {
			ai.answer = func(string) (string, error) { return "", errors.New("overloaded") }
		}
		want := ""
		if c.kept {
			want = c.hint
		}
		// The second refresh: a verdict is stored, a failed call is made again.
		for n := 1; n <= 2; n++ {
			calls := c.calls
			if c.says == failed {
				calls *= n
			}
			if got := again(t, e, id(i), false); got[c.path] != want || ai.judgeCalls() != calls {
				t.Errorf("%s, the judge says %s, refresh %d: %v after %d calls; want %q after %d", c.path, c.says, n, got, ai.judgeCalls(), want, calls)
			}
		}
		if !hasFilmSigns(files[id(i)][0]) && ai.calls() != 0 {
			t.Errorf("%s: %d calls to the AI, want none", c.path, ai.calls())
		}
	}
	// Without a judge the link stays, but not one the search's rules refuse or
	// one for its year alone, unless the judge said "right" before.
	enrich(private, ferryID)
	enrich(privateYear, ferryID)
	if got, year := again(t, e, private, false), again(t, e, privateYear, false); got[film] != ferryID || year[other] != "" {
		t.Errorf("private: %v and %v, want the first link kept", got, year)
	}
	e.aiResolver = nil
	for i, want := range map[int]string{0: ferryID, 9: "", 11: ferryID, 12: "", 13: ""} {
		if _, err := e.enrichMediaInfo(context.Background(), e.pg.Get(), id(i), false, ferryID); err != nil {
			t.Fatal(err)
		}
		if got := again(t, e, id(i), false); got[cases[i].path] != want {
			t.Errorf("%s without an AI resolver: %v, want %q", cases[i].path, got, want)
		}
	}
}

// The judge refuses what the search found: the row goes back to the other
// entry it had, but not to the same one.
func TestEnrichEarlierLinkAfterRefusal(t *testing.T) {
	const (
		id, file         = "00000000000000000000000000000000000000e9", "/Quiet Ferry Harbour Version WEB-DL.mkv"
		sameID, sameFile = "00000000000000000000000000000000000000ee", "/Quiet Ferry WEB-DL.mkv"
		harbour          = "tt9000960"
	)
	m := earlierMapper()
	m.byT["Quiet Ferry Harbour Version"] = &models.VideoMetadata{VideoID: harbour, Title: "Harbour Version"}
	m.byT["Quiet Ferry"] = m.byID[ferryID]
	ai := &judgeAI{answer: func(p string) (string, error) {
		if strings.Contains(p, "Harbour") && strings.Contains(p, "Entry: film Quiet Ferry (") {
			return "right", nil
		}
		return "wrong", nil
	}}
	enrich, e := judgeFixture(t, map[string][]string{id: {file}, sameID: {sameFile}}, ai, m)
	for _, c := range []struct {
		id, file, want string
		calls          int
	}{{id, file, ferryID, 2}, {sameID, sameFile, "", 1}} {
		if got := enrich(c.id, ferryID); got[c.file] != ferryID {
			t.Fatalf("%s by the hint: %v", c.file, got)
		}
		ai.prompts = nil
		for n := 1; n <= 2; n++ {
			if got := again(t, e, c.id, false); got[c.file] != c.want || ai.judgeCalls() != c.calls {
				t.Errorf("%s, refresh %d: %v after %d calls, want %q after %d", c.file, n, got, ai.judgeCalls(), c.want, c.calls)
			}
		}
	}
}

// A film of a pack gets back its own link, not a neighbour's, and none the
// search refuses: to the film a folder of films (the section-folder rule) or of
// an episode (rule EPy) is named after.
func TestEnrichEarlierLinkPack(t *testing.T) {
	const packID, folderID, showID = "00000000000000000000000000000000000000ea", "00000000000000000000000000000000000000eb", "00000000000000000000000000000000000000ed"
	pack := []string{"/Harbour Shorts/Quiet Ferry WEB-DL.mkv", "/Harbour Shorts/Quiet Ferry Making Of WEB-DL.mkv"}
	var folder []string
	for _, w := range []string{"Quiet Ferry", "Low Lantern", "High Lantern", "Old Mill"} {
		folder = append(folder, "/Quiet Ferry Collection/"+w+" WEB-DL.mkv")
	}
	show := []string{"/Harbour Archive/Quiet Ferry/Episode 5/Low Lantern.mkv", "/Harbour Archive/Quiet Ferry/High Lantern WEB-DL.mkv"}
	enrich, e := judgeFixture(t, map[string][]string{packID: pack, folderID: folder, showID: show}, &judgeAI{}, earlierMapper())
	e.aiResolver = nil
	e.Known = map[string]string{packID: ferryID, folderID: ferryID, showID: ferryID}
	if n, m, k := countLinked(enrich(packID, "")), countLinked(enrich(folderID, "")), countLinked(enrich(showID, "")); n != 2 || m != 4 || k != 2 {
		t.Fatalf("by the hint %d, %d and %d linked, want 2, 4 and 2", n, m, k)
	}
	if _, err := e.pg.Get().Exec(`UPDATE movie SET movie_metadata_id = NULL WHERE path = ?`, pack[1]); err != nil {
		t.Fatal(err)
	}
	e.Known = nil
	if got := again(t, e, packID, false); got[pack[0]] != ferryID || got[pack[1]] != "" {
		t.Errorf("the pack: %v, want only the first file linked", got)
	}
	if got := again(t, e, folderID, false); got[folder[0]] != ferryID || countLinked(got) != 1 {
		t.Errorf("the folder of films: %v, want only its namesake linked", got)
	}
	if got := again(t, e, showID, false); got[show[0]] != "" || got[show[1]] != ferryID {
		t.Errorf("the folder of an episode: %v, want only the other file linked", got)
	}
}

// The earlier links come after the pack analysis: they take none of its calls
// and no row it finds a film for.
func TestEnrichEarlierLinkAfterPack(t *testing.T) {
	const id, earlier = "00000000000000000000000000000000000000ec", "tt9000961"
	files := []string{"/Harbour Collection/Old Ferry 2001.mkv", "/Harbour Collection/Lamps 2003.mkv", "/Harbour Collection/Old Ferry Tide 2004.mkv"}
	m := packMapper()
	m.byID = map[string]*models.VideoMetadata{earlier: {VideoID: earlier, Title: "Old Ferry"}}
	ai := &judgeAI{answer: says("right"), pack: packAnswer}
	enrich, e := judgeFixture(t, map[string][]string{id: files}, ai, m)
	e.Known = map[string]string{id: earlier}
	if got := enrich(id, ""); countLinked(got) != 3 {
		t.Fatalf("by the hint: %v", got)
	}
	// The answer has films for the first two files, the third is a series.
	if got := again(t, e, id, false); got[files[0]] != ferryID || got[files[1]] != lampsID || got[files[2]] != earlier {
		t.Errorf("%v, want the films of the pack analysis and the third file's earlier link", got)
	}
	if ai.judgeCalls() != 3 {
		t.Errorf("%d calls to the judge, want one a file", ai.judgeCalls())
	}
}

// Going back to an earlier link does not bring back the entry as it was before
// another file of the torrent found it anew, and a link the database refuses
// takes none of the others with it.
func TestEnrichEarlierLinkWrites(t *testing.T) {
	const id = "00000000000000000000000000000000000000ef"
	files := []string{"/Harbour Shorts/Quiet Ferry 2001 WEB-DL.mkv", "/Harbour Shorts/Quiet Ferry Making Of WEB-DL.mkv", "/Harbour Shorts/Quiet Ferry Trailer WEB-DL.mkv"}
	m := earlierMapper()
	enrich, e := judgeFixture(t, map[string][]string{id: files}, &judgeAI{}, m)
	e.aiResolver = nil
	e.Known = map[string]string{id: ferryID}
	if got := enrich(id, ""); countLinked(got) != 3 {
		t.Fatalf("by the hint: %v", got)
	}
	e.Known = nil
	m.byT["Quiet Ferry"] = &models.VideoMetadata{VideoID: ferryID, Title: "Quiet Ferry", Year: new(int16(2001)), Plot: "new"}
	if _, err := e.pg.Get().Exec(`CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
		CREATE TRIGGER refuse BEFORE UPDATE ON movie FOR EACH ROW WHEN (NEW.path LIKE '%Making Of%') EXECUTE FUNCTION refuse()`); err != nil {
		t.Fatal(err)
	}
	if got := again(t, e, id, false); got[files[0]] != ferryID || got[files[1]] != "" || got[files[2]] != ferryID {
		t.Errorf("%v, want all linked but the refused one", got)
	}
	entry, err := models.GetMovieMetadataByVideoID(context.Background(), e.pg.Get(), ferryID)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Plot != "new" {
		t.Errorf("the entry's plot is %q, want the new one", entry.Plot)
	}
}

// A film found under another year is linked if nothing better is and the judge
// says "right": not without its answer, unlike what the search trusts.
func TestEnrichYearApart(t *testing.T) {
	const (
		film    = "/Quiet Ferry 1987 DVDRip.mkv"
		failed  = "failed"
		private = "aa000000000000000000000000000000000000f5"
	)
	box := []string{"/Quiet Ferry (1987)/Porch Light WEB-DL.mkv", "/Quiet Ferry (1987)/Harbour Lights WEB-DL.mkv", "/Quiet Ferry (1987)/Making the Boat WEB-DL.mkv"}
	cases := []struct {
		files  []string
		says   string
		linked string
		calls  int
	}{
		{[]string{film}, "right", ferryID, 1},
		{[]string{film}, "wrong", "", 1},
		{[]string{film}, "unsure", "", 1},
		{[]string{film}, failed, "", 1},
		{[]string{"/Quiet Ferry (1987)/Interview WEB-DL.mkv"}, "right", ferryID, 1},            // the folder's title
		{box, "right", "", 0},                                                                  // a folder of works
		{[]string{"/Harbour Nights 1987 DVDRip.mkv"}, "right", "", 0},                          // rule E too
		{[]string{"/Quiet Ferry 1987 XXX DVDRip.mkv"}, "right", "", 0},                         // adult
		{[]string{"/Ox 1987 DVDRip.mkv"}, "right", "", 0},                                      // rule LS
		{[]string{film, "/holiday.mp4"}, "right", ferryID, 1},                                  // no film signs beside it
		{[]string{"/Night Kites 1987 DVDRip.mkv"}, "right", "tt9000960", 1},                    // OMDB's, TMDB's by its id
		{[]string{"/Lamps Row (1987)/Quiet Ferry 1987 WEB-DL.mkv"}, "right", lampsID, 1},       // something better
		{[]string{"/26 08 2001 WEBDL 1080p.mp4"}, "right", "", 0},                              // a clip's date
		{[]string{"/Porch Lamp_26.08.2001_WEBDL_1080p.mp4"}, "right", "", 0},                   // the same after a title
		{[]string{"/Quiet Ferry (1987)/Night Kites 1987 WEB-DL.mkv"}, "right", "tt9000960", 1}, // the file's title before the folder's
	}
	id := func(i int) string { return fmt.Sprintf("%040x", 0xf500+i) }
	files := map[string][]string{private: {film, "/Night Kites 1987 DVDRip.mkv"}}
	for i, c := range cases {
		files[id(i)] = c.files
	}
	ai := &judgeAI{}
	mapper := &titleAwareMapper{name: tmdbName, byT: map[string]*models.VideoMetadata{
		"26 08":          {VideoID: ferryID, Title: "26 08", Year: new(int16(2015))},
		"Porch Lamp 26":  {VideoID: ferryID, Title: "Porch Lamp", Year: new(int16(2015))},
		"Quiet Ferry":    {VideoID: ferryID, Title: "Quiet Ferry", OriginalTitle: "Stille Fähre", Year: new(int16(2001))},
		"Harbour Nights": {VideoID: tideID, Title: "Harbour Nights: Tide", Year: new(int16(2001))},
		"Ox":             {VideoID: ferryID, Title: "Ox", Year: new(int16(2001))},
		"Lamps Row":      {VideoID: lampsID, Title: "Lamps Row Hotel", OriginalTitle: "Lamps Row", Year: new(int16(1988))}},
		byID: map[string]*models.VideoMetadata{
			"tt9000960": {VideoID: "tt9000960", Title: "Night Kites", OriginalTitle: "Stille Drachen", Year: new(int16(2001)), PosterURL: "/k.jpg"}}}
	omdb := &titleAwareMapper{name: omdbName, byT: map[string]*models.VideoMetadata{
		"Quiet Ferry": {VideoID: "tt9000961", Title: "Quiet Ferry", Year: new(int16(2010))}, // TMDB's comes first
		"Night Kites": {VideoID: "tt9000960", Title: "Night Kites", Year: new(int16(2001))}}}
	enrich, e := judgeFixture(t, files, ai, mapper, omdb)
	for i, c := range cases {
		ai.prompts = nil
		ai.answer = says(c.says)
		if c.says == failed {
			ai.answer = func(string) (string, error) { return "", errors.New("overloaded") }
		}
		got := enrich(id(i), "")
		if got[c.files[0]] != c.linked || ai.judgeCalls() != c.calls {
			t.Errorf("%s, the judge says %s: %v after %d calls; want %q after %d", c.files[0], c.says, got, ai.judgeCalls(), c.linked, c.calls)
		}
		// The entry as the search found it: a stored one has no original title.
		if asked := strings.Join(ai.prompts, "\n"); strings.Count(asked, " / ") != c.calls {
			t.Errorf("%s: asked %q, want the original title each time", c.files[0], asked)
		}
	}
	ai.prompts, ai.answer, mapper.direct = nil, says("right"), 0
	if got := enrich(private, ""); countLinked(got) != 0 || ai.calls() != 0 {
		t.Errorf("private: %v after %d calls, want no link and none", got, ai.calls())
	}
	e.aiResolver = nil
	for _, i := range []int{1, 10} {
		if got := again(t, e, id(i), true); countLinked(got) != 0 {
			t.Errorf("%s without an AI resolver: %v, want no link", cases[i].files[0], got)
		}
	}
	if mapper.direct != 0 {
		t.Errorf("%d lookups by id with nobody to ask, want none", mapper.direct)
	}
}

// Past the judge's cap a film of another year gets no link, and it leaves the
// calls to the link a later row had before.
func TestEnrichYearApartCap(t *testing.T) {
	const id, had = "00000000000000000000000000000000000000f6", "/Harbour Shorts/Zz Stille Fähre 2001 WEB-DL.mkv"
	var pack []string
	mapper, apart := earlierMapper(), map[string]*models.VideoMetadata{}
	for i := range maxJudgeCalls + 1 {
		title := fmt.Sprintf("Old Lantern %c%c", 'a'+i/26, 'a'+i%26)
		pack = append(pack, "/Harbour Shorts/"+title+" 1987 WEB-DL.mkv")
		apart[title] = &models.VideoMetadata{VideoID: fmt.Sprintf("tt90020%02d", i), Title: title, Year: new(int16(2015))}
	}
	ai := &judgeAI{answer: says("wrong")}
	enrich, e := judgeFixture(t, map[string][]string{id: append(pack, had)}, ai, mapper)
	e.Known = map[string]string{id: ferryID}
	if got := enrich(id, ""); got[had] != ferryID {
		t.Fatalf("%v, want the hint's link", got)
	}
	mapper.byT = apart
	if got := again(t, e, id, false); countLinked(got) != 0 || ai.judgeCalls() != maxJudgeCalls {
		t.Errorf("%v after %d calls, want no link after %d", got, ai.judgeCalls(), maxJudgeCalls)
	}
}

// Past the judge's cap an earlier link stays unjudged: dropped, it would not
// be found again.
func TestEnrichEarlierLinkCap(t *testing.T) {
	const id = "00000000000000000000000000000000000000f1"
	const over = 2
	var pack []string
	for i := range maxJudgeCalls + over {
		pack = append(pack, fmt.Sprintf("/Harbour Shorts/Quiet Ferry %c%c WEB-DL.mkv", 'a'+i/26, 'a'+i%26))
	}
	ai := &judgeAI{answer: says("wrong")}
	enrich, e := judgeFixture(t, map[string][]string{id: pack}, ai, earlierMapper())
	e.Known = map[string]string{id: ferryID}
	if got := enrich(id, ""); countLinked(got) != maxJudgeCalls+over {
		t.Fatalf("%d rows, %d linked by the hint, want %d", len(got), countLinked(got), maxJudgeCalls+over)
	}
	for i, want := range []int{over, 0} {
		if got := again(t, e, id, false); countLinked(got) != want {
			t.Errorf("refresh %d: %d linked, want %d", i+1, countLinked(got), want)
		}
	}
	if ai.judgeCalls() != maxJudgeCalls+over {
		t.Errorf("%d calls, want %d", ai.judgeCalls(), maxJudgeCalls+over)
	}
}

// The links for the year alone are the last to take the judge's calls.
func TestEnrichEarlierLinkCapYear(t *testing.T) {
	const id, titled = "00000000000000000000000000000000000000f3", "/Harbour Shorts/Zz Quiet Ferry WEB-DL.mkv"
	var pack []string
	for i := range maxJudgeCalls {
		pack = append(pack, fmt.Sprintf("/Harbour Shorts/Stille Fähre %c%c 2001 WEB-DL.mkv", 'a'+i/26, 'a'+i%26))
	}
	enrich, e := judgeFixture(t, map[string][]string{id: append(pack, titled)}, &judgeAI{answer: says("wrong")}, earlierMapper())
	e.Known = map[string]string{id: ferryID}
	if got := enrich(id, ""); countLinked(got) != maxJudgeCalls+1 {
		t.Fatalf("%d linked by the hint, want %d", countLinked(got), maxJudgeCalls+1)
	}
	if got := again(t, e, id, false); got[titled] != "" || countLinked(got) != 1 {
		t.Errorf("%d linked, %s to %q; want one and not this", countLinked(got), titled, got[titled])
	}
}
