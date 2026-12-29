package enrich

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/webtor-io/web-ui/models"
	ptn "github.com/webtor-io/web-ui/services/parse_torrent_name"
)

// sectionFolders indexes one resource's movies for the section-folder
// rule of mapMetadata. Once a movie's own title misses, every folder
// title on its path is tried as a search key and the first hit is taken.
// Measured on prod 2026-12-21 (a 1/16 sample of resources, 240 groups
// labelled by two independent judges, agreeing on 222 of 222): 50% of
// all movie links came through a folder title and ~82% of those were
// wrong, ~400k links DB-wide. The typical wrong one is a section folder
// over many differently named works, "/Evening Talks/Saltmarrow/<83
// distinct talks>.mp4", where "Saltmarrow" happens to title an unrelated
// film. The typical right one is the film's own release folder, which
// carries its year: "/The Harbour Clerk (2010) (1080p BluRay x265)/
// Featurettes/…". Refusing a folder match when the folder holds >= 3
// distinct readable titles and carries no year within ±1 of the match's
// removes ~67% of the wrong folder links and ~2% of the right ones.
// The sample counted the titles linked through the folder; this index
// counts every readable movie under it, so it refuses at least as often.
//
// Each entry is a movie's path and its lowercased title, kept only for a
// movie whose title is readable (readableMovieTitle) and that has no
// episode or season.
type sectionFolders []struct{ path, title string }

func newSectionFolders(movies []*models.Movie) sectionFolders {
	var sf sectionFolders
	for _, m := range movies {
		if m.Path == nil || m.Metadata["episode"] != nil || m.Metadata["season"] != nil || !readableMovieTitle(m.Title) {
			continue
		}
		sf = append(sf, struct{ path, title string }{*m.Path, strings.ToLower(strings.TrimSpace(m.Title))})
	}
	return sf
}

// rejects reports whether md, found by the path title pt of the movie at
// moviePath, is a section folder's match. The folder is the first one
// from the root whose parsed title is pt; a pt no folder carries (the
// file's own name) is never refused. The works under the folder are the
// indexed movies below it at a segment boundary, so "/Saltmarrow" does
// not hold "/Saltmarrowfen/…".
func (sf sectionFolders) rejects(moviePath, pt string, md *models.VideoMetadata) bool {
	parts := strings.Split(moviePath, "/")
	for i, part := range parts[:len(parts)-1] { // the last part is the file
		if part == "" {
			continue
		}
		ti, err := ptn.Parse(&ptn.TorrentInfo{}, part)
		if err != nil || ti.Title != pt && discTitle(ti.Title) != pt {
			continue
		}
		folder := strings.Join(parts[:i+1], "/") + "/"
		titles := map[string]bool{}
		for _, m := range sf {
			if strings.HasPrefix(m.path, folder) {
				titles[m.title] = true
			}
		}
		return rejectFolderMatch(len(titles), ti.Year, md.Year)
	}
	return false
}

// rejectFolderMatch is the decision: a folder over >= 3 distinct readable
// titles is a section, not a work, unless its own year (0 when it has
// none) is within ±1 of the match's (nil counts as no match). Two titles
// are still a film with its bonus or a two-part release.
func rejectFolderMatch(distinctTitles, folderYear int, matchYear *int16) bool {
	if distinctTitles < 3 {
		return false
	}
	if folderYear == 0 || matchYear == nil {
		return true
	}
	d := int(*matchYear) - folderYear
	return d < -1 || d > 1
}

// Letters and digits of any script: Go's \w is ASCII-only, so the
// measured [^\W_]+ is spelled out to keep "Медленный маяк" two words.
var readableWordRe = regexp.MustCompile(`[\p{L}\p{N}]+`)

// nonTitleWords is the measured list of file, disc, release and part
// vocabulary; its short entries and video_ts never survive the
// tokeniser and the length cut and are kept so the list stays the one
// measured.
var nonTitleWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`m2ts mts vob ifo bup mkv mp4 avi mov wmv ts bdmv stream video_ts vts
		disc disk cd dvd part pt sample trailer extra extras featurette featurettes bonus menu title
		track chapter episode ep series season seria serie sezon chast film movie bd rip web dl hdtv
		bdrip webrip x264 x265 h264 h265 hevc 1080p 720p 2160p 480p`) {
		m[w] = true
	}
	return m
}()

// readableMovieTitle reports whether a title names a work: two or more
// words of 3+ letters or digits with a letter in them, not counting
// nonTitleWords. "Salt Marsh Mapping" is readable; "Disc 1",
// "VTS_01_1", "DSC 0042" and "x265 1080p" are not.
func readableMovieTitle(title string) bool {
	n := 0
	for _, w := range readableWordRe.FindAllString(strings.ToLower(title), -1) {
		if utf8.RuneCountInString(w) >= 3 && strings.IndexFunc(w, unicode.IsLetter) >= 0 && !nonTitleWords[w] {
			n++
		}
	}
	return n >= 2
}
