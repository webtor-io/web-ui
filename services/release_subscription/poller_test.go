package release_subscription

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/notification"
	"github.com/webtor-io/web-ui/services/stremio"
)

// --- fakes ---

type fakeStore struct {
	due      []models.ReleaseSubscription
	episodes []models.EpisodeMetadata
	pending  []models.ReleaseSubscriptionHit

	inserted       []models.ReleaseSubscriptionHit
	insertBaseline bool
	insertErr      error
	episodesErr    error
	notifiedHashes []string
	checkedState   string
	checkedNext    time.Time
	markedNotified bool
	markedRule     int16
	lang           string
}

func (s *fakeStore) ListDue(context.Context, time.Time, int) ([]models.ReleaseSubscription, error) {
	return s.due, nil
}

func (s *fakeStore) ListOpenSeasons(context.Context) ([]models.ReleaseSubscription, error) {
	return s.due, nil
}

func (s *fakeStore) InsertHits(_ context.Context, hits []models.ReleaseSubscriptionHit, baseline bool) (int, error) {
	if s.insertErr != nil {
		return 0, s.insertErr
	}
	s.inserted = append(s.inserted, hits...)
	s.insertBaseline = baseline
	return len(hits), nil
}

func (s *fakeStore) ListPendingHits(context.Context, uuid.UUID) ([]models.ReleaseSubscriptionHit, error) {
	return s.pending, nil
}

func (s *fakeStore) MarkHitsNotified(_ context.Context, _ uuid.UUID, infohashes []string) error {
	s.notifiedHashes = append(s.notifiedHashes, infohashes...)
	return nil
}

func (s *fakeStore) MarkLangRule(_ context.Context, _ uuid.UUID, rule int16) error {
	s.markedRule = rule
	return nil
}

func (s *fakeStore) MarkChecked(_ context.Context, _ uuid.UUID, state string, next time.Time) error {
	s.checkedState = state
	s.checkedNext = next
	return nil
}

func (s *fakeStore) MarkNotified(context.Context, uuid.UUID) error {
	s.markedNotified = true
	return nil
}

func (s *fakeStore) SeasonEpisodes(context.Context, string, int16) ([]models.EpisodeMetadata, error) {
	return s.episodes, s.episodesErr
}

func (s *fakeStore) AccountLang(context.Context, uuid.UUID) string { return s.lang }

type fakeSearch struct {
	byContentID  map[string][]stremio.StreamItem
	asked        []string
	err          error
	errByContent map[string]error
}

func (s *fakeSearch) Search(_ context.Context, _ *auth.User, _, contentID string) ([]stremio.StreamItem, error) {
	s.asked = append(s.asked, contentID)
	if s.err != nil {
		return nil, s.err
	}
	if err := s.errByContent[contentID]; err != nil {
		return nil, err
	}
	return s.byContentID[contentID], nil
}

type fakeMailer struct {
	updates  [][]notification.ReleaseView
	offs     []bool
	failWith error
}

func (m *fakeMailer) SendSubscriptionUpdate(_ string, _ uuid.UUID, _ notification.SubscriptionView, releases []notification.ReleaseView) error {
	if m.failWith != nil {
		return m.failWith
	}
	m.updates = append(m.updates, releases)
	return nil
}

func (m *fakeMailer) SendSubscriptionOff(_ string, _ uuid.UUID, _ notification.SubscriptionView, completed bool) error {
	m.offs = append(m.offs, completed)
	return nil
}

type fakeTier struct{ free bool }

func (t fakeTier) IsFree(string, *string) bool { return t.free }

type fakeAiring struct {
	airing bool
	err    error
	// seasons, when set, answers the season-grained check per season number.
	seasons map[int]bool
}

func (a fakeAiring) IsAiringSeriesChecked(context.Context, string) (bool, error) {
	return a.airing, a.err
}

func (a fakeAiring) IsAiringSeasonChecked(_ context.Context, _ string, season int) (bool, error) {
	if a.err != nil {
		return false, a.err
	}
	if a.seasons != nil {
		return a.seasons[season], nil
	}
	return a.airing, nil
}

// --- helpers ---

func testConfig() PollConfig {
	return PollConfig{
		Batch:          100,
		Concurrency:    1,
		MaxEpisodes:    3,
		NotifyInterval: 12 * time.Hour,
		IntervalHot:    3 * time.Hour,
		IntervalPaid:   6 * time.Hour,
		IntervalFree:   12 * time.Hour,
		IntervalMax:    24 * time.Hour,
		HotWindow:      72 * time.Hour,
		Domain:         "https://webtor.io",
		Secret:         "test-secret",
	}
}

func seasonSub() *models.ReleaseSubscription {
	season := int16(3)
	title := "The Kettles"
	return &models.ReleaseSubscription{
		ID:        uuid.NewV4(),
		UserID:    uuid.NewV4(),
		Kind:      models.ReleaseSubscriptionKindSeason,
		VideoID:   "tt9000001",
		Season:    &season,
		Title:     &title,
		Lang:      "en",
		Enabled:   true,
		State:     models.ReleaseSubscriptionStateActive,
		CreatedAt: time.Now().Add(-24 * time.Hour),
		User:      &models.User{Email: "viewer@example.com"},
	}
}

func episode(n int16, airedAgo time.Duration) models.EpisodeMetadata {
	at := time.Now().Add(-airedAgo)
	return models.EpisodeMetadata{VideoID: "tt9000001", Season: 3, Episode: n, AirDate: &at}
}

func futureEpisode(n int16, in time.Duration) models.EpisodeMetadata {
	at := time.Now().Add(in)
	return models.EpisodeMetadata{VideoID: "tt9000001", Season: 3, Episode: n, AirDate: &at}
}

// --- tests ---

