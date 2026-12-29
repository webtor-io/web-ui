package enrich

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
)

func TestDiscFolder(t *testing.T) {
	for p, want := range map[string]string{
		"/Quiet Ferry 2001/BDMV/STREAM/00001.m2ts":           "/Quiet Ferry 2001",
		"/Quiet Ferry 2001/bdmv/stream/00001.MTS":            "/Quiet Ferry 2001",
		"/Quiet Ferry 2001/VIDEO_TS/VTS_01_1.VOB":            "/Quiet Ferry 2001",
		"/Quiet Ferry 2001/VIDEO TS/VIDEO_TS.VOB":            "/Quiet Ferry 2001",
		"/Quiet Ferry 2001/VTS_01_1.VOB":                     "/Quiet Ferry 2001", // a DVD's files alone
		"/Quiet Ferry 2001/BDMV/STREAM/[site.example].m2ts":  "/Quiet Ferry 2001",
		"/Ferries/Quiet Ferry 2001/BDMV/STREAM/00001.m2ts":   "/Ferries/Quiet Ferry 2001",
		"/Saltmarrow Tide S01/DISC 2/BDMV/STREAM/00001.m2ts": "/Saltmarrow Tide S01",
		"/Saltmarrow Tide S01/Диск 1/VIDEO_TS/VTS_01_1.VOB":  "/Saltmarrow Tide S01",
		"/Saltmarrow Tide/Vol.1/BDROM/BDMV/STREAM/1.m2ts":    "/Saltmarrow Tide",
		"/Quiet Ferry/FullDisc/DVD-1/VIDEO_TS/VTS_01_1.VOB":  "/Quiet Ferry",
		"/Quiet Ferry/Extras/VIDEO_TS/VTS_01_1.VOB":          "/Quiet Ferry",
		"/Quiet Ferry/Disc 1 - Low Water/BDMV/STREAM/1.m2ts": "/Quiet Ferry/Disc 1 - Low Water",
		"/DVD1/VIDEO_TS/VTS_01_1.VOB":                        "/DVD1", // the root is never skipped
		"/Quiet Ferry/BDMV/BDMV/STREAM/1.m2ts":               "/Quiet Ferry",
		"/BDMV/Quiet Ferry/BDMV/STREAM/1.m2ts":               "/BDMV/Quiet Ferry",
		"/Quiet Ferry/Bonus/VIDEO_TS/VTS_01_1.VOB":           "/Quiet Ferry",
		"/Quiet Ferry/Bonus DVD/VIDEO_TS/VTS_01_1.VOB":       "/Quiet Ferry",
		"/Quiet Ferry/Main Movie/VIDEO_TS/VTS_01_1.VOB":      "/Quiet Ferry",
		"/Quiet Ferry/Disc One/VIDEO_TS/VTS_01_1.VOB":        "/Quiet Ferry",
		"/Quiet Ferry/DVD 1 of 2/VIDEO_TS/VTS_01_1.VOB":      "/Quiet Ferry",
		"/Quiet Ferry/DVD9 PAL/VIDEO_TS/VTS_01_1.VOB":        "/Quiet Ferry",
		"/Quiet Ferry/UHDBD/BDMV/STREAM/1.m2ts":              "/Quiet Ferry",
		"/Quiet Ferry/BDISO/BDMV/STREAM/1.m2ts":              "/Quiet Ferry",
		"/Quiet Ferry/BD_ROM/BDMV/STREAM/1.m2ts":             "/Quiet Ferry",
		"/Quiet Ferry/Blu-ray Disc/BDMV/STREAM/1.m2ts":       "/Quiet Ferry",
		"/Quiet Ferry/DISC_1_OF_2/VIDEO_TS/VTS_01_1.VOB":     "/Quiet Ferry",
		"/Quiet Ferry/Disco 1/VIDEO_TS/VTS_01_1.VOB":         "/Quiet Ferry",
		"/Quiet Ferry/Фильм/VIDEO_TS/VTS_01_1.VOB":           "/Quiet Ferry",
		"/Quiet Ferry/1080p_Bonus/BDMV/STREAM/1.m2ts":        "/Quiet Ferry",
		"/Ferries/Three/VIDEO_TS/VTS_01_1.VOB":               "/Ferries/Three",
		// A root that names nothing.
		"/VIDEO_TS/VTS_01_1.VOB":        "",
		"/Movies/VIDEO_TS/VTS_01_1.VOB": "",
		"/Video/21/BDMV/STREAM/1.m2ts":  "",
	} {
		if got, ok := discFolder(p); got != want || !ok {
			t.Errorf("discFolder(%q) = %q, %v; want %q", p, got, ok, want)
		}
	}
	for _, p := range []string{"/Quiet Ferry 2001.m2ts", "/Not BDMV/Quiet Ferry.mkv", "/Quiet Ferry/00001.m2ts", "/BDMV.mkv", "/Ferry VTS_01_1.VOB", "",
		// Files with a name of their own.
		"/VIDEO_TS/Quiet Ferry 2001.vob", "/Saltmarrow Tide/BDMV/STREAM/Saltmarrow.Tide.S01E02.m2ts",
		"/Saltmarrow Tide/VIDEO_TS/Saltmarrow Tide 1x02.avi", "/Saltmarrow Tide S01/BDMV/STREAM/E02.m2ts", "/Saltmarrow Tide/VIDEO_TS/Episode 2.vob"} {
		if got, ok := discFolder(p); ok {
			t.Errorf("discFolder(%q) = %q, want no disc", p, got)
		}
	}
}

