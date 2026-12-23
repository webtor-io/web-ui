package enrich

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/golang-jwt/jwt/v5"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
	aem "github.com/webtor-io/web-ui/models/ai_enrich"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
)

func TestDurationFits(t *testing.T) {
	for _, tc := range []struct {
		d, r float64
		want bool
	}{
		{84.9, 100, false}, {85, 100, true}, {100, 100, true}, {140, 100, true}, {140.1, 100, false},
		{44.9, 100, false}, {45, 100, true}, {60, 100, true}, {60.1, 100, false}, // one file of two
		{2, 5, true}, {1.9, 5, false}, {8, 5, true}, {8.1, 5, false}, // a short
		{0, 100, true}, {100, 0, true}, {0, 0, true}, // unknown
	} {
		if got := durationFits(tc.d, tc.r, false); got != tc.want {
			t.Errorf("%v min for a film of %v: fits = %v, want %v", tc.d, tc.r, got, tc.want)
		}
	}
	for _, tc := range []struct {
		d, r float64
		want bool
	}{{44.9, 100, false}, {45, 100, true}, {70, 100, true}, {200, 100, true}, {200.1, 100, false}, {8, 5, true}, {2, 5, true}} {
		if got := durationFits(tc.d, tc.r, true); got != tc.want {
			t.Errorf("%v min for a film of %v, named by the file: fits = %v, want %v", tc.d, tc.r, got, tc.want)
		}
	}
}

// A file named as the film, year included, keeps its link when only TMDB's
// runtime is off.
func TestCheckDurationNamed(t *testing.T) {
	db := pgtest.Start(t)
	e := &Enricher{pg: pgtest.CS(t, db)}
	storeRuntime(t, db, 901, 1, checkedEntry, `{"runtime": 100}`)
	for i, tc := range []struct {
		title    string
		year     any // the row's; the film is Quiet Ferry, 2001
		filmYear any
		minutes  float64
		kept     bool
	}{
		{"The Quiet-Ferry", 2001, 2001, 70, true},
		{"Quiet Ferry", 2001, 2001, 30, false},
		{"Quiet Ferry", 2002, 2001, 70, false},
		{"Quiet Ferry", nil, 2001, 70, false},
		{"Quiet Ferry", 2001, nil, 70, false},
		{"Quiet Ferry", nil, nil, 70, false},
		{"Quiet Wharf", 2001, 2001, 70, false},
	} {
		id, p := fmt.Sprintf("%040d", i), checkedFilm
		linkFile(t, db, id, &p, checkedEntry)
		if _, err := db.Exec(`UPDATE movie SET title = ?, year = ? WHERE resource_id = ?; UPDATE movie_metadata SET year = ?`,
			tc.title, tc.year, id, tc.filmYear); err != nil {
			t.Fatal(err)
		}
		e.CheckDuration(id, checkedFilm, tc.minutes*60)
		e.Wait()
		if got := linkedRows(t, db, id)[checkedFilm] != ""; got != tc.kept {
			t.Errorf("%q %v, a film of %v, %v of 100 minutes: linked = %v, want %v", tc.title, tc.year, tc.filmYear, tc.minutes, got, tc.kept)
		}
	}
}

const (
	checkedID    = "00000000000000000000000000000000000001a1"
	checkedFilm  = "/Quiet Ferry 2001/Quiet Ferry 2001.mkv"
	checkedEntry = "tt9000901"
)