// TestQueriesSeason pins what a season poll actually asks for: the newest
// aired episodes, capped, newest first. Asking for every episode of a long
// season would multiply one subscription into a dozen outbound requests per
// source, and the old episodes are precisely where nothing new appears.
func TestQueriesSeason(t *testing.T) {
	p := NewPoller(&fakeStore{}, &fakeSearch{}, &fakeMailer{}, fakeTier{}, fakeAiring{}, testConfig())
	sub := seasonSub()

	episodes := []models.EpisodeMetadata{
		episode(1, 28*24*time.Hour),
		episode(2, 21*24*time.Hour),
		episode(3, 14*24*time.Hour),
		episode(4, 7*24*time.Hour),
		futureEpisode(5, 24*time.Hour),
	}

	qs := p.queries(sub, episodes)
	if len(qs) != 3 {
		t.Fatalf("queries: got %d, want 3 (MaxEpisodes)", len(qs))
	}
	want := []string{"tt9000001:3:4", "tt9000001:3:3", "tt9000001:3:2"}
	for i, q := range qs {
		if q.contentID != want[i] {
			t.Errorf("query %d: got %q, want %q", i, q.contentID, want[i])
		}
		if q.contentType != "series" {
			t.Errorf("query %d: content type %q, want series", i, q.contentType)
		}
	}
}

// TestQueriesSeasonWithoutAirDates covers a season the mappers know nothing
// about. Asking nothing would make the subscription permanently silent; the
// first episode is the one query certain to be answerable, and it is what
// brings back the season packs.
func TestQueriesSeasonWithoutAirDates(t *testing.T) {
	p := NewPoller(&fakeStore{}, &fakeSearch{}, &fakeMailer{}, fakeTier{}, fakeAiring{}, testConfig())
	qs := p.queries(seasonSub(), nil)
	if len(qs) != 1 || qs[0].contentID != "tt9000001:3:1" {
		t.Fatalf("queries: got %+v, want a single tt9000001:3:1", qs)
	}
}

func TestQueriesMovie(t *testing.T) {
	p := NewPoller(&fakeStore{}, &fakeSearch{}, &fakeMailer{}, fakeTier{}, fakeAiring{}, testConfig())
	sub := &models.ReleaseSubscription{Kind: models.ReleaseSubscriptionKindMovie, VideoID: "tt9000002"}
	qs := p.queries(sub, nil)
	if len(qs) != 1 || qs[0].contentType != "movie" || qs[0].contentID != "tt9000002" {
		t.Fatalf("queries: got %+v, want a single movie query", qs)
	}
}

// TestBaselineDoesNotMail is the guard against the worst first impression
// the feature could make: subscribing to a season halfway through and being
// mailed its entire back catalogue a minute later.
func TestBaselineDoesNotMail(t *testing.T) {
	sub := seasonSub()
	sub.State = models.ReleaseSubscriptionStatePendingBaseline

	store := &fakeStore{
		due:      []models.ReleaseSubscription{*sub},
		episodes: []models.EpisodeMetadata{episode(1, 14*24*time.Hour)},
		pending:  []models.ReleaseSubscriptionHit{{InfoHash: "aa", SubscriptionID: sub.ID}},
	}
	search := &fakeSearch{byContentID: map[string][]stremio.StreamItem{
		"tt9000001:3:1": {{InfoHash: "AA", Title: "The.Kettles.S03E01\n👤 20", Name: "Torrentio\n1080p"}},
	}}
	mail := &fakeMailer{}
	p := NewPoller(store, search, mail, fakeTier{}, fakeAiring{airing: true}, testConfig())

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}

	if !store.insertBaseline {
		t.Error("first poll must record its findings as baseline")
	}
	if len(mail.updates) != 0 {
		t.Errorf("first poll sent %d emails, want 0", len(mail.updates))
	}
	if store.checkedState != models.ReleaseSubscriptionStateActive {
		t.Errorf("state after baseline: got %q, want active", store.checkedState)
	}
	if len(store.inserted) != 1 || store.inserted[0].InfoHash != "aa" {
		t.Errorf("inserted hits: %+v, want one normalised hash", store.inserted)
	}
}

// TestActivePollMailsPending checks the ordinary run: what is pending goes
// out in one letter, and only then is it marked as delivered.
func TestActivePollMailsPending(t *testing.T) {
	sub := seasonSub()
	name := "The.Kettles.S03E05.1080p"
	store := &fakeStore{
		due:      []models.ReleaseSubscription{*sub},
		episodes: []models.EpisodeMetadata{episode(5, 2*24*time.Hour)},
		pending: []models.ReleaseSubscriptionHit{
			{SubscriptionID: sub.ID, InfoHash: "aa", Name: &name},
			{SubscriptionID: sub.ID, InfoHash: "bb"},
		},
	}
	mail := &fakeMailer{}
	p := NewPoller(store, &fakeSearch{}, mail, fakeTier{}, fakeAiring{airing: true}, testConfig())

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}

	if len(mail.updates) != 1 {
		t.Fatalf("emails sent: got %d, want 1", len(mail.updates))
	}
	if len(mail.updates[0]) != 2 {
		t.Errorf("releases in the email: got %d, want 2 — a batch is one letter", len(mail.updates[0]))
	}
	if got := mail.updates[0][1].Name; got != "bb" {
		t.Errorf("nameless release rendered as %q, want its infohash", got)
	}
	if len(store.notifiedHashes) != 2 || !store.markedNotified {
		t.Errorf("hits marked: %v, notified stamp: %v — both must follow a successful send", store.notifiedHashes, store.markedNotified)
	}
}

// TestFailedMailKeepsHitsPending is the reason MarkHitsNotified runs after
// the send and not before: a hash marked as delivered is a hash the user
// will never hear about.
func TestFailedMailKeepsHitsPending(t *testing.T) {
	sub := seasonSub()
	store := &fakeStore{
		due:      []models.ReleaseSubscription{*sub},
		episodes: []models.EpisodeMetadata{episode(5, 2*24*time.Hour)},
		pending:  []models.ReleaseSubscriptionHit{{SubscriptionID: sub.ID, InfoHash: "aa"}},
	}
	mail := &fakeMailer{failWith: errors.New("smtp is down")}
	p := NewPoller(store, &fakeSearch{}, mail, fakeTier{}, fakeAiring{airing: true}, testConfig())

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}

	if len(store.notifiedHashes) != 0 || store.markedNotified {
		t.Error("a failed send must leave the hits pending")
	}
	if store.checkedState == "" {
		t.Error("a failed send must not stop the schedule from moving on")
	}
}