func TestDiscTitle(t *testing.T) {
	for s, want := range map[string]string{
		"Quiet Ferry DVD5": "Quiet Ferry", "Тихий паром DVD-9 Custom": "Тихий паром", "Quiet Ferry dvd9 by someone": "Quiet Ferry",
		"Quiet Ferry 2хDVD-9 Custom Criterion#140": "Quiet Ferry", "Quiet Ferry PAL DVD5": "Quiet Ferry", "Quiet-Ferry-DVD9": "Quiet-Ferry",
		"QUIET FERRY BDREMUX HDCLUB BY SOMEONE": "QUIET FERRY", "Quiet Ferry BD-Remux": "Quiet Ferry", "Quiet Ferry Remux": "Quiet Ferry",
		"Quiet Ferry Blu-Ray": "Quiet Ferry", "Quiet Ferry BDRip1080p": "Quiet Ferry", "QUIET FERRY HDCLUB": "QUIET FERRY", "Quiet Ferry Criterion": "Quiet Ferry",
		"QUIET FERRY BD SOMEONE": "QUIET FERRY", "Quiet Ferry BD-DVD": "Quiet Ferry", "Quiet Ferry UHD": "Quiet Ferry", "Quiet Ferry hd": "Quiet Ferry", "Quiet Ferry DVD": "Quiet Ferry", "Quiet Ferry NTSC": "Quiet Ferry",
		"QUIET FERRY DISC1": "QUIET FERRY", "Quiet Ferry Disc 01": "Quiet Ferry", "Quiet Ferry CD2": "Quiet Ferry", "Quiet Ferry dvd1 10": "Quiet Ferry",
		"Quiet Ferry - DVD9": "Quiet Ferry", "Quiet Ferry 2xDVD-9": "Quiet Ferry", "Quiet Ferry+DVD9": "Quiet Ferry", "Quiet Ferry Bluray": "Quiet Ferry", "Quiet Ferry Disk 1": "Quiet Ferry", "Quiet Ferry Disco 1": "Quiet Ferry",
		"Quiet Ferry, The DVD5": "Quiet Ferry, The", "BD1 Quiet Ferry": "Quiet Ferry", "Disk 1 - Quiet Ferry": "Quiet Ferry",
		"DVD 1 - Quiet Ferry": "Quiet Ferry", "Disc 2 Quiet Ferry": "Quiet Ferry", "DVD Quiet Ferry": "Quiet Ferry",
		// Words of the title.
		"Quiet Ferry": "", "Disco Ferry": "", "Quiet Disco 2000": "", "MY PAL FERRY": "", "Ferry and My Pal": "", "Pal Ferry": "", "BD in the Harbour": "", "Quiet BDSM": "", "Remuxed Ferry": "", "Quiet Discovery": "", "Quiet DVDs": "",
		// Nothing else is left.
		"DVD": "", "Disc 1": "", "Disc 2 - Bonus DVD": "", "Disc 3 - Blu-ray": "", "VIDEO DVD 1": "", "The Criterion Collection": "", "Quiet Ferry The DVD": "",
	} {
		if want == "" {
			want = s
		}
		if got := discTitle(s); got != want {
			t.Errorf("discTitle(%q) = %q, want %q", s, got, want)
		}
	}
	for _, year := range []int{1998, 2001} {
		ti, err := MakeTorrentInfo(&ra.ListItem{PathStr: fmt.Sprintf("/Harbour Films DVD9/Quiet Ferry %dBD-DVD9/VIDEO_TS/VTS_01_1.VOB", year)})
		if err != nil || ti.Title != "Quiet Ferry" || ti.Year != year || !slices.Equal(ti.PathTitles, []string{"Harbour Films", "Quiet Ferry"}) {
			t.Errorf("%q %d %q, %v", ti.Title, ti.Year, ti.PathTitles, err)
		}
	}
}

