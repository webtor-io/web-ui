package job

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	pkgerrors "github.com/pkg/errors"
	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/metrics/metricstest"
)

func itemsOf(j *Job) []LogItem {
	j.lmux.Lock()
	defer j.lmux.Unlock()
	return append([]LogItem(nil), j.l...)
}

// The warm-up watchdog redraws the status line once a second. A redraw that
// changes nothing must not become a new log item (it would be published,
// logged and pushed to every observer per tick); a changed line, or the same
// line after another step, must.
func TestStatusUpdate_DropsIdenticalRedraw(t *testing.T) {
	j := New(context.Background(), "id", "q", nil, &NilStorage{}, true, nil)
	j.InProgress("warming up")
	j.StatusUpdate("waiting for peers · 60s")
	j.StatusUpdate("waiting for peers · 60s")
	j.StatusUpdate("waiting for peers · 60s")
	if got := itemsOf(j); len(got) != 2 {
		t.Fatalf("identical redraws must collapse: got %d items, want 2 (inprogress + one status)", len(got))
	}
	j.StatusUpdate("waiting for peers · 59s")
	if got := itemsOf(j); len(got) != 3 {
		t.Fatalf("changed line must be logged: got %d items, want 3", len(got))
	}
	j.InProgress("downloading")
	j.StatusUpdate("waiting for peers · 59s")
	got := itemsOf(j)
	if len(got) != 5 {
		t.Fatalf("same text under a new step must be logged again: got %d items, want 5", len(got))
	}
	if got[4].Tag != "downloading" {
		t.Fatalf("status must carry the current step tag, got %q", got[4].Tag)
	}
}

func TestStatusUpdate_LogsAtDebug(t *testing.T) {
	if levelMap[StatusUpdate] != log.DebugLevel {
		t.Fatalf("status redraws must stay out of prod (Info) logs, got %v", levelMap[StatusUpdate])
	}
	for _, lvl := range []LogItemLevel{Info, InProgress, Done, Error, Warn} {
		if levelMap[lvl] == log.DebugLevel {
			t.Fatalf("%s must remain visible in prod logs", lvl)
		}
	}
}

// recordingStorage counts Drop so the retirement decision is observable.
type recordingStorage struct {
	NilStorage
	drops int
}

func (s *recordingStorage) Drop(_ context.Context, _ string, _ string) error {
	s.drops++
	return nil
}

// TestRetireDropsAResultTheScriptRefusedToCache: the job queue is also a
// cache — a finished run's log is replayed to every later request with the
// same id, which for the stream job is ten minutes of viewers. A run that
// reached a correct page from an incomplete answer (OpenSubtitles never
// answered, so the page has no such tracks) must not be that cache's
// content: DoNotCache retires it the same way a failure is retired, grace
// period included.
func TestRetireDropsAResultTheScriptRefusedToCache(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		noCache bool
		want    int
	}{
		{name: "an ordinary success is kept", want: 0},
		{name: "a failure is dropped, as before", err: context.Canceled, want: 1},
		{name: "and so is a success the script refused", noCache: true, want: 1},
		{name: "both at once drops once", err: context.Canceled, noCache: true, want: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			storage := &recordingStorage{}
			jobs := newJobs("q", storage)
			j := New(context.Background(), "id", "q", nil, storage, true, nil)
			if c.noCache {
				if got := j.DoNotCache(); got != j {
					t.Error("DoNotCache must return the job so it can be called in an expression")
				}
			}
			jobs.jobs["id"] = j

			jobs.retire("id", j, c.err)
			if storage.drops != c.want {
				t.Errorf("Drop called %d times, want %d", storage.drops, c.want)
			}
			if _, ok := jobs.jobs["id"]; ok {
				t.Error("a retired job must leave the map either way")
			}
		})
	}
}

// A restart replaces the entry under the same id. The old run retiring
// afterwards must not drop the new run's storage or take it out of the map —
// the check predates this change and is easy to lose when the body moves.
func TestRetireLeavesAReplacementAlone(t *testing.T) {
	storage := &recordingStorage{}
	jobs := newJobs("q", storage)
	old := New(context.Background(), "id", "q", nil, storage, true, nil)
	replacement := New(context.Background(), "id", "q", nil, storage, true, nil)
	jobs.jobs["id"] = replacement

	jobs.retire("id", old.DoNotCache(), context.Canceled)
	if storage.drops != 0 {
		t.Errorf("Drop called %d times for a job that is no longer current", storage.drops)
	}
	if jobs.jobs["id"] != replacement {
		t.Error("the replacement must stay in the map")
	}
}

// replayStorage answers Sub with a stored log, the way Redis does for a job
// id that already ran on another replica.
type replayStorage struct {
	NilStorage
}

func (s *replayStorage) Sub(_ context.Context, _ string, _ string) (chan LogItem, error) {
	c := make(chan LogItem, 2)
	c <- LogItem{Level: Info, Message: "stored"}
	c <- LogItem{Level: Close}
	close(c)
	return c, nil
}

type panicScript struct{}

func (panicScript) Run(_ context.Context, _ *Job) error { panic("script exploded") }