// TestNotifyIntervalBatches covers the accumulation window: a subscription
// mailed an hour ago waits rather than sending a second letter, and its
// hits stay pending so they ride along with the next one.
func TestNotifyIntervalBatches(t *testing.T) {
	sub := seasonSub()
	recent := time.Now().Add(-time.Hour)
	sub.LastNotifiedAt = &recent
	store := &fakeStore{
		due:      []models.ReleaseSubscription{*sub},
		episodes: []models.EpisodeMetadata{episode(5, 2*24*time.Hour)},
		pending:  []models.ReleaseSubscriptionHit{{SubscriptionID: sub.ID, InfoHash: "aa"}},
	}
	mail := &fakeMailer{}
	p := NewPoller(store, &fakeSearch{}, mail, fakeTier{}, fakeAiring{airing: true}, testConfig())

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(mail.updates) != 0 {
		t.Errorf("emails sent: got %d, want 0 inside the notify interval", len(mail.updates))
	}
	if len(store.notifiedHashes) != 0 {
		t.Error("hits must stay pending while the batch accumulates")
	}
}

// TestSeasonIsOver covers both halves of the completion rule. Air dates
// alone would end a subscription during the gap between a finale and the
// next season's schedule — exactly when its owner wants to stay subscribed.
func TestSeasonIsOver(t *testing.T) {
	for _, tt := range []struct {
		name     string
		episodes []models.EpisodeMetadata
		airing   bool
		want     bool
	}{
		{
			name:     "all aired and the show has ended",
			episodes: []models.EpisodeMetadata{episode(1, 30*24*time.Hour), episode(2, 23*24*time.Hour)},
			airing:   false,
			want:     true,
		},
		{
			name:     "all aired but still in production",
			episodes: []models.EpisodeMetadata{episode(1, 30*24*time.Hour)},
			airing:   true,
			want:     false,
		},
		{
			name:     "an episode is still to come",
			episodes: []models.EpisodeMetadata{episode(1, 7*24*time.Hour), futureEpisode(2, 24*time.Hour)},
			airing:   false,
			want:     false,
		},
		{
			name:     "an episode has no air date at all",
			episodes: []models.EpisodeMetadata{episode(1, 7*24*time.Hour), {VideoID: "tt9000001", Season: 3, Episode: 2}},
			airing:   false,
			want:     false,
		},
		{
			name:     "nothing known about the season",
			episodes: nil,
			airing:   false,
			want:     false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPoller(&fakeStore{}, &fakeSearch{}, &fakeMailer{}, fakeTier{}, fakeAiring{airing: tt.airing}, testConfig())
			if got := p.seasonIsOver(context.Background(), seasonSub(), tt.episodes); got != tt.want {
				t.Errorf("seasonIsOver: got %v, want %v", got, tt.want)
			}
		})
	}
}

// TestSeasonSurvivesAiringCheckFailure: completion is terminal, so "could
// not ask whether the show still airs" must read as "still airs". The
// checked interface exists for exactly this — the unchecked one folded a
// mapper error into the false that closes the subscription forever.
func TestSeasonSurvivesAiringCheckFailure(t *testing.T) {
	aired := []models.EpisodeMetadata{episode(1, 60*24*time.Hour), episode(2, 53*24*time.Hour)}

	p := NewPoller(&fakeStore{}, &fakeSearch{}, &fakeMailer{}, fakeTier{}, fakeAiring{airing: false, err: errors.New("tmdb cache unreachable")}, testConfig())
	if p.seasonIsOver(context.Background(), seasonSub(), aired) {
		t.Error("an unanswered airing check must keep the subscription open")
	}

	// And with no checker wired at all — a deployment whose enricher has no
	// mappers — nothing ever completes.
	p = NewPoller(&fakeStore{}, &fakeSearch{}, &fakeMailer{}, fakeTier{}, nil, testConfig())
	if p.seasonIsOver(context.Background(), seasonSub(), aired) {
		t.Error("without an airing checker no subscription may complete")
	}
}

// TestCollectDropsOverlongInfohash: the hit column is varchar(40), and the
// insert is one multi-row statement — a single 64-hex BitTorrent-v2 hash
// from a third-party addon would fail the whole batch, valid hits included,
// on every poll forever.
func TestCollectDropsOverlongInfohash(t *testing.T) {
	v2 := strings.Repeat("ab", 32) // 64 hex chars
	search := &fakeSearch{byContentID: map[string][]stremio.StreamItem{
		"tt9000001:3:5": {
			{InfoHash: v2, Title: "The.Kettles.S03E05.v2-only"},
			{InfoHash: "aa", Title: "The.Kettles.S03E05.1080p"},
		},
	}}
	p := NewPoller(&fakeStore{}, search, &fakeMailer{}, fakeTier{}, fakeAiring{}, testConfig())

	hits, searched, err := p.collect(context.Background(), &auth.User{}, seasonSub(), []models.EpisodeMetadata{episode(5, time.Hour)})
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if !searched {
		t.Error("dropping a hash is not a failed query")
	}
	if len(hits) != 1 || hits[0].InfoHash != "aa" {
		t.Errorf("hits: %+v, want only the 40-char hash", hits)
	}
}

// TestMovieNeverCompletes: the owner decides when they have the release they
// were waiting for. Nothing the poller can see says it for them.
func TestMovieNeverCompletes(t *testing.T) {
	p := NewPoller(&fakeStore{}, &fakeSearch{}, &fakeMailer{}, fakeTier{}, fakeAiring{airing: false}, testConfig())
	sub := &models.ReleaseSubscription{Kind: models.ReleaseSubscriptionKindMovie, VideoID: "tt9000002"}
	if p.seasonIsOver(context.Background(), sub, nil) {
		t.Error("a movie subscription must never complete on its own")
	}
}