// storeRuntime puts an entry's TMDB details in the cache: tmdbID, type,
// IMDb id ("" none) and the metadata.
func storeRuntime(t *testing.T, db *pg.DB, tmdbID, typ int, imdbID, metadata string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO tmdb.info (tmdb_id, type, imdb_id, title, metadata) VALUES (?, ?, nullif(?, ''), 'x', ?)`,
		tmdbID, typ, imdbID, metadata); err != nil {
		t.Fatal(err)
	}
}

// linkFile gives a resource a movie row linked to an entry; a nil path is a
// row written before the column.
func linkFile(t *testing.T, db *pg.DB, id string, path *string, videoID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO media_info (resource_id, status) VALUES (?, 1) ON CONFLICT DO NOTHING`, id); err != nil {
		t.Fatal(err)
	}
	mdID, err := models.UpsertMovieMetadata(ctx, db, &models.VideoMetadata{VideoID: videoID, Title: "Quiet Ferry"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO movie (resource_id, title, path, movie_metadata_id) VALUES (?, 'Quiet Ferry', ?, ?)`, id, path, mdID); err != nil {
		t.Fatal(err)
	}
}

// Whose link a played file's length takes away, and what is stored for it.
func TestCheckDuration(t *testing.T) {
	db := pgtest.Start(t)
	e := &Enricher{pg: pgtest.CS(t, db)}
	storeRuntime(t, db, 900, 2, checkedEntry, `{"runtime": 30}`) // a series with the film's IMDb id
	storeRuntime(t, db, 901, 1, checkedEntry, `{"runtime": 100}`)
	storeRuntime(t, db, 902, 1, "", `{"runtime": 100}`)
	storeRuntime(t, db, 902, 2, "", `{"runtime": 30}`) // a series of the same number
	storeRuntime(t, db, 903, 1, "tt9000903", `{"runtime": 0}`)
	storeRuntime(t, db, 904, 1, "tt9000904", `{}`)
	storeRuntime(t, db, 905, 2, "tt9000905", `{"runtime": 100}`)
	const trailer, disc = "/Quiet Ferry 2001/Trailer.mkv", "/Quiet Ferry 2001/%s/a.mkv"
	type check struct {
		name, entry string
		links       []string // the resource's linked files
		played      string
		minutes     float64
		unlinked    bool // the played file's
	}
	cases := []check{
		{"IMDb id", checkedEntry, []string{checkedFilm}, checkedFilm, 30, true},
		{"TMDB-only id", "tmdb902", []string{checkedFilm}, checkedFilm, 30, true},
		{"the length fits", checkedEntry, []string{checkedFilm}, checkedFilm, 95, false},
		{"unknown length", checkedEntry, []string{checkedFilm}, checkedFilm, 0, false},
		{"runtime 0", "tt9000903", []string{checkedFilm}, checkedFilm, 30, false},
		{"no runtime", "tt9000904", []string{checkedFilm}, checkedFilm, 30, false},
		{"a series' entry", "tt9000905", []string{checkedFilm}, checkedFilm, 30, false},
		{"no details stored", "tt9000906", []string{checkedFilm}, checkedFilm, 30, false},
		{"another database's id", "kp901", []string{checkedFilm}, checkedFilm, 30, false},
		{"a DVD's file", checkedEntry, []string{fmt.Sprintf(disc, "Video_TS")}, fmt.Sprintf(disc, "Video_TS"), 30, false},
		{"a Blu-ray's file", checkedEntry, []string{fmt.Sprintf(disc, "BDMV/STREAM")}, fmt.Sprintf(disc, "BDMV/STREAM"), 30, false},
		{"a folder that only sounds like a disc", checkedEntry, []string{fmt.Sprintf(disc, "Not BDMV")}, fmt.Sprintf(disc, "Not BDMV"), 30, true},
		{"a trailer without a row", checkedEntry, []string{checkedFilm}, trailer, 2, false},
		{"a trailer linked to its film", checkedEntry, []string{checkedFilm, trailer}, trailer, 2, true},
	}
	// A disc's file without its folder, and streams joined from parts.
	for _, f := range []string{"VTS_01_1.VOB", "STREAM/00001.m2ts", "a.mts", "a.ts", "a.mpg", "a.mpeg"} {
		f = "/Quiet Ferry 2001/" + f
		cases = append(cases, check{f, checkedEntry, []string{f}, f, 30, false})
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := fmt.Sprintf("%040d", i)
			for _, p := range tc.links {
				linkFile(t, db, id, &p, tc.entry)
			}
			e.CheckDuration(id, tc.played, tc.minutes*60)
			e.Wait()
			want, stored := map[string]string{}, ""
			for _, p := range tc.links {
				want[p] = tc.entry
			}
			if tc.unlinked {
				want[tc.played], stored = "", tc.played+" "+tc.entry+" 2 duration"
			}
			if got := linkedRows(t, db, id); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("links %v, want %v", got, want)
			}
			if got := storedVerdicts(t, e, id); got != stored {
				t.Errorf("stored %q, want %q", got, stored)
			}
			// What "watched" is marked by.
			ref, err := models.ResolveVideoFromResourcePath(context.Background(), db, id, tc.played)
			if err != nil || (ref == nil) != (want[tc.played] == "") {
				t.Errorf("the played file resolves to %+v, %v", ref, err)
			}
		})
	}

	t.Run("a row without a path", func(t *testing.T) {
		linkFile(t, db, checkedID, nil, checkedEntry)
		e.CheckDuration(checkedID, checkedFilm, 30*60)
		e.Wait()
		n, err := db.Model((*models.Movie)(nil)).Where("resource_id = ? AND movie_metadata_id IS NOT NULL", checkedID).Count()
		if err != nil || n != 1 || storedVerdicts(t, e, checkedID) != "" {
			t.Errorf("%d linked, %v, stored %q; want the link kept", n, err, storedVerdicts(t, e, checkedID))
		}
	})
}

// A row linked to another entry while the check ran keeps the new link.
func TestUnlinkMovieFromMetadata_OtherEntry(t *testing.T) {
	db := pgtest.Start(t)
	p := checkedFilm
	linkFile(t, db, checkedID, &p, checkedEntry)
	other, err := models.UpsertMovieMetadata(context.Background(), db, &models.VideoMetadata{VideoID: "tt9000907", Title: "Quiet Ferry"})
	if err != nil {
		t.Fatal(err)
	}
	if err := models.UnlinkMovieFromMetadata(context.Background(), db, checkedID, p, other); err != nil {
		t.Fatal(err)
	}
	if got := linkedRows(t, db, checkedID); got[p] != checkedEntry {
		t.Errorf("linked %v, want %s kept", got, checkedEntry)
	}
}

// Without the verdict the next enrichment would bring the link back, so a
// verdict that is not stored removes nothing. A removal, a failure and a
// panic are one line each.
func TestCheckDurationFailures(t *testing.T) {
	hook := logtest.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(log.LevelHooks{})
	said := func(level log.Level, msg string) *log.Entry {
		t.Helper()
		for _, l := range hook.AllEntries() {
			if l.Level == level && strings.HasPrefix(l.Message, msg) {
				return l
			}
		}
		t.Errorf("no %s %q", level, msg)
		return &log.Entry{}
	}
	db := pgtest.Start(t)
	e := &Enricher{pg: pgtest.CS(t, db)}
	storeRuntime(t, db, 901, 1, checkedEntry, `{"runtime": 100}`)
	const other = "00000000000000000000000000000000000001a2"
	p := checkedFilm
	linkFile(t, db, checkedID, &p, checkedEntry)
	linkFile(t, db, other, &p, checkedEntry)
	e.CheckDuration(other, checkedFilm, 30*60)
	e.Wait()
	if got, want := said(log.InfoLevel, "enrich: unlinked").Data, (log.Fields{"resource_id": other, "video_id": checkedEntry, "minutes": 30., "runtime": 100.}); !reflect.DeepEqual(got, want) {
		t.Errorf("logged %v, want %v", got, want)
	}
	if _, err := db.Exec(`ALTER TABLE ai_enrich.verdict ADD CHECK (false) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	e.CheckDuration(checkedID, checkedFilm, 30*60)
	e.Wait()
	if got := linkedRows(t, db, checkedID); got[checkedFilm] != checkedEntry {
		t.Errorf("linked %v, want the link kept", got)
	}
	said(log.WarnLevel, "enrich: length check failed")

	broken := &Enricher{} // no database handle
	broken.CheckDuration(checkedID, checkedFilm, 30*60)
	broken.Wait()
	if s, _ := said(log.ErrorLevel, "enrich: length check panic").Data["stack"].(string); !strings.Contains(s, "checkDuration") {
		t.Errorf("the panic's stack: %q", s)
	}
}

// A length's verdict decides on every later match of the file and the
// entry; the judge's stored "wrong" still says nothing about a sure one.
func TestEnrichDurationVerdict(t *testing.T) {
	const id = checkedID
	y := int16(2001)
	md := &models.VideoMetadata{VideoID: checkedEntry, Title: "Quiet Ferry", Year: &y}
	sure := &titleAwareMapper{name: tmdbName, byT: map[string]*models.VideoMetadata{"Quiet Ferry": md},
		byID: map[string]*models.VideoMetadata{md.VideoID: md}}
	doubtful := &titleAwareMapper{name: omdbName, byT: sure.byT}
	ai := &judgeAI{answer: says("right")}
	enrich, e := judgeFixture(t, map[string][]string{id: {checkedFilm}}, ai, sure)
	db, resolver := e.pg.Get(), e.aiResolver
	enrich(id, "")
	for _, tc := range []struct {
		name, hint string
		mapper     MetadataMapper
		noAI       bool
		judge      bool // the judge's "wrong" lets the link through
	}{
		{"a sure match", "", sure, false, true},
		{"a hint", md.VideoID, sure, false, true},
		{"no resolver", "", doubtful, true, true},
		{"a doubtful match", "", doubtful, false, false},
	} {
		e.mappers, e.aiResolver = []MetadataMapper{tc.mapper}, resolver
		if tc.noAI {
			e.aiResolver = nil
		}
		for model, linked := range map[string]bool{aem.ModelDuration: false, "judge-model": tc.judge} {
			for _, force := range []bool{false, true} {
				if force && !linked && model != aem.ModelDuration {
					continue // the judge is asked again: TestEnrichJudgeStored
				}
				putVerdict(t, db, id, model)
				if _, err := e.enrichMediaInfo(context.Background(), db, id, force, tc.hint); err != nil {
					t.Fatal(err)
				}
				if got := linkedRows(t, db, id); (got[checkedFilm] != "") != linked {
					t.Errorf("%s, %s's verdict, force %v: %v, want linked %v", tc.name, model, force, got, linked)
				}
			}
		}
	}
	if ai.calls() != 0 {
		t.Errorf("the judge was asked %d times", ai.calls())
	}
	// Another entry for the file is a new question.
	ai.answer = func(string) (string, error) { return "", errors.New("overloaded") }
	e.aiResolver = resolver
	e.mappers = []MetadataMapper{noYear{}}
	putVerdict(t, db, id, aem.ModelDuration)
	if got := again(t, e, id, false); got[checkedFilm] != judgedID {
		t.Errorf("another entry: %v, want %s", got, judgedID)
	}
}

// putVerdict stores a "wrong" on checkedFilm and its entry, and nothing else.
func putVerdict(t *testing.T, db *pg.DB, id, model string) {
	t.Helper()
	if _, err := db.Exec(`DELETE FROM ai_enrich.verdict`); err != nil {
		t.Fatal(err)
	}
	if stored, err := aem.PutVerdict(context.Background(), db, id, aem.LinkKey{Path: checkedFilm, VideoID: checkedEntry}, aem.VerdictWrong, model); err != nil || !stored {
		t.Fatal(stored, err)
	}
}

// A judge that answers after the length refused the link neither replaces
// the verdict nor writes the link.
func TestEnrichDurationBeforeJudge(t *testing.T) {
	asked, answer := make(chan struct{}), make(chan struct{})
	ai := &judgeAI{answer: func(string) (string, error) { close(asked); <-answer; return "right", nil }}
	y := int16(2001)
	enrich, e := judgeFixture(t, map[string][]string{checkedID: {checkedFilm}}, ai, &titleAwareMapper{name: omdbName,
		byT: map[string]*models.VideoMetadata{"Quiet Ferry": {VideoID: checkedEntry, Title: "Quiet Ferry", Year: &y}}})
	wait := judgeWait
	judgeWait = 0
	defer func() { judgeWait = wait }()
	enrich(checkedID, "")
	<-asked
	putVerdict(t, e.pg.Get(), checkedID, aem.ModelDuration)
	close(answer)
	e.Wait()
	if got, want := storedVerdicts(t, e, checkedID), checkedFilm+" "+checkedEntry+" 2 duration"; got != want {
		t.Errorf("stored %q, want %q", got, want)
	}
	if got := linkedRows(t, e.pg.Get(), checkedID); got[checkedFilm] != "" {
		t.Errorf("linked %v, want none", got)
	}
}

// A trailer that comes first and shares the film's title costs the film
// nothing: the row is the film's, played or probed. One written on the
// trailer before that rule is the film's after the next enrichment.
func TestCheckDurationTrailerFirst(t *testing.T) {
	const (
		sureID = "00000000000000000000000000000000000004a1"
		packID = "00000000000000000000000000000000000004a2"
		weakID = "00000000000000000000000000000000000004a3"
	)
	files := map[string][]string{
		sureID: {"/Quiet.Ferry.2001/Quiet.Ferry.2001.1080p-trailer.mkv", "/Quiet.Ferry.2001/Quiet.Ferry.2001.1080p.mkv"},
		packID: {"/Harbour/Quiet.Ferry.2001.1080p-trailer.mkv", "/Harbour/Quiet.Ferry.2001.1080p.mkv", "/Harbour/Marsh.Lantern.1999.1080p.mkv"},
		weakID: {"/Quiet.Ferry.WEB-DL/Quiet.Ferry.WEB-DL-trailer.mkv", "/Quiet.Ferry.WEB-DL/Quiet.Ferry.WEB-DL.mkv"},
	}
	enrich, e, _, p := probeFixture(t, files, weakMapper(tmdbName))
	db := e.pg.Get()
	for id, fs := range files {
		enrich(id, "")
		e.Wait()
		e.CheckDuration(id, fs[0], 2*60)
		e.CheckDuration(id, fs[1], 100*60)
		e.Wait()
		if got := linkedRows(t, db, id); got[fs[1]] != weakEntry || countLinked(got) != 1 || strings.Contains(storedVerdicts(t, e, id), aem.ModelDuration) {
			t.Errorf("%s: linked %v, stored %q", fs[1], got, storedVerdicts(t, e, id))
		}
	}
	if want := files[weakID][1:]; !slices.Equal(p.asked, want) {
		t.Errorf("probed %q, want %q", p.asked, want)
	}

	if _, err := db.Exec(`UPDATE movie SET path = ? WHERE resource_id = ?`, files[sureID][0], sureID); err != nil {
		t.Fatal(err)
	}
	e.CheckDuration(sureID, files[sureID][0], 2*60)
	e.Wait()
	if got := linkedRows(t, db, sureID); countLinked(got) != 0 {
		t.Errorf("an earlier row: %v, want it unlinked", got)
	}
	if got := again(t, e, sureID, false); got[files[sureID][1]] != weakEntry {
		t.Errorf("an earlier row, enriched again: %v", got)
	}
}

// An over-long path is stored cut, as the judge's: the whole of it does not
// fit the table's index, and the verdict must be found again.
func TestEnrichDurationLongPath(t *testing.T) {
	file := "/" + longFolder() + checkedFilm
	y := int16(2001)
	mapper := &titleAwareMapper{name: tmdbName, byT: map[string]*models.VideoMetadata{
		"Quiet Ferry": {VideoID: checkedEntry, Title: "Quiet Ferry", Year: &y}}}
	enrich, e := enrichFixtureLookup(t, map[string][]string{checkedID: {file}}, nil, mapper)
	storeRuntime(t, e.pg.Get(), 901, 1, checkedEntry, `{"runtime": 100}`)
	if got := enrich(checkedID, ""); got[file] != checkedEntry {
		t.Fatalf("not linked: %d rows", len(got))
	}
	e.CheckDuration(checkedID, file, 30*60)
	e.Wait()
	if got := linkedRows(t, e.pg.Get(), checkedID); got[file] != "" {
		t.Error("still linked after the check")
	}
	if got := again(t, e, checkedID, false); got[file] != "" {
		t.Error("linked again")
	}
}

// prober is torrent-http-proxy with content-prober behind it: answer gives a
// file's length in seconds, 0 for a failed probe.
type prober struct {
	answer func(ctx context.Context, path string) float64

	mu            sync.Mutex
	asked         []string // the files probed
	running, most int
}

func (p *prober) serve(w http.ResponseWriter, r *http.Request, path string) {
	p.mu.Lock()
	p.asked = append(p.asked, path)
	p.running++
	p.most = max(p.most, p.running)
	p.mu.Unlock()
	d := p.answer(r.Context(), path)
	p.mu.Lock()
	p.running--
	p.mu.Unlock()
	if d == 0 {
		http.Error(w, "probing failed for http://thp/f?token=secret&api-key=k", http.StatusInternalServerError)
		return
	}
	_, _ = fmt.Fprintf(w, `{"format":{"duration":"%f"}}`, d)
}

func lasts(minutes float64) func(context.Context, string) float64 {
	return func(context.Context, string) float64 { return minutes * 60 }
}

const (
	weakFile  = "/Quiet Ferry WEB-DL.mkv" // no year
	weakEntry = "tt9000931"               // 100 minutes
)

// weakMapper knows one film by its title, as TMDB does.
func weakMapper(name string) *titleAwareMapper {
	y := int16(2001)
	md := &models.VideoMetadata{VideoID: weakEntry, Title: "Quiet Ferry", Year: &y}
	return &titleAwareMapper{name: name, byT: map[string]*models.VideoMetadata{"Quiet Ferry": md},
		byID: map[string]*models.VideoMetadata{weakEntry: md}}
}

// probeFixture is judgeFixture in the web server: with probes.
func probeFixture(t *testing.T, files map[string][]string, mappers ...MetadataMapper) (func(id, hint string) map[string]string, *Enricher, *judgeAI, *prober) {
	t.Helper()
	ai, p := &judgeAI{answer: says("right")}, &prober{answer: lasts(100)}
	enrich, e := judgeFixture(t, files, ai, mappers...)
	rest := restAPI(t, files, ai.lookup)
	e.ProbeLengths = true
	e.api = fixtureAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var id, file string
		var i int
		if n, _ := fmt.Sscanf(strings.ReplaceAll(r.URL.Path, "/", " "), " resource %s export f%d", &id, &i); n == 2 {
			var claims api.Claims
			if _, err := jwt.ParseWithClaims(r.Header.Get("X-Token"), &claims, func(*jwt.Token) (any, error) { return []byte("test"), nil }); err != nil || !claims.Internal {
				t.Errorf("exported as %+v, %v; want internal", claims, err)
			}
			_, _ = fmt.Fprintf(w, `{"exports":{"download":{"url":"http://%s/dl/%s/f%d?token=t"}}}`, r.Host, id, i)
			return
		}
		if n, _ := fmt.Sscanf(strings.ReplaceAll(r.URL.Path, "/", " "), " dl %s %s", &id, &file); n == 2 {
			if n, _ := fmt.Sscanf(file, "f%d~cp", &i); n != 1 || r.URL.Query().Get("token") != "t" {
				t.Errorf("asked for %s", r.URL)
			}
			p.serve(w, r, files[id][i])
			return
		}
		rest(w, r)
	}))
	storeRuntime(t, e.pg.Get(), 931, 1, weakEntry, `{"runtime": 100}`)
	return enrich, e, ai, p
}

