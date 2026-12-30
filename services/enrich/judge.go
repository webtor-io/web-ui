package enrich

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"

	"github.com/webtor-io/web-ui/models"
	aem "github.com/webtor-io/web-ui/models/ai_enrich"
	ac "github.com/webtor-io/web-ui/services/ai_client"
)

// The judge: a short AI call that says whether an entry the mappers found
// is the work in the file. Every match that is not sure (matchCase.sure)
// goes to it, and only "right" links the row. Numbers and what each answer
// does: docs/ai_enrichment.md, "The judge".

const (
	// maxJudgeCalls bounds the calls of one enrichment, all rounds of them,
	// judgeWorkers at a time: at the default 30 s timeout the worst resource
	// takes 4 minutes, inside judgeDeadline. The second looks (judgeAgain) are
	// not counted, they take what is left of that.
	maxJudgeCalls = 64
	judgeWorkers  = 8

	judgeMaxPlotLen     = 200 // characters
	judgeMaxOtherTitles = 30
	otherTitlesTimeout  = 5 * time.Second // the mapper's client waits longer
)

// digitsRe takes a frame size whole: "1920x1080" has no year.
var digitsRe = regexp.MustCompile(`[0-9]+(?:[xX×][0-9]+)?`)

// clipDateRe is a day, a month and a year, as the names of clips have them.
// No spaces: "DD5.1 2001" is no date.
var clipDateRe = regexp.MustCompile(`[0-9]{1,2}[._-][0-9]{1,2}[._-](?:19|20)[0-9]{2}`)

// judgeWait is how long Enrich waits for the judge and the pack analysis
// before it leaves them to the background, judgeDeadline how long the calls
// of one round may take in all. Vars for the tests.
var (
	judgeWait     = 3 * time.Second
	judgeDeadline = 5 * time.Minute
)

// verdictNames are the answers the judge may give, by the verdict stored.
var verdictNames = []string{aem.VerdictRight: "right", aem.VerdictWrong: "wrong", aem.VerdictUnsure: "unsure"}

// foundLink is a movie or series row and the entry found for it.
type foundLink struct {
	row  *models.VideoContent
	ct   models.ContentType
	path string // the row's file, a series' first episode
	md   *models.VideoMetadata
	sure bool // trustSure
	// apart: rule Y refused the entry. Only the judge's "right" links it.
	apart bool
	// write links the row. If it was replaced or purged since it was read,
	// nothing is linked.
	write func(ctx context.Context) error
}

// link writes a found link or leaves it to the judge (judgeLinks). A sure
// one is written at once, and so is any without an AI resolver; for a
// resource that may not go to the AI see unanswered. An entry the file's
// length refused (CheckDuration) is not linked again, however it was found.
func (s *Enricher) link(ctx context.Context, run *resourceRun, l foundLink) error {
	v, stored := run.verdicts()[l.key()]
	if v.Model == aem.ModelDuration {
		return l.apply(ctx, v.Verdict, true)
	}
	if l.sure || s.aiResolver == nil {
		return l.write(ctx)
	}
	// public asks rest-api, so it comes after the stored verdict: a refresh
	// with every verdict stored asks nobody, but for the length probe of a
	// weak link (write) and an earlier link (judgeLinks). A stored one past the cap is force's: it would only
	// be dropped there.
	if stored && (!run.force || len(run.asked)+len(run.doubtful) >= maxJudgeCalls) || !run.public() {
		return l.unanswered(ctx, run)
	}
	run.doubtful = append(run.doubtful, l)
	return nil
}

// judgedPath is the path a verdict is stored under and the judge asked about
// (but see asked): the end of an over-long one, for the file name is what is
// judged. Whoever makes the torrent chooses the names, and a path of a few
// thousand bytes does not fit the table's index.
func judgedPath(p string) string {
	if over := len(p) - aiResolveMaxFilenameLen; over > 0 {
		return strings.ToValidUTF8(p[over:], "") // the cut may split a letter
	}
	return p
}

