package enrich

import (
	"fmt"
	"math"
	"slices"
	"testing"

	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/models"
	ptn "github.com/webtor-io/web-ui/services/parse_torrent_name"
)

func mkInfo(title string, season, episode, scene int) *TorrentInfo {
	return &TorrentInfo{
		TorrentInfo: &ptn.TorrentInfo{
			Title:   title,
			Season:  season,
			Episode: episode,
			Scene:   scene,
		},
	}
}

func mkMovieInfo(title string, year int, path string) *TorrentInfo {
	return &TorrentInfo{
		TorrentInfo: &ptn.TorrentInfo{Title: title, Year: year},
		ListItem:    &ra.ListItem{PathStr: path},
	}
}

// Each case mirrors a real-world torrent we hit in production. The
// classifier was historically too eager to declare SeriesSingleSeason
// whenever the parser saw any episode-like number — which then routed
// movies through the series-metadata code path and let Kinopoisk
// Unofficial overwrite them with kp{id} entries. These cases lock in
// the corrected behaviour: scrappy episode hints alone don't flip a
// torrent into a series.
func TestGetMediaType(t *testing.T) {
	cases := []struct {
		name  string
		infos []*TorrentInfo
		want  models.MediaInfoMediaType
	}{
		{
			"single-file movie, no markers",
			[]*TorrentInfo{mkInfo("Starwake", 0, 0, 0)},
			models.MediaInfoMediaTypeMovieSingle,
		},
		{
			"movie with sample (2 files, same title)",
			[]*TorrentInfo{
				mkInfo("Some Movie", 0, 0, 0),
				mkInfo("Some Movie", 0, 0, 0),
			},
			models.MediaInfoMediaTypeMovieSingle,
		},
		{
			"single-file movie with parser-leaked episode (e.g. - 1046 from filename)",
			[]*TorrentInfo{mkInfo("Velaestrela", 0, 1046, 0)},
			models.MediaInfoMediaTypeMovieSingle,
		},
		{
			"multi-movie pack, sameTitle=false with leaked episode part numbers (two interleaved French titles)",
			[]*TorrentInfo{
				mkInfo("Le Lanternier", 0, 1, 0),
				mkInfo("Le Gardien des Phares", 0, 1, 0),
				mkInfo("Le Lanternier", 0, 2, 0),
				mkInfo("Le Gardien des Phares", 0, 2, 0),
				mkInfo("Le Lanternier", 0, 3, 0),
				mkInfo("Le Gardien des Phares", 0, 3, 0),
			},
			models.MediaInfoMediaTypeMovieMultiple,
		},
		{
			"trilogy of distinct movies, no episode tags (Porch Light)",
			[]*TorrentInfo{
				mkInfo("Porch Light", 0, 0, 0),
				mkInfo("Porch Light 2 Lost in Lisbon", 0, 0, 0),
				mkInfo("Porch Light 3", 0, 0, 0),
			},
			models.MediaInfoMediaTypeMovieMultiple,
		},
		{
			"single-season series with explicit S01EXX",
			[]*TorrentInfo{
				mkInfo("Mednaya Pristan", 2, 1, 0),
				mkInfo("Mednaya Pristan", 2, 2, 0),
				mkInfo("Mednaya Pristan", 2, 3, 0),
			},
			models.MediaInfoMediaTypeSeriesSingleSeason,
		},
		{
			"multi-season series",
			[]*TorrentInfo{
				mkInfo("BBT", 1, 1, 0),
				mkInfo("BBT", 1, 2, 0),
				mkInfo("BBT", 2, 1, 0),
				mkInfo("BBT", 2, 2, 0),
			},
			models.MediaInfoMediaTypeSeriesMultipleSeasons,
		},
		{
			"season-less anime fansub, sameTitle + sequential episodes (>=3 files)",
			[]*TorrentInfo{
				mkInfo("Kazemaru", 0, 1, 0),
				mkInfo("Kazemaru", 0, 2, 0),
				mkInfo("Kazemaru", 0, 3, 0),
				mkInfo("Kazemaru", 0, 4, 0),
			},
			models.MediaInfoMediaTypeSeriesSingleSeason,
		},
		{
			"season-less batch, the episodes under one title and an NCOP named apart",
			[]*TorrentInfo{
				mkInfo("Saltmarrow Batch", 0, 1, 0),
				mkInfo("Saltmarrow Batch", 0, 2, 0),
				mkInfo("Saltmarrow Batch", 0, 3, 0),
				mkInfo("Saltmarrow", 0, 0, 0),
			},
			models.MediaInfoMediaTypeSeriesSingleSeason,
		},
		{
			"half the files under one title is no series",
			[]*TorrentInfo{
				mkInfo("Saltmarrow", 0, 1, 0),
				mkInfo("Saltmarrow", 0, 2, 0),
				mkInfo("Quiet Harbor Days", 0, 0, 0),
				mkInfo("The Harbour Clerk", 0, 0, 0),
			},
			models.MediaInfoMediaTypeMovieMultiple,
		},
		{
			"split-scenes torrent",
			[]*TorrentInfo{
				mkInfo("Some Adult Pack", 0, 0, 1),
				mkInfo("Some Adult Pack", 0, 0, 2),
				mkInfo("Some Adult Pack", 0, 0, 3),
			},
			models.MediaInfoMediaTypeSeriesSplitScenes,
		},
	}

	en := &Enricher{}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := en.getMediaType(c.infos)
			if got != c.want {
				t.Fatalf("getMediaType: want %v, got %v", c.want, got)
			}
		})
	}
}