// Which links have their file's length asked for: those of a public
// torrent's film found without its own title or year, once written, in the
// web server. Every file here is 30 minutes of a 100 minute film.
func TestEnrichProbesWeakLinks(t *testing.T) {
	const folderFile = "/Quiet Ferry/Lamps of Gullhaven 2001.mkv"
	series := []string{"/Quiet Ferry S01/Quiet Ferry S01E01.mkv", "/Quiet Ferry S01/Quiet Ferry S01E02.mkv", "/Quiet Ferry S01/Quiet Ferry S01E03.mkv"}
	cases := []struct {
		name, id string // id: the prefix
		files    []string
		mapper   MetadataMapper
		set      func(e *Enricher, ai *judgeAI)
		hint     string
		probed   bool
		linked   bool
	}{
		{name: "no year", files: []string{weakFile}, probed: true},
		{name: "a folder's title", files: []string{folderFile}, probed: true},
		{name: "titled by its folder", files: []string{"/Quiet Ferry (2001)/05 - Lamps of Gullhaven.mkv"}, probed: true},
		{name: "an AI candidate", files: []string{"/Lamps of Gullhaven 2001.mkv"}, probed: true, set: func(e *Enricher, _ *judgeAI) {
			e.aiResolver.client, e.aiResolver.maxCandidates = &fakeAI{title: "Quiet Ferry"}, 1
		}},
		{name: "no resolver", files: []string{weakFile}, probed: true, set: func(e *Enricher, _ *judgeAI) { e.aiResolver = nil }},
		{name: "a failed judge", files: []string{weakFile}, probed: true, set: func(_ *Enricher, ai *judgeAI) {
			ai.answer = func(string) (string, error) { return "", errors.New("overloaded") }
		}},

		{name: "sure", files: []string{"/Quiet Ferry 2001.mkv"}, linked: true},
		{name: "own title and year, judged", files: []string{"/Quiet Ferry 2001.mkv"}, mapper: weakMapper(omdbName), linked: true},
		{name: "a hint", files: []string{weakFile}, hint: weakEntry, linked: true},
		{name: "a series", files: series, linked: true},
		{name: "refused by the judge", files: []string{weakFile}, set: func(_ *Enricher, ai *judgeAI) { ai.answer = says("wrong") }},
		{name: "private", id: "aa", files: []string{weakFile}, linked: true},
		{name: "private, no resolver", id: "aa", files: []string{weakFile}, linked: true, set: func(e *Enricher, _ *judgeAI) { e.aiResolver = nil }},
		{name: "upload", id: models.UploadPrefix, files: []string{weakFile}, linked: true},
		{name: "rest-api down", files: []string{weakFile}, linked: true, set: func(_ *Enricher, ai *judgeAI) { ai.apiDown.Store(true) }},
		{name: "a batch command", files: []string{weakFile}, linked: true, set: func(e *Enricher, _ *judgeAI) { e.ProbeLengths = false }},
		{name: "no runtime", files: []string{weakFile}, mapper: noYear{}, linked: true},
		{name: "a disc folder", files: []string{"/Quiet Ferry WEB-DL/VIDEO_TS/VTS_01_1.vob"}, linked: true},
	}
	files := map[string][]string{}
	for i := range cases {
		cases[i].id = fmt.Sprintf("%s%0*d", cases[i].id, 40-len(cases[i].id), i)
		files[cases[i].id] = cases[i].files
	}
	enrich, e, ai, p := probeFixture(t, files)
	p.answer = lasts(30)
	resolver := *e.aiResolver
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := resolver
			e.aiResolver, e.ProbeLengths, e.mappers = &r, true, []MetadataMapper{weakMapper(tmdbName)}
			ai.answer, p.asked = says("right"), nil
			ai.apiDown.Store(false)
			if c.mapper != nil {
				e.mappers = []MetadataMapper{c.mapper}
			}
			if c.set != nil {
				c.set(e, ai)
			}
			enrich(c.id, c.hint)
			e.Wait()
			if got := countLinked(linkedRows(t, e.pg.Get(), c.id)) == 1; got != c.linked || (len(p.asked) == 1) != c.probed || len(p.asked) > 1 {
				t.Errorf("probed %q, linked %v; want probed %v, linked %v", p.asked, got, c.probed, c.linked)
			}
		})
	}
}

