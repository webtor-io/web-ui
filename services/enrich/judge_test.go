package enrich

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/webtor-io/web-ui/models"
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
// searched title and year, so only the way decides.
func TestMapMetadata_Sure(t *testing.T) {
	y := int16(2001)
	md := &models.VideoMetadata{VideoID: "tt9000801", Title: "Quiet Ferry", Year: &y, PosterURL: "https://image.example/p.jpg"}
	byT := map[string]*models.VideoMetadata{"Quiet Ferry": md}
	byID := map[string]*models.VideoMetadata{md.VideoID: md}
	for _, tc := range []struct {
		name, title, hint string
		mappers           []MetadataMapper
		want              bool
	}{
		{"the hint", "Lamps of Gullhaven", md.VideoID, []MetadataMapper{&titleAwareMapper{name: tmdbName, byID: byID}}, true},
		{"the own key", "Quiet Ferry", "", []MetadataMapper{&titleAwareMapper{name: tmdbName, byT: byT}}, true},
		{"a folder title", "Lamps of Gullhaven", "", []MetadataMapper{&titleAwareMapper{name: tmdbName, byT: byT}}, false},
		{"Kinopoisk upgraded to TMDB", "Quiet Ferry", "", []MetadataMapper{&titleAwareMapper{name: tmdbName, byID: byID},
			&titleAwareMapper{name: kpuName, byT: byT}}, false},
	} {
		vc := &models.VideoContent{Title: tc.title, Year: &y, Metadata: map[string]any{"path_titles": []any{"Quiet Ferry"}}}
		en := &Enricher{mappers: tc.mappers}
		got, sure, err := en.mapMetadata(context.Background(), vc, models.ContentTypeMovie, false, tc.hint, filmPath, &resourceRun{})
		if err != nil || got == nil || sure != tc.want {
			t.Errorf("%s: %+v, sure %v, %v; want sure %v", tc.name, got, sure, err, tc.want)
		}
	}
}

// judgeAI is the judge: answer turns the user prompt into its verdict.
type judgeAI struct {
	ac.Client
	answer func(prompt string) (string, error)

	mu            sync.Mutex
	prompts       []string
	running, most int
}

func (*judgeAI) Provider() ac.Provider { return ac.Anthropic }

func (c *judgeAI) CallTool(_ context.Context, r ac.Request, _ ac.Tool) (ac.ToolResponse, error) {
	p := r.Messages[0].Content
	c.mu.Lock()
	c.prompts = append(c.prompts, p)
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

// judgeFixture is enrichFixtureLookup with a judge. A resource whose id
// starts with "aa" is private.
func judgeFixture(t *testing.T, files map[string][]string, ai *judgeAI, mappers ...MetadataMapper) (func(id, hint string) map[string]string, *Enricher) {
	t.Helper()
	enrich, e := enrichFixtureLookup(t, files, func(w http.ResponseWriter, id string) {
		_, _ = fmt.Fprintf(w, `{"id":%q,"private":%v}`, id, strings.HasPrefix(id, "aa"))
	}, mappers...)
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

// The user message is the one the numbers were measured with.
func TestJudgePrompt(t *testing.T) {
	y := int16(2001)
	ai := &judgeAI{answer: says("right")}
	r := &AIResolver{client: ai, timeout: time.Minute}
	for _, tc := range []struct {
		ct   models.ContentType
		md   models.VideoMetadata
		want string
	}{
		{models.ContentTypeMovie, models.VideoMetadata{Title: "Quiet Ferry", OriginalTitle: "Тихий паром", Year: &y, Plot: strings.Repeat("ж", 201)},
			"File: /a/b.mkv\nEntry: film Quiet Ferry / Тихий паром (2001)\nPlot: " + strings.Repeat("ж", 200)},
		{models.ContentTypeSeries, models.VideoMetadata{Title: "Saltmarrow Tide", OriginalTitle: "Saltmarrow Tide"},
			"File: /a/b.mkv\nEntry: series Saltmarrow Tide (no date)\nPlot: none"},
	} {
		ai.prompts = nil
		if _, err := r.JudgeLink(context.Background(), "/a/b.mkv", tc.ct, &tc.md); err != nil {
			t.Fatal(err)
		}
		if ai.prompts[0] != tc.want {
			t.Errorf("asked %q, want %q", ai.prompts[0], tc.want)
		}
	}
}

// A sure link is not judged. A stored verdict is used without a call until
// force asks again, and goes with the resource.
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
		step := func(name, link string, calls int, got map[string]string) {
			t.Helper()
			if got[c.row] != link || ai.calls() != calls {
				t.Errorf("%s %s: %v after %d calls, want %q after %d", c.row, name, got, ai.calls(), link, calls)
			}
		}
		ai.answer = says("wrong")
		step("first", "", 1, enrich(id, ""))
		ai.answer = says("right")
		step("stored wrong", "", 1, again(t, e, id, false))
		step("force", c.videoID, 2, again(t, e, id, true))
		ai.answer = says("wrong")
		step("stored right", c.videoID, 2, again(t, e, id, false))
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
// each once; the rest have no link until the next enrichment asks.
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
}

// A panic in one call costs its own link and not the process; a provider
// that is down is one line per resource.
func TestEnrichJudgePanicAndOutage(t *testing.T) {
	const (
		panicID  = "00000000000000000000000000000000000000e1"
		outageID = "00000000000000000000000000000000000000e2"
	)
	ai := &judgeAI{}
	enrich, _ := judgeFixture(t, map[string][]string{panicID: shorts(4), outageID: shorts(4)}, ai, noYear{})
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
		l.Data["resource_id"] != panicID || !strings.HasPrefix(l.Data["title"].(string), "Quiet Wharf") {
		t.Errorf("%d links logged, the last as %+v; want 3 with what was judged", lines("judged a link"), l)
	}
	ai.answer = func(string) (string, error) { return "", errors.New("overloaded") }
	if got := enrich(outageID, ""); countLinked(got) != 4 || lines("judging failed") != 1 {
		t.Errorf("%v with %d failures logged, want 4 linked and one", got, lines("judging failed"))
	}
}

// failOn answers like noYear until the title it fails on.
type failOn struct {
	noYear
	title string
}

func (m failOn) Map(ctx context.Context, vc *models.VideoContent, t models.ContentType, f bool) (*models.VideoMetadata, error) {
	if vc.Title == m.title {
		return nil, errors.New("tmdb is down")
	}
	return m.noYear.Map(ctx, vc, t, f)
}

// A mapper error fails the resource, and the rows mapped before it are
// still judged and linked.
func TestEnrichJudgeBeforeAMapperError(t *testing.T) {
	const id = "00000000000000000000000000000000000000f1"
	files := []string{"/Quiet Ferry 2001.mkv", "/Lamps of Gullhaven 2003.mkv", "/Brine Flats Walk 2004.mkv"}
	ai := &judgeAI{answer: says("right")}
	_, e := judgeFixture(t, map[string][]string{id: files}, ai, failOn{title: "Brine Flats Walk"})
	if _, err := e.pg.Get().Exec(`INSERT INTO media_info (resource_id, status) VALUES (?, 0)`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.enrichMediaInfo(context.Background(), e.pg.Get(), id, false, ""); err == nil {
		t.Error("the mapper's error is lost")
	}
	if got := linkedRows(t, e.pg.Get(), id); countLinked(got) != 2 || got[files[2]] != "" {
		t.Errorf("linked %v, want the first two", got)
	}
}
