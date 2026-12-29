package enrich

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/webtor-io/web-ui/models"
	aem "github.com/webtor-io/web-ui/models/ai_enrich"
	ac "github.com/webtor-io/web-ui/services/ai_client"
)

// partlySigned is a pack of n differently named files, the first signed of
// them with a year.
func partlySigned(signed, n int) (out []string) {
	for i := range n {
		year := ""
		if i < signed {
			year = " 2001"
		}
		out = append(out, fmt.Sprintf("/Harbour Shorts/Quiet Wharf%c%c%s.mkv", 'a'+i/26, 'a'+i%26, year))
	}
	return
}

// Which torrents the AI reads as a whole; the other packs keep the fallback,
// one call per file.
func TestEnrichPackGate(t *testing.T) {
	cases := []struct {
		name, id string // id: the prefix
		files    []string
		noAI     bool
		packs    int
		fallback bool
		lookups  int32 // is it public?
	}{
		{name: "30% film signs", files: partlySigned(30, 100), packs: 1, lookups: 1},
		{name: "29%", files: partlySigned(29, 100), fallback: true, lookups: 1},
		{name: "the sign in the folder's name", files: []string{"/Harbour Shorts 2001/Quiet Wharf.mkv",
			"/Harbour Shorts 2001/Brine Flats.mkv", "/Harbour Shorts 2001/Low Lantern.mkv"}, packs: 1, lookups: 1},
		{name: "a series", files: seriesFiles(), fallback: true, lookups: 1},
		{name: "one film", files: []string{judgedMovie}, fallback: true, lookups: 1},
		{name: "adult", files: append(partlySigned(3, 3), "/00 -XXX- 00.nfo")},
		{name: "private", id: "aa", files: partlySigned(3, 3), lookups: 1},
		{name: "upload", id: models.UploadPrefix, files: partlySigned(3, 3)},
		{name: "no resolver", files: partlySigned(3, 3), noAI: true},
	}
	files := map[string][]string{}
	for i := range cases {
		cases[i].id = fmt.Sprintf("%s%0*d", cases[i].id, 40-len(cases[i].id), i)
		files[cases[i].id] = cases[i].files
	}
	ai := &judgeAI{answer: says("right")}
	enrich, e := judgeFixture(t, files, ai, &titleAwareMapper{name: tmdbName})
	resolver := e.aiResolver
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ai.packs, ai.prompts, e.aiResolver = nil, nil, resolver
			if c.noAI {
				e.aiResolver = nil
			}
			enrich(c.id, "")
			// Nothing is found, so every other call is the fallback's.
			if lookups := ai.lookups.Swap(0); len(ai.packs) != c.packs || (ai.calls() > 0) != c.fallback || lookups != c.lookups {
				t.Errorf("%d packs read, %d fallback calls, %d lookups; want %d, fallback %v, %d", len(ai.packs), ai.calls(), lookups, c.packs, c.fallback, c.lookups)
			}
		})
	}
}

// oneCall answers a tool call and keeps what was asked.
type oneCall struct {
	ac.Client
	answer, stop string

	request ac.Request
	tool    ac.Tool
	timeout time.Duration
}

func (*oneCall) Provider() ac.Provider { return ac.Anthropic }

func (c *oneCall) CallTool(ctx context.Context, r ac.Request, tool ac.Tool) (ac.ToolResponse, error) {
	d, _ := ctx.Deadline()
	c.request, c.tool, c.timeout = r, tool, time.Until(d)
	return ac.ToolResponse{Input: json.RawMessage(c.answer), Usage: ac.Usage{StopReason: c.stop}}, nil
}

// The prompt and the tool are those the numbers were measured with: a red
// digest means a new measurement, not a new digest.
func TestPackPrompt(t *testing.T) {
	ai := &oneCall{answer: `{"works":[],"skip":""}`}
	r := &AIResolver{client: ai, timeout: time.Second, model: "pack-model"}
	if _, err := r.AnalysePack(context.Background(), []string{"/Brine Flats.mkv", "/Harbour Shorts/1. Quiet Ferry.mkv",
		"/Harbour Shorts/Extras/a\r\n  9. b.mkv", "/Harbour Shorts/2. Lamps of Gullhaven.mkv"}); err != nil {
		t.Fatal(err)
	}
	const asked = `Torrent files:
(root)/
  1. Brine Flats.mkv
Harbour Shorts/
  2. 1. Quiet Ferry.mkv
Harbour Shorts/Extras/
  3. a    9. b.mkv
Harbour Shorts/
  4. 2. Lamps of Gullhaven.mkv`
	if m := ai.request.Messages; len(m) != 1 || m[0].Content != asked {
		t.Errorf("asked %+v, want %q", m, asked)
	}
	if ai.request.Model != "pack-model" || ai.request.MaxTokens != 16_000 || ai.timeout < 110*time.Second || ai.timeout > 2*time.Minute {
		t.Errorf("%d tokens of %s in %v, want 16000 in 2 minutes", ai.request.MaxTokens, ai.request.Model, ai.timeout)
	}
	const (
		measuredPrompt     = "d4116276ddfb13057181e6c5f82df4b4d40c1b29e49fc81dcc87d3080ed7a206"
		measuredProperties = "9f3e8c13aa3fb10fdbd7ac97df12c6a653c685130473a5d3243c2aebd0f930d8" // compact, in order
	)
	if sys := ai.request.System; len(sys) != 1 || fmt.Sprintf("%x", sha256.Sum256([]byte(sys[0].Text))) != measuredPrompt {
		t.Errorf("not the measured system prompt: %+v", sys)
	}
	properties, err := json.Marshal(ai.tool.Properties)
	if err != nil {
		t.Fatal(err)
	}
	if tl := ai.tool; tl.Name != "report_works" || tl.Description != "Report the works found in the torrent and the files of each." ||
		fmt.Sprintf("%x", sha256.Sum256(properties)) != measuredProperties || !slices.Equal(tl.Required, []string{"works", "skip"}) {
		t.Errorf("not the measured tool: %+v, properties %s", tl, properties)
	}
}