// weakPack is a pack of n films without a year.
func weakPack(n int) (out []string) {
	for i := range n {
		out = append(out, fmt.Sprintf("/Harbour Shorts/Quiet Wharf%c WEB-DL.mkv", 'a'+i))
	}
	return
}

// A resource's files are probed one after another in the torrent's order,
// maxProbes at most, and none after a failed probe or one that took its time.
// Enrich waits for none of it.
func TestEnrichProbeLimits(t *testing.T) {
	const (
		packID = "00000000000000000000000000000000000003a1"
		failID = "00000000000000000000000000000000000003a2"
		slowID = "00000000000000000000000000000000000003a3"
	)
	pack := weakPack(10)
	enrich, e, _, p := probeFixture(t, map[string][]string{packID: pack, failID: pack, slowID: pack}, noYear{})
	storeRuntime(t, e.pg.Get(), 932, 1, judgedID, `{"runtime": 100}`)
	wait := judgeWait
	judgeWait = 20 * time.Second // what waiting for the probes would take
	defer func() { judgeWait = wait }()
	release := make(chan struct{})
	p.answer = func(context.Context, string) float64 { <-release; return 6000 }
	start := time.Now()
	if got := enrich(packID, ""); countLinked(got) != len(pack) || time.Since(start) >= judgeWait {
		t.Errorf("%d of %d linked before the first answer, after %v", countLinked(got), len(pack), time.Since(start))
	}
	close(release)
	e.Wait()
	if !slices.Equal(p.asked, pack[:8]) || p.most != 1 {
		t.Errorf("probed %q, %d at a time; want the first 8, one by one", p.asked, p.most)
	}

	hook := logtest.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(log.LevelHooks{})
	p.asked = nil
	p.answer = func(_ context.Context, path string) float64 {
		if path == pack[2] {
			return 0
		}
		return 1800
	}
	enrich(failID, "")
	e.Wait()
	if got := linkedRows(t, e.pg.Get(), failID); !slices.Equal(p.asked, pack[:3]) || countLinked(got) != len(pack)-2 || got[pack[2]] == "" {
		t.Errorf("probed %q, linked %v; want three probed and the first two unlinked", p.asked, got)
	}
	var said []log.Fields
	for _, l := range hook.AllEntries() {
		if l.Message == "enrich: probed the files of weak links" {
			said = append(said, l.Data)
		}
	}
	if len(said) != 1 || said[0]["files"] != 3 || !strings.Contains(fmt.Sprint(said[0]["cause"]), "probing failed") || strings.Contains(fmt.Sprint(said[0]), "secret") {
		t.Errorf("logged %v, want one line with 3 files and a cause without the token", said)
	}

	was := probeTimeout
	probeTimeout = 50 * time.Millisecond
	defer func() { probeTimeout = was }()
	p.asked = nil
	p.answer = func(ctx context.Context, _ string) float64 {
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		return 1800
	}
	enrich(slowID, "")
	e.Wait()
	if got := linkedRows(t, e.pg.Get(), slowID); len(p.asked) != 1 || countLinked(got) != len(pack) {
		t.Errorf("a probe out of time: probed %q, %d linked", p.asked, countLinked(got))
	}
}

