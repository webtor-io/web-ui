package enrich

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"slices"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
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
	// maxJudgeCalls bounds the calls of one enrichment, judgeWorkers of them
	// at a time: at the default 30 s timeout the worst resource takes 4
	// minutes, inside judgeDeadline.
	maxJudgeCalls = 64
	judgeWorkers  = 8
	judgeDeadline = 5 * time.Minute

	judgeMaxPlotLen = 200 // characters
)

// judgeWait is how long Enrich waits for the judge before it leaves it to
// the background. A var for the tests.
var judgeWait = 3 * time.Second

// verdictNames are the answers the judge may give, by the verdict stored.
var verdictNames = []string{aem.VerdictRight: "right", aem.VerdictWrong: "wrong", aem.VerdictUnsure: "unsure"}

// foundLink is a movie or series row and the entry found for it.
type foundLink struct {
	row  *models.VideoContent
	ct   models.ContentType
	path string // the row's file, a series' first episode
	md   *models.VideoMetadata
	sure bool // see mapMetadata
	// write links the row. A row replaced or purged since it was read is
	// gone by its id, and then nothing is linked.
	write func(ctx context.Context) error
}

// link writes a found link or leaves it to the judge (judgeLinks). A sure
// one is written at once, and so is any where the judge cannot be asked: no
// AI resolver, or a resource that may not go to the AI.
func (s *Enricher) link(ctx context.Context, run *resourceRun, l foundLink) error {
	if l.sure || s.aiResolver == nil {
		return l.write(ctx)
	}
	// Before aiAllowed, which asks rest-api: a refresh with every verdict
	// stored asks nobody.
	if v, ok := run.verdicts()[l.key()]; ok {
		return l.apply(ctx, v, true)
	}
	if !run.aiAllowed() {
		return l.write(ctx)
	}
	run.doubtful = append(run.doubtful, l)
	return nil
}

func (l foundLink) key() aem.LinkKey { return aem.LinkKey{Path: l.path, VideoID: l.md.VideoID} }

// apply does what the verdict says: "right" writes the link, "wrong" and
// "unsure" leave the row without metadata.
func (l foundLink) apply(ctx context.Context, v aem.Verdict, stored bool) error {
	log.WithFields(log.Fields{"verdict": verdictNames[v], "video_id": l.md.VideoID, "resource_id": l.row.ResourceID,
		"title": l.row.Title, "stored": stored}).Info("ai_enrich: judged a link")
	if v != aem.VerdictRight {
		return nil
	}
	return l.write(ctx)
}

// judgeLinks asks the judge about the run's doubtful links. It returns once
// all are settled, judgeWait has passed or ctx is done; what is left goes on
// in the background, and Wait waits for it.
func (s *Enricher) judgeLinks(ctx context.Context, db *pg.DB, hash string, run *resourceRun) {
	found := run.doubtful
	if len(found) == 0 {
		return
	}
	if over := len(found) - maxJudgeCalls; over > 0 {
		log.WithFields(log.Fields{"hash": hash, "rows": over}).
			Warn("ai_enrich: too many links to judge, the rest wait for the next enrichment")
		found = found[:maxJudgeCalls]
	}
	done := make(chan struct{})
	s.background.Go(func() {
		defer close(done)
		// Not the caller's context: a web run's ends with its job.
		ctx, cancel := context.WithTimeout(context.Background(), judgeDeadline)
		defer cancel()
		var g errgroup.Group
		g.SetLimit(judgeWorkers)
		for _, l := range found {
			g.Go(func() error { return s.judgeLink(ctx, db, l) })
		}
		// The first error stands for all: a provider that is down fails
		// every call the same way.
		if err := g.Wait(); err != nil {
			log.WithError(err).WithField("hash", hash).Warn("ai_enrich: judging failed, unjudged links are written as found")
		}
	})
	select {
	case <-done:
	case <-time.After(judgeWait):
	case <-ctx.Done():
	}
}

// judgeLink judges one link. A failed call writes it, as without a judge,
// and stores no verdict, so the next enrichment asks again.
func (s *Enricher) judgeLink(ctx context.Context, db *pg.DB, l foundLink) error {
	// No gin above: a panic here would take the process down.
	defer func() {
		if r := recover(); r != nil {
			log.WithField("stack", string(debug.Stack())).Errorf("ai_enrich: judge panic: %v", r)
		}
	}()
	v, err := s.aiResolver.JudgeLink(ctx, l.path, l.ct, l.md)
	if err != nil {
		if werr := l.write(ctx); werr != nil {
			return werr
		}
		return err
	}
	serr := aem.PutVerdict(ctx, db, l.row.ResourceID, l.key(), v, s.aiResolver.model)
	if err := l.apply(ctx, v, false); err != nil {
		return err
	}
	return errors.Wrap(serr, "failed to store a verdict")
}

// Wait returns when the links left to the judge by every Enrich so far are
// settled. A batch command calls it before it exits.
func (s *Enricher) Wait() { s.background.Wait() }

// JudgeLink asks whether md is the film in the file, or the series the
// episode belongs to.
func (r *AIResolver) JudgeLink(ctx context.Context, filePath string, ct models.ContentType, md *models.VideoMetadata) (aem.Verdict, error) {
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
	raw, err := r.call(ctx, judgeSystemPrompt,
		fmt.Sprintf("File: %s\nEntry: %s %s (%s)\nPlot: %s", filePath, kind, title, year, plot),
		ac.Tool{
			Name:        "report",
			Description: "Report the verdict.",
			Properties:  map[string]any{"verdict": map[string]any{"type": "string", "enum": verdictNames[1:]}},
			Required:    []string{"verdict"},
		})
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