// Porch Light Trilogy is the canonical multi-movie pack: a single torrent
// hash carries three distinct films with different titles and years. The
// enricher must produce three Movie rows so each can resolve to its own
// TMDB id (tt9000101, tt9000102, tt9000103) — historically the whole
// torrent fell into SeriesCompilation and got no metadata at all.
func TestMakeMovies_PorchLightTrilogy(t *testing.T) {
	hash := "deadbeef"
	en := &Enricher{}
	infos := []*TorrentInfo{
		mkMovieInfo("Porch Light", 1990, "/Trilogy/Porch Light (1990).mkv"),
		mkMovieInfo("Porch Light 2 Lost in Lisbon", 1992, "/Trilogy/Porch Light 2 Lost in Lisbon (1992).mkv"),
		mkMovieInfo("Porch Light 3", 1997, "/Trilogy/Porch Light 3 (1997).mkv"),
	}

	movies, err := en.makeMovies(infos, hash)
	if err != nil {
		t.Fatalf("makeMovies: %v", err)
	}
	if len(movies) != 3 {
		t.Fatalf("expected 3 movies, got %d", len(movies))
	}

	expect := []struct {
		title string
		year  int16
	}{
		{"Porch Light", 1990},
		{"Porch Light 2 Lost in Lisbon", 1992},
		{"Porch Light 3", 1997},
	}
	for i, m := range movies {
		if m.Title != expect[i].title {
			t.Errorf("movie[%d].Title = %q, want %q", i, m.Title, expect[i].title)
		}
		if m.Year == nil || *m.Year != expect[i].year {
			t.Errorf("movie[%d].Year = %v, want %d", i, m.Year, expect[i].year)
		}
		if m.ResourceID != hash {
			t.Errorf("movie[%d].ResourceID = %q, want %q", i, m.ResourceID, hash)
		}
	}
}

// Multi-disc / multi-audio packs share a parsed title across files;
// makeMovies must collapse them into a single Movie row, otherwise the
// same film gets enriched twice and we end up with duplicate cards.
func TestMakeMovies_DeduplicatesByTitle(t *testing.T) {
	en := &Enricher{}
	infos := []*TorrentInfo{
		mkMovieInfo("The Movie", 2020, "/path/disc1.mkv"),
		mkMovieInfo("The Movie", 2020, "/path/disc2.mkv"),
		mkMovieInfo("Bonus Feature", 2020, "/path/extras.mkv"),
	}
	movies, err := en.makeMovies(infos, "h")
	if err != nil {
		t.Fatalf("makeMovies: %v", err)
	}
	if len(movies) != 2 {
		t.Fatalf("expected 2 movies (deduplicated), got %d", len(movies))
	}
	if movies[0].Title != "The Movie" || movies[1].Title != "Bonus Feature" {
		t.Fatalf("unexpected dedup order: %v / %v", movies[0].Title, movies[1].Title)
	}
}