// A pack's other files are not asked for, and a file with nothing to compare
// counts too: eight without a row leave none for the ninth.
func TestEnrichProbesOnlyWeakFiles(t *testing.T) {
	const mixedID, lastID = "00000000000000000000000000000000000005a1", "00000000000000000000000000000000000005a2"
	pack, mixed := weakPack(9), []string{"/Harbour/Marsh Lantern 1999.mkv", "/Harbour/Quiet Ferry WEB-DL.mkv"}
	y, mapper := int16(1999), weakMapper(tmdbName)
	mapper.byT["Marsh Lantern"] = &models.VideoMetadata{VideoID: "tt9000933", Title: "Marsh Lantern", Year: &y}
	enrich, e, _, p := probeFixture(t, map[string][]string{mixedID: mixed, lastID: pack}, mapper)
	db := e.pg.Get()
	storeRuntime(t, db, 933, 1, "tt9000933", `{"runtime": 100}`)
	p.answer = lasts(30)
	enrich(mixedID, "")
	e.Wait()
	if got := linkedRows(t, db, mixedID); !slices.Equal(p.asked, mixed[1:]) || got[mixed[0]] == "" || got[mixed[1]] != "" {
		t.Errorf("probed %q, linked %v; want the weak link's file alone", p.asked, got)
	}

	p.asked = nil
	linkFile(t, db, lastID, &pack[8], weakEntry)
	var items []ra.ListItem
	for i, f := range pack {
		items = append(items, ra.ListItem{ID: fmt.Sprintf("f%d", i), PathStr: f})
	}
	e.probeLinks(lastID, &resourceRun{items: items, unprobed: pack})
	if len(p.asked) != 0 {
		t.Errorf("probed %q, the ninth", p.asked)
	}
	e.probeLinks(lastID, &resourceRun{items: items[1:], unprobed: pack})
	if !slices.Equal(p.asked, pack[8:]) {
		t.Errorf("probed %q, want the eighth", p.asked)
	}
}

