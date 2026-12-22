package enrich

import (
	"context"
	"reflect"
	"testing"

	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/models"
)

// titleAwareMapper returns metadata keyed on the VideoContent.Title
// it's asked about. Used by TestMapMetadata_PathTitleFallback to
// verify that mapMetadata walks each parser-harvested path-segment
// title as a search-key candidate before reaching for the AI fallback.
type titleAwareMapper struct {
	name string
	byT  map[string]*models.VideoMetadata
	byID map[string]*models.VideoMetadata
}

func (m *titleAwareMapper) GetName() string { return m.name }
func (m *titleAwareMapper) Map(_ context.Context, vc *models.VideoContent, _ models.ContentType, _ bool) (*models.VideoMetadata, error) {
	return m.byT[vc.Title], nil
}
func (m *titleAwareMapper) MapByID(_ context.Context, id string, _ models.ContentType, _ bool) (*models.VideoMetadata, error) {
	return m.byID[id], nil
}

var _ MetadataMapper = (*titleAwareMapper)(nil)
var _ DirectMapper = (*titleAwareMapper)(nil)

// TestMapMetadata_PathTitleFallback locks in the "try the path-segment
// titles before falling through to Claude" branch in mapMetadata. The
// Nerds and Knaves case (the shape of a real torrent) is the canonical
// example: the canonical Title ("Kites and Kettles" — the episode
// subtitle, before parseItem's series-shape fix) misses TMDB, but
// "Nerds and Knaves" — extracted from the root folder and stored in
// Metadata["path_titles"] — hits it. With the fallback the resource
// is enriched WITHOUT a Claude call.
//
// Asserts via a no-AI Enricher (aiResolver=nil): the only way the
// metadata can resolve is through the path-title iteration.
func TestMapMetadata_PathTitleFallback(t *testing.T) {
	mapper := &titleAwareMapper{
		name: "TMDB",
		byT: map[string]*models.VideoMetadata{
			"Nerds and Knaves": {
				VideoID:   "tt9000008",
				Title:     "Nerds and Knaves",
				PosterURL: "https://image.tmdb.org/p.jpg",
			},
		},
	}
	en := &Enricher{mappers: []MetadataMapper{mapper}}

	// Primary Title is the episode subtitle — misses. The path-title
	// list holds the series name as the root candidate. mapMetadata
	// must walk to that.
	vc := &models.VideoContent{
		Title: "Kites and Kettles",
		Metadata: map[string]any{
			"path_titles": []interface{}{
				"Nerds and Knaves",
				"Season 1",
				"Kites and Kettles",
			},
		},
	}
	md, err := en.mapMetadata(context.Background(), vc, models.ContentTypeSeries, false, "", "", nil, nil)
	if err != nil {
		t.Fatalf("mapMetadata: %v", err)
	}
	if md == nil {
		t.Fatal("expected metadata resolved via path-title candidate; got nil")
	}
	if md.Title != "Nerds and Knaves" {
		t.Errorf("Title = %q, want %q", md.Title, "Nerds and Knaves")
	}
}

// TestMapMetadata_PathTitleAdultGate locks in the safety net that
// adult-flagged paths skip the path-title fallback. Without the gate,
// short site-tokens like "FC2" / "SLR" / "Brazzers" can accidentally
// hit obscure same-name films in TMDB and stamp wrong metadata onto
// an adult torrent (observed in prod 2026-05-13: candidate=FC2 →
// tmdb24376, a 2007 Japanese film unrelated to the JAV resource).
func TestMapMetadata_PathTitleAdultGate(t *testing.T) {
	mapper := &titleAwareMapper{
		name: "TMDB",
		byT: map[string]*models.VideoMetadata{
			"FC2":  {VideoID: "tmdb24376", Title: "FC2"},
			"PPV":  {VideoID: "tmdbXXXX", Title: "Some other film"},
			"Test": {VideoID: "tmdbYYYY", Title: "Test"},
		},
	}
	en := &Enricher{mappers: []MetadataMapper{mapper}}
	vc := &models.VideoContent{
		Title: "nonexistent",
		Metadata: map[string]any{
			"path_titles": []interface{}{"FC2", "PPV", "Test"},
		},
	}
	// Adult-flagged path — must NOT resolve via path-title candidates.
	// "Brazzers" is in the adult-studio alternation so isAdultPath
	// unambiguously fires on the path segment.
	md, err := en.mapMetadata(context.Background(), vc, models.ContentTypeMovie, false, "", "/Brazzers/some-scene.mp4", nil, nil)
	if err != nil {
		t.Fatalf("mapMetadata: %v", err)
	}
	if md != nil {
		t.Fatalf("expected nil (path-title fallback gated by Adult); got %+v", md)
	}
}