// The row stands for the film, not for a trailer before it; of a film in two
// parts it is the first, the larger second one or not.
func TestMainFile(t *testing.T) {
	for _, tc := range []struct {
		sizes []int64
		want  int
	}{
		{[]int64{700}, 0}, {[]int64{0, 0}, 0}, {[]int64{50, 700}, 1}, {[]int64{700, 50}, 0},
		{[]int64{700, 720}, 0}, {[]int64{50, 700, 720}, 1},
		{[]int64{1, math.MaxInt64}, 1}, {[]int64{-2, -1}, 0},
	} {
		var infos []*TorrentInfo
		for _, s := range tc.sizes {
			infos = append(infos, &TorrentInfo{ListItem: &ra.ListItem{Size: s}})
		}
		if got := mainFile(infos); got != infos[tc.want] {
			t.Errorf("%v: picked %d, want %d", tc.sizes, got.ListItem.Size, tc.sizes[tc.want])
		}
	}
}

// Films the parser leaves one title differ by the episode it read: the
// "Chapter 2" of a sequel, a numbered OVA beside an unnumbered one.
func TestMakeMovies_KeepsEpisodesApart(t *testing.T) {
	infos := mkPathInfos(t,
		"/Saltmarrow Collection 2001-2009/Saltmarrow 2001 1080p.mkv",
		"/Saltmarrow Collection 2001-2009/Saltmarrow Chapter 2 2004 1080p.mkv",
		"/Saltmarrow Collection 2001-2009/The Harbour Clerk 2009 1080p.mkv",
	)
	en := &Enricher{}
	if got := en.getMediaType(infos); got != models.MediaInfoMediaTypeMovieMultiple {
		t.Fatalf("getMediaType = %v, want MovieMultiple", got)
	}
	movies, err := en.makeMovies(infos, "h")
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 3 {
		t.Fatalf("makeMovies: %d movies, want 3", len(movies))
	}
}

// "<Show> NN <episode title>.mkv" numbered 1..N over 10 or more files,
// more than half the pack, reads as episodes; fewer files, numbered
// extras of a larger pack, repeated or sparse numbers do not.
func TestNumberSiblings(t *testing.T) {
	pack := func(dir string, nums ...int) []string {
		var ps []string
		for _, n := range nums {
			ps = append(ps, fmt.Sprintf("/%s/Saltmarrow %02d Low Tide at Noon.mkv", dir, n))
		}
		return ps
	}
	seq := func(from, to int) []int {
		var ns []int
		for n := from; n <= to; n++ {
			ns = append(ns, n)
		}
		return ns
	}
	episodes := func(infos []*TorrentInfo) []int {
		var es []int
		for _, ti := range infos {
			es = append(es, ti.Episode)
		}
		return es
	}
	infos := mkPathInfos(t, pack("Saltmarrow 1080p", seq(1, 12)...)...)
	numberSiblings(infos)
	if !slices.Equal(episodes(infos), seq(1, 12)) || infos[0].Title != "Saltmarrow" {
		t.Fatalf("12 files: episodes %v, title %q", episodes(infos), infos[0].Title)
	}
	if got := (&Enricher{}).getMediaType(infos); got != models.MediaInfoMediaTypeSeriesSingleSeason {
		t.Fatalf("12 files: getMediaType = %v, want SeriesSingleSeason", got)
	}
	extras := pack("Quiet Harbor Days/Extra", seq(1, 12)...)
	for i := 1; i <= 13; i++ {
		extras = append(extras, fmt.Sprintf("/Quiet Harbor Days/Quiet Harbor Days S01E%02d.mkv", i))
	}
	for name, paths := range map[string][]string{
		"9 files":         pack("Saltmarrow", seq(1, 9)...),
		"extras":          extras,
		"repeated":        pack("Saltmarrow", append(seq(1, 6), seq(1, 6)...)...),
		"a fifth missing": pack("Saltmarrow", append(seq(1, 10), 13, 14, 15)...),
	} {
		infos := mkPathInfos(t, paths...)
		before := episodes(infos)
		numberSiblings(infos)
		if got := episodes(infos); !slices.Equal(got, before) {
			t.Errorf("%s: episodes %v, want %v", name, got, before)
		}
	}
}