// asked is the path the judge is told. For a disc's stream it is the disc's
// folder, if the entry's year is in the name: of
// "/<Film> 2018/BDMV/STREAM/00000.m2ts" the judge took the entry for the
// folder's and the file for another work. Of a folder without the year it
// believed any film of that title. The verdict stays under the file (key).
func (l foundLink) asked() string {
	if own, _ := streamDisc(l.path); own != "" && namesYear(l.path, l.md.Year) {
		return judgedPath(own)
	}
	return judgedPath(l.path)
}

// unanswered settles a link the judge was not asked about or gave no
// answer for. An earlier run's verdict decides, so that force with the
// provider down brings no refused entry back; without one the link is
// written, as without a judge, unless its year is another (apart).
func (l foundLink) unanswered(ctx context.Context, run *resourceRun) error {
	if v, ok := run.verdicts()[l.key()]; ok {
		return l.apply(ctx, v.Verdict, true)
	}
	if l.apart {
		return nil
	}
	return l.write(ctx)
}

func (l foundLink) key() aem.LinkKey {
	return aem.LinkKey{Path: judgedPath(l.path), VideoID: l.md.VideoID}
}

// apply does what the verdict says: "right" writes the link, "wrong" and
// "unsure" leave the row without metadata.
func (l foundLink) apply(ctx context.Context, v aem.Verdict, stored bool) error {
	log.WithFields(log.Fields{"verdict": verdictNames[v], "video_id": l.md.VideoID, "resource_id": l.row.ResourceID,
		"title": l.row.Title, "entry": l.md.Title, "stored": stored}).Info("ai_enrich: judged a link")
	if v != aem.VerdictRight {
		return nil
	}
	return l.write(ctx)
}

// earlierLink is the link a row had before this enrichment, id the one it has
// now. Nothing else remembers it: the rows are written anew. An apart one the
// search found just now.
type earlierLink struct {
	foundLink
	id     **uuid.UUID
	byYear bool // only the judge may keep it: nothing but the year speaks for it, or it is apart
}

// keepEarlier notes the link a row had, l, in case the row ends up without one
// (offerEarlier). vc is the row as it was searched. An entry is offered if its
// title, two words or more, is in the path and the rules of the search do not
// refuse it for the row; or if its year is in the path: the title may be a
// translation there, or without its subtitle.
//
// A file without film signs is not searched, so that the names of unmarked
// adult clips stay here: the judge does not see it either, nor for the year
// alone a name with no title to read or with that year in a date. The link of a file
// without signs stays if the file is titled as the entry, a readable title,
// and a film's goes to the length check. Numbers: docs/ai_enrichment.md.
func (r *resourceRun) keepEarlier(vc *models.VideoContent, l foundLink, id **uuid.UUID) {
	if l.md == nil || r.noSearch {
		return
	}
	in := func(where string) bool {
		words := func(s string) string { return " " + strings.Join(titleTokens(s), " ") + " " }
		return strings.Contains(words(where), words(l.md.Title))
	}
	c := newMatchCase(vc, l.md, "", l.ct, *borrowedKey(vc))
	c.key.borrowed = !c.namesQuery()
	l.sure = !hasFilmSigns(l.path)
	byYear := len(titleTokens(l.md.Title)) < 2 || !in(l.path) || precisionRule(c) != "" ||
		l.sure && (!c.namesQuery() || !readableMovieTitle(l.md.Title)) ||
		!in(path.Base(l.path)) && slices.ContainsFunc(extractPathTitles(vc), func(pt string) bool { return in(pt) && r.folders.rejects(l.path, pt, l.md) })
	if byYear && (l.sure || isGarbageTitle(vc.Title) || !hasYear(clipDateRe.ReplaceAllString(l.path, ""), l.md.Year)) {
		return
	}
	r.earlier = append(r.earlier, earlierLink{l, id, byYear})
}