// disc lists a disc's streams: a menu first, then its titles.
func disc(dir string, n int) (out []string) {
	for i := range n {
		out = append(out, fmt.Sprintf("%s/BDMV/STREAM/%05d.m2ts", dir, i))
	}
	return
}

func TestDiscMediaType(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		want  models.MediaInfoMediaType
		films []string // "title year" of the movie rows
	}{
		{"a film's disc", disc("/Quiet.Ferry.2001.1080p.Blu-ray", 40), models.MediaInfoMediaTypeMovieSingle, []string{"Quiet Ferry 2001"}},
		{"over a hundred streams", disc("/Quiet.Ferry.2001.1080p.Blu-ray", 150), models.MediaInfoMediaTypeMovieSingle, []string{"Quiet Ferry 2001"}},
		{"one film on two discs", append(disc("/Quiet Ferry 2001/Disc 1", 3), disc("/Quiet Ferry 2001/Disc 2", 3)...),
			models.MediaInfoMediaTypeMovieSingle, []string{"Quiet Ferry 2001"}},
		{"a film on discs of its name", slices.Concat(disc("/Quiet Ferry 2001/QUIET FERRY DISC 1", 3), disc("/Quiet Ferry 2001/QUIET FERRY DISC 2", 3), disc("/Quiet Ferry 2001/QUIET FERRY DISC 3", 3)),
			models.MediaInfoMediaTypeMovieSingle, []string{"QUIET FERRY 2001"}},
		{"a trilogy, one stream each", slices.Concat(disc("/Porch Light Trilogy/Porch.Light.1984", 1), disc("/Porch Light Trilogy/Porch.Light.II.1986", 1), disc("/Porch Light Trilogy/Porch.Light.III.1988", 1)),
			models.MediaInfoMediaTypeMovieMultiple, []string{"Porch Light 1984", "Porch Light II 1986", "Porch Light III 1988"}},
		{"a season's discs", slices.Concat(disc("/Saltmarrow.Tide.S01.BluRay/DISC1", 5), disc("/Saltmarrow.Tide.S01.BluRay/DISC2", 5)),
			models.MediaInfoMediaTypeSeriesCompilation, nil},
		{"a disc an episode", slices.Concat(disc("/Saltmarrow Tide S01/Saltmarrow.Tide.S01E01", 2), disc("/Saltmarrow Tide S01/Saltmarrow.Tide.S01E02", 2)),
			models.MediaInfoMediaTypeSeriesSingleSeason, nil},
		{"discs of several episodes", slices.Concat(disc("/Saltmarrow Tide/Saltmarrow.Tide.2001.S01E01-E04", 5), disc("/Saltmarrow Tide/Saltmarrow.Tide.2001.S01E05-E08", 5)),
			models.MediaInfoMediaTypeSeriesCompilation, nil},
		{"a box of numbered films", slices.Concat(disc("/Harbour Films/01 - Quiet Ferry 2001", 3), disc("/Harbour Films/02 - Low Water 2003", 3), disc("/Harbour Films/03 - Slack Tide 2005", 3)),
			models.MediaInfoMediaTypeMovieMultiple, []string{"Quiet Ferry 2001", "Low Water 2003", "Slack Tide 2005"}},
		{"a box of films told apart by the number", slices.Concat(disc("/Porch Light Box/Porch Light - 1 (1984)", 3), disc("/Porch Light Box/Porch Light - 2 (1986)", 3), disc("/Porch Light Box/Porch Light - 3 (1988)", 3)),
			models.MediaInfoMediaTypeMovieMultiple, []string{"Porch Light 1984", "Porch Light 1986", "Porch Light 1988"}},
		{"a series and a numbered film's disc", append(disc("/Saltmarrow Tide/Movie 01 - Low Water (1986)", 3),
			"/Saltmarrow Tide/Saltmarrow Tide - 01.mkv", "/Saltmarrow Tide/Saltmarrow Tide - 02.mkv", "/Saltmarrow Tide/Saltmarrow Tide - 03.mkv", "/Saltmarrow Tide/Saltmarrow Tide - 04.mkv"),
			models.MediaInfoMediaTypeSeriesSingleSeason, nil},
		{"one film of a box", disc("/Harbour Films/02 - Low Water 2003", 3), models.MediaInfoMediaTypeMovieSingle, []string{"Low Water 2003"}},
		{"numbered discs without a year", slices.Concat(disc("/Saltmarrow Tide/Saltmarrow Tide - 01", 2), disc("/Saltmarrow Tide/Saltmarrow Tide - 02", 2), disc("/Saltmarrow Tide/Saltmarrow Tide - 03", 2)),
			models.MediaInfoMediaTypeSeriesSingleSeason, nil},
		{"a season and its numbered films", slices.Concat(disc("/Saltmarrow Tide/Saltmarrow Tide S01E01", 2), disc("/Saltmarrow Tide/Saltmarrow Tide S01E02", 2), disc("/Saltmarrow Tide/Saltmarrow Tide - 1 (2003)", 2)),
			models.MediaInfoMediaTypeSeriesSingleSeason, nil},
		{"a season's disc and a numbered film", append(disc("/Saltmarrow Tide/Saltmarrow Tide S01", 5), disc("/Saltmarrow Tide/Saltmarrow Tide - 1 (2003)", 2)...),
			models.MediaInfoMediaTypeSeriesSingleSeason, nil},
		{"a film beside a clip", append(disc("/Quiet.Ferry.2001", 3), "/Quiet.Ferry.2001/Low Water.mkv"),
			models.MediaInfoMediaTypeMovieMultiple, []string{"Quiet Ferry 2001", "Low Water 2001"}},
	} {
		var infos []*TorrentInfo
		for _, p := range tc.files {
			size := int64(100)
			if strings.HasSuffix(p, "00000.m2ts") {
				size = 1
			}
			ti, err := MakeTorrentInfo(&ra.ListItem{PathStr: p, Size: size})
			if err != nil {
				t.Fatal(err)
			}
			infos = append(infos, ti)
		}
		dropSharedFolderEpisodes(infos)
		_, infos = discFiles(infos)
		e := &Enricher{}
		mt := e.getMediaType(infos)
		if mt != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, mt, tc.want)
			continue
		}
		if mt == models.MediaInfoMediaTypeSeriesCompilation && !namesSeason(infos) {
			t.Errorf("%s: not searched", tc.name)
		}
		if tc.films == nil {
			continue
		}
		movies, err := e.makeMovies(infos, "")
		if err != nil {
			t.Fatal(err)
		}
		var films []string
		for _, m := range movies {
			films = append(films, fmt.Sprint(m.Title, " ", *m.Year))
			for _, pt := range extractPathTitles(m.VideoContent) {
				if strings.EqualFold(pt, "stream") || strings.EqualFold(pt, "bdmv") {
					t.Errorf("%s: %q is searched as a title", tc.name, pt)
				}
			}
		}
		if !slices.Equal(films, tc.films) {
			t.Errorf("%s: films %q, want %q", tc.name, films, tc.films)
		}
	}
}