// A fansub batch whose CRCs no longer read as seasons, from the paths
// through the parser: the episodes take the root's title, the NCOP keeps
// its own, and the pack stays one series rather than two films.
func TestGetMediaType_SeasonlessBatchWithNCOP(t *testing.T) {
	var infos []*TorrentInfo
	for _, f := range []string{
		"[Grp] Saltmarrow - 01 [1080p][2E0F5096].mkv",
		"[Grp] Saltmarrow - 02 [1080p][A1B2C3D4].mkv",
		"[Grp] Saltmarrow - 03 [1080p][1E34D08D].mkv",
		"[Grp] Saltmarrow - NCOP [1080p][9C09B7B9].mkv",
	} {
		ti, err := MakeTorrentInfo(&ra.ListItem{PathStr: "/[Grp] Saltmarrow Batch/" + f})
		if err != nil {
			t.Fatal(err)
		}
		infos = append(infos, ti)
	}
	if got := (&Enricher{}).getMediaType(infos); got != models.MediaInfoMediaTypeSeriesSingleSeason {
		t.Fatalf("getMediaType = %v, want SeriesSingleSeason", got)
	}
}

func mkPathInfos(t *testing.T, paths ...string) []*TorrentInfo {
	t.Helper()
	var infos []*TorrentInfo
	for _, p := range paths {
		ti, err := MakeTorrentInfo(&ra.ListItem{PathStr: p})
		if err != nil {
			t.Fatal(err)
		}
		infos = append(infos, ti)
	}
	return infos
}

// A single file that names itself an episode, by a fansub CRC or an
// episode word, is a series; a film word in its title keeps it a film.
func TestGetMediaType_MarkedSingleEpisode(t *testing.T) {
	for _, c := range []struct {
		path string
		want models.MediaInfoMediaType
	}{
		{"/[Grp] Saltmarrow - 76 (1080p) [9E3EE516].mkv", models.MediaInfoMediaTypeSeriesSingleSeason},
		{"/Saltmarrow/Saltmarrow EP07.mp4", models.MediaInfoMediaTypeSeriesSingleSeason},
		{"/[Grp] Saltmarrow Movie - Episode of Ash - 02 [1080p][3E33395B].mkv", models.MediaInfoMediaTypeMovieSingle},
		{"/[Grp] Saltmarrow Tide - 19.mkv", models.MediaInfoMediaTypeSeriesSingleSeason},
		{"/[Grp.org] Saltmarrow Tide [TV-1] - 07v2 END [1080p].mp4", models.MediaInfoMediaTypeSeriesSingleSeason},
		{"/[Grp] Saltmarrow - 1086 (AT-X 1280x720 x264 AAC).mp4", models.MediaInfoMediaTypeSeriesSingleSeason},
		{"/[Grp] Saltmarrow Movie - 02 [1080p].mkv", models.MediaInfoMediaTypeMovieSingle},
		{"/[Grp] Saltmarrow Tide - 2 [1080p].mkv", models.MediaInfoMediaTypeMovieSingle},
		{"/[Site] Anna Quill - 19 year-old (06.03.2021).mp4", models.MediaInfoMediaTypeMovieSingle},
		// No mark: an episode alone is still a film's leaked number.
		{"/Saltmarrow - 76 (1080p).mkv", models.MediaInfoMediaTypeMovieSingle},
	} {
		if got := (&Enricher{}).getMediaType(mkPathInfos(t, c.path)); got != c.want {
			t.Errorf("%q: getMediaType = %v, want %v", c.path, got, c.want)
		}
	}
}