func TestPackListLimits(t *testing.T) {
	list, shown := packList(partlySigned(0, 300))
	if shown != 300 || strings.Count(list, "\n") != 300 || strings.Contains(list, "not shown") {
		t.Errorf("300 files: %d shown, ends %q", shown, list[len(list)-60:])
	}
	list, shown = packList(partlySigned(0, 302))
	if shown != 300 || !strings.HasSuffix(list, "\n(2 more files in the same folders are not shown)") || strings.Contains(list, " 301. ") {
		t.Errorf("302 files: %d shown, ends %q", shown, list[len(list)-60:])
	}
	long := make([]string, 100)
	for i := range long {
		long[i] = "/" + strings.Repeat("a", 991) + ".mkv" // with its number a line of 1,000 or 1,001
	}
	list, shown = packList(long)
	list, _, _ = strings.Cut(list, "\n(")
	if want := maxPackList / 1002; shown != want || len(list) > maxPackList {
		t.Errorf("long names: %d shown in %d bytes, want %d in at most %d", shown, len(list), want, maxPackList)
	}
	if _, shown = packList([]string{"/" + strings.Repeat("a", maxPackList) + ".mkv", "/b.mkv"}); shown != 0 {
		t.Errorf("a name longer than the list: %d shown", shown)
	}
}

func TestTakeFiles(t *testing.T) {
	const all = "abcde"
	for _, tc := range []struct {
		numbers any
		want    string
	}{
		{"1-3,5", "abce"}, {"2", "b"}, {"1, 3  4", "acd"}, {"1,\n3", "ac"}, {"4,1", "da"}, {"2,2,1-2", "ba"},
		{[]any{1.0, "3-4"}, "acd"}, {5.0, "e"},
		{"", ""}, {nil, ""}, {"none", ""}, {"x2", ""}, {"0", ""}, {"6", ""}, {"-3", ""}, {"3-", ""}, {"4-2", ""}, {"1-2-3", ""}, {true, ""},
		{"0-2", "ab"}, {"4-9", "de"},
		{"1-999999999", all}, {"999999999-1", ""}, {"999999998-999999999", ""}, {"1-99999999999999999999999", ""},
		{strings.Repeat("1-999999999,", 100_000), all},
	} {
		start := time.Now()
		if got := strings.Join(takeFiles(tc.numbers, strings.Split(all, "")), ""); got != tc.want {
			t.Errorf("%.40q: files %q, want %q", fmt.Sprint(tc.numbers), got, tc.want)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("%.40q took %v", fmt.Sprint(tc.numbers), d)
		}
	}
}

// What of the answer is kept, and which answers are none.
func TestAnalysePackAnswer(t *testing.T) {
	files := []string{"/a.mkv", "/b.mkv", "/c.mkv", "/d.mkv"}
	y := int16(2001)
	for _, tc := range []struct {
		name, answer, stop string
		want               []aem.Work // nil: a failed call
	}{
		{"film and series", `{"works":[
			{"files":"1,9","type":"movie","name_in_files":"Ferry","title":"Quiet Ferry","original_title":"Тихий паром","year":2001,"year_from":"name","seasons":null,"sure":true},
			{"files":"2-3","type":"tv","name_in_files":"Tide","title":"Saltmarrow Tide","original_title":null,"year":null,"year_from":"none","seasons":[1,2],"sure":false}],"skip":"4"}`, "tool_use",
			[]aem.Work{{Files: files[:1], Type: "movie", NameInFiles: "Ferry", Title: "Quiet Ferry", OriginalTitle: "Тихий паром", Year: &y, YearFrom: "name", Sure: true},
				{Files: files[1:3], Type: "tv", NameInFiles: "Tide", Title: "Saltmarrow Tide", YearFrom: "none", Seasons: []int{1, 2}}}},
		{"a file is in the first work that names it, a skipped one in none", `{"works":[{"files":"1-2","type":"movie"},{"files":"1-3","type":"movie"},{"files":"2","type":"tv"}],"skip":"3"}`, "",
			[]aem.Work{{Files: files[:2], Type: "movie"}}},
		{"no such year", `{"works":[{"files":"1","type":"movie","year":70001}],"skip":""}`, "", []aem.Work{{Files: files[:1], Type: "movie"}}},
		{"a field of another type costs itself alone", `{"works":[
			{"files":"1","type":"movie","name_in_files":"Ferry","year":2001,"sure":"true"},
			{"files":"2","type":"movie","name_in_files":1984,"title":"Quiet Ferry","year":"2001"},
			{"files":"3","type":"tv","title":"Saltmarrow Tide","year":2001.0,"seasons":"1-2"},
			"4", {"files":"4","type":"movie","title":"Brine Flats","year":99999999999999999999999}],"skip":""}`, "",
			[]aem.Work{{Files: files[:1], Type: "movie", NameInFiles: "Ferry", Year: &y}, {Files: files[1:2], Type: "movie", Title: "Quiet Ferry"},
				{Files: files[2:3], Type: "tv", Title: "Saltmarrow Tide"}, {Files: files[3:], Type: "movie", Title: "Brine Flats"}}},
		{"nothing", `{"works":[],"skip":"1-4"}`, "", []aem.Work{}},
		{"no works", `{"skip":"1-4"}`, "", nil},
		{"works of another shape", `{"works":"none","skip":""}`, "", nil},
		{"cut off", `{"works":[{"files":"1","type":"movie"}]}`, "max_tokens", nil},
	} {
		r := &AIResolver{client: &oneCall{answer: tc.answer, stop: tc.stop}}
		got, err := r.AnalysePack(context.Background(), files)
		if (err != nil) != (tc.want == nil) || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
	}
	// A file that was not shown is in no work.
	r := &AIResolver{client: &oneCall{answer: `{"works":[{"files":"300-302","type":"movie"}],"skip":""}`}}
	if got, err := r.AnalysePack(context.Background(), partlySigned(0, 302)); err != nil || len(got) != 1 || len(got[0].Files) != 1 {
		t.Errorf("files not shown: %+v, %v; want the 300th alone", got, err)
	}
}

