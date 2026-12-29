package enrich

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/models"
	aem "github.com/webtor-io/web-ui/models/ai_enrich"
	ac "github.com/webtor-io/web-ui/services/ai_client"
)

// The pack analysis: one AI call reads the whole file list of a pack of
// films, where a folder has the collection's name and a file a number, and
// names the films. They are search titles and nothing more: the entries come
// from the mappers and pass the judge. Numbers: docs/ai_enrichment.md, "A
// pack as a whole".

const (
	// maxPackFiles and maxPackList (bytes) bound the list shown: whoever
	// makes the torrent chooses the names.
	maxPackFiles = 300
	maxPackList  = 60_000

	// A line of the answer per film, and all of them in one call.
	packMaxTokens = 16_000
	packTimeout   = 2 * time.Minute

	// packDeadline bounds the call and the searches, the judge's rounds
	// between them included. Those have their own (judgeDeadline) too: a
	// judge's call cut off here would write its link unchecked.
	packDeadline = 5 * time.Minute
)

// filmPack returns the paths of a pack's files when at least 30% of them look
// like a film's, nil when fewer do. A disc without a film sign is left out, its
// name does not go to the AI (mapMetadata).
func filmPack(infos []*TorrentInfo) []string {
	infos = slices.DeleteFunc(slices.Clone(infos), func(ti *TorrentInfo) bool {
		_, disc := discFolder(ti.PathStr)
		return disc && !hasFilmSigns(ti.PathStr)
	})
	files, signs := make([]string, len(infos)), 0
	for i, ti := range infos {
		files[i] = ti.PathStr
		// Not past the 30%: it parses the whole path.
		if 10*signs < 3*len(files) && hasFilmSigns(ti.PathStr) {
			signs++
		}
	}
	if signs == 0 || 10*signs < 3*len(files) {
		return nil
	}
	return files
}

// analysePack searches for the pack's films without a link by the titles the
// AI read out of the file list, one title of each film a round. The judge
// answers between the rounds, so a film whose entry it refused goes on to its
// next title. What the last round finds is left to it (run.doubtful).
func (s *Enricher) analysePack(db *pg.DB, hash string, run *resourceRun) error {
	defer logPanic("ai_enrich: pack analysis")
	left := run.unlinked()
	if len(left) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), packDeadline)
	defer cancel()
	works, stored, err := s.packWorks(ctx, db, hash, run)
	if err != nil {
		return err
	}
	found := map[*models.Movie]bool{}
	for i := range 3 { // packTitles gives no more
		s.judgeRound(db, hash, run) // of the round before
		for _, m := range run.unlinked() {
			if ctx.Err() != nil {
				break // every search would fail; the next enrichment has the answer stored
			}
			titles := packTitles(works, *m.Path)
			if i >= len(titles) {
				continue
			}
			md := s.runCandidates(ctx, m.VideoContent, m.GetContentType(), run.force, titles[i:i+1])
			if md == nil {
				continue
			}
			l := s.movieLink(db, run, m, *m.Path, md, trustWeak)
			if slices.Contains(run.asked, l.key()) {
				continue // refused in this run; link knows the stored verdicts
			}
			found[m] = true
			if err := s.link(ctx, run, l); err != nil {
				return err
			}
		}
	}
	films := 0
	for _, w := range works {
		if w.Type == aem.WorkMovie {
			films++
		}
	}
	_, shown := packList(run.pack)
	log.WithFields(log.Fields{"resource_id": hash, "shown": shown, "files": len(run.pack), "films": films,
		"tv": len(works) - films, "rows": len(left), "found": len(found), "stored": stored}).Info("ai_enrich: analysed a pack")
	return nil
}