func TestDiscFiles(t *testing.T) {
	const dvd, bd, box = "/Quiet Ferry/VIDEO_TS/VTS_0", "/Quiet Ferry/BDMV/STREAM/", "/Saltmarrow Tide S01/Disc "
	type files map[string]int64
	for name, tc := range map[string]struct {
		in            files
		titles, works []string
	}{
		"a DVD's first part, not its menu": {files{dvd + "1_0.VOB": 700, dvd + "1_1.VOB": 1000, dvd + "1_2.VOB": 1000, dvd + "1_3.VOB": 300, "/Low Water.mkv": 1},
			[]string{"/Low Water.mkv", dvd + "1_1.VOB", dvd + "1_2.VOB", dvd + "1_3.VOB"}, []string{"/Low Water.mkv", dvd + "1_1.VOB"}},
		"a DVD's bonus title before the film": {files{dvd + "1_1.VOB": 1000, dvd + "2_1.VOB": 1000, dvd + "2_2.VOB": 1000, dvd + "2_3.VOB": 1000},
			[]string{dvd + "2_1.VOB", dvd + "2_2.VOB", dvd + "2_3.VOB"}, []string{dvd + "2_1.VOB"}},
		"a long bonus before the film": {files{bd + "00002.m2ts": 600, bd + "00003.m2ts": 1000, bd + "00004.m2ts": 30},
			[]string{bd + "00002.m2ts", bd + "00003.m2ts"}, []string{bd + "00003.m2ts"}},
		"a bonus disc": {files{"/Quiet Ferry/Bonus Disc/VIDEO_TS/VTS_01_1.VOB": 1000, "/Quiet Ferry/Disc 1/VIDEO_TS/VTS_01_1.VOB": 900},
			[]string{"/Quiet Ferry/Bonus Disc/VIDEO_TS/VTS_01_1.VOB", "/Quiet Ferry/Disc 1/VIDEO_TS/VTS_01_1.VOB"}, []string{"/Quiet Ferry/Disc 1/VIDEO_TS/VTS_01_1.VOB"}},
		"a bonus disc named after the film, a number in the root": {files{"/Harbour Films - 6x DVD5/Quiet Ferry (Bonus Disc)/VIDEO_TS/VTS_01_1.VOB": 1000, "/Harbour Films - 6x DVD5/Quiet Ferry (Disc 1)/VIDEO_TS/VTS_01_1.VOB": 900},
			[]string{"/Harbour Films - 6x DVD5/Quiet Ferry (Bonus Disc)/VIDEO_TS/VTS_01_1.VOB", "/Harbour Films - 6x DVD5/Quiet Ferry (Disc 1)/VIDEO_TS/VTS_01_1.VOB"}, []string{"/Harbour Films - 6x DVD5/Quiet Ferry (Disc 1)/VIDEO_TS/VTS_01_1.VOB"}},
		"a film on two discs starts on the first": {files{"/Quiet Ferry/Disc 1/BDMV/STREAM/1.m2ts": 900, "/Quiet Ferry/Disc 2/BDMV/STREAM/1.m2ts": 1000},
			[]string{"/Quiet Ferry/Disc 1/BDMV/STREAM/1.m2ts", "/Quiet Ferry/Disc 2/BDMV/STREAM/1.m2ts"}, []string{"/Quiet Ferry/Disc 1/BDMV/STREAM/1.m2ts"}},
		"but not on a small one": {files{"/Quiet Ferry/Disc 0/BDMV/STREAM/1.m2ts": 90, "/Quiet Ferry/Disc 1/BDMV/STREAM/1.m2ts": 1000},
			[]string{"/Quiet Ferry/Disc 0/BDMV/STREAM/1.m2ts", "/Quiet Ferry/Disc 1/BDMV/STREAM/1.m2ts"}, []string{"/Quiet Ferry/Disc 1/BDMV/STREAM/1.m2ts"}},
		"but two films of one name, or in two folders": {files{"/Ferries/Slack Tide 1978 DVD5/BDMV/STREAM/1.m2ts": 9, "/Ferries/Slack Tide 2018 DVD9/BDMV/STREAM/1.m2ts": 9, "/Ferries/Low Water 1978/BDMV/STREAM/1.m2ts": 9, "/Old/Slack Tide 1978/BDMV/STREAM/1.m2ts": 9},
			[]string{"/Ferries/Low Water 1978/BDMV/STREAM/1.m2ts", "/Ferries/Slack Tide 1978 DVD5/BDMV/STREAM/1.m2ts", "/Ferries/Slack Tide 2018 DVD9/BDMV/STREAM/1.m2ts", "/Old/Slack Tide 1978/BDMV/STREAM/1.m2ts"},
			[]string{"/Ferries/Low Water 1978/BDMV/STREAM/1.m2ts", "/Ferries/Slack Tide 1978 DVD5/BDMV/STREAM/1.m2ts", "/Ferries/Slack Tide 2018 DVD9/BDMV/STREAM/1.m2ts", "/Old/Slack Tide 1978/BDMV/STREAM/1.m2ts"}},
		"nor numbered ones": {files{"/Porch Light/PORCH_LIGHT_EP1_DVD9/VIDEO_TS/VTS_01_1.VOB": 9, "/Porch Light/PORCH_LIGHT_EP1_DVD9/VIDEO_TS/VTS_01_2.VOB": 9, "/Porch Light/PORCH_LIGHT_EP2_DVD9/VIDEO_TS/VTS_01_1.VOB": 9, "/Porch Light/PORCH_LIGHT_EP2_DVD9/VIDEO_TS/VTS_01_2.VOB": 9},
			[]string{"/Porch Light/PORCH_LIGHT_EP1_DVD9/VIDEO_TS/VTS_01_1.VOB", "/Porch Light/PORCH_LIGHT_EP1_DVD9/VIDEO_TS/VTS_01_2.VOB", "/Porch Light/PORCH_LIGHT_EP2_DVD9/VIDEO_TS/VTS_01_1.VOB", "/Porch Light/PORCH_LIGHT_EP2_DVD9/VIDEO_TS/VTS_01_2.VOB"},
			[]string{"/Porch Light/PORCH_LIGHT_EP1_DVD9/VIDEO_TS/VTS_01_1.VOB", "/Porch Light/PORCH_LIGHT_EP2_DVD9/VIDEO_TS/VTS_01_1.VOB"}},
		"nor two seasons": {files{"/Tide/Saltmarrow Tide S01/BDMV/STREAM/1.m2ts": 9, "/Tide/Saltmarrow Tide S02/BDMV/STREAM/1.m2ts": 9},
			[]string{"/Tide/Saltmarrow Tide S01/BDMV/STREAM/1.m2ts", "/Tide/Saltmarrow Tide S02/BDMV/STREAM/1.m2ts"}, []string{"/Tide/Saltmarrow Tide S01/BDMV/STREAM/1.m2ts", "/Tide/Saltmarrow Tide S02/BDMV/STREAM/1.m2ts"}},
		"a season's episodes": {files{box + "1/BDMV/STREAM/0.m2ts": 1, box + "1/BDMV/STREAM/1.m2ts": 90, box + "1/BDMV/STREAM/2.m2ts": 100, box + "2/BDMV/STREAM/1.m2ts": 100},
			[]string{box + "1/BDMV/STREAM/1.m2ts", box + "1/BDMV/STREAM/2.m2ts", box + "2/BDMV/STREAM/1.m2ts"}, []string{box + "1/BDMV/STREAM/2.m2ts"}},
		"declared sizes that overflow or are below zero": {files{bd + "1.m2ts": math.MaxInt64, bd + "2.m2ts": math.MaxInt64, dvd + "1_1.VOB": -5, dvd + "1_2.VOB": math.MinInt64},
			[]string{bd + "1.m2ts", bd + "2.m2ts", dvd + "1_1.VOB", dvd + "1_2.VOB"}, []string{bd + "1.m2ts"}},
	} {
		var in []*TorrentInfo
		// Last first: the order of a torrent's files is anyone's.
		for _, p := range slices.Backward(slices.Sorted(maps.Keys(tc.in))) {
			ti, err := MakeTorrentInfo(&ra.ListItem{PathStr: p, Size: tc.in[p]})
			if err != nil {
				t.Fatal(err)
			}
			in = append(in, ti)
		}
		dropSharedFolderEpisodes(in)
		titles, works := discFiles(in)
		paths := func(infos []*TorrentInfo) (out []string) {
			for _, ti := range infos {
				out = append(out, ti.PathStr)
			}
			slices.Sort(out)
			return
		}
		if got := paths(titles); !slices.Equal(got, tc.titles) {
			t.Errorf("%s: titles %q, want %q", name, got, tc.titles)
		}
		if got := paths(works); !slices.Equal(got, tc.works) {
			t.Errorf("%s: works %q, want %q", name, got, tc.works)
		}
	}
}