// TestMapMetadata_PathTitleMinLength filters out path-segment titles
// shorter than 3 characters. Single-letter folder names ("D", "X")
// have TMDB collision risk against obscure shorts.
func TestMapMetadata_PathTitleMinLength(t *testing.T) {
	mapper := &titleAwareMapper{
		name: "TMDB",
		byT: map[string]*models.VideoMetadata{
			"D":     {VideoID: "tt0223152", Title: "D"},
			"Drama": {VideoID: "tt9999999", Title: "Drama"},
		},
	}
	en := &Enricher{mappers: []MetadataMapper{mapper}}
	vc := &models.VideoContent{
		Title: "nothing in mapper",
		Metadata: map[string]any{
			// 1-letter "D" must be skipped; "Drama" must be tried.
			"path_titles": []interface{}{"D", "Drama"},
		},
	}
	md, err := en.mapMetadata(context.Background(), vc, models.ContentTypeMovie, false, "", "/some/path.mkv", nil, nil)
	if err != nil {
		t.Fatalf("mapMetadata: %v", err)
	}
	if md == nil || md.VideoID != "tt9999999" {
		t.Fatalf("expected resolution via 'Drama' (>=3 chars); got %+v", md)
	}
}

// A file under a container folder must not resolve to a film found by
// the folder's name, neither as a path title nor as the primary title
// (prod 2026-12-20: 2254 rows linked to one unrelated film; later that
// day 186 rows by "Videos 1".."Videos 5" and 117 by "Extra").
func TestMapMetadata_ContainerFolderNotACandidate(t *testing.T) {
	wrong := &models.VideoMetadata{VideoID: "tt9000100", Title: "Movie A"}
	mapper := &titleAwareMapper{name: "TMDB", byT: map[string]*models.VideoMetadata{
		"Videos":   wrong,
		"~Videos":  wrong,
		"Videos 1": wrong,
		"Extra":    wrong,
	}}
	en := &Enricher{mappers: []MetadataMapper{mapper}}
	for _, p := range []string{
		"/user/Videos/311972403792060416.mp4",
		"/x/~Videos/311972403792060416.mp4",
		"/Videos/2028.mp4",
		"/user/Videos/Videos 1/001_2018-09-12.mp4",
		"/Some Archive/Videos/Extra/Topic/1.mp4",
	} {
		ti, err := MakeTorrentInfo(&ra.ListItem{PathStr: p})
		if err != nil {
			t.Fatal(err)
		}
		m, err := en.makeMovie([]*TorrentInfo{ti}, "h")
		if err != nil {
			t.Fatal(err)
		}
		md, err := en.mapMetadata(context.Background(), m.VideoContent, models.ContentTypeMovie, false, "", p, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if md != nil {
			t.Errorf("%s resolved to %q via the folder name", p, md.Title)
		}
	}
}

// AI candidates go through the same rule: a fresh or cached answer
// naming the container folder is skipped, and the next one is tried.
func TestRunCandidates_SkipsContainerFolderName(t *testing.T) {
	mapper := &titleAwareMapper{name: "TMDB", byT: map[string]*models.VideoMetadata{
		"Videos":   {VideoID: "tt9000100", Title: "Movie A"},
		"Videos 1": {VideoID: "tt9000100", Title: "Movie A"},
		"Extras":   {VideoID: "tt9000102", Title: "Extras: Saltmarrow"},
		"Movie B":  {VideoID: "tt9000101", Title: "Movie B"},
	}}
	en := &Enricher{mappers: []MetadataMapper{mapper}}
	vc := &models.VideoContent{Title: "311972403792060416"}
	for _, c := range []string{"Videos", "Videos 1", "Extras"} {
		if md := en.runCandidates(context.Background(), vc, models.ContentTypeMovie, false, []TitleCandidate{{Title: c}}); md != nil {
			t.Errorf("candidate %s resolved to %q", c, md.Title)
		}
	}
	md := en.runCandidates(context.Background(), vc, models.ContentTypeMovie, false, []TitleCandidate{{Title: "Videos"}, {Title: "Movie B"}})
	if md == nil || md.VideoID != "tt9000101" {
		t.Errorf("got %+v, want the next candidate Movie B", md)
	}
	// With a year the candidate names a work of that title.
	y := int16(2031)
	if md := en.runCandidates(context.Background(), vc, models.ContentTypeSeries, false, []TitleCandidate{{Title: "Extras", Year: &y}}); md == nil {
		t.Error("dated candidate Extras was skipped")
	}
}

// Sanity: when the primary Title already hits, the path-title loop
// must NOT run (we don't want to overwrite a primary mapper hit
// with a candidate match from a different title).
func TestMapMetadata_PrimaryTitleWins(t *testing.T) {
	mapper := &titleAwareMapper{
		name: "TMDB",
		byT: map[string]*models.VideoMetadata{
			"Meridian 13": {VideoID: "tt9000007", Title: "Meridian 13"},
			"Some Other":  {VideoID: "tt9999999", Title: "Some Other"},
		},
	}
	en := &Enricher{mappers: []MetadataMapper{mapper}}

	vc := &models.VideoContent{
		Title: "Meridian 13",
		Metadata: map[string]any{
			"path_titles": []interface{}{"Some Other", "Meridian 13"},
		},
	}
	md, err := en.mapMetadata(context.Background(), vc, models.ContentTypeMovie, false, "", "", nil, nil)
	if err != nil {
		t.Fatalf("mapMetadata: %v", err)
	}
	if md == nil || md.Title != "Meridian 13" {
		t.Fatalf("expected Meridian 13 from primary search; got %+v", md)
	}
}

// TestParseItem_MultiSegmentPath locks in how the per-path-segment
// parser merges fields across a torrent file path. Each path level
// often carries different metadata — the root folder usually names
// the series/movie, the season/episode markers live in a sub-folder
// or filename, the technical tags (resolution, codec, group) sit in
// the filename. parseItem must surface ALL of those without one
// segment's parse OVERWRITING another's contribution.
//
// Cases driven by real torrents in production telemetry.
func TestParseItem_MultiSegmentPath(t *testing.T) {
	cases := []struct {
		name string
		path string

		// Whole-info expectations. Only non-zero fields are asserted;
		// zero values mean "we don't care for this case".
		wantTitle      string
		wantSeason     int
		wantEpisode    int
		wantYear       int
		wantContainer  string
		wantQuality    string
		wantResolution string
		wantPathTitles []string // titles from each segment, root-first
	}{
		{
			// The shape of a real torrent. Root folder
			// holds the SERIES name, the file holds the EPISODE title.
			// Pre-fix the file's title overwrote the root one, so the
			// final Title was "Kites and Kettles" (an episode title)
			// — useless as a TMDB key. Fix preserves the root title
			// and exposes ALL parsed segment titles via PathTitles so
			// the enricher can try each as a metadata candidate.
			name:          "series episode under series root folder",
			path:          "/Nerds and Knaves/Season 1/Episode 18 - Kites and Kettles.mkv",
			wantTitle:     "Nerds and Knaves",
			wantEpisode:   18,
			wantContainer: "mkv",
			// "Season 1" used to survive here as a garbage search
			// candidate; since the parser learned the word form it is a
			// season (1), not a title.
			wantPathTitles: []string{"Nerds and Knaves", "Kites and Kettles"},
		},
		{
			// Movie at filesystem root — no parent folder. Title comes
			// from the only segment; PathTitles has a single entry.
			// Quality value "BRRip" is the MapTransformer canonical
			// form for raw "BrRip" (see qualityTransformer).
			name:           "single-segment movie",
			path:           "/Halvard (2014) 1080p BrRip H264 - GRPX.mkv",
			wantTitle:      "Halvard",
			wantYear:       2014,
			wantResolution: "1080p",
			wantQuality:    "BRRip",
			wantContainer:  "mkv",
			wantPathTitles: []string{"Halvard"},
		},
		{
			// Two-segment series with explicit SxxExx in filename.
			// Title from root, Season/Episode from file. Earlier code
			// would set Title="Pilot" (the episode name leaking).
			name:           "S01E01 series episode under series root",
			path:           "/Glass Orchard/Glass.Orchard.S01E01.Pilot.720p.BluRay.x264.mkv",
			wantTitle:      "Glass Orchard",
			wantSeason:     1,
			wantEpisode:    1,
			wantResolution: "720p",
			wantQuality:    "BluRay",
			wantContainer:  "mkv",
			// Both segments parse to Title="Glass Orchard" (the "Pilot"
			// token leaks into Extra, not Title), and the dedup in
			// parseItem collapses the duplicate. Single entry expected.
			wantPathTitles: []string{"Glass Orchard"},
		},
		{
			// Movie in a GENERIC parent folder ("Movies" / "Downloads").
			// The root-title-wins rule must NOT trigger here — the file
			// segment has no Episode marker, so the file-level Title is
			// the canonical movie title. A one-word container folder is
			// no title at all, so it is not a path title either
			// (isContainerFolderName).
			name:           "movie in generic parent folder",
			path:           "/Movies/Halvard (2014) 1080p BluRay x264.mkv",
			wantTitle:      "Halvard",
			wantYear:       2014,
			wantResolution: "1080p",
			wantQuality:    "BluRay",
			wantContainer:  "mkv",
			wantPathTitles: []string{"Halvard"},
		},
		{
			// Prod shape 2026-12-20: files named by a number under a
			// "Videos" folder. "Videos" was a path-title search key and
			// every file matched one unrelated film.
			name:           "numbered file under a Videos folder",
			path:           "/user/Videos/311972403792060416.mp4",
			wantTitle:      "311972403792060416",
			wantContainer:  "mp4",
			wantPathTitles: []string{"user", "311972403792060416"},
		},
		{
			name:           "tilde-prefixed container folder",
			path:           "/x/~Videos/clip 2030.mp4",
			wantTitle:      "clip",
			wantYear:       2030,
			wantPathTitles: []string{"x", "clip"},
		},
		{
			// The folder was the only title: no title beats a wrong one
			// (the folder used to gap-fill the primary Title).
			name:      "container folder is the only title source",
			path:      "/Videos/2028.mp4",
			wantTitle: "",
			wantYear:  2028,
		},
		{
			// A container ROOT must not switch the series-shape override
			// off: the root moves past the leading container folders.
			name:           "series episode under a container root",
			path:           "/Videos/Show Name/Episode 18 - Some Subtitle.mkv",
			wantTitle:      "Show Name",
			wantEpisode:    18,
			wantContainer:  "mkv",
			wantPathTitles: []string{"Show Name", "Some Subtitle"},
		},
		{
			// Only LEADING containers move the root. An untitled root
			// that is not a container ("Season 2") keeps the override
			// off, so the subfolder ("Disc 1") does not replace the
			// series name the file already has.
			name:           "untitled non-container root over a subfolder",
			path:           "/Season 2/Disc 1/Show Name - 05.mkv",
			wantTitle:      "Show Name",
			wantEpisode:    5,
			wantPathTitles: []string{"Disc 1", "Show Name"},
		},
		{
			// Prod shape 2026-12-20: "Videos 1".."Videos 5" were search
			// keys, two tokens that pass acceptableTMDBMatch.
			name:           "numbered container folder",
			path:           "/x/Videos 1/clip.mp4",
			wantTitle:      "clip",
			wantPathTitles: []string{"x", "clip"},
		},
		{
			// Two digits stay a title: "<word> NN" is a real film shape.
			name:           "container word with two digits",
			path:           "/x/Videos 12/clip.mp4",
			wantTitle:      "clip",
			wantPathTitles: []string{"x", "Videos 12", "clip"},
		},
		{
			// Prod shape 2026-12-20: a bonus-material folder.
			name:           "extras folder under a container folder",
			path:           "/Movie/Extras/Featurette.mkv",
			wantTitle:      "Featurette",
			wantPathTitles: []string{"Featurette"},
		},
		{
			// A leading "Extras" moves the series root like "Videos".
			name:           "series episode under an extras root",
			path:           "/Extras/Show Name - 05.mkv",
			wantTitle:      "Show Name",
			wantEpisode:    5,
			wantPathTitles: []string{"Show Name"},
		},
		{
			// A folder with its own year or season names a work of
			// that title, not bonus material.
			name:           "extras folder with its own year",
			path:           "/Extras (2031)/Season 1/Episode 01.mkv",
			wantTitle:      "Extras",
			wantYear:       2031,
			wantEpisode:    1,
			wantPathTitles: []string{"Extras"},
		},
		{
			name:           "extras folder with its own season",
			path:           "/Extras S01/Episode 01.mkv",
			wantTitle:      "Extras",
			wantSeason:     1,
			wantEpisode:    1,
			wantPathTitles: []string{"Extras"},
		},
		{
			// The file keeps its own title whatever the folder is.
			name:           "file titled Extras under an extras folder",
			path:           "/Extras/Extras.S01E01.mkv",
			wantTitle:      "Extras",
			wantSeason:     1,
			wantEpisode:    1,
			wantPathTitles: []string{"Extras"},
		},
		{
			// A container BELOW the series root leaves the root alone.
			name:           "container folder under the series root",
			path:           "/Show Name/Videos/Episode 18 - Some Subtitle.mkv",
			wantTitle:      "Show Name",
			wantEpisode:    18,
			wantPathTitles: []string{"Show Name", "Some Subtitle"},
		},
		{
			// Prod shape: the parser cuts the root at the year to the
			// country code, and that title matched an unrelated reality
			// series ending in it. The file repeats the series name the
			// root carries after the year, so the file's title stays.
			// Season is not asserted: "1280x720" is read as a season.
			name:      "country and year before the series name in the root",
			path:      "/NZ - 2016 - The Harbour Clerk - Series 1 - 8 (1280x720) Episodes/2016-03-01 - The Harbour Clerk - 01 - Low Tide.mp4",
			wantTitle: "The Harbour Clerk",
		},
		{
			// A short real series name in the root still wins over the
			// episode subtitle, which the root does not contain.
			name:           "two-letter series name in the root",
			path:           "/Ko/Episode 18 - Kites and Kettles.mkv",
			wantTitle:      "Ko",
			wantEpisode:    18,
			wantPathTitles: []string{"Ko", "Kites and Kettles"},
		},
		{
			name:           "numeric series name in the root",
			path:           "/31/Episode 18 - Kites and Kettles.mkv",
			wantTitle:      "31",
			wantEpisode:    18,
			wantPathTitles: []string{"31", "Kites and Kettles"},
		},
		{
			// The root contains the subtitle, but its own title is no
			// fragment: the series name wins.
			name:        "episode subtitle repeating a word of the root",
			path:        "/Nerds and Knaves/Episode 18 - Knaves.mkv",
			wantTitle:   "Nerds and Knaves",
			wantEpisode: 18,
		},
		{
			// Neither title is a good key, but a short file title turns
			// up in a folder name by chance, so finding it there says
			// nothing about the series: the override stays as before.
			name:      "short file title found in a fragment root",
			path:      "/NZ - 2016 - The Harbour Clerk - Series 1 - 8 Episodes/The - 01.mp4",
			wantTitle: "NZ",
		},
		{
			// The file's words must run unbroken through the root.
			name:      "file title words scattered in the root",
			path:      "/NZ - 2016 - Clerk the Harbour - Series 1/Harbour Clerk - 01.mp4",
			wantTitle: "NZ",
		},
		{
			// Whole words only: "clerk" is not found inside "clerkenwell".
			name:      "file title only a prefix of a root word",
			path:      "/NZ - 2016 - The Harbour Clerkenwell - Series 1/The Harbour Clerk - 01.mp4",
			wantTitle: "NZ",
		},
		{
			// The root is the first segment after leading containers, so
			// the check reads that folder's raw name, not the container's.
			name:      "fragment root under a container folder",
			path:      "/Videos/NZ - 2016 - The Harbour Clerk - Series 1/2016-03-01 - The Harbour Clerk - 01 - Low Tide.mp4",
			wantTitle: "The Harbour Clerk",
		},
		{
			// Series with SxxExx in filename inside a generic parent.
			// Title comes from the FILE segment (it parsed Season=1
			// AND Episode=1 alongside the series Title), so the
			// root-title-wins rule must NOT fire (the file's Title
			// is already the series name, not just an episode name).
			name:           "S01E01 series under generic parent folder",
			path:           "/TV Shows/Glass.Orchard.S01E01.Pilot.720p.BluRay.x264.mkv",
			wantTitle:      "Glass Orchard",
			wantSeason:     1,
			wantEpisode:    1,
			wantResolution: "720p",
			wantQuality:    "BluRay",
			wantContainer:  "mkv",
			wantPathTitles: []string{"TV Shows", "Glass Orchard"},
		},
		{
			// The nearest folder's season beats the root's range: the
			// root-first fill read "S01-S03" as season 1 for every file.
			name:        "season folder under a season-range root",
			path:        "/Saltmarrow S01-S03/Season 2/Episode 5.mkv",
			wantTitle:   "Saltmarrow",
			wantSeason:  2,
			wantEpisode: 5,
		},
		{
			name:        "S folder under a season-range root",
			path:        "/Saltmarrow S01-S03/S02/Saltmarrow - 05.mkv",
			wantTitle:   "Saltmarrow",
			wantSeason:  2,
			wantEpisode: 5,
		},
		{
			// Episode too: the folder over the file is the episode, the
			// root's "- 6" a count.
			name:        "episode folder under a count root",
			path:        "/Saltmarrow - 6 (720p)/Saltmarrow - Episode 5/video.mkv",
			wantTitle:   "video",
			wantEpisode: 5,
		},
		{
			// Title stays the root's: the folder above the file is a
			// disc, not the work.
			name:      "untitled file under a disc folder",
			path:      "/Show Name (2010)/Disc 1/1080p.mkv",
			wantTitle: "Show Name",
			wantYear:  2010,
		},
		{
			// Year stays the root's: the show's year, not a season's.
			name:        "dated season folder under a dated root",
			path:        "/Saltmarrow (2009)/Saltmarrow S02 (2010)/Saltmarrow - 05.mkv",
			wantTitle:   "Saltmarrow",
			wantYear:    2009,
			wantSeason:  2,
			wantEpisode: 5,
		},
		{
			// Anime fansub structure: group tag in root, episode in file.
			// PathTitles should expose both "Ignis Fatuus" (file Title)
			// and the fansub root if it parses to anything.
			name:           "anime fansub series",
			path:           "/[Cleo] Ignis Fatuus [BD1080p_x265]/[Cleo]Ignis_Fatuus_-_ONA_01_(Dual Audio_10bit_BD1080p_x265).mkv",
			wantTitle:      "Ignis Fatuus",
			wantEpisode:    1,
			wantContainer:  "mkv",
			wantResolution: "1080p",
			wantQuality:    "BluRay",
			wantPathTitles: []string{"Ignis Fatuus"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			item := &ra.ListItem{PathStr: c.path}
			ti, _, err := parseItem(item)
			if err != nil {
				t.Fatalf("parseItem(%q): %v", c.path, err)
			}
			if ti.Title != c.wantTitle {
				t.Errorf("Title = %q, want %q", ti.Title, c.wantTitle)
			}
			if c.wantSeason != 0 && ti.Season != c.wantSeason {
				t.Errorf("Season = %d, want %d", ti.Season, c.wantSeason)
			}
			if c.wantEpisode != 0 && ti.Episode != c.wantEpisode {
				t.Errorf("Episode = %d, want %d", ti.Episode, c.wantEpisode)
			}
			if c.wantYear != 0 && ti.Year != c.wantYear {
				t.Errorf("Year = %d, want %d", ti.Year, c.wantYear)
			}
			if c.wantContainer != "" && ti.Container != c.wantContainer {
				t.Errorf("Container = %q, want %q", ti.Container, c.wantContainer)
			}
			if c.wantQuality != "" && ti.Quality != c.wantQuality {
				t.Errorf("Quality = %q, want %q", ti.Quality, c.wantQuality)
			}
			if c.wantResolution != "" && ti.Resolution != c.wantResolution {
				t.Errorf("Resolution = %q, want %q", ti.Resolution, c.wantResolution)
			}
			if c.wantPathTitles != nil {
				if !reflect.DeepEqual(ti.PathTitles, c.wantPathTitles) {
					t.Errorf("PathTitles = %q, want %q", ti.PathTitles, c.wantPathTitles)
				}
			}
		})
	}
}

// packInfos parses paths as one resource's video files, as
// enrichMediaInfo does before it picks the media type.
func packInfos(t *testing.T, paths ...string) []*TorrentInfo {
	t.Helper()
	var infos []*TorrentInfo
	for _, p := range paths {
		ti, err := MakeTorrentInfo(&ra.ListItem{PathStr: p, MediaFormat: ra.Video})
		if err != nil {
			t.Fatal(err)
		}
		infos = append(infos, ti)
	}
	dropSharedFolderEpisodes(infos)
	return infos
}

// A folder's episode reaches a file only when the folder holds that one
// video: then the folder is the episode. Over more files it is a count
// or noise every file would share.
func TestDropSharedFolderEpisodes(t *testing.T) {
	type ep struct{ season, episode int } // 0: nil
	for _, c := range []struct {
		name  string
		paths []string
		mt    models.MediaInfoMediaType
		title string
		want  []ep
	}{
		{
			// Prod shape: the root's "- 6" gave each dated file episode 6.
			// With no episodes the pack is a compilation, titled like
			// parseItem's step 3 by the file, not the fragment "UK".
			name: "count in the folder over dated files",
			paths: []string{
				"/UK - 2015 - The Harbour Clerk - Series 1 - 6 (1280x720) Episodes/2015-11-16 - The Harbour Clerk.mp4",
				"/UK - 2015 - The Harbour Clerk - Series 1 - 6 (1280x720) Episodes/2015-11-23 - The Harbour Clerk.mp4",
				"/UK - 2015 - The Harbour Clerk - Series 1 - 6 (1280x720) Episodes/2015-11-30 - The Harbour Clerk.mp4",
			},
			mt:    models.MediaInfoMediaTypeSeriesCompilation,
			title: "The Harbour Clerk",
			want:  []ep{{1, 0}, {1, 0}, {1, 0}},
		},
		{
			name: "one video in each episode folder",
			paths: []string{
				"/Saltmarrow/Saltmarrow - Episode 5/Saltmarrow.mkv",
				"/Saltmarrow/Saltmarrow - Episode 6/Saltmarrow.mkv",
				"/Saltmarrow/Saltmarrow - Episode 7/Saltmarrow.mkv",
			},
			mt:    models.MediaInfoMediaTypeSeriesSingleSeason,
			title: "Saltmarrow",
			want:  []ep{{0, 5}, {0, 6}, {0, 7}},
		},
		{
			// A video with its own episode counts too: the promo beside
			// the episode is not episode 4.
			name: "promo next to the episode in its folder",
			paths: []string{
				"/Saltmarrow.S01E04.1080p/Saltmarrow.S01E04.1080p.mkv",
				"/Saltmarrow.S01E04.1080p/promo.mp4",
			},
			mt:    models.MediaInfoMediaTypeSeriesSingleSeason,
			title: "Saltmarrow",
			want:  []ep{{1, 4}, {1, 0}},
		},
		{
			// Prod shape: three seasons of "- 01" files were three S1E1.
			name: "season folders under a season-range root",
			paths: []string{
				"/Saltmarrow S01-S03/S01/Saltmarrow - 01.mkv",
				"/Saltmarrow S01-S03/S02/Saltmarrow - 01.mkv",
				"/Saltmarrow S01-S03/S03/Saltmarrow - 01.mkv",
			},
			mt:    models.MediaInfoMediaTypeSeriesMultipleSeasons,
			title: "Saltmarrow",
			want:  []ep{{1, 1}, {2, 1}, {3, 1}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			en := &Enricher{}
			infos := packInfos(t, c.paths...)
			mt := en.getMediaType(infos)
			if mt != c.mt {
				t.Fatalf("media type = %v, want %v", mt, c.mt)
			}
			ser, err := en.makeSeriesWithEpisodes(infos, "h", mt)
			if err != nil {
				t.Fatal(err)
			}
			if ser.Title != c.title {
				t.Errorf("series title = %q, want %q", ser.Title, c.title)
			}
			for i, e := range ser.Episodes {
				var got ep
				if e.Season != nil {
					got.season = int(*e.Season)
				}
				if e.Episode != nil {
					got.episode = int(*e.Episode)
				}
				if got != c.want[i] {
					t.Errorf("%s: S%dE%d, want S%dE%d", *e.Path, got.season, got.episode, c.want[i].season, c.want[i].episode)
				}
			}
		})
	}
}

// seriesAIPathHint — the AI/path-title skip gate in mapMetadata only
// sees pathHint. For series that used to be the torrent ROOT alone, so
// a clean root over a flagged episode folder ("Murrsuit/drunk furs
// trying to make porn - season 1/…") slipped past every skip check and
// still spent a Claude call (skiplist-weekly 2026-08-17..09-07).
func TestSeriesAIPathHint(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		// Clean series: root folder only, as before.
		{"Stand.Up.S13.Complete/01 - haunt in inn.mkv", "Stand.Up.S13.Complete"},
		{"/Stand.Up.S13.Complete/S01/01.mkv", "Stand.Up.S13.Complete"},
		// Single-file series: nothing to cut.
		{"Some.Show.S01E01.mkv", "Some.Show.S01E01.mkv"},
		// Marker below the root: keep the full path so the gate sees it.
		{"Murrsuit/drunk furs trying to make porn - season 1/ep01.mp4", "Murrsuit/drunk furs trying to make porn - season 1/ep01.mp4"},
		{"Packs/Premier League 2026 S01/E01.mkv", "Packs/Premier League 2026 S01/E01.mkv"},
		{"Misc/Udemy - Go Bootcamp S01/01.mp4", "Misc/Udemy - Go Bootcamp S01/01.mp4"},
		// Marker in the root: still the full path — one rule ("flagged
		// anywhere → full path"), and a flagged hint never reaches Claude.
		{"Brazzers.S01/e01.mp4", "Brazzers.S01/e01.mp4"},
		{"", ""},
	}
	for _, c := range cases {
		if got := seriesAIPathHint(c.path); got != c.want {
			t.Errorf("seriesAIPathHint(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

// A special's S00E01 is season 0 by its own name; a "Season 1" folder
// above it must not fill the zero, or it duplicates the real S01E01.
func TestParseItem_SeasonZeroSpecial(t *testing.T) {
	cases := []struct {
		path            string
		season, episode int
	}{
		{"/Saltmarrow Season 1 Complete/Saltmarrow S01E01.mkv", 1, 1},
		{"/Saltmarrow Season 1 Complete/Specials/Saltmarrow S00E01 Unaired Pilot.mkv", 0, 1},
		{"/Saltmarrow.S01.1080p/Specials/Saltmarrow.S00E02.1080p.mkv", 0, 2},
		{"/Saltmarrow Season 1 Complete/Specials/Saltmarrow - S00SP01.mkv", 0, 0},
		// A file without its own season still takes the folder's.
		{"/Saltmarrow Season 1 Complete/Saltmarrow - 03.mkv", 1, 3},
	}
	for _, c := range cases {
		ti, _, err := parseItem(&ra.ListItem{PathStr: c.path})
		if err != nil {
			t.Fatal(err)
		}
		if ti.Season != c.season || ti.Episode != c.episode {
			t.Errorf("%q: Season, Episode = %d, %d, want %d, %d", c.path, ti.Season, ti.Episode, c.season, c.episode)
		}
	}
}

// A root Title that is the file's title with the pack's description
// after it ("<Show> 1-13 Complete") is no better series name: the file
// keeps its own.
func TestParseItem_RootExtendsFileTitle(t *testing.T) {
	for _, c := range []struct{ path, want string }{
		{"/Saltmarrow 1-13 Complete/[Grp] Saltmarrow - 01 [1080p][3197EF9D].mkv", "Saltmarrow"},
		{"/Saltmarrow - TV + SP/[Grp] Saltmarrow - 05 [1080p].mkv", "Saltmarrow"},
		// The episode title still gives way to the root.
		{"/Saltmarrow/Episode 18 - Kites and Kettles.mkv", "Saltmarrow"},
		// A film's number read as an episode: the root is the film.
		{"/Saltmarrow 17 (2025) [1080p]/Saltmarrow.17.2025.1080p.BluRay.mkv", "Saltmarrow 17"},
	} {
		ti, _, err := parseItem(&ra.ListItem{PathStr: c.path})
		if err != nil {
			t.Fatal(err)
		}
		if ti.Title != c.want {
			t.Errorf("%q: Title = %q, want %q", c.path, ti.Title, c.want)
		}
	}
}