// TestNextCheckAt pins the schedule: tier decides the resting cadence, an
// airing episode overrides it for paying accounts, and a subscription that
// has been quiet for weeks backs off on its own.
func TestNextCheckAt(t *testing.T) {
	cfg := testConfig()
	longAgo := time.Now().Add(-30 * 24 * time.Hour)

	for _, tt := range []struct {
		name     string
		free     bool
		episodes []models.EpisodeMetadata
		notified *time.Time
		wantMin  time.Duration
		wantMax  time.Duration
	}{
		{
			name:     "paid account with an episode airing",
			episodes: []models.EpisodeMetadata{episode(5, 12*time.Hour)},
			wantMin:  2*time.Hour + 30*time.Minute,
			wantMax:  3*time.Hour + 30*time.Minute,
		},
		{
			name:     "paid account between episodes",
			episodes: []models.EpisodeMetadata{episode(5, 30*24*time.Hour)},
			wantMin:  5 * time.Hour,
			wantMax:  7 * time.Hour,
		},
		{
			name:     "free account, airing or not",
			free:     true,
			episodes: []models.EpisodeMetadata{episode(5, 12*time.Hour)},
			wantMin:  10 * time.Hour,
			wantMax:  14 * time.Hour,
		},
		{
			name:     "quiet for a month: backed off to the ceiling",
			episodes: []models.EpisodeMetadata{episode(5, 60*24*time.Hour)},
			notified: &longAgo,
			wantMin:  21 * time.Hour,
			wantMax:  24*time.Hour + 30*time.Minute,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPoller(&fakeStore{}, &fakeSearch{}, &fakeMailer{}, fakeTier{free: tt.free}, fakeAiring{}, cfg)
			sub := seasonSub()
			sub.LastNotifiedAt = tt.notified
			u := &auth.User{Email: "viewer@example.com"}

			got := time.Until(p.nextCheckAt(sub, u, tt.episodes, false))
			if got < tt.wantMin || got > tt.wantMax {
				t.Errorf("next check in %v, want between %v and %v", got.Round(time.Minute), tt.wantMin, tt.wantMax)
			}
		})
	}
}

// TestCollectReadsNamesFromTheRightLines: both stream sources put the
// release name on the first line of Title and the source label on the first
// line of Name. An email that swapped them would name Torrentio as the
// release and the release as the source.
func TestCollectReadsNamesFromTheRightLines(t *testing.T) {
	sub := seasonSub()
	search := &fakeSearch{byContentID: map[string][]stremio.StreamItem{
		"tt9000001:3:5": {{
			InfoHash: "AbCdEf",
			Title:    "The.Kettles.S03E05.1080p.WEB-DL\n👤 42 💾 3.1 GB",
			Name:     "Tracker.example\n1080p",
		}},
	}}
	p := NewPoller(&fakeStore{}, search, &fakeMailer{}, fakeTier{}, fakeAiring{}, testConfig())

	hits, _, err := p.collect(context.Background(), &auth.User{}, sub, []models.EpisodeMetadata{episode(5, time.Hour)})
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("hits: got %d, want 1", len(hits))
	}
	h := hits[0]
	if h.InfoHash != "abcdef" {
		t.Errorf("infohash: got %q, want it lower-cased", h.InfoHash)
	}
	if h.Name == nil || *h.Name != "The.Kettles.S03E05.1080p.WEB-DL" {
		t.Errorf("release name: got %v", h.Name)
	}
	if h.SourceName == nil || *h.SourceName != "Tracker.example" {
		t.Errorf("source name: got %v", h.SourceName)
	}
	if h.Episode == nil || *h.Episode != 5 {
		t.Errorf("episode: got %v, want 5", h.Episode)
	}
}

// TestCollectDedupesAcrossEpisodeQueries: a season pack answers the query
// for every episode in the season, so the same infohash comes back from
// each. One row, not three.
func TestCollectDedupesAcrossEpisodeQueries(t *testing.T) {
	pack := stremio.StreamItem{InfoHash: "pack", Title: "The.Kettles.S03.COMPLETE", Name: "Torrentio"}
	search := &fakeSearch{byContentID: map[string][]stremio.StreamItem{
		"tt9000001:3:3": {pack},
		"tt9000001:3:2": {pack},
		"tt9000001:3:1": {pack},
	}}
	p := NewPoller(&fakeStore{}, search, &fakeMailer{}, fakeTier{}, fakeAiring{}, testConfig())

	episodes := []models.EpisodeMetadata{episode(1, 21*24*time.Hour), episode(2, 14*24*time.Hour), episode(3, 7*24*time.Hour)}
	hits, _, err := p.collect(context.Background(), &auth.User{}, seasonSub(), episodes)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("hits: got %d, want 1 — the pack answers every episode query", len(hits))
	}
	if len(search.asked) != 3 {
		t.Errorf("queries run: got %d, want 3", len(search.asked))
	}
}

// TestCompletionSendsNotice: when a season runs out of future the
// subscription ends, and the user is told why.
func TestCompletionSendsNotice(t *testing.T) {
	sub := seasonSub()
	store := &fakeStore{
		due:      []models.ReleaseSubscription{*sub},
		episodes: []models.EpisodeMetadata{episode(1, 60*24*time.Hour), episode(2, 53*24*time.Hour)},
	}
	mail := &fakeMailer{}
	p := NewPoller(store, &fakeSearch{}, mail, fakeTier{}, fakeAiring{airing: false}, testConfig())

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(mail.offs) != 1 || !mail.offs[0] {
		t.Errorf("completion notice: got %v, want one marked as completed", mail.offs)
	}
	if store.checkedState != models.ReleaseSubscriptionStateCompleted {
		t.Errorf("state: got %q, want completed", store.checkedState)
	}
}