// One counter increment per script execution, under the outcome the run
// actually had. The failure log line is written twice on purpose (Error and
// retire); the counter must not follow the logging.
func TestRun_ReportsOutcomeOnce(t *testing.T) {
	const q = "metrics-outcome-test"
	before := func(outcome string) float64 {
		return metricstest.Counter(t, "webui_jobs_total", map[string]string{"job": q, "outcome": outcome})
	}
	ok0, err0, rej0 := before(metrics.JobOK), before(metrics.JobError), before(metrics.JobRejected)

	run := func(r Runnable, storage Storage) {
		_ = New(context.Background(), "id", q, r, storage, true, nil).Run(context.Background())
	}
	run(NewScript(func(j *Job) error { return nil }), &NilStorage{})
	run(NewScript(func(j *Job) error { return errors.New("boom: detail") }), &NilStorage{})
	run(NewScript(func(j *Job) error { return errors.New("hash found in stoplist") }), &NilStorage{})
	// rest-api's 403 for the same refusal: the client keeps no body text.
	run(NewScript(func(j *Job) error {
		return pkgerrors.Wrap(fmt.Errorf("%w url=u", api.ErrForbidden), "failed to store resource by magnet")
	}), &NilStorage{})
	run(panicScript{}, &NilStorage{})

	if got := before(metrics.JobOK) - ok0; got != 1 {
		t.Fatalf("ok: got %v, want 1", got)
	}
	if got := before(metrics.JobError) - err0; got != 2 {
		t.Fatalf("error: got %v, want 2 (one failure, one panic)", got)
	}
	if got := before(metrics.JobRejected) - rej0; got != 2 {
		t.Fatalf("rejected: got %v, want 2", got)
	}
	if got := metricstest.Gauge(t, "webui_jobs_in_flight"); got != 0 {
		t.Fatalf("in-flight must return to 0, also after a panic: got %v", got)
	}

	// A replay from storage serves a stored result; the script never runs.
	j := New(context.Background(), "id", q, NewScript(func(j *Job) error {
		t.Fatal("script must not run when storage has a result")
		return nil
	}), &replayStorage{}, false, nil)
	_ = j.Run(context.Background())
	if got := before(metrics.JobOK) - ok0; got != 1 {
		t.Fatalf("replay must not be counted as a run: ok=%v", got)
	}
}

// A rendered item is the player with the stream URL in it, the site's
// api-key and the viewer's token included. The log keeps it without them;
// the item itself (storage, browser) is untouched.
func TestLogToLogger_RedactsCredentials(t *testing.T) {
	var buf bytes.Buffer
	out, lvl := log.StandardLogger().Out, log.GetLevel()
	log.SetOutput(&buf)
	log.SetLevel(log.InfoLevel)
	defer func() { log.SetOutput(out); log.SetLevel(lvl) }()

	u := "https://h.example/89f8ee4c/a.mp4?api-key=SECRET-KEY&token=SECRET-TOKEN"
	j := &Job{ID: "id", Queue: "download"}
	l := LogItem{Level: RenderTemplate, Body: `<script>var url = "` + u + `";</script>`, Location: u, Message: "failed: " + u}
	j.logToLogger(l)
	if got := buf.String(); strings.Contains(got, "SECRET") || !strings.Contains(got, `var url = \"https://h.example/89f8ee4c/a.mp4?api-key=<redacted>`) {
		t.Errorf("log line: %s", got)
	}
	if !strings.Contains(l.Body, "SECRET-KEY") {
		t.Error("the item itself must keep the URL whole")
	}
}

// A card (Custom) is rendered from what the job was asked, which can be the
// visitor's own input -- the dead-magnet card's retry form held the magnet,
// trackers and a private tracker's passkey included -- and a pattern cannot
// tell every shape it takes (a value escaped for a script is not one for an
// attribute). The log keeps the card's name, not its body; the item itself
// is untouched.
func TestLogToLogger_KeepsNoCardBody(t *testing.T) {
	var buf bytes.Buffer
	out, lvl := log.StandardLogger().Out, log.GetLevel()
	log.SetOutput(&buf)
	log.SetLevel(log.InfoLevel)
	defer func() { log.SetOutput(out); log.SetLevel(lvl) }()

	const input = "visitor-input-0123456789abcdef"
	j := &Job{ID: "id", Queue: "load"}
	l := LogItem{Level: Custom, Template: "load/errors/magnet", Body: `<script>var q = "` + input + `";</script><input value="` + input + `" />`}
	j.logToLogger(l)
	got := buf.String()
	if strings.Contains(got, input) {
		t.Errorf("the log keeps the card's body: %s", got)
	}
	if !strings.Contains(got, "Template=load/errors/magnet") {
		t.Errorf("the log lost the card's name: %s", got)
	}
	if !strings.Contains(l.Body, input) {
		t.Error("the item itself must keep its body")
	}
}

// failingStorage is the job store refusing writes, as dragonfly-ui did on
// 2026-10-03 (ERR Out of memory): Sub cannot create the job's list and Drop
// cannot clear it.
type failingStorage struct{ NilStorage }

