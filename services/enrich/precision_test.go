package enrich

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-pg/pg/v10"
	"github.com/urfave/cli"
	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
)

// A borrowed key reads the episode off the file's stored parse: a folder
// title through mapMetadata, an AI candidate through runCandidates (the
// fresh and the locked path both call it).
func TestPrecisionEPy_BorrowedKeys(t *testing.T) {
	y2001 := int16(2001)
	m := &titleAwareMapper{name: "TMDB", byT: map[string]*models.VideoMetadata{
		"Saltmarrow Tide": {VideoID: "tt9000621", Title: "Saltmarrow Tide", Year: &y2001}}}
	en := &Enricher{mappers: []MetadataMapper{m}}
	ctx := context.Background()
	for _, episode := range []bool{false, true} {
		meta := map[string]any{"path_titles": []any{"Harbour Archive", "Saltmarrow Tide"}}
		if episode {
			meta["episode"] = float64(5) // as read back from the stored JSON
		}
		vc := &models.VideoContent{Title: "Quiet Ferry", Metadata: meta}
		folder, _, err := en.mapMetadata(ctx, vc, models.ContentTypeMovie, false, "", filmPath, &resourceRun{})
		if err != nil {
			t.Fatal(err)
		}
		if (folder != nil) == episode {
			t.Errorf("episode %v: folder title took %+v", episode, folder)
		}
		if ai := en.runCandidates(ctx, vc, models.ContentTypeMovie, false, []TitleCandidate{{Title: "Saltmarrow Tide"}}); (ai != nil) == episode {
			t.Errorf("episode %v: AI candidate took %+v", episode, ai)
		}
		dated := []TitleCandidate{{Title: "Saltmarrow Tide", Year: &y2001}}
		if ai := en.runCandidates(ctx, vc, models.ContentTypeMovie, false, dated); ai == nil {
			t.Errorf("episode %v: a candidate whose year confirms the match was rejected", episode)
		}
	}
}

// enrichFixture serves files (resource id -> paths) through a fake
// rest-api and returns a function that enriches one resource and reports
// the video id linked to each movie path and to "series" ("" unlinked).
func enrichFixture(t *testing.T, files map[string][]string, mappers ...MetadataMapper) func(id, hint string) map[string]string {
	t.Helper()
	enrich, _ := enrichFixtureLookup(t, files, func(w http.ResponseWriter, id string) {
		t.Errorf("unexpected lookup of %s", id)
	}, mappers...)
	return enrich
}

// enrichFixtureLookup is enrichFixture with an answer to GET /resource/<id>
// and the Enricher itself. A .nfo path is a sidecar, the rest are videos.
func enrichFixtureLookup(t *testing.T, files map[string][]string, lookup func(w http.ResponseWriter, id string), mappers ...MetadataMapper) (func(id, hint string) map[string]string, *Enricher) {
	t.Helper()
	db := pgtest.Start(t)
	e := &Enricher{pg: pgtest.CS(t, db), api: fixtureAPI(t, restAPI(t, files, lookup)), mappers: mappers}
	return func(id, hint string) map[string]string {
		t.Helper()
		if err := e.Enrich(context.Background(), id, false, hint); err != nil {
			t.Fatal(err)
		}
		var failed []string
		if _, err := db.Query(&failed, `SELECT coalesce(error, '') FROM media_info WHERE resource_id = ? AND status = ?`,
			id, models.MediaInfoStatusError); err != nil {
			t.Fatal(err)
		}
		if len(failed) > 0 {
			t.Errorf("%s: media_info in Error: %s", id, failed[0])
		}
		return linkedRows(t, db, id)
	}, e
}

// restAPI is the fake rest-api of enrichFixtureLookup. A file's id is "f" and
// its index; one with "trailer" in its name is small.
func restAPI(t *testing.T, files map[string][]string, lookup func(w http.ResponseWriter, id string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		for id, paths := range files {
			if r.URL.Path == "/resource/"+id {
				lookup(w, id)
				return
			}
			if r.URL.Path != "/resource/"+id+"/list" {
				continue
			}
			resp := ra.ListResponse{Count: len(paths)}
			for i, p := range paths {
				mf := ra.Video
				if strings.HasSuffix(p, ".nfo") {
					mf = ra.Unknown
				}
				size := int64(1 << 30)
				if strings.Contains(p, "trailer") {
					size = 1 << 20
				}
				resp.Items = append(resp.Items, ra.ListItem{ID: fmt.Sprintf("f%d", i), Type: ra.ListTypeFile, Index: i,
					PathStr: p, MediaFormat: mf, Size: size})
			}
			b, _ := json.Marshal(resp)
			_, _ = w.Write(b)
			return
		}
		t.Errorf("unexpected %v %v", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
	}
}

// fixtureAPI is an Api whose rest-api is h.
func fixtureAPI(t *testing.T, h http.Handler) *api.Api {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--use-internal-torrent-http-proxy=false", "--webtor-secret=test", "--rapidapi-host="}); err != nil {
		t.Fatal(err)
	}
	return api.New(cli.NewContext(cli.NewApp(), fs, nil), srv.Client())
}