// TestUnsubscribeToken round-trips the credential and rejects the two ways
// it can be wrong: a different secret, and a token minted for something
// else that happens to share it.
func TestUnsubscribeToken(t *testing.T) {
	id := uuid.NewV4()
	token, err := SignUnsubscribeToken("secret", id)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	got, err := ParseUnsubscribeToken("secret", token)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got != id {
		t.Errorf("round trip: got %v, want %v", got, id)
	}
	if _, err := ParseUnsubscribeToken("another-secret", token); err == nil {
		t.Error("a token signed with a different secret must be rejected")
	}

	// Same secret, different purpose — the audience claim is what keeps a
	// playback token from doubling as an unsubscribe link.
	foreign, err := SignUnsubscribeToken("secret", id)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if _, err := ParseUnsubscribeToken("secret", foreign+"x"); err == nil {
		t.Error("a tampered token must be rejected")
	}
}

func TestUnsubscribeURL(t *testing.T) {
	url := UnsubscribeURL("https://webtor.io/", "secret", uuid.NewV4())
	if url == "" {
		t.Fatal("no url")
	}
	if want := "https://webtor.io/subscription/unsubscribe/"; len(url) <= len(want) || url[:len(want)] != want {
		t.Errorf("url: got %q, want it to start with %q", url, want)
	}
	if UnsubscribeURL("https://webtor.io", "", uuid.NewV4()) != "" {
		t.Error("without a secret there is no link to render")
	}
}

// --- regressions found in review ---

// A completed subscription is never polled again, so anything still pending
// when it closes is pending forever. The finale's releases arriving inside
// the batching window is exactly when this happens.
func TestCompletionFlushesPendingHitsFirst(t *testing.T) {
	sub := seasonSub()
	recent := time.Now().Add(-time.Hour) // well inside the 12h notify window
	sub.LastNotifiedAt = &recent
	store := &fakeStore{
		due: []models.ReleaseSubscription{*sub},
		// Everything has aired, and the show is done — the season closes.
		episodes: []models.EpisodeMetadata{episode(1, 60*24*time.Hour), episode(2, 53*24*time.Hour)},
		pending:  []models.ReleaseSubscriptionHit{{SubscriptionID: sub.ID, InfoHash: "aa"}},
	}
	mail := &fakeMailer{}
	p := NewPoller(store, &fakeSearch{}, mail, fakeTier{}, fakeAiring{airing: false}, testConfig())

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(mail.updates) != 1 {
		t.Fatalf("update letters: got %d, want 1 — the last finds must go out before the row closes", len(mail.updates))
	}
	if len(store.notifiedHashes) != 1 {
		t.Errorf("hits marked: %v, want the pending one", store.notifiedHashes)
	}
	if len(mail.offs) != 1 || !mail.offs[0] {
		t.Errorf("completion notice: %v", mail.offs)
	}
}

// "Found nothing" and "could not ask" look the same in the result slice.
// Promoting to active on the second one makes the next poll read the whole
// back catalogue as new — a 40-line email for a season that has been out
// for months.
func TestBaselineStaysPendingWhenEverySourceFailed(t *testing.T) {
	sub := seasonSub()
	sub.State = models.ReleaseSubscriptionStatePendingBaseline
	store := &fakeStore{
		due:      []models.ReleaseSubscription{*sub},
		episodes: []models.EpisodeMetadata{episode(1, 7*24*time.Hour)},
	}
	search := &fakeSearch{err: errors.New("addon unreachable")}
	p := NewPoller(store, search, &fakeMailer{}, fakeTier{}, fakeAiring{airing: true}, testConfig())

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if store.checkedState != models.ReleaseSubscriptionStatePendingBaseline {
		t.Errorf("state: got %q, want it to stay pending_baseline", store.checkedState)
	}
	if !store.checkedNext.After(time.Now()) {
		t.Error("the row was not rescheduled")
	}
}

// One failed episode query out of three is enough to hold the promotion:
// that episode's releases were never seen, so a baseline that promoted past
// them would insert them on the next poll as new — and mail them.
func TestBaselineStaysPendingOnPartialFailure(t *testing.T) {
	sub := seasonSub()
	sub.State = models.ReleaseSubscriptionStatePendingBaseline
	store := &fakeStore{
		due: []models.ReleaseSubscription{*sub},
		episodes: []models.EpisodeMetadata{
			episode(1, 21*24*time.Hour),
			episode(2, 14*24*time.Hour),
			episode(3, 7*24*time.Hour),
		},
	}
	search := &fakeSearch{
		byContentID: map[string][]stremio.StreamItem{
			"tt9000001:3:3": {{InfoHash: "aa", Title: "The.Kettles.S03E03"}},
			"tt9000001:3:1": {{InfoHash: "bb", Title: "The.Kettles.S03E01"}},
		},
		errByContent: map[string]error{
			"tt9000001:3:2": errors.New("indexer timed out"),
		},
	}
	p := NewPoller(store, search, &fakeMailer{}, fakeTier{}, fakeAiring{airing: true}, testConfig())

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if store.checkedState != models.ReleaseSubscriptionStatePendingBaseline {
		t.Errorf("state: got %q, want it to stay pending_baseline until every query answers", store.checkedState)
	}
	if !store.insertBaseline || len(store.inserted) != 2 {
		t.Errorf("the hits that were found must still be recorded as baseline: %+v", store.inserted)
	}
}

// The same distinction the other way round: a baseline poll that reached a
// source and legitimately found nothing has done its job.
func TestBaselineCompletesWhenSourcesAnsweredEmpty(t *testing.T) {
	sub := seasonSub()
	sub.State = models.ReleaseSubscriptionStatePendingBaseline
	store := &fakeStore{
		due:      []models.ReleaseSubscription{*sub},
		episodes: []models.EpisodeMetadata{episode(1, 7*24*time.Hour)},
	}
	p := NewPoller(store, &fakeSearch{}, &fakeMailer{}, fakeTier{}, fakeAiring{airing: true}, testConfig())

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if store.checkedState != models.ReleaseSubscriptionStateActive {
		t.Errorf("state: got %q, want active", store.checkedState)
	}
}

