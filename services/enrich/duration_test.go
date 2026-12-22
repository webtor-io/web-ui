package enrich

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/go-pg/pg/v10"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/webtor-io/web-ui/models"
	aem "github.com/webtor-io/web-ui/models/ai_enrich"
	"github.com/webtor-io/web-ui/models/pgtest"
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
		if got := durationFits(tc.d, tc.r); got != tc.want {
			t.Errorf("%v min for a film of %v: fits = %v, want %v", tc.d, tc.r, got, tc.want)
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
	storeRuntime(t, db, 901, 1, checkedEntry, `{"runtime": 100}`)
	storeRuntime(t, db, 902, 1, "", `{"runtime": 100}`)
	storeRuntime(t, db, 902, 2, "", `{"runtime": 30}`) // a series of the same number
	storeRuntime(t, db, 903, 1, "tt9000903", `{"runtime": 0}`)
	storeRuntime(t, db, 904, 1, "tt9000904", `{}`)
	storeRuntime(t, db, 905, 2, "tt9000905", `{"runtime": 100}`)
	const trailer, disc = "/Quiet Ferry 2001/Trailer.mkv", "/Quiet Ferry 2001/%s/a.vob"
	for i, tc := range []struct {
		name, entry string
		links       []string // the resource's linked files
		played      string
		minutes     float64
		unlinked    bool // the played file's
	}{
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
	} {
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
// verdict that is not stored removes nothing. A failure and a panic are one
// line each and end there.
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
	p := checkedFilm
	linkFile(t, db, checkedID, &p, checkedEntry)
	if _, err := db.Exec(`ALTER TABLE ai_enrich.verdict ADD CHECK (false)`); err != nil {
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
				if err := aem.PutVerdict(context.Background(), db, id, aem.LinkKey{Path: checkedFilm, VideoID: md.VideoID}, aem.VerdictWrong, model); err != nil {
					t.Fatal(err)
				}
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
	if err := aem.PutVerdict(context.Background(), db, id, aem.LinkKey{Path: checkedFilm, VideoID: md.VideoID}, aem.VerdictWrong, aem.ModelDuration); err != nil {
		t.Fatal(err)
	}
	if got := again(t, e, id, false); got[checkedFilm] != judgedID {
		t.Errorf("another entry: %v, want %s", got, judgedID)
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