func TestPackTitles(t *testing.T) {
	y := int16(2001)
	work := aem.Work{Files: []string{"/a.mkv"}, Type: "movie", NameInFiles: "Ferry", OriginalTitle: "Тихий паром", Title: "Quiet Ferry", Year: &y, YearFrom: "name"}
	for _, tc := range []struct {
		name string
		edit func(w *aem.Work)
		want string
	}{
		{"in order", func(*aem.Work) {}, "Ferry 2001, Тихий паром 2001, Quiet Ferry 2001"},
		{"a year from knowledge", func(w *aem.Work) { w.YearFrom = "knowledge" }, "Ferry 2001, Тихий паром 2001, Quiet Ferry 2001"},
		{"a year from nowhere", func(w *aem.Work) { w.YearFrom = "none" }, "Ferry , Тихий паром , Quiet Ferry "},
		{"no repeats", func(w *aem.Work) { w.OriginalTitle, w.Title = " ferry", "Ferry" }, "Ferry 2001"},
		{"no empty ones", func(w *aem.Work) { w.NameInFiles, w.OriginalTitle, w.Year = "", "", nil }, "Quiet Ferry "},
		{"a series", func(w *aem.Work) { w.Type = "tv" }, ""},
		{"another file's", func(w *aem.Work) { w.Files = []string{"/b.mkv"} }, ""},
	} {
		w := work
		tc.edit(&w)
		var got []string
		for _, c := range packTitles([]aem.Work{{Type: "movie", Files: []string{"/c.mkv"}, Title: "Brine Flats"}, w}, "/a.mkv") {
			got = append(got, c.Title+" "+yearKey(c.Year))
		}
		if strings.Join(got, ", ") != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A pack whose files have short names. The mappers know only the full ones,
// which packAnswer gives.
var packFiles = []string{"/Harbour Collection/Ferry 2001.mkv", "/Harbour Collection/Lamps 2003.mkv",
	"/Harbour Collection/Tide 2004.mkv", "/Harbour Collection/Making of 2001.mkv"}

const (
	ferryID = "tt9000951"
	lampsID = "tt9000952"
	tideID  = "tt9000953"
)

func packMapper() *searchLog {
	return &searchLog{titleAwareMapper: titleAwareMapper{name: tmdbName, byT: map[string]*models.VideoMetadata{
		"Quiet Ferry":        {VideoID: ferryID, Title: "Quiet Ferry", Year: new(int16(2001))},
		"Lamps of Gullhaven": {VideoID: lampsID, Title: "Lamps of Gullhaven", Year: new(int16(2003))},
		"Saltmarrow Tide":    {VideoID: tideID, Title: "Saltmarrow Tide", Year: new(int16(2004))},
	}}}
}

func packAnswer(string) (string, error) {
	return `{"works":[
		{"files":"1","type":"movie","name_in_files":"Ferry","title":"Quiet Ferry","original_title":null,"year":2001,"year_from":"name","sure":true},
		{"files":"2","type":"movie","name_in_files":"Lamps","title":"Lamps of Gullhaven","original_title":null,"year":null,"year_from":"none","sure":true},
		{"files":"3","type":"tv","name_in_files":"Tide","title":"Saltmarrow Tide","original_title":null,"year":2004,"year_from":"name","seasons":[1],"sure":true}],
		"skip":"4"}`, nil
}

// packLinks is the linked entries of packFiles, in order.
func packLinks(rows map[string]string) string {
	var out []string
	for _, f := range packFiles {
		out = append(out, rows[f])
	}
	return strings.Join(out, " ")
}

func storedPacks(t *testing.T, e *Enricher, id string) (n int) {
	t.Helper()
	if _, err := e.pg.Get().QueryOne(pg.Scan(&n), `SELECT count(*) FROM ai_enrich.pack WHERE resource_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	return
}

// The films the search by file names missed are found by the titles the AI
// read out of the list, and the judge decides on them. A series and a skipped
// file get nothing. The answer is stored: it is asked for again by force
// only, which falls back to it, and it goes with the resource.
func TestEnrichPack(t *testing.T) {
	const (
		id      = "00000000000000000000000000000000000006a1"
		wrongID = "00000000000000000000000000000000000006a2"
		failID  = "00000000000000000000000000000000000006a3"
		emptyID = "00000000000000000000000000000000000006a4"
		none    = "   "
		both    = ferryID + " " + lampsID + "  "
	)
	failed := func(string) (string, error) { return "", errors.New("overloaded") }
	ai := &judgeAI{answer: says("right"), pack: packAnswer}
	mapper := packMapper()
	enrich, e := judgeFixture(t, map[string][]string{id: packFiles, wrongID: packFiles, failID: packFiles, emptyID: packFiles}, ai, mapper)
	db := e.pg.Get()
	hook := logtest.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(log.LevelHooks{})
	// calls of the pack analysis and of the judge since the last step
	step := func(name string, got map[string]string, want string, packs, judged int) {
		t.Helper()
		if packLinks(got) != want || len(ai.packs) != packs || ai.calls() != judged {
			t.Errorf("%s: linked %q after %d packs read and %d links judged; want %q after %d and %d",
				name, packLinks(got), len(ai.packs), ai.calls(), want, packs, judged)
		}
		for _, p := range ai.prompts {
			if !strings.HasPrefix(p, "File: ") {
				t.Errorf("%s: the fallback was asked %q", name, p)
			}
		}
		ai.packs, ai.prompts = nil, nil
	}

	step("first", enrich(id, ""), both, 1, 2)
	if slices.Contains(mapper.searched, "Saltmarrow Tide") {
		t.Errorf("searched %q: a film for a series", mapper.searched)
	}
	want := log.Fields{"resource_id": id, "shown": 4, "files": 4, "films": 2, "tv": 1, "rows": 4, "found": 2, "stored": false}
	var said []log.Fields
	for _, l := range hook.AllEntries() {
		if l.Message == "ai_enrich: analysed a pack" && l.Level == log.InfoLevel {
			said = append(said, l.Data)
		}
	}
	if len(said) != 1 || !reflect.DeepEqual(said[0], want) {
		t.Errorf("logged %v, want one line with %v", said, want)
	}
	var model string
	if _, err := db.QueryOne(pg.Scan(&model), `SELECT model FROM ai_enrich.pack WHERE resource_id = ?`, id); err != nil || model != "judge-model" {
		t.Errorf("stored the model %q, %v", model, err)
	}
	stored, err := aem.GetPack(context.Background(), db, id)
	if want := []aem.Work{
		{Files: packFiles[:1], Type: "movie", NameInFiles: "Ferry", Title: "Quiet Ferry", Year: new(int16(2001)), YearFrom: "name", Sure: true},
		{Files: packFiles[1:2], Type: "movie", NameInFiles: "Lamps", Title: "Lamps of Gullhaven", YearFrom: "none", Sure: true},
		{Files: packFiles[2:3], Type: "tv", NameInFiles: "Tide", Title: "Saltmarrow Tide", Year: new(int16(2004)), YearFrom: "name", Seasons: []int{1}, Sure: true},
	}; err != nil || !reflect.DeepEqual(stored, want) {
		t.Errorf("stored %+v, %v; want %+v", stored, err, want)
	}
	step("stored", again(t, e, id, false), both, 0, 0)
	step("force", again(t, e, id, true), both, 1, 2)
	if !slices.Contains(mapper.forced, "Quiet Ferry") {
		t.Errorf("force searched only %q past the mappers' caches", mapper.forced)
	}
	ai.pack = failed
	step("force without an answer", again(t, e, id, true), both, 1, 2)
	step("stored after it", again(t, e, id, false), both, 0, 0)

	ai.pack, ai.answer = packAnswer, func(p string) (string, error) {
		if strings.Contains(p, "Lamps") {
			return "unsure", nil
		}
		return "wrong", nil
	}
	step("wrong and unsure", enrich(wrongID, ""), none, 1, 2)
	ai.answer = says("right")
	step("stored wrong and unsure", again(t, e, wrongID, false), none, 0, 0)
	step("force after them", again(t, e, wrongID, true), both, 1, 2)

	ai.pack = failed
	step("failed call", enrich(failID, ""), none, 1, 0)
	if n := storedPacks(t, e, failID); n != 0 {
		t.Errorf("a failed call stored %d rows", n)
	}
	ai.pack = packAnswer
	step("asked again after it", again(t, e, failID, false), both, 1, 2)

	ai.pack = nil
	step("no works", enrich(emptyID, ""), none, 1, 0)
	step("stored no works", again(t, e, emptyID, false), none, 0, 0)

	if a, b := storedPacks(t, e, id), storedPacks(t, e, wrongID); a != 1 || b != 1 {
		t.Fatalf("%d and %d rows stored", a, b)
	}
	if err := models.PurgeResourceByID(context.Background(), db, id); err != nil {
		t.Fatal(err)
	}
	if err := models.DropUploadTraces(context.Background(), db, wrongID, false); err != nil {
		t.Fatal(err)
	}
	if a, b := storedPacks(t, e, id), storedPacks(t, e, wrongID); a != 0 || b != 0 {
		t.Errorf("%d and %d rows left behind", a, b)
	}
}

// Every film has a link, sure or by the judge's answer: the AI has nothing to
// look for. With sure ones rest-api is not asked whether it may.
func TestEnrichPackNothingLeft(t *testing.T) {
	const sureID, judgedID = "00000000000000000000000000000000000006b1", "00000000000000000000000000000000000006b2"
	ai := &judgeAI{answer: says("right"), pack: packAnswer}
	enrich, _ := judgeFixture(t, map[string][]string{
		sureID:   {"/Quiet Ferry 2001.mkv", "/Lamps of Gullhaven 2003.mkv", "/Saltmarrow Tide 2004.mkv"},
		judgedID: {"/Quiet Ferry WEB-DL.mkv", "/Lamps of Gullhaven WEB-DL.mkv", "/Saltmarrow Tide WEB-DL.mkv"},
	}, ai, packMapper())
	for i, id := range []string{sureID, judgedID} {
		if got := enrich(id, ""); countLinked(got) != 3 || len(ai.packs) != 0 || ai.calls() != 3*i || int(ai.lookups.Load()) != i {
			t.Errorf("%v after %d packs read, %d links judged, %d lookups; want 3 links after 0, %d, %d", got, len(ai.packs), ai.calls(), ai.lookups.Load(), 3*i, i)
		}
	}
}

// The judge or the length refused the entry a file's own name finds. The
// AI's first title finds it again: nobody is asked about it a second time,
// and the next title is searched.
func TestEnrichPackRefusedEntry(t *testing.T) {
	const (
		id      = "00000000000000000000000000000000000006c1"
		forceID = "00000000000000000000000000000000000006c2"
		wrongID = "tt9000961"
	)
	mapper := packMapper()
	mapper.byT["Ferry"] = &models.VideoMetadata{VideoID: wrongID, Title: "Ferry", Year: new(int16(2001))} // one word: doubtful
	ai := &judgeAI{pack: packAnswer, answer: func(p string) (string, error) {
		if strings.Contains(p, "Entry: film Ferry (2001)") {
			return "wrong", nil
		}
		return "right", nil
	}}
	enrich, e := judgeFixture(t, map[string][]string{id: packFiles, forceID: packFiles}, ai, mapper)
	step := func(name string, got map[string]string, judged int) {
		t.Helper()
		if packLinks(got) != ferryID+" "+lampsID+"  " || ai.calls() != judged {
			t.Errorf("%s: linked %q, asked %q; want both films after %d", name, packLinks(got), ai.prompts, judged)
		}
		ai.prompts = nil
	}
	step("the judge", enrich(id, ""), 3)
	step("force", again(t, e, id, true), 3)
	step("stored", again(t, e, id, false), 0)

	enrich(forceID, "") // the row the verdict hangs on
	ai.prompts = nil
	if ok, err := aem.PutVerdict(context.Background(), e.pg.Get(), forceID, aem.LinkKey{Path: packFiles[0], VideoID: wrongID}, aem.VerdictWrong, aem.ModelDuration); !ok || err != nil {
		t.Fatal(ok, err)
	}
	step("the length, under force", again(t, e, forceID, true), 2)
}

// The titles of a film can find different entries. The next one is searched
// when the judge refused the entry before it, in the same enrichment, so that
// force has the links a refresh has; a film that got its link is done.
func TestEnrichPackNextTitle(t *testing.T) {
	const (
		id     = "00000000000000000000000000000000000006c3"
		nameID = "tt9000962"
	)
	mapper := packMapper()
	for _, title := range []string{"The Ferry", "The Lamps"} { // the mapper does not know the original title
		mapper.byT[title] = &models.VideoMetadata{VideoID: nameID, Title: title}
	}
	ai := &judgeAI{answer: func(p string) (string, error) {
		if strings.Contains(p, "Entry: film The Ferry") {
			return "wrong", nil
		}
		return "right", nil
	}, pack: func(string) (string, error) {
		return `{"works":[{"files":"1","type":"movie","name_in_files":"The Ferry","original_title":"Тихий паром","title":"Quiet Ferry"},
			{"files":"2","type":"movie","name_in_files":"The Lamps","title":"Lamps of Gullhaven"}],"skip":""}`, nil
	}}
	enrich, e := judgeFixture(t, map[string][]string{id: packFiles}, ai, mapper)
	for _, step := range []struct {
		name string
		run  func() map[string]string
		want int // links judged
	}{
		{"first", func() map[string]string { return enrich(id, "") }, 3},
		{"stored", func() map[string]string { return again(t, e, id, false) }, 0},
		{"force", func() map[string]string { return again(t, e, id, true) }, 3},
	} {
		ai.prompts = nil
		if got := packLinks(step.run()); got != ferryID+" "+nameID+"  " || ai.calls() != step.want {
			t.Errorf("%s: linked %q, asked %q; want %d links judged", step.name, got, ai.prompts, step.want)
		}
	}
}

// The cap of judge calls holds for what the names found and what the pack
// analysis found together. The rest is asked about by the next enrichment,
// with the stored answer. The last film's name finds a wrong entry: past the
// cap too it goes on to its title's.
func TestEnrichPackCap(t *testing.T) {
	const id = "00000000000000000000000000000000000006d1"
	const own, packed = maxJudgeCalls - 10, 15
	files := partlySigned(own+packed, own+packed)
	byT := map[string]*models.VideoMetadata{}
	var works []string
	for i, f := range files {
		name := strings.TrimSuffix(strings.TrimPrefix(f, "/Harbour Shorts/"), " 2001.mkv")
		if i >= own {
			works = append(works, fmt.Sprintf(`{"files":"%d","type":"movie","name_in_files":"The %s","year_from":"none"}`, i+1, name))
			name = "The " + name
		}
		byT[name] = &models.VideoMetadata{VideoID: fmt.Sprintf("tt90020%02d", i), Title: name}
	}
	works[packed-1] = fmt.Sprintf(`{"files":"%d","type":"movie","name_in_files":"Low Lantern","title":"Quiet Ferry"}`, own+packed)
	byT["Low Lantern"] = &models.VideoMetadata{VideoID: "tt9000963", Title: "Low Lantern"}
	byT["Quiet Ferry"] = &models.VideoMetadata{VideoID: ferryID, Title: "Quiet Ferry"}
	ai := &judgeAI{answer: func(p string) (string, error) {
		if strings.Contains(p, "Low Lantern") {
			return "wrong", nil
		}
		return "right", nil
	}, pack: func(string) (string, error) {
		return `{"works":[` + strings.Join(works, ",") + `],"skip":""}`, nil
	}}
	enrich, e := judgeFixture(t, map[string][]string{id: files}, ai, &titleAwareMapper{name: tmdbName, byT: byT})
	if got := enrich(id, ""); countLinked(got) != maxJudgeCalls || ai.calls() != maxJudgeCalls || len(ai.packs) != 1 {
		t.Errorf("%d linked after %d links judged and %d packs read; want %d after as many and one", countLinked(got), ai.calls(), len(ai.packs), maxJudgeCalls)
	}
	if got := again(t, e, id, false); countLinked(got) != own+packed || ai.calls() != own+packed+1 || len(ai.packs) != 1 {
		t.Errorf("next run: %d linked after %d links judged in all and %d packs read; want %d after one more and one", countLinked(got), ai.calls(), len(ai.packs), own+packed)
	}
	// Force asks about as many again, and stored verdicts decide on the rest.
	ai.prompts = nil
	if got := again(t, e, id, true); countLinked(got) != own+packed || ai.calls() != maxJudgeCalls || len(ai.packs) != 2 {
		t.Errorf("force: %d linked after %d links judged and %d packs read in all; want %d after %d and 2", countLinked(got), ai.calls(), len(ai.packs), own+packed, maxJudgeCalls)
	}
}

// A slow answer does not hold Enrich, and finds the films though the caller's
// context is gone. It touches no rows of a newer enrichment, and for a purged
// resource nothing is stored or judged; none of it is worth a warning. A
// panic costs the analysis alone.
func TestEnrichPackInBackground(t *testing.T) {
	const (
		lateID   = "00000000000000000000000000000000000006e1"
		newerID  = "00000000000000000000000000000000000006e2"
		purgedID = "00000000000000000000000000000000000006e3"
		panicID  = "00000000000000000000000000000000000006e4"
	)
	was := judgeWait
	judgeWait = 50 * time.Millisecond
	defer func() { judgeWait = was }()
	files := map[string][]string{lateID: packFiles, newerID: packFiles, purgedID: packFiles, panicID: packFiles}
	for id, want := range map[string]struct {
		links  string
		stored int
		judged int
	}{
		lateID:   {ferryID + " " + lampsID + "  ", 1, 2},
		newerID:  {"   ", 1, 2},
		purgedID: {"   ", 0, 0},
		panicID:  {"   ", 0, 0},
	} {
		t.Run(id, func(t *testing.T) {
			hold := make(chan struct{})
			ai := &judgeAI{answer: says("right"), pack: func(p string) (string, error) {
				<-hold
				if id == panicID {
					panic("a pack panic")
				}
				return packAnswer(p)
			}}
			_, e := judgeFixture(t, files, ai, packMapper())
			ctx, cancel := context.WithCancel(context.Background())
			if err := e.Enrich(ctx, id, false, ""); err != nil {
				t.Fatal(err)
			}
			cancel()
			db := e.pg.Get()
			if got := packLinks(linkedRows(t, db, id)); got != "   " {
				t.Errorf("linked %q before the answer", got)
			}
			switch id {
			case newerID:
				newer := &Enricher{pg: e.pg, api: e.api, mappers: e.mappers, aiResolver: &AIResolver{client: &judgeAI{}, pg: e.pg}}
				again(t, newer, id, false)
				newer.Wait()
			case purgedID:
				if err := models.PurgeResourceByID(context.Background(), db, id); err != nil {
					t.Fatal(err)
				}
			}
			waited := make(chan struct{})
			go func() { e.Wait(); close(waited) }()
			select {
			case <-waited:
				t.Error("Wait returned with the call in flight")
			case <-time.After(50 * time.Millisecond):
			}
			hook := logtest.NewGlobal()
			defer log.StandardLogger().ReplaceHooks(log.LevelHooks{})
			close(hold)
			<-waited
			for _, l := range hook.AllEntries() {
				if l.Level <= log.WarnLevel && id != panicID {
					t.Errorf("logged %s: %s (%v)", l.Level, l.Message, l.Data[log.ErrorKey])
				}
			}
			if got := packLinks(linkedRows(t, db, id)); got != want.links || storedPacks(t, e, id) != want.stored || ai.calls() != want.judged {
				t.Errorf("linked %q, %d answers stored, %d links judged; want %q, %d and %d", got, storedPacks(t, e, id), ai.calls(), want.links, want.stored, want.judged)
			}
		})
	}
}

// downMapper fails as an http client does, its URL with the key in the text.
type downMapper struct{ err error }

func (*downMapper) GetName() string { return kpuName }

func (m *downMapper) Map(context.Context, *models.VideoContent, models.ContentType, bool) (*models.VideoMetadata, error) {
	return nil, m.err
}

// A mapper's error on a film its name does not find is a miss: the names after
// it are searched, and the resource ends Done, for the daily refresh takes no
// Error row. In a pack the AI reads the analysis looks for that film; a
// private one it does not read. The error stays in media_info, for
// --force-error, until a run without one; a film its folder names all the same
// leaves none.
func TestEnrichMapperError(t *testing.T) {
	const id, privateID, linkedID = "00000000000000000000000000000000000006f1", "aa000000000000000000000000000000000006f1", "00000000000000000000000000000000000006f3"
	files := []string{"/Harbour Collection/Ferry 2001.mkv", "/Harbour Collection/Lamps of Gullhaven 2003.mkv", "/Harbour Collection/Saltmarrow Tide 2004.mkv"}
	ai := &judgeAI{answer: says("right"), pack: func(string) (string, error) {
		return `{"works":[{"files":"1","type":"movie","name_in_files":"Ferry","title":"Quiet Ferry"}],"skip":"2-3"}`, nil
	}}
	kpu := &downMapper{err: errors.New("no route")}
	enrich, e := judgeFixture(t, map[string][]string{id: files, privateID: files, linkedID: {"/Quiet Ferry 2001 WEB-DL/Brine Flats.mkv"}}, ai, kpu, packMapper())
	db := e.pg.Get()
	state := func(id string) string {
		t.Helper()
		var status models.MediaInfoStatus
		var failure string
		if _, err := db.QueryOne(pg.Scan(&status, &failure), `SELECT status, coalesce(error, '') FROM media_info WHERE resource_id = ?`, id); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(status, " ", failure)
	}
	const failed = `1 got "` + kpuName + `" mapper error: no route`
	for id, ferry := range map[string]string{id: ferryID, privateID: ""} {
		if got, want := enrich(id, ""), map[string]string{files[0]: ferry, files[1]: lampsID, files[2]: tideID}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: linked %v, want %v", id, got, want)
		}
		if got := state(id); got != failed {
			t.Errorf("%s ended as %q, want %q", id, got, failed)
		}
	}

	if got := enrich(linkedID, ""); countLinked(got) != 1 || state(linkedID) != "1 " {
		t.Errorf("a film found by its folder: %v, %q; want it linked and no error", got, state(linkedID))
	}

	if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'a', 1, 1)`, id); err != nil {
		t.Fatal(err)
	}
	if got, err := models.GetErrorResources(context.Background(), db); err != nil || len(got) != 1 {
		t.Errorf("--force-error takes %d resources, %v; want the one with the error", len(got), err)
	}
	kpu.err = nil
	if _, err := db.Exec(`ALTER TABLE media_info DISABLE TRIGGER USER; UPDATE media_info SET updated_at = now() - interval '25 hours' WHERE resource_id = ?; ALTER TABLE media_info ENABLE TRIGGER USER`, id); err != nil {
		t.Fatal(err)
	}
	enrich(id, "")
	if got := state(id); got != "1 " {
		t.Errorf("after a run with the mapper up: %q, want no error", got)
	}
}

// surelyLamps matches like noYear, and "Lamps of Gullhaven" with its year,
// which is sure.
type surelyLamps struct{ noYear }

func (m surelyLamps) Map(ctx context.Context, vc *models.VideoContent, t models.ContentType, f bool) (*models.VideoMetadata, error) {
	if vc.Title == "Lamps of Gullhaven" {
		return &models.VideoMetadata{VideoID: lampsID, Title: vc.Title, Year: vc.Year}, nil
	}
	return m.noYear.Map(ctx, vc, t, f)
}

// A failed write of a sure link fails the resource, and the doubtful row
// before it is still judged and linked.
func TestEnrichJudgeBeforeAWriteError(t *testing.T) {
	const id = "00000000000000000000000000000000000006f4"
	files := []string{"/a/Quiet Ferry 2001.mkv", "/b/Lamps of Gullhaven 2003.mkv"}
	_, e := judgeFixture(t, map[string][]string{id: files}, &judgeAI{answer: says("right")}, surelyLamps{})
	db := e.pg.Get()
	if _, err := db.Exec(`INSERT INTO media_info (resource_id, status) VALUES (?, 0); ALTER TABLE movie_metadata ADD CHECK (video_id <> ?)`, id, lampsID); err != nil {
		t.Fatal(err)
	}
	if mt, err := e.enrichMediaInfo(context.Background(), db, id, false, ""); err == nil || mt != nil {
		t.Errorf("type %v, error %v; want the failed write alone", mt, err)
	}
	if got := linkedRows(t, db, id); got[files[0]] != judgedID || got[files[1]] != "" {
		t.Errorf("linked %v, want the first alone", got)
	}
}

// A pack without episode numbers is searched as a series when most of its files
// have a season; without one it is a course, clips or a disc. Scenes are not
// searched even so, nor is a folder of films with one odd file.
func TestEnrichUnnumberedSeries(t *testing.T) {
	const compilation, scenes = models.MediaInfoMediaTypeSeriesCompilation, models.MediaInfoMediaTypeSeriesSplitScenes
	cases := []struct {
		files []string
		mt    models.MediaInfoMediaType
		want  string
	}{
		{[]string{"/Saltmarrow.Tide.S04E00.Low.Lantern.1080p.mkv"}, compilation, tideID},
		{[]string{"/Saltmarrow Tide 1080p/Season 4/Low Lantern.mkv", "/Saltmarrow Tide 1080p/Season 4/High Lantern.mkv"}, compilation, tideID},
		{[]string{"/Saltmarrow Tide/a/Saltmarrow Tide WEB-DL 1080p.mkv", "/Saltmarrow Tide/b/Saltmarrow Tide WEB-DL 1080p.mkv", "/Saltmarrow Tide/c/Saltmarrow Tide WEB-DL 1080p.mkv"}, compilation, ""},
		{[]string{"/Saltmarrow Tide Season 4 1080p/Scene01.mkv", "/Saltmarrow Tide Season 4 1080p/Scene02.mkv"}, scenes, ""},
		{[]string{"/Saltmarrow Tide 1080p/Season 1/Scene01.mkv", "/Saltmarrow Tide 1080p/Season 2/Scene01.mkv"}, compilation, ""},
		{[]string{"/Saltmarrow Tide 1080p/S01 Anna Quill.mp4", "/Saltmarrow Tide 1080p/S02 Cara Lantern.mp4"}, compilation, ""},
		{[]string{"/Saltmarrow Tide/SaltmarrowTide_s01_AnnaQuill_1080p.mp4"}, compilation, ""},
		{[]string{"/Saltmarrow Tide/Low Lantern 2001.mkv", "/Saltmarrow Tide/High Lantern 2004.mkv", "/Saltmarrow Tide/Extras/Saltmarrow Tide Season 4.mkv"}, compilation, ""},
		{[]string{"/Videos/Saltmarrow Tide 1080p/Season 4/Low Lantern.mkv"}, compilation, ""},
		{[]string{"/Saltmarrow Tide 1080p/S1 (1).avi", "/Saltmarrow Tide 1080p/S1 (2).avi"}, compilation, tideID},
		{[]string{"/Saltmarrow Tide 1080p/S1 E5 The Ford.mkv", "/Saltmarrow Tide 1080p/S1 E6 The Mill.mkv"}, compilation, tideID},
		{[]string{"/Saltmarrow_Tide_s02_BluRay_1080p/The_Ford.mkv"}, compilation, tideID},
	}
	id := func(i int) string { return fmt.Sprintf("%040x", 0x6f20+i) }
	files := map[string][]string{}
	for i, c := range cases {
		files[id(i)] = c.files
	}
	m := packMapper()
	m.byT["Videos"] = &models.VideoMetadata{VideoID: lampsID, Title: "Videos"}
	enrich, e := judgeFixture(t, files, &judgeAI{answer: says("right")}, m)
	for i, c := range cases {
		if got := enrich(id(i), ""); len(got) != 1 || got["series"] != c.want {
			t.Errorf("%v: linked %v, want the series to %q", c.files, got, c.want)
		}
		var mt models.MediaInfoMediaType
		if _, err := e.pg.Get().QueryOne(pg.Scan(&mt), `SELECT media_type FROM media_info WHERE resource_id = ?`, id(i)); err != nil || mt != c.mt {
			t.Errorf("%v: media type %v, %v; want %v", c.files, mt, err, c.mt)
		}
	}
	// The torrent's first file, neither the first by name nor the first written.
	first := func(want string) {
		t.Helper()
		var seriesID uuid.UUID
		if _, err := e.pg.Get().QueryOne(pg.Scan(&seriesID), `SELECT series_id FROM series WHERE resource_id = ?`, id(1)); err != nil {
			t.Fatal(err)
		}
		if got, err := models.GetFirstEpisodePathForSeries(context.Background(), e.pg.Get(), seriesID); err != nil || got != want {
			t.Errorf("judged by %q, %v; want %q", got, err, want)
		}
	}
	first(cases[1].files[0])
	if _, err := e.pg.Get().Exec(`UPDATE episode SET file_idx = 100 WHERE path = ?`, cases[1].files[0]); err != nil {
		t.Fatal(err)
	}
	first(cases[1].files[1])
}

// A film the pack analysis found is a weak link: the file's length has the
// last word.
func TestEnrichPackProbed(t *testing.T) {
	const id = "00000000000000000000000000000000000006f2"
	enrich, e, ai, p := probeFixture(t, map[string][]string{id: packFiles}, packMapper())
	ai.pack = packAnswer
	storeRuntime(t, e.pg.Get(), 951, 1, ferryID, `{"runtime": 100}`)
	p.answer = lasts(30)
	enrich(id, "")
	e.Wait()
	if got := packLinks(linkedRows(t, e.pg.Get(), id)); got != " "+lampsID+"  " || !slices.Equal(p.asked, packFiles[:1]) {
		t.Errorf("linked %q after probing %q; want the film of another length gone", got, p.asked)
	}
}