// A row that fails deterministically keeps its past-due next_check_at, and
// the queue is ordered by it — so without a reschedule it sits at the head
// of every batch forever, re-running its whole outbound search each time.
func TestFailedPollIsStillRescheduled(t *testing.T) {
	for _, tt := range []struct {
		name  string
		store func(sub *models.ReleaseSubscription) *fakeStore
	}{
		{
			name: "episode metadata unavailable",
			store: func(sub *models.ReleaseSubscription) *fakeStore {
				return &fakeStore{due: []models.ReleaseSubscription{*sub}, episodesErr: errors.New("db down")}
			},
		},
		{
			name: "the hit could not be stored",
			store: func(sub *models.ReleaseSubscription) *fakeStore {
				return &fakeStore{
					due:       []models.ReleaseSubscription{*sub},
					episodes:  []models.EpisodeMetadata{episode(1, 7*24*time.Hour)},
					insertErr: errors.New("value too long for type character varying(40)"),
				}
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sub := seasonSub()
			store := tt.store(sub)
			search := &fakeSearch{byContentID: map[string][]stremio.StreamItem{
				"tt9000001:3:1": {{InfoHash: "aa", Title: "The.Kettles.S03E01"}},
			}}
			p := NewPoller(store, search, &fakeMailer{}, fakeTier{}, fakeAiring{airing: true}, testConfig())

			if _, err := p.Run(context.Background()); err != nil {
				t.Fatalf("run: %v", err)
			}
			if store.checkedNext.IsZero() || !store.checkedNext.After(time.Now()) {
				t.Errorf("next check: %v, want a future time so the row leaves the head of the queue", store.checkedNext)
			}
		})
	}
}

// TestPollOneReachesTheFeedForAnUndeliverableAddress guards the site that
// costs the most if a deliverability guard is ever put back into pollOne:
// an early return there does not merely skip a letter, it skips the source
// search entirely and reschedules the subscription a day out, forever. The
// self-hosted admin account carries the literal "admin" sentinel
// (services/adminauth/pg_repo.go), so that account — the only one a default
// self-hosted instance has — would never hear about a release again.
//
// The mailer here is the real notification.Service over a real journal,
// not fakeMailer, because the property under test is that a feed row lands.
// Only Service.Send decides that, and a fake that merely records a call
// would pass even if Send had been written to bail out on an undeliverable
// address.
func TestPollOneReachesTheFeedForAnUndeliverableAddress(t *testing.T) {
	journal := &memJournal{}
	mail := &sentMail{}
	ns := notification.NewWith(journal, mail, nil, "https://webtor.io", "../../templates/notification")

	sub := seasonSub()
	sub.User = &models.User{UserID: sub.UserID, Email: "admin"}

	name := "The.Kettles.S03E01.1080p"
	store := &fakeStore{
		due:      []models.ReleaseSubscription{*sub},
		episodes: []models.EpisodeMetadata{episode(1, 7*24*time.Hour)},
		pending: []models.ReleaseSubscriptionHit{
			{SubscriptionID: sub.ID, InfoHash: "aa", Name: &name},
		},
	}
	search := &fakeSearch{byContentID: map[string][]stremio.StreamItem{
		"tt9000001:3:1": {{InfoHash: "aa", Title: "The.Kettles.S03E01"}},
	}}
	p := NewPoller(store, search, ns, fakeTier{}, fakeAiring{airing: true}, testConfig())

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}

	if len(search.asked) == 0 {
		t.Errorf("source search: got 0 queries — an address that cannot be mailed must not stop the poll")
	}

	rows, err := ns.ListByUser(context.Background(), sub.UserID, 10)
	if err != nil {
		t.Fatalf("list notifications: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("feed rows for the account: got %d, want 1 — the entry IS the notification when there is no mailbox", len(rows))
	}
	if !strings.HasPrefix(rows[0].Key, "sub-upd-") {
		t.Errorf("feed row key: got %q, want the subscription-update key", rows[0].Key)
	}
	if rows[0].To != nil {
		t.Errorf("feed row carries To=%q; an undeliverable address must not be recorded as a destination", *rows[0].To)
	}
	if !strings.Contains(rows[0].Body, name) {
		t.Errorf("feed row body does not name the release:\n%s", rows[0].Body)
	}
	if len(mail.all()) != 0 {
		t.Errorf("letters sent: got %d, want 0 — there is no address to send to", len(mail.all()))
	}

	// The hits are spent, and the row goes back into the normal rotation
	// rather than the far-out retry slot the old early return used.
	if len(store.notifiedHashes) != 1 || !store.markedNotified {
		t.Errorf("hits marked: %v, notified stamp: %v — both must follow a delivered feed entry", store.notifiedHashes, store.markedNotified)
	}
	if store.checkedState != sub.State {
		t.Errorf("state: got %q, want unchanged %q", store.checkedState, sub.State)
	}
	if store.checkedNext.IsZero() {
		t.Errorf("next check was never written — the row would stay permanently due")
	}
}

// The row in hand was read before the letter went out, so its
// LastNotifiedAt is stale by exactly the event that matters. Reading it
// literally backs off a subscription on the run where it finally delivered.
func TestASubscriptionThatJustDeliveredIsNotBackedOff(t *testing.T) {
	sub := seasonSub()
	sub.CreatedAt = time.Now().Add(-40 * 24 * time.Hour) // long silent
	store := &fakeStore{
		due:      []models.ReleaseSubscription{*sub},
		episodes: []models.EpisodeMetadata{episode(5, 24*time.Hour)},
		pending:  []models.ReleaseSubscriptionHit{{SubscriptionID: sub.ID, InfoHash: "aa"}},
	}
	mail := &fakeMailer{}
	p := NewPoller(store, &fakeSearch{}, mail, fakeTier{}, fakeAiring{airing: true}, testConfig())

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(mail.updates) != 1 {
		t.Fatalf("updates: got %d, want 1", len(mail.updates))
	}
	// Paid account with an episode inside the hot window: 3h, not the 24h
	// ceiling the stale idle counter would have produced.
	if d := time.Until(store.checkedNext); d > 4*time.Hour {
		t.Errorf("next check in %v, want the hot cadence — the show just delivered", d.Round(time.Minute))
	}
}