// The marker in a stream's own name must still flag the torrent.
func TestDiscKeepsFlags(t *testing.T) {
	ti, err := MakeTorrentInfo(&ra.ListItem{PathStr: "/Quiet Ferry/VIDEO_TS/XXX Low Water.vob"})
	if err != nil || !ti.Adult || ti.Title != "Quiet Ferry" {
		t.Errorf("%+v, %v; want an adult Quiet Ferry", ti, err)
	}
	if ti, err := MakeTorrentInfo(&ra.ListItem{PathStr: "/Quiet Ferry/VIDEO_TS/sample.vob"}); err != nil || !ti.Sample {
		t.Errorf("%+v, %v; want a sample", ti, err)
	}
}

// Through enrichMediaInfo: one row and one link for the disc, which has no
// year, and none for "Stream".
func TestEnrichDisc(t *testing.T) {
	const id = "00000000000000000000000000000000000000d1"
	ai := &judgeAI{answer: says("right")}
	enrich, _ := judgeFixture(t, map[string][]string{id: disc("/QUIET_FERRY", 120)}, ai, noYear{})
	got := enrich(id, "")
	if want := map[string]string{"/QUIET_FERRY/BDMV/STREAM/00000.m2ts": judgedID}; !maps.Equal(got, want) {
		t.Errorf("%d rows: %v, want %v", len(got), got, want)
	}
}