func (s *failingStorage) Sub(_ context.Context, _ string, _ string) (chan LogItem, error) {
	return nil, errors.New("ERR Out of memory")
}

func (s *failingStorage) Drop(_ context.Context, _ string, _ string) error {
	return errors.New("ERR Out of memory")
}

// A run the store refuses never reaches the script, and must still count as
// a failed run: otherwise a store outage reads as fewer jobs, not failing
// ones, and WebUIJobFailures stays quiet while every job fails.
func TestRun_CountsARunTheStoreRefused(t *testing.T) {
	const q = "metrics-store-refused-test"
	errs := func() float64 {
		return metricstest.Counter(t, "webui_jobs_total", map[string]string{"job": q, "outcome": metrics.JobError})
	}
	e0, fly0 := errs(), metricstest.Gauge(t, "webui_jobs_in_flight")
	script := NewScript(func(j *Job) error {
		t.Fatal("script must not run when the store refused the job")
		return nil
	})
	for _, purge := range []bool{false, true} {
		if err := New(context.Background(), "id", q, script, &failingStorage{}, purge, nil).Run(context.Background()); err == nil {
			t.Fatalf("purge=%v: want the store's error", purge)
		}
	}
	if got := errs() - e0; got != 2 {
		t.Fatalf("error: got %v, want 2 (Sub refused, Drop refused)", got)
	}
	if got := metricstest.Gauge(t, "webui_jobs_in_flight"); got != fly0 {
		t.Fatalf("in-flight moved: %v -> %v", fly0, got)
	}
	// Watching a job that runs elsewhere is not a run.
	_ = New(context.Background(), "id", q, nil, &failingStorage{}, false, nil).Run(context.Background())
	if got := errs() - e0; got != 2 {
		t.Fatalf("an observer was counted as a run: %v", got)
	}
}

// rest-api refusing a private torrent (403 or 422 with a code) is a decision
// about this torrent, like the stoplist, not a failed run: counted as error it
// would raise WebUIJobFailures on the night private access is switched on.
// A check that did not answer (503) or hit its limit (429) is still a failure.
func TestPrivateRefusalIsRejected(t *testing.T) {
	for err, want := range map[error]string{
		&api.PrivateError{Status: 403, Code: "private_torrent"}:                                             metrics.JobRejected,
		pkgerrors.Wrap(&api.PrivateError{Status: 422, Code: "private_no_tracker"}, "failed to upload file"): metrics.JobRejected,
		&api.PrivateError{Status: 503, Code: "private_verify_unavailable"}:                                  metrics.JobError,
		&api.PrivateError{Status: 429, Code: "rate_limited"}:                                                metrics.JobError,
	} {
		if got := outcomeOf(err); got != want {
			t.Errorf("outcomeOf(%v) = %s, want %s", err, got, want)
		}
	}
}

// A card the script rendered in place of the red line (Shown) is counted by
// the error it carries (Р6), and Run returns that error for retire, but
// writes no red line under the card.
func TestRun_ShownErrorIsCountedWithoutARedLine(t *testing.T) {
	const q = "metrics-shown-test"
	count := func(outcome string) float64 {
		return metricstest.Counter(t, "webui_jobs_total", map[string]string{"job": q, "outcome": outcome})
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{&api.PrivateError{Status: 422, Code: "private_needs_account"}, metrics.JobRejected},
		{&api.PrivateError{Status: 503, Code: "store_outdated"}, metrics.JobError},
	} {
		before := count(c.want)
		j := New(context.Background(), "id", q, NewScript(func(j *Job) error {
			j.Fail()
			j.Custom("card", "")
			return Shown(c.err)
		}), &NilStorage{}, true, nil)
		if err := j.Run(context.Background()); !errors.Is(err, c.err) {
			t.Errorf("Run = %v, want %v for retire", err, c.err)
		}
		if got := count(c.want) - before; got != 1 {
			t.Errorf("%v: %s moved by %v, want 1", c.err, c.want, got)
		}
		for _, i := range itemsOf(j) {
			if i.Level == Error && i.Message != "" {
				t.Errorf("%v: a red line under the card: %+v", c.err, i)
			}
		}
	}
}

// Our link limiter and the probe's semaphore turn a visitor away; neither is
// a failure of ours, so WebUIJobFailures stays quiet on a burst (§13).
func TestLinkRateAndBusyAreRejected(t *testing.T) {
	for err, want := range map[error]string{
		&api.PrivateError{Status: 429, Code: "link_rate"}:                                                     metrics.JobRejected,
		pkgerrors.Wrap(&api.PrivateError{Status: 429, Code: "link_busy"}, "failed to store resource by link"): metrics.JobRejected,
		&api.PrivateError{Status: 429, Code: "rate_limited"}:                                                  metrics.JobError,
		&api.PrivateError{Status: 503, Code: "link_busy"}:                                                     metrics.JobError,
	} {
		if got := outcomeOf(err); got != want {
			t.Errorf("outcomeOf(%v) = %s, want %s", err, got, want)
		}
	}
}
