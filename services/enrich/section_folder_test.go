package enrich

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/urfave/cli"
	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
)

func TestReadableMovieTitle(t *testing.T) {
	for title, want := range map[string]bool{
		"How Estuaries Breathe":         true,
		"Lamps of Gullhaven":            true,
		"Медленный маяк":                true, // any script, not only ASCII
		"Rigging the Office 2":          true,
		"Disc 1":                        false,
		"VTS_01_1":                      false,
		"DSC 0042":                      false, // one word, the rest digits
		"x265 1080p":                    false,
		"Featurette Bonus Trailer":      false,
		"Of the 20":                     false, // "the" only: "of" is short
		"Lamps":                         false,
		"  ":                            false,
		"Episode Extra Chapter 12 Menu": false,
	} {
		if got := readableMovieTitle(title); got != want {
			t.Errorf("readableMovieTitle(%q) = %v, want %v", title, got, want)
		}
	}
}

func TestRejectFolderMatch(t *testing.T) {
	for _, tc := range []struct {
		distinct, folderYear int
		matchYear            int16 // 0: the match has no year
		want                 bool
	}{
		{3, 0, 2019, true}, // a section: many works, no year
		{83, 0, 2019, true},
		{2, 0, 2019, false},    // a film and its bonus
		{3, 2010, 2010, false}, // the film's own release folder
		{3, 2010, 2011, false}, // within ±1
		{3, 2010, 2009, false},
		{3, 2010, 2012, true}, // a year, but another film's
		{3, 2010, 0, true},    // no year to agree with
		{3, 0, 0, true},
	} {
		var y *int16
		if tc.matchYear != 0 {
			y = &tc.matchYear
		}
		if got := rejectFolderMatch(tc.distinct, tc.folderYear, y); got != tc.want {
			t.Errorf("rejectFolderMatch(%d, %d, %d) = %v, want %v", tc.distinct, tc.folderYear, tc.matchYear, got, tc.want)
		}
	}
}

// An episode is part of a series, not a separate work under the folder.
// A disc's path titles have no "DVD5" (discTitle), its folders do.
func TestSectionFoldersDiscs(t *testing.T) {
	var movies []*models.Movie
	for _, title := range []string{"Quiet Ferry", "Low Water", "Slack Tide"} {
		p := "/Harbour Trilogy 3xDVD5/" + title + " DVD5/VIDEO_TS/VTS_01_1.VOB"
		movies = append(movies, &models.Movie{Path: &p, VideoContent: &models.VideoContent{Title: title}})
	}
	if !newSectionFolders(movies).rejects(*movies[0].Path, "Harbour Trilogy", &models.VideoMetadata{VideoID: "tt9000201", Title: "Harbour Trilogy"}) {
		t.Error("a box of three films took the card of its folder")
	}
}

func TestSectionFoldersSkipEpisodes(t *testing.T) {
	movie := func(p, title string, md map[string]any) *models.Movie {
		return &models.Movie{Path: &p, VideoContent: &models.VideoContent{Title: title, Metadata: md}}
	}
	md := &models.VideoMetadata{VideoID: "tt9000201", Title: "Saltmarrow"}
	sf := newSectionFolders([]*models.Movie{
		movie("/Evening Talks/Saltmarrow/How Estuaries Breathe.mp4", "How Estuaries Breathe", nil),
		movie("/Evening Talks/Saltmarrow/Mapping the Brine Flats.mp4", "Mapping the Brine Flats", nil),
		movie("/Evening Talks/Saltmarrow/Ferries After Midnight E03.mp4", "Ferries After Midnight", map[string]any{"episode": 3.0}),
	})
	if sf.rejects("/Evening Talks/Saltmarrow/How Estuaries Breathe.mp4", "Saltmarrow", md) {
		t.Error("an episode counted as a third work")
	}
	sf = newSectionFolders([]*models.Movie{
		movie("/Evening Talks/Saltmarrow/How Estuaries Breathe.mp4", "How Estuaries Breathe", nil),
		movie("/Evening Talks/Saltmarrow/Mapping the Brine Flats.mp4", "Mapping the Brine Flats", nil),
		movie("/Evening Talks/Saltmarrow/Ferries After Midnight S01.mp4", "Ferries After Midnight", map[string]any{"season": 1.0}),
	})
	if sf.rejects("/Evening Talks/Saltmarrow/How Estuaries Breathe.mp4", "Saltmarrow", md) {
		t.Error("a season counted as a third work")
	}
	sf = newSectionFolders([]*models.Movie{
		movie("/Evening Talks/Saltmarrow/How Estuaries Breathe.mp4", "How Estuaries Breathe", nil),
		movie("/Evening Talks/Saltmarrow/how estuaries breathe 2.mp4", " how estuaries BREATHE ", nil),
		movie("/Evening Talks/Saltmarrow/Mapping the Brine Flats.mp4", "Mapping the Brine Flats", nil),
	})
	if sf.rejects("/Evening Talks/Saltmarrow/How Estuaries Breathe.mp4", "Saltmarrow", md) {
		t.Error("titles differing only in case and spaces counted as two works")
	}
}