// A disc nothing tells for a film goes to the mappers only: when they do not
// know it, it may be an unmarked adult one, and the AI does not see the name.
func TestEnrichDiscKeptFromAI(t *testing.T) {
	const discs = "00000000000000000000000000000000000000d9"
	const bare, film, mixed, pack = "00000000000000000000000000000000000000d2", "00000000000000000000000000000000000000d3", "00000000000000000000000000000000000000d4", "00000000000000000000000000000000000000d7"
	ai := &judgeAI{answer: func(string) (string, error) { return "", errors.New("no answer") }}
	enrich, _ := judgeFixture(t, map[string][]string{
		bare:  disc("/Quiet Ferry Vol 3", 3),
		discs: append(disc("/Ferries/Quiet Ferry", 3), disc("/Ferries/Low Water", 3)...),
		film:  disc("/Quiet Ferry 2001", 3),
		mixed: slices.Concat(disc("/Ferries/Quiet Ferry", 3), disc("/Ferries/Low Water", 3), []string{"/Ferries/Slack Tide.mkv"}),
		pack:  slices.Concat(disc("/Ferries/Quiet Ferry", 3), disc("/Ferries/Porch Light 1984", 3), []string{"/Ferries/Low Water 2003.mkv", "/Ferries/Slack Tide 2005.mkv"}),
	}, ai, &titleAwareMapper{})
	for id, want := range map[string]int{bare: 0, discs: 0, film: 1, mixed: 0, pack: 1} {
		ai.prompts, ai.packs = nil, nil
		enrich(id, "")
		if n := len(ai.prompts) + len(ai.packs); n != want {
			t.Errorf("%s: %d AI calls, want %d", id, n, want)
		}
		for _, p := range ai.packs {
			if strings.Contains(p, "Quiet Ferry") || !strings.Contains(p, "Porch Light") {
				t.Errorf("%s: the pack's list has the disc without a year, or not the one with: %s", id, p)
			}
		}
	}
}