// offerEarlier puts up the earlier and the apart links for the rows still
// without one, once the search, the judge and the pack analysis are through.
// An earlier link the judge has no call left for stays: the next enrichment
// would not find it either. An apart one is dropped, for it would.
// It returns the last error, and the other rows' links are written all the same.
func (s *Enricher) offerEarlier(db *pg.DB, run *resourceRun) (failed error) {
	defer logPanic("enrich: earlier links")
	ctx, cancel := context.WithTimeout(context.Background(), judgeDeadline)
	defer cancel()
	// The year's come last, not to take the calls of the others, and the apart
	// ones after them: past the cap those lose nothing.
	rank := func(l earlierLink) int {
		switch {
		case l.apart:
			return 2
		case l.byYear:
			return 1
		}
		return 0
	}
	slices.SortStableFunc(run.earlier, func(a, b earlierLink) int { return cmp.Compare(rank(a), rank(b)) })
	// A disc's row may have several (earlierOf), and the judge answers about all
	// at once: the first one is put up.
	offered := map[**uuid.UUID]bool{}
	for _, l := range run.earlier {
		if *l.id != nil || offered[l.id] || slices.Contains(run.asked, l.key()) {
			continue
		}
		v, stored := run.verdicts()[l.key()]
		// The year alone is no reason to keep it where the judge is never asked.
		if l.byYear && v.Verdict != aem.VerdictRight && (s.aiResolver == nil || !run.public()) {
			continue
		}
		offered[l.id] = true
		log.WithFields(log.Fields{"resource_id": l.row.ResourceID, "video_id": l.md.VideoID, "entry": l.md.Title, "apart": l.apart}).
			Info("enrich: nothing better found, offering the earlier link or a film of another year")
		full := len(run.asked)+len(run.doubtful) >= maxJudgeCalls
		switch {
		case l.apart && !full && (!stored || run.force):
			// The search upgrades another mapper's entry it takes. Here only the
			// first mapper is asked, TMDB, for its own entry too.
			if up := s.tryUpgrade(ctx, l.md, l.ct, 1); up != nil {
				*l.md = *up
			}
		case l.ct == models.ContentTypeMovie:
			// The entry is written with the link, and another file of the torrent
			// may have brought it up to date since it was read.
			if m, err := models.GetMovieMetadataByVideoID(ctx, db, l.md.VideoID); err == nil && m != nil {
				*l.md = *m.VideoMetadata
			}
		}
		offer := func() error { return s.link(ctx, run, l.foundLink) }
		if full {
			offer = func() error { return l.unanswered(ctx, run) }
		}
		if err := offer(); err != nil {
			failed = err
		}
	}
	return failed
}

// judgeLinks asks the judge about the run's doubtful links, then has a pack's
// films left without a link looked for by the pack analysis, which judges what
// it finds, and last offers the rows without a link the one they had or a
// film of another year. It returns once all are settled, judgeWait has passed or ctx is done; what is
// left goes on in the background, and so do the length probes after it
// (probeLinks). Wait waits for all of it.
func (s *Enricher) judgeLinks(ctx context.Context, db *pg.DB, hash string, run *resourceRun) {
	pack := run.pack != nil && len(run.unlinked()) > 0 && run.public()
	run.earlier = slices.DeleteFunc(run.earlier, func(l earlierLink) bool { return *l.id != nil })
	if pack || len(run.earlier) > 0 {
		// Both are read once, and the background may outlive the caller's context.
		run.verdicts()
		run.public()
	}
	if len(run.doubtful) == 0 && len(run.unprobed) == 0 && len(run.earlier) == 0 && !pack {
		return
	}
	done := make(chan struct{})
	s.background.Go(func() {
		defer s.probeLinks(hash, run)
		defer close(done)
		s.judgeRound(db, hash, run)
		if pack {
			if err := s.analysePack(db, hash, run); err != nil {
				log.WithError(err).WithField("resource_id", hash).Warn("ai_enrich: pack analysis failed")
			}
			s.judgeRound(db, hash, run)
		}
		if err := s.offerEarlier(db, run); err != nil {
			log.WithError(err).WithField("resource_id", hash).Warn("enrich: an earlier link was not written")
		}
		s.judgeRound(db, hash, run)
	})
	select {
	case <-done:
	case <-time.After(judgeWait):
	case <-ctx.Done():
	}
}