// Four resources are probed at a time; one more is not, nor queued. A slot
// comes back after a panic too.
func TestEnrichProbeSlots(t *testing.T) {
	id := func(i int) string { return fmt.Sprintf("%038db%d", 0, i) }
	files := map[string][]string{}
	for i := range 6 {
		files[id(i)] = []string{weakFile}
	}
	enrich, e, _, p := probeFixture(t, files, weakMapper(tmdbName))
	hold, started := make(chan struct{}), make(chan struct{}, 6)
	release := sync.OnceFunc(func() { close(hold) })
	defer release()
	p.answer = func(context.Context, string) float64 { started <- struct{}{}; <-hold; return 1800 }
	for i := range 4 {
		enrich(id(i), "")
	}
	for range 4 {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("four resources are not probed at a time")
		}
	}
	hook := logtest.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(log.LevelHooks{})
	enrich(id(4), "")
	time.Sleep(200 * time.Millisecond) // a queued one would start below, an extra one here
	release()
	e.Wait()
	for i := range 5 {
		if got := linkedRows(t, e.pg.Get(), id(i)); (got[weakFile] == "") != (i < 4) {
			t.Errorf("resource %d: %v after %d probes", i, got, len(p.asked))
		}
	}

	enrichAPI := e.api
	e.api = nil // probeLength's first step
	for range 5 {
		linkFile(t, e.pg.Get(), id(6), new(weakFile), weakEntry)
		e.probeLinks(id(6), &resourceRun{items: []ra.ListItem{{PathStr: weakFile}}, unprobed: []string{weakFile}})
	}
	panics := 0
	var skipped []any
	for _, l := range hook.AllEntries() {
		if l.Message == "enrich: no slot to probe a weak link's file" {
			skipped = append(skipped, l.Data["resource_id"])
		}
		if strings.HasPrefix(l.Message, "enrich: length probe panic") {
			panics++
		}
	}
	if panics != 5 || len(probeSlots) != 0 {
		t.Errorf("%d panics logged, %d slots taken; want 5 and none", panics, len(probeSlots))
	}
	if !slices.Equal(skipped, []any{id(4)}) {
		t.Errorf("said to be skipped: %v, want %s", skipped, id(4))
	}
	e.api = enrichAPI
	enrich(id(5), "")
	e.Wait()
	if got := linkedRows(t, e.pg.Get(), id(5)); got[weakFile] != "" {
		t.Errorf("after the panics: %v, want it probed", got)
	}
}