// packWorks returns the works of a pack and whether they are a stored answer,
// which is used without a call. Force asks again and falls back to it.
func (s *Enricher) packWorks(ctx context.Context, db *pg.DB, hash string, run *resourceRun) (works []aem.Work, stored bool, err error) {
	works, err = aem.GetPack(ctx, db, hash)
	if err != nil {
		return nil, false, errors.Wrap(err, "failed to read the stored answer")
	}
	if works != nil && !run.force {
		return works, true, nil
	}
	answer, err := s.aiResolver.AnalysePack(ctx, run.pack)
	if err != nil {
		if works == nil {
			return nil, false, err
		}
		log.WithError(err).WithField("resource_id", hash).Warn("ai_enrich: pack analysis failed, using the stored answer")
		return works, true, nil
	}
	ok, err := aem.PutPack(ctx, db, hash, answer, s.aiResolver.model)
	if err != nil {
		return nil, false, errors.Wrap(err, "failed to store the answer")
	}
	if !ok {
		return nil, false, nil // the resource is gone
	}
	return answer, false, nil
}

// packTitles are the titles to search a file by: those of the film it is in,
// none for a file of a series or of no work.
func packTitles(works []aem.Work, filePath string) []TitleCandidate {
	for _, w := range works {
		if w.Type != aem.WorkMovie || !slices.Contains(w.Files, filePath) {
			continue
		}
		year := w.Year
		if w.YearFrom != "name" && w.YearFrom != "knowledge" {
			year = nil
		}
		var titles []TitleCandidate
		for _, t := range []string{w.NameInFiles, w.OriginalTitle, w.Title} {
			if t = strings.TrimSpace(t); t != "" {
				titles = append(titles, TitleCandidate{Title: t, Year: year})
			}
		}
		return dedupeCandidates(titles, "", nil)
	}
	return nil
}

// lineBreaks keeps a line break in a file name from passing for a line of a
// prompt.
var lineBreaks = strings.NewReplacer("\n", " ", "\r", " ")

// packList is the list the AI reads, the files numbered from 1 under their
// folders, and how many of them it shows.
func packList(files []string) (list string, shown int) {
	var lines []string
	folder, size := "", 0
	for i, f := range files {
		dir, name := path.Split(strings.TrimLeft(lineBreaks.Replace(f), "/"))
		line := fmt.Sprintf("  %d. %s", i+1, name)
		if i == 0 || dir != folder {
			line = cmp.Or(dir, "(root)/") + "\n" + line
		}
		if size += len(line) + 1; i == maxPackFiles || size > maxPackList {
			break
		}
		folder, lines = dir, append(lines, line)
	}
	shown = len(lines)
	if shown < len(files) {
		lines = append(lines, fmt.Sprintf("(%d more files in the same folders are not shown)", len(files)-shown))
	}
	return strings.Join(lines, "\n"), shown
}

// AnalysePack asks which films and series the files of a pack are.
func (r *AIResolver) AnalysePack(ctx context.Context, files []string) ([]aem.Work, error) {
	list, shown := packList(files)
	raw, err := r.call(ctx, packSystemPrompt, "Torrent files:\n"+list, packTool, packMaxTokens, packTimeout)
	if err != nil {
		return nil, err
	}
	var answer struct {
		Works []struct {
			aem.Work
			Files any  `json:"files"` // numbers, not Work's paths
			Year  *int `json:"year"`
		} `json:"works"`
		Skip any `json:"skip"`
	}
	// A field of another type costs itself alone: Unmarshal reads the rest.
	var mistyped *json.UnmarshalTypeError
	if err := json.Unmarshal(raw, &answer); err != nil && !errors.As(err, &mistyped) {
		return nil, errors.Wrap(err, "ai_enrich: tool input json")
	}
	if answer.Works == nil {
		return nil, errors.New("ai_enrich: no works in the answer")
	}
	// A file is in one work: the first to name it, and none if skipped.
	left := slices.Clone(files[:shown])
	takeFiles(answer.Skip, left)
	works := []aem.Work{}
	for _, w := range answer.Works {
		w.Work.Files, w.Work.Year = takeFiles(w.Files, left), saneYear(w.Year)
		if len(w.Work.Files) > 0 {
			works = append(works, w.Work)
		}
	}
	return works, nil
}