// A date in the disc's name is a concert's, no film's.
func TestEnrichDatedDisc(t *testing.T) {
	const id = "00000000000000000000000000000000000000d8"
	enrich, _ := judgeFixture(t, map[string][]string{id: disc("/Harbour Trio 1986-08-22 Low Hall", 3)}, &judgeAI{answer: says("right")}, noYear{})
	for p, md := range enrich(id, "") {
		if md != "" {
			t.Errorf("%s linked to %s", p, md)
		}
	}
}

// The link of a disc enriched before may be on any of its streams. The judge
// is asked about one a run, the best: all at once, the last answer would win.
func TestEnrichDiscEarlierLink(t *testing.T) {
	const id, dir = "00000000000000000000000000000000000000d5", "/Quiet Ferry 2001"
	ai := &judgeAI{answer: says("right")}
	enrich, e := judgeFixture(t, map[string][]string{id: append(disc(dir+"/Disc 1", 3), disc(dir+"/Disc 2", 3)...)}, ai, &titleAwareMapper{})
	enrich(id, "")
	db := e.pg.Get()
	entry := func(videoID, title string, year int16) uuid.UUID {
		md, err := models.UpsertMovieMetadata(context.Background(), db, &models.VideoMetadata{VideoID: videoID, Title: title, Year: &year})
		if err != nil {
			t.Fatal(err)
		}
		return md
	}
	// As the rule before left it: a row a stream, the first linked to a film
	// named as the disc's folder.
	if _, err := db.Exec(`UPDATE movie SET movie_metadata_id = ? WHERE resource_id = ?;
		INSERT INTO movie (resource_id, title, path, movie_metadata_id) VALUES (?, '00002 m2ts', ?, ?), (?, '00001 m2ts', ?, ?)`,
		entry("tt9000971", "Stream", 2024), id, id, dir+"/Disc 2/BDMV/STREAM/00002.m2ts", entry("tt9000972", "Quiet Ferry", 2001),
		id, dir+"/Disc 1/BDMV/STREAM/00001.m2ts", entry("tt9000973", "Stream", 2001)); err != nil {
		t.Fatal(err)
	}
	ai.prompts = nil
	if got, want := again(t, e, id, false), map[string]string{dir + "/Disc 1/BDMV/STREAM/00000.m2ts": "tt9000972"}; !maps.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if n := ai.calls(); n != 1 {
		t.Errorf("%d judge calls, want 1", n)
	}
}