// linkedRows is the video id linked to each movie path and to "series" of a
// resource ("" unlinked).
func linkedRows(t *testing.T, db *pg.DB, id string) map[string]string {
	t.Helper()
	var rows []struct{ Path, VideoID string }
	if _, err := db.Query(&rows, `SELECT m.path, coalesce(mm.video_id, '') video_id FROM movie m
		LEFT JOIN movie_metadata mm ON mm.movie_metadata_id = m.movie_metadata_id WHERE m.resource_id = ?
		UNION ALL SELECT 'series', coalesce(sm.video_id, '') FROM series s
		LEFT JOIN series_metadata sm ON sm.series_metadata_id = s.series_metadata_id WHERE s.resource_id = ?`, id, id); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Path] = r.VideoID
	}
	return got
}

// EPy reads the episode the file is stored with, after
// dropSharedFolderEpisodes: a folder over two videos ("Episode 5/") gives
// neither an episode, so both keep the folder title's match; a folder over
// one video keeps its episode and the match is refused.
func TestEnrichPrecisionEPy_StoredParse(t *testing.T) {
	const (
		sharedID = "e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5"
		ownID    = "e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6"
	)
	files := map[string][]string{
		sharedID: {
			"/Harbour Archive/Saltmarrow Tide/Episode 5/Quiet Ferry.mkv",
			"/Harbour Archive/Saltmarrow Tide/Episode 5/Lamps of Gullhaven.mkv",
			"/Harbour Archive/Brine Flats Walk WEB-DL.mkv",
		},
		ownID: {
			"/Harbour Archive/Saltmarrow Tide/Episode 5/Quiet Ferry.mkv",
			"/Harbour Archive/Saltmarrow Tide/Lamps of Gullhaven WEB-DL.mkv",
			"/Harbour Archive/Brine Flats Walk WEB-DL.mkv",
		},
	}
	y2001 := int16(2001)
	enrich := enrichFixture(t, files, &titleAwareMapper{name: "TMDB", byT: map[string]*models.VideoMetadata{
		"Saltmarrow Tide": {VideoID: "tt9000622", Title: "Saltmarrow Tide", Year: &y2001}}})
	for _, tc := range []struct {
		id   string
		want map[string]string
	}{
		{sharedID, map[string]string{files[sharedID][0]: "tt9000622", files[sharedID][1]: "tt9000622", files[sharedID][2]: ""}},
		{ownID, map[string]string{files[ownID][0]: "", files[ownID][1]: "tt9000622", files[ownID][2]: ""}},
	} {
		got := enrich(tc.id, "")
		if len(got) != len(tc.want) {
			t.Errorf("%s: %v, want %v", tc.id, got, tc.want)
		}
		for p, want := range tc.want {
			if got[p] != want {
				t.Errorf("%s: %s linked to %q, want %q", tc.id, p, got[p], want)
			}
		}
	}
}

// H: a hint names one work. A single movie and a series take it; the films
// of a pack do not, each goes its own way (its own title here).
func TestEnrichPrecisionH_HintForOneWork(t *testing.T) {
	const (
		packID   = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
		singleID = "a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2"
		seriesID = "a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3"
		hint     = "tt9000631"
	)
	files := map[string][]string{
		packID: {"/Harbour Shorts WEB-DL/Quiet Ferry.mkv", "/Harbour Shorts WEB-DL/Lamps of Gullhaven.mkv",
			"/Harbour Shorts WEB-DL/Brine Flats Walk.mkv"},
		singleID: {"/Quiet Ferry (2001)/Quiet Ferry (2001).mkv"},
		seriesID: {"/Saltmarrow Tide S01/Saltmarrow Tide S01E01.mkv", "/Saltmarrow Tide S01/Saltmarrow Tide S01E02.mkv",
			"/Saltmarrow Tide S01/Saltmarrow Tide S01E03.mkv"},
	}
	enrich := enrichFixture(t, files, &titleAwareMapper{name: "TMDB",
		byT:  map[string]*models.VideoMetadata{"Lamps of Gullhaven": {VideoID: "tt9000632", Title: "Lamps of Gullhaven"}},
		byID: map[string]*models.VideoMetadata{hint: {VideoID: hint, Title: "Quiet Ferry"}}})
	for _, tc := range []struct {
		id   string
		want map[string]string
	}{
		{packID, map[string]string{files[packID][0]: "", files[packID][1]: "tt9000632", files[packID][2]: ""}},
		{singleID, map[string]string{files[singleID][0]: hint}},
		{seriesID, map[string]string{"series": hint}},
	} {
		got := enrich(tc.id, hint)
		if len(got) != len(tc.want) {
			t.Errorf("%s: %v, want %v", tc.id, got, tc.want)
		}
		for p, want := range tc.want {
			if got[p] != want {
				t.Errorf("%s: %s linked to %q, want %q", tc.id, p, got[p], want)
			}
		}
	}
}