// takeFiles takes the files of the given numbers ("1-3,7", or a list of such)
// out of left, where it leaves "". What is no number is passed over.
func takeFiles(numbers any, left []string) (out []string) {
	for _, part := range strings.FieldsFunc(fmt.Sprint(numbers), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",[]", r)
	}) {
		first, last, ok := strings.Cut(part, "-")
		if !ok {
			last = first
		}
		from, err := strconv.Atoi(first)
		to, err2 := strconv.Atoi(last)
		if err != nil || err2 != nil {
			continue
		}
		for i := max(from, 1) - 1; i < min(to, len(left)); i++ {
			if left[i] != "" {
				out, left[i] = append(out, left[i]), ""
			}
		}
	}
	return out
}

// packTool is the tool the numbers in the docs were measured with, its
// properties in that order.
var packTool = ac.Tool{
	Name:        "report_works",
	Description: "Report the works found in the torrent and the files of each.",
	Properties: json.RawMessage(`{
		"works": {"type": "array", "items": {"type": "object", "properties": {
			"files": {"type": "string", "description": "File numbers of this work, e.g. \"1-3,7\""},
			"type": {"type": "string", "enum": ["movie", "tv"]},
			"name_in_files": {"type": "string", "description": "The work's name as the file or folder names write it, without release tags"},
			"title": {"type": "string", "description": "Title as TMDB lists it (English or original)"},
			"original_title": {"type": ["string", "null"]},
			"year": {"type": ["integer", "null"]},
			"year_from": {"type": "string", "enum": ["name", "knowledge", "none"]},
			"seasons": {"type": ["array", "null"], "items": {"type": "integer"}},
			"sure": {"type": "boolean"}},
			"required": ["files", "type", "name_in_files", "title", "year", "year_from", "sure"]}},
		"skip": {"type": "string", "description": "File numbers that are not a film or series episode, or that you cannot identify"}}`),
	Required: []string{"works", "skip"},
}

// packSystemPrompt is the measured prompt, as judgeSystemPrompt is.
const packSystemPrompt = `You identify the films and TV series in one torrent's video files, so that each file can be linked to its entry in TMDB.

The user message lists the torrent's video files, numbered and grouped by folder. Decide for each file which work it is: one film, or episodes of one TV series. Report each distinct work once, with the numbers of its files.

How to read the names:
- A collection, franchise, filmography or anthology folder ("Collection", "Trilogy", "Filmography", a director's or actor's name, "1-5") holds several different films. Give each file its own film, never the collection's name.
- The file's own title and year come first. A folder name is context, not the title of the files inside, unless the folder is plainly one film split into parts (CD1/CD2, part 1/2).
- name_in_files: the work's name exactly as the files or folders write it, without release tags (quality, group, codec, language, numbering). This is the name that will be searched.
- title: the title as TMDB lists it, in English or the original language. Translate or expand a name only when you are certain of the official title; otherwise repeat name_in_files. original_title: the title in the original language, only when you know it.
- Year: the release year written in the name (year_from "name"). Give a year from your own knowledge only when you are certain which film it is (year_from "knowledge"). Otherwise null and year_from "none".
- Episodes (S01E02, 1x02, "серия", "Episode 5", "Ep.") are type tv: give the series title and its season numbers, not a film of the same franchise.
- Extras, featurettes, trailers, samples, making-of, deleted scenes, bonus discs, menus, music videos, concerts, stand-up recordings, sport events, adult content and anything you cannot identify go to skip.

Precision matters more than coverage. A file left in skip is looked up later by other means; a file linked to the wrong work shows users the wrong film. If you are unsure which work a file is, put it in skip or mark the work sure=false.

Answer by calling report_works once. Every listed file number goes either into exactly one work or into skip.
`