// The ceiling is a flag and can be misconfigured to zero; the retry path
// must not turn that into a row that is due again immediately.
func TestRetryDoesNotBecomeAHotLoopWithoutACeiling(t *testing.T) {
	cfg := testConfig()
	cfg.IntervalMax = 0
	sub := seasonSub()
	sub.User = nil // nothing to mail: the early-return retry path
	store := &fakeStore{due: []models.ReleaseSubscription{*sub}}
	p := NewPoller(store, &fakeSearch{}, &fakeMailer{}, fakeTier{}, fakeAiring{}, cfg)

	if _, err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !store.checkedNext.After(time.Now().Add(time.Hour)) {
		t.Errorf("next check: %v, want it comfortably in the future", store.checkedNext)
	}
}

// --- per-subscription preferences ---

func withPrefs(sub *models.ReleaseSubscription, resolutions []string, lang string) *models.ReleaseSubscription {
	sub.PreferredResolutions = resolutions
	if lang != "" {
		sub.PreferredLanguage = &lang
	}
	return sub
}

// A subscription reports only what it was asked for. Anything outside its
// preferences is not even recorded: the hit table is the memory of "already
// mentioned", so storing a release the user cannot be told about would bury
// it for good if the preferences widen later.
func TestPreferencesFilterWhatIsRecorded(t *testing.T) {
	for _, tt := range []struct {
		name        string
		resolutions []string
		lang        string
		streams     []stremio.StreamItem
		wantHashes  []string
	}{
		{
			name:        "resolution",
			resolutions: []string{"1080p", "720p"},
			streams: []stremio.StreamItem{
				{InfoHash: "aa", Name: "Torrentio\n1080p", Title: "The.Kettles.S03E05.1080p.WEB-DL"},
				{InfoHash: "bb", Name: "Torrentio\n2160p", Title: "The.Kettles.S03E05.2160p.WEB-DL"},
			},
			wantHashes: []string{"aa"},
		},
		{
			// The profile's vocabulary calls 2160p "4k", and a subscription
			// that enabled it must get it.
			name:        "4k spelled the way the profile spells it",
			resolutions: []string{"4k"},
			streams: []stremio.StreamItem{
				{InfoHash: "aa", Name: "Torrentio\n1080p", Title: "The.Kettles.S03E05.1080p"},
				{InfoHash: "bb", Name: "Torrentio\n2160p", Title: "The.Kettles.S03E05.2160p"},
			},
			wantHashes: []string{"bb"},
		},
		{
			// A release whose name carries no resolution token is "other",
			// which is a choice the profile offers explicitly.
			name:        "other",
			resolutions: []string{"other"},
			streams: []stremio.StreamItem{
				{InfoHash: "aa", Name: "Tracker.example", Title: "Чайники / The Kettles"},
				{InfoHash: "bb", Name: "Torrentio\n1080p", Title: "The.Kettles.S03E05.1080p"},
			},
			wantHashes: []string{"aa"},
		},
		{
			name: "language",
			lang: "ru",
			streams: []stremio.StreamItem{
				{InfoHash: "aa", Name: "Tracker.example", Title: "The.Kettles.S03E05\n🇷🇺 Русский"},
				{InfoHash: "bb", Name: "Torrentio", Title: "The.Kettles.S03E05\n🇬🇧 English"},
			},
			wantHashes: []string{"aa"},
		},
		{
			// For English an untagged release counts: the scene tags only
			// what is not English (stremio.StreamMatchesLanguage).
			name: "english keeps untagged releases",
			lang: "en",
			streams: []stremio.StreamItem{
				{InfoHash: "aa", Name: "Torrentio\n1080p", Title: "The.Kettles.S03E05.1080p.WEB-DL"},
				{InfoHash: "bb", Name: "Tracker.example", Title: "The.Kettles.S03E05\n🇷🇺 Русский"},
				{InfoHash: "cc", Name: "Torrentio\n1080p", Title: "The.Kettles.S03E05.1080p\n🇵🇹"},
			},
			wantHashes: []string{"aa"},
		},
		{
			name:        "both at once",
			resolutions: []string{"1080p"},
			lang:        "ru",
			streams: []stremio.StreamItem{
				{InfoHash: "aa", Name: "Tracker.example\n1080p", Title: "The.Kettles.S03E05.1080p\n🇷🇺 Русский"},
				{InfoHash: "bb", Name: "Tracker.example\n720p", Title: "The.Kettles.S03E05.720p\n🇷🇺 Русский"},
				{InfoHash: "cc", Name: "Torrentio\n1080p", Title: "The.Kettles.S03E05.1080p\n🇬🇧 English"},
			},
			wantHashes: []string{"aa"},
		},
		{
			// A subscription made before the columns existed has no
			// preferences and still reports everything.
			name: "no preferences at all",
			streams: []stremio.StreamItem{
				{InfoHash: "aa", Name: "Torrentio\n1080p", Title: "The.Kettles.S03E05.1080p"},
				{InfoHash: "bb", Name: "Torrentio\n2160p", Title: "The.Kettles.S03E05.2160p"},
			},
			wantHashes: []string{"aa", "bb"},
		},
		{
			// An unknown language code must not silence the subscription.
			name: "unresolvable language",
			lang: "zz",
			streams: []stremio.StreamItem{
				{InfoHash: "aa", Name: "Torrentio", Title: "The.Kettles.S03E05"},
			},
			wantHashes: []string{"aa"},
		},
		{
			// Nor must a language that resolves but can never be read out
			// of a title (stremio.Language.Detectable): Catalan is in the
			// table so it can be named and chosen, and carries no title
			// aliases, so filtering by it would refuse every release
			// forever — the same silence as an unknown code, reached a
			// different way.
			name: "resolvable but undetectable language",
			lang: "ca",
			streams: []stremio.StreamItem{
				{InfoHash: "aa", Name: "Torrentio", Title: "The.Kettles.S03E05.1080p"},
				{InfoHash: "bb", Name: "Tracker.example", Title: "The.Kettles.S03E05\n🇷🇺 Русский"},
			},
			wantHashes: []string{"aa", "bb"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sub := withPrefs(seasonSub(), tt.resolutions, tt.lang)
			search := &fakeSearch{byContentID: map[string][]stremio.StreamItem{
				"tt9000001:3:5": tt.streams,
			}}
			p := NewPoller(&fakeStore{}, search, &fakeMailer{}, fakeTier{}, fakeAiring{}, testConfig())

			hits, _, err := p.collect(context.Background(), &auth.User{}, sub, []models.EpisodeMetadata{episode(5, time.Hour)})
			if err != nil {
				t.Fatalf("collect: %v", err)
			}
			got := make([]string, 0, len(hits))
			for _, h := range hits {
				got = append(got, h.InfoHash)
			}
			if len(got) != len(tt.wantHashes) {
				t.Fatalf("hits: got %v, want %v", got, tt.wantHashes)
			}
			for i := range got {
				if got[i] != tt.wantHashes[i] {
					t.Errorf("hit %d: got %q, want %q", i, got[i], tt.wantHashes[i])
				}
			}
		})
	}
}