// A file whose own title misses must not take the film a section
// folder's name finds (prod 2026-12-21: ~82% of folder links wrong), but
// keeps the film its own dated release folder names, and a folder of two
// works stays a match. Through Enrich, so the index is built from the
// stored movies of the resource.
func TestEnrichSectionFolderMatch(t *testing.T) {
	const (
		sectionID = "5ec7105ec7105ec7105ec7105ec7105ec7105ec7"
		releaseID = "2e1ea5e2e1ea5e2e1ea5e2e1ea5e2e1ea5e2e1ea"
		twoID     = "7a07a07a07a07a07a07a07a07a07a07a07a07a07"
		nextID    = "4e7a4e7a4e7a4e7a4e7a4e7a4e7a4e7a4e7a4e7a"
		countID   = "c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0"
	)
	release := "/The Harbour Clerk (2010) (1080p BluRay x265)/Featurettes/"
	files := map[string][]string{
		sectionID: {
			"/Evening Talks WEB-DL/Saltmarrow/How Estuaries Breathe.mp4",
			"/Evening Talks WEB-DL/Saltmarrow/Mapping the Brine Flats.mp4",
			"/Evening Talks WEB-DL/Saltmarrow/Ferries After Midnight.mp4",
		},
		releaseID: {
			release + "Building the Quay.mkv",
			release + "Scoring the Harbour Fog.mkv",
			release + "Rigging the Clerk Office.mkv",
		},
		// Two works under the folder: an unreadable name does not count,
		// nor does the sibling folder that only starts with its name.
		twoID: {
			"/Evening Talks WEB-DL/Saltmarrow/How Estuaries Breathe.mp4",
			"/Evening Talks WEB-DL/Saltmarrow/Mapping the Brine Flats.mp4",
			"/Evening Talks WEB-DL/Saltmarrow/DSC 0042.mp4",
			"/Evening Talks WEB-DL/Saltmarrowfen/Lamps of Gullhaven.mp4",
		},
		// A refused section folder hands over to the next candidate:
		// the dated release folder deeper on the third file's path.
		nextID: {
			"/Saltmarrow WEB-DL/How Estuaries Breathe.mp4",
			"/Saltmarrow WEB-DL/Mapping the Brine Flats.mp4",
			"/Saltmarrow WEB-DL/The Harbour Clerk (2010)/Making the Harbour Fog.mkv",
		},
		// Prod shape: "strange10" parses as the title "strang" and
		// episode 10. Every file took the episode, so none was counted as
		// a work and the folder was never refused (dropSharedFolderEpisodes).
		countID: {
			"/Harbour Archive/videos/strange10/harbour_lights_hi.mp4",
			"/Harbour Archive/videos/strange10/salt_marsh_walk_hi.mp4",
			"/Harbour Archive/videos/strange10/quiet_tide_pool_hi.mp4",
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for id, paths := range files {
			if r.URL.Path != "/resource/"+id+"/list" {
				continue
			}
			resp := ra.ListResponse{Count: len(paths)}
			for i, p := range paths {
				resp.Items = append(resp.Items, ra.ListItem{Type: ra.ListTypeFile, Index: i, PathStr: p,
					MediaFormat: ra.Video, Size: 1 << 30})
			}
			b, _ := json.Marshal(resp)
			_, _ = w.Write(b)
			return
		}
		t.Errorf("unexpected %v %v", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--webtor-secret=test", "--rapidapi-host="}); err != nil {
		t.Fatal(err)
	}
	y2019, y2010 := int16(2019), int16(2010)
	mapper := &titleAwareMapper{name: "TMDB", byT: map[string]*models.VideoMetadata{
		"Saltmarrow":        {VideoID: "tt9000201", Title: "Saltmarrow", Year: &y2019},
		"The Harbour Clerk": {VideoID: "tt9000202", Title: "The Harbour Clerk", Year: &y2010},
		"strang":            {VideoID: "tt9000203", Title: "Strang", Year: &y2019},
	}}
	db := pgtest.Start(t)
	e := &Enricher{pg: pgtest.CS(t, db), api: api.New(cli.NewContext(cli.NewApp(), fs, nil), srv.Client()),
		mappers: []MetadataMapper{mapper}}
	ctx := context.Background()
	linked := func(id string) map[string]bool {
		t.Helper()
		if err := e.Enrich(ctx, id, false, ""); err != nil {
			t.Fatal(err)
		}
		mv, err := models.GetMoviesByResourceID(ctx, db, id)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, m := range mv {
			got[*m.Path] = m.MovieMetadataID != nil
		}
		return got
	}
	for _, tc := range []struct {
		name string
		id   string
		want map[string]bool
	}{
		{"section folder", sectionID, map[string]bool{
			files[sectionID][0]: false, files[sectionID][1]: false, files[sectionID][2]: false}},
		{"dated release folder", releaseID, map[string]bool{
			files[releaseID][0]: true, files[releaseID][1]: true, files[releaseID][2]: true}},
		{"two works", twoID, map[string]bool{
			files[twoID][0]: true, files[twoID][1]: true, files[twoID][2]: true, files[twoID][3]: false}},
		{"next candidate after a refusal", nextID, map[string]bool{
			files[nextID][0]: false, files[nextID][1]: false, files[nextID][2]: true}},
		{"numbered section folder", countID, map[string]bool{
			files[countID][0]: false, files[countID][1]: false, files[countID][2]: false}},
	} {
		got := linked(tc.id)
		if len(got) != len(tc.want) {
			t.Errorf("%s: %d movies %v, want %d", tc.name, len(got), got, len(tc.want))
		}
		for p, want := range tc.want {
			if got[p] != want {
				t.Errorf("%s: %s linked = %v, want %v", tc.name, p, got[p], want)
			}
		}
	}
}