// judgeRound settles run.doubtful, as many of them as maxJudgeCalls leaves.
func (s *Enricher) judgeRound(db *pg.DB, hash string, run *resourceRun) {
	found := run.doubtful
	run.doubtful = nil
	if over := len(run.asked) + len(found) - maxJudgeCalls; over > 0 {
		log.WithFields(log.Fields{"hash": hash, "rows": over}).
			Warn("ai_enrich: too many links to judge, the rest wait for the next enrichment")
		found = found[:len(found)-over]
	}
	for _, l := range found {
		run.asked = append(run.asked, l.key())
	}
	// Not the caller's context: a web run's ends with its job.
	ctx, cancel := context.WithTimeout(context.Background(), judgeDeadline)
	defer cancel()
	// The second looks come after all the first ones: a link judgeDeadline
	// leaves without an answer is written, one without a second look or apart is not.
	var mu sync.Mutex
	type refused struct {
		foundLink
		first aem.Verdict
	}
	var again []refused
	err := eachLink(found, func(l foundLink) error {
		v, err := s.aiResolver.JudgeLink(ctx, l.asked(), cmp.Or(l.md.Kind, l.ct), l.md, nil)
		if err == nil && v != aem.VerdictRight && namesYear(l.path, l.md.Year) {
			mu.Lock()
			defer mu.Unlock()
			again = append(again, refused{l, v})
			return nil
		}
		return s.settle(ctx, db, run, l, v, err)
	})
	if err2 := eachLink(again, func(l refused) error {
		v, err := s.judgeAgain(ctx, l.foundLink, l.first)
		if _, stored := run.verdicts()[l.key()]; err != nil && !stored {
			return err // refused once, it is not written
		}
		return s.settle(ctx, db, run, l.foundLink, v, err)
	}); err == nil {
		err = err2
	}
	// The first error stands for all: a provider or a database that is
	// down fails every link the same way.
	if err != nil {
		log.WithError(err).WithField("hash", hash).Warn("ai_enrich: judging failed for some links")
	}
}

// eachLink runs judge for the links, judgeWorkers at a time.
func eachLink[L any](links []L, judge func(L) error) error {
	var g errgroup.Group
	g.SetLimit(judgeWorkers)
	for _, l := range links {
		g.Go(func() error {
			defer logPanic("ai_enrich: judge")
			return judge(l)
		})
	}
	return g.Wait()
}

// settle does what the judge's answer v says, or err, a failed call's. That
// stores no verdict, so a link without an earlier one is asked about again by
// the next enrichment.
func (s *Enricher) settle(ctx context.Context, db *pg.DB, run *resourceRun, l foundLink, v aem.Verdict, err error) error {
	// judgeDeadline is the calls': a link whose call it cut off is written, but for an apart one.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err != nil {
		if werr := l.unanswered(ctx, run); werr != nil {
			return werr
		}
		return err
	}
	stored, serr := aem.PutVerdict(ctx, db, l.row.ResourceID, l.key(), v, s.aiResolver.model)
	if serr == nil && !stored {
		return nil // the file's length refused the link meanwhile, or the resource is gone
	}
	if err := l.apply(ctx, v, false); err != nil {
		return err
	}
	return errors.Wrap(serr, "failed to store a verdict")
}

// judgeAgain asks about a refused link once more, now with the titles the
// entry has in other countries: the file may have one of those. A film's row is
// told as a film: a mini-series in one file is named as one, and was refused
// for being a series. With nothing new to tell the first answer stands.
func (s *Enricher) judgeAgain(ctx context.Context, l foundLink, first aem.Verdict) (aem.Verdict, error) {
	kind := cmp.Or(l.md.Kind, l.ct)
	told := kind
	if l.ct == models.ContentTypeMovie {
		told = l.ct
	}
	for _, m := range s.mappers {
		p, ok := m.(OtherTitlesProvider)
		if !ok {
			continue
		}
		tctx, cancel := context.WithTimeout(ctx, otherTitlesTimeout)
		titles, err := p.OtherTitles(tctx, l.md.VideoID, kind)
		cancel()
		if err != nil {
			return 0, errors.Wrap(err, "other titles")
		}
		if len(titles) > 0 || told != kind {
			return s.aiResolver.JudgeLink(ctx, l.asked(), told, l.md, titles)
		}
	}
	return first, nil
}