// The sweep closes only the seasons that are no longer airing, mails each
// of them the completion notice once, and leaves the rest untouched. An
// airing check that cannot answer keeps the row — completion is terminal.
func TestSweepFinishedSeasonsClosesOnlyFinishedOnes(t *testing.T) {
	finished := seasonSub()
	one := int16(1)
	finished.Season = &one
	airing := seasonSub()
	three := int16(3)
	airing.Season = &three
	store := &fakeStore{due: []models.ReleaseSubscription{*airing, *finished}}
	mail := &fakeMailer{}
	p := NewPoller(store, &fakeSearch{}, mail, fakeTier{}, fakeAiring{seasons: map[int]bool{1: false, 3: true}}, testConfig())

	closed, kept, err := p.SweepFinishedSeasons(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if closed != 1 || kept != 1 {
		t.Fatalf("closed=%d kept=%d, want 1/1", closed, kept)
	}
	if store.checkedState != models.ReleaseSubscriptionStateCompleted {
		t.Errorf("finished season must be marked completed, got %q", store.checkedState)
	}
	if len(mail.offs) != 1 || !mail.offs[0] {
		t.Errorf("completion notices: %v, want exactly one 'completed'", mail.offs)
	}
}

func TestSweepFinishedSeasonsKeepsRowsItCannotJudge(t *testing.T) {
	store := &fakeStore{due: []models.ReleaseSubscription{*seasonSub()}}
	mail := &fakeMailer{}
	p := NewPoller(store, &fakeSearch{}, mail, fakeTier{}, fakeAiring{err: errors.New("tmdb down")}, testConfig())
	closed, kept, err := p.SweepFinishedSeasons(context.Background())
	if err != nil || closed != 0 || kept != 1 || len(mail.offs) != 0 || store.checkedState != "" {
		t.Fatalf("err=%v closed=%d kept=%d offs=%v state=%q — an unanswered check must change nothing", err, closed, kept, mail.offs, store.checkedState)
	}
	if _, _, err := NewPoller(store, &fakeSearch{}, mail, fakeTier{}, nil, testConfig()).SweepFinishedSeasons(context.Background()); err == nil {
		t.Error("without an airing checker the sweep must refuse to run")
	}
}

// TestWidenedLanguageRuleBaselinesOnce: a subscription with a language whose
// hit table was recorded under an older language rule never stored what
// that rule refused, so its first poll under the current rule is a silent
// baseline -- what it finds is recorded, not mailed -- and marks the rule.
// A subscription recorded under the current rule, or without a language
// (nothing was ever refused), polls as usual.
func TestWidenedLanguageRuleBaselinesOnce(t *testing.T) {
	current := langRule
	older := langRule - 1
	for _, tt := range []struct {
		name         string
		lang         string
		rule         *int16
		wantBaseline bool
	}{
		{"english, recorded before the column existed", "en", nil, true},
		{"english, recorded under the older rule", "en", &older, true},
		{"russian too: Description is read now", "ru", nil, true},
		{"english, recorded under the current rule", "en", &current, false},
		{"no language", "", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sub := withPrefs(seasonSub(), nil, tt.lang)
			sub.LangRule = tt.rule
			store := &fakeStore{
				due:      []models.ReleaseSubscription{*sub},
				episodes: []models.EpisodeMetadata{episode(5, 2*24*time.Hour)},
			}
			search := &fakeSearch{byContentID: map[string][]stremio.StreamItem{
				"tt9000001:3:5": {
					{InfoHash: "aa", Name: "Torrentio\n1080p", Title: "The.Kettles.S03E05.1080p.WEB-DL"},
					{InfoHash: "bb", Name: "Tracker.example", Title: "The.Kettles.S03E05\n🇷🇺 Русский"},
				},
			}}
			mail := &fakeMailer{}
			p := NewPoller(store, search, mail, fakeTier{}, fakeAiring{airing: true}, testConfig())
			if _, err := p.Run(context.Background()); err != nil {
				t.Fatalf("run: %v", err)
			}
			if len(store.inserted) == 0 {
				t.Fatal("nothing recorded: the case does not exercise the baseline decision")
			}
			if store.insertBaseline != tt.wantBaseline {
				t.Errorf("recorded as baseline: %v, want %v", store.insertBaseline, tt.wantBaseline)
			}
			if store.checkedState != models.ReleaseSubscriptionStateActive {
				t.Errorf("state: got %q, want active", store.checkedState)
			}
			wantMarked := langRule
			if tt.rule != nil && *tt.rule == langRule {
				wantMarked = 0 // already current: no write
			}
			if store.markedRule != wantMarked {
				t.Errorf("marked rule %d, want %d", store.markedRule, wantMarked)
			}
		})
	}
}