// A file whose name has no film signs is not searched: it keeps its film only by
// what the deployment knows of the resource (Known), every version of it. That
// goes before a visitor's hint: one for another film, or one no catalog has,
// would take the link away until the next refresh.
func TestEnrichKnownWork(t *testing.T) {
	const (
		knownID  = "a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4"
		hintedID = "a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5"
		otherID  = "a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6"
		packID   = "a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7"
		packToo  = "a8a8a8a8a8a8a8a8a8a8a8a8a8a8a8a8a8a8a8a8"
		otherToo = "a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9"
		film     = "tt9000641"
		hint     = "tt9000642"
	)
	one := []string{"/Quiet Ferry/Quiet Ferry.mp4"}
	versions := []string{"/QuietFerry/QuietFerry.avi", "/QuietFerry/QuietFerry.ia.mp4", "/QuietFerry/QuietFerry_512kb.mp4"}
	quiet := &models.VideoMetadata{VideoID: film, Title: "Quiet Ferry"}
	files := map[string][]string{knownID: one, hintedID: one, otherID: one, packID: versions, packToo: versions, otherToo: one}
	enrich, e := enrichFixtureLookup(t, files, func(w http.ResponseWriter, id string) { t.Errorf("unexpected lookup of %s", id) },
		&titleAwareMapper{name: "TMDB", byT: map[string]*models.VideoMetadata{"Quiet Ferry": quiet},
			byID: map[string]*models.VideoMetadata{film: quiet, hint: {VideoID: hint, Title: "Quiet Ferry"}}})
	e.Known = map[string]string{knownID: film, hintedID: film, packID: film, packToo: film}
	for _, tc := range []struct{ id, hint, want string }{
		{knownID, "", film}, {hintedID, hint, film}, {otherID, "", ""}, {packID, "", film}, {packToo, hint, film}, {otherToo, hint, hint},
	} {
		got := enrich(tc.id, tc.hint)
		if len(got) != len(files[tc.id]) {
			t.Errorf("%s: %d rows, want %d", tc.id, len(got), len(files[tc.id]))
		}
		for p, id := range got {
			if id != tc.want {
				t.Errorf("%s, hint %q: %s linked to %q, want %q", tc.id, tc.hint, p, id, tc.want)
			}
		}
	}
}

// Y judges an AI candidate by the candidate's year, not the file's.
func TestPrecisionY_CandidateYear(t *testing.T) {
	y2001 := int16(2001)
	m := &titleAwareMapper{name: "TMDB", byT: map[string]*models.VideoMetadata{
		"Saltmarrow Tide": {VideoID: "tt9000641", Title: "Saltmarrow Tide", Year: &y2001}}}
	en := &Enricher{mappers: []MetadataMapper{m}}
	vc := &models.VideoContent{Title: "Quiet Ferry", Year: &y2001}
	for year, want := range map[int16]bool{2015: false, 2001: true, 0: true} { // 0: no year
		cand := TitleCandidate{Title: "Saltmarrow Tide"}
		if year != 0 {
			cand.Year = &year
		}
		md := en.runCandidates(context.Background(), vc, models.ContentTypeMovie, false, []TitleCandidate{cand})
		if (md != nil) != want {
			t.Errorf("candidate year %d: got %+v, want matched %v", year, md, want)
		}
	}
}

// A refused match plus a later mapper's error (OMDB's spent quota) leaves
// the resource Done: the other films of the pack keep their matches.
func TestEnrichPrecision_RefusalKeepsPack(t *testing.T) {
	const id = "b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1"
	files := map[string][]string{id: {"/Harbour Shorts/The Harbour Clerk (2010).mkv",
		"/Harbour Shorts/Quiet Ferry (2001).mkv", "/Harbour Shorts/Lamps of Gullhaven (2003).mkv"}}
	y2001, y2003, y2015 := int16(2001), int16(2003), int16(2015)
	enrich := enrichFixture(t, files,
		&titleAwareMapper{name: "TMDB", byT: map[string]*models.VideoMetadata{
			"The Harbour Clerk":  {VideoID: "tt9000661", Title: "The Harbour Clerk", Year: &y2015}, // Y
			"Quiet Ferry":        {VideoID: "tt9000662", Title: "Quiet Ferry", Year: &y2001},
			"Lamps of Gullhaven": {VideoID: "tt9000663", Title: "Lamps of Gullhaven", Year: &y2003}}},
		&fakeMapper{name: omdbName, mapErr: errors.New("omdb error: Request limit reached!")},
		&fakeMapper{name: kpuName})
	want := map[string]string{files[id][0]: "", files[id][1]: "tt9000662", files[id][2]: "tt9000663"}
	got := enrich(id, "")
	if len(got) != len(want) {
		t.Errorf("%v, want %v", got, want)
	}
	for p, w := range want {
		if got[p] != w {
			t.Errorf("%s linked to %q, want %q", p, got[p], w)
		}
	}
}