func TestEarlierOf(t *testing.T) {
	films := map[string]*models.VideoMetadata{}
	for p, id := range map[string]string{
		"/Ferries/VIDEO_TS/VTS_01_1.VOB":           "tt1",
		"/Ferries/VIDEO_TS/VTS_01_2.VOB":           "tt2",
		"/Ferries/VIDEO_TS/VTS_01_3.VOB":           "tt1",
		"/Ferries/Low Water/VIDEO_TS/VTS_01_1.VOB": "tt3",
		"/Ferries/Slack Tide.mkv":                  "tt4",
	} {
		films[p] = &models.VideoMetadata{VideoID: id}
	}
	for p, want := range map[string]string{
		"/Ferries/VIDEO_TS/VTS_01_2.VOB":           "tt2 tt1",
		"/Ferries/VIDEO_TS/VTS_02_1.VOB":           "tt1 tt2",
		"/Ferries/Low Water/VIDEO_TS/VTS_01_1.VOB": "tt3",
		"/Ferries/Slack Tide.mkv":                  "tt4",
		"/Ferries/Quiet Ferry.mkv":                 "",
	} {
		var got []string
		for _, md := range earlierOf(films, p) {
			got = append(got, md.VideoID)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %q, want %q", p, got, want)
		}
	}
}

// A season's disc has a row for each of its episodes: "Continue watching"
// goes from one to the next.
func TestEnrichDiscSeason(t *testing.T) {
	const id = "00000000000000000000000000000000000000d6"
	enrich, e := judgeFixture(t, map[string][]string{id: append(disc("/Saltmarrow Tide S01/Disc 1", 4), "/Saltmarrow Tide S01/Disc 1/BDMV/STREAM/trailer.m2ts")}, &judgeAI{answer: says("right")}, noYear{})
	if got := enrich(id, ""); !maps.Equal(got, map[string]string{"series": judgedID}) {
		t.Errorf("%v, want a series", got)
	}
	var n int
	if _, err := e.pg.Get().QueryOne(pg.Scan(&n), `SELECT count(*) FROM episode WHERE resource_id = ?`, id); err != nil || n != 4 {
		t.Errorf("%d episodes, %v; want 4", n, err)
	}
}