// More than 100 titles with at most one year among them is no film
// collection.
func TestGetMediaType_LargeUndatedPack(t *testing.T) {
	pack := func(n int, year func(i int) int) []*TorrentInfo {
		var infos []*TorrentInfo
		for i := 0; i < n; i++ {
			infos = append(infos, mkMovieInfo(fmt.Sprintf("Lesson %d Low Tide", i), year(i), "/c/l.mp4"))
		}
		return infos
	}
	e := &Enricher{}
	for _, c := range []struct {
		name  string
		infos []*TorrentInfo
		want  models.MediaInfoMediaType
	}{
		{"101 titles, no year", pack(101, func(int) int { return 0 }), models.MediaInfoMediaTypeSeriesCompilation},
		{"101 titles, the root's year", pack(101, func(int) int { return 2020 }), models.MediaInfoMediaTypeSeriesCompilation},
		{"101 titles, two years", pack(101, func(i int) int { return 1990 + i%2 }), models.MediaInfoMediaTypeMovieMultiple},
		{"100 titles, no year", pack(100, func(int) int { return 0 }), models.MediaInfoMediaTypeMovieMultiple},
	} {
		if got := e.getMediaType(c.infos); got != c.want {
			t.Errorf("%s: getMediaType = %v, want %v", c.name, got, c.want)
		}
	}
}

// A collection of sub-series: the files named "<Show> NN" keep their
// title, the others take the root's "<Show> Complete Series", and the
// episodes still sit mostly under one title.
func TestGetMediaType_SubSeriesCollection(t *testing.T) {
	var paths []string
	for i := 1; i <= 3; i++ {
		paths = append(paths, fmt.Sprintf("/Saltmarrow Complete Series v2/Part 1/[Grp] Saltmarrow %02d [1080p].mkv", i))
		paths = append(paths, fmt.Sprintf("/Saltmarrow Complete Series v2/Part 2/[Grp] Low Tide %02d [1080p].mkv", i))
	}
	paths = append(paths, "/Saltmarrow Complete Series v2/Extras/Menu.mkv")
	infos := mkPathInfos(t, paths...)
	if infos[0].Title != "Saltmarrow" || infos[1].Title != "Saltmarrow Complete Series v2" {
		t.Fatalf("titles = %q, %q", infos[0].Title, infos[1].Title)
	}
	if got := (&Enricher{}).getMediaType(infos); got != models.MediaInfoMediaTypeSeriesSingleSeason {
		t.Fatalf("getMediaType = %v, want SeriesSingleSeason", got)
	}
	// An untitled file is no prefix of every title.
	lessons := []*TorrentInfo{mkInfo("", 0, 1, 0), mkInfo("Low Tide", 0, 2, 0),
		mkInfo("High Water", 0, 3, 0), mkInfo("Salt Flats", 0, 4, 0)}
	if got := (&Enricher{}).getMediaType(lessons); got != models.MediaInfoMediaTypeMovieMultiple {
		t.Fatalf("untitled + 3 titles: getMediaType = %v, want MovieMultiple", got)
	}
}

// A creditless ending numbered like a real episode of the pack loses
// its number; one with a number of its own keeps it.
func TestDropCreditlessOnEpisodes(t *testing.T) {
	infos := mkPathInfos(t,
		"/Saltmarrow.S01.1080p/Saltmarrow.S01E01.1080p.mkv",
		"/Saltmarrow.S01.1080p/Saltmarrow.S01E02.1080p.mkv",
		"/Saltmarrow.S01.1080p/Extras/[Grp] Saltmarrow - NCED 01 [1080p] [0719C366].mkv",
		"/Saltmarrow.S01.1080p/Extras/[Grp] Saltmarrow - NCED 05 [1080p] [F6B2282D].mkv",
	)
	dropCreditlessOnEpisodes(infos)
	var got []int
	for _, ti := range infos {
		got = append(got, ti.Episode)
	}
	if want := []int{1, 2, 0, 5}; !slices.Equal(got, want) {
		t.Fatalf("episodes = %v, want %v", got, want)
	}
}