// namesYear tells whether the file's own name has the year: its folder's says
// nothing of an extra or of a film in a collection, and a year apart is often
// the next part of a franchise. A disc's stream has the name of its folder.
func namesYear(file string, year *int16) bool {
	if _, named := streamDisc(file); named != "" {
		file = named
	}
	return hasYear(path.Base(file), year)
}

func hasYear(s string, year *int16) bool {
	return year != nil && slices.Contains(digitsRe.FindAllString(s, -1), yearKey(year))
}

// logPanic is deferred by the background work: no gin above it, a panic
// there would take the process down.
func logPanic(what string) {
	if r := recover(); r != nil {
		log.WithField("stack", string(debug.Stack())).Errorf("%s panic: %v", what, r)
	}
}

// Wait returns when the background work of every Enrich and CheckDuration so
// far is done. A batch command calls it before it exits.
func (s *Enricher) Wait() { s.background.Wait() }

// JudgeLink asks whether md is the film in the file, or the series the
// episode belongs to. ct is what the entry is told to be, otherTitles are its
// titles in other countries, if they are to be told.
func (r *AIResolver) JudgeLink(ctx context.Context, filePath string, ct models.ContentType, md *models.VideoMetadata, otherTitles []string) (aem.Verdict, error) {
	kind := "film"
	if ct == models.ContentTypeSeries {
		kind = "series"
	}
	title := md.Title
	if md.OriginalTitle != "" && md.OriginalTitle != title {
		title += " / " + md.OriginalTitle
	}
	year := yearKey(md.Year)
	if year == "" {
		year = "no date"
	}
	plot := md.Plot
	if p := []rune(plot); len(p) > judgeMaxPlotLen {
		plot = string(p[:judgeMaxPlotLen])
	}
	if plot == "" {
		plot = "none"
	}
	others := ""
	if len(otherTitles) > 0 {
		others = "Other titles: " + strings.Join(otherTitles[:min(len(otherTitles), judgeMaxOtherTitles)], "; ") + "\n"
	}
	raw, err := r.call(ctx, judgeSystemPrompt,
		fmt.Sprintf("File: %s\nEntry: %s %s (%s)\n%sPlot: %s", lineBreaks.Replace(filePath), kind, title, year, others, plot),
		ac.Tool{
			Name:        "report",
			Description: "Report the verdict.",
			Properties:  map[string]any{"verdict": map[string]any{"type": "string", "enum": verdictNames[1:]}},
			Required:    []string{"verdict"},
		}, aiResolveMaxTokens, r.timeout)
	if err != nil {
		return 0, err
	}
	var answer struct {
		Verdict string `json:"verdict"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return 0, errors.Wrap(err, "ai_enrich: tool input json")
	}
	v := slices.Index(verdictNames, answer.Verdict)
	if v < 1 {
		return 0, errors.Errorf("ai_enrich: unknown verdict %q", answer.Verdict)
	}
	return aem.Verdict(v), nil
}

// judgeSystemPrompt is the prompt the numbers in the docs were measured
// with: a change of wording needs a new measurement.
const judgeSystemPrompt = `You check one link between a video file from a torrent and a film or series entry.

The link is right when the entry is the film in the file, or the series the episode belongs to. An extra or trailer linked to the very film it comes from is also right. It is wrong when the entry only shares a word or a number with the name, is another film of the same franchise, is a film while the file is an episode of a series (or the reverse), or carries the title of the folder or collection while the file is a different work. Titles can be translations or transliterations of each other. Years may differ by one.

Answer by calling report once: "right", "wrong", or "unsure" when the names do not let you tell.`
