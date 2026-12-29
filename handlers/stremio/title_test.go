package stremio

import (
	"context"
	"encoding/json"
	"flag"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	"github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	ci "github.com/webtor-io/web-ui/services/cache_index"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/i18n"
	lr "github.com/webtor-io/web-ui/services/link_resolver"
	co "github.com/webtor-io/web-ui/services/link_resolver/common"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/stremio"
)

const (
	webtorURL = "https://seeder.example/file.mkv"
	debridURL = "https://debrid.example/file.mkv"
	episode   = "tt1:1:5"
)

// webtorLink is a resolver with nothing in the account's own backends.
func webtorLink() *fakeResolver {
	return &fakeResolver{gated: true, res: &co.LinkResult{URL: webtorURL, ServiceType: models.StreamingBackendTypeWebtor}}
}

// fakeTitles is a title in a fixed state and the choices made of it.
type fakeTitles struct {
	title     *reward.Title
	err       error
	outcome   string
	chooseErr error
	asked     []string
	chosen    []string
}

func (f *fakeTitles) Title(_ context.Context, _ *auth.User, _ *claims.Data, id string) (*reward.Title, error) {
	f.asked = append(f.asked, id)
	return f.title, f.err
}

func (f *fakeTitles) ChooseTitle(_ context.Context, _ *auth.User, _ *claims.Data, id string) (string, error) {
	f.chosen = append(f.chosen, id)
	return f.outcome, f.chooseErr
}

// inState is a title of a trial at 50 Mbit/s.
func inState(s reward.State) *fakeTitles {
	return &fakeTitles{title: &reward.Title{Status: &reward.Status{State: s, Rate: 50}}, outcome: reward.TitleStarted}
}

// movable is a title the latest try may still move to.
func movable() *fakeTitles {
	f := inState(reward.StateUsed)
	f.title.Change, f.outcome = &models.Reward{}, reward.TitleChanged
	return f
}

// press asks for the episode's link as Stremio does.
func press(t *testing.T, method string, res *fakeResolver, ts titles) *httptest.ResponseRecorder {
	t.Helper()
	return resolveWith(t, resolveCase{res: res, promo: trialPlan, clips: clipsIn(t, "en"), method: method, cid: episode, titles: ts,
		apiClaims: &api.Claims{Rate: "5M", Role: "free"}})
}

// went is what the answer is: "clip", "webtor", "debrid", or the status with no
// link in it.
func went(w *httptest.ResponseRecorder) string {
	loc := w.Header().Get("Location")
	switch {
	case w.Code == http.StatusFound && loc == webtorURL:
		return "webtor"
	case w.Code == http.StatusFound && loc == debridURL:
		return "debrid"
	case w.Code == http.StatusFound && strings.HasPrefix(loc, "https://webtor.io/pub/stremio/paywall-en.mp4"):
		return "clip"
	}
	return strings.TrimSpace(http.StatusText(w.Code) + " " + loc)
}

// logged returns the fields of the one line with this message, nil without one.
func logged(t *testing.T, hook *test.Hook, message string) logrus.Fields {
	t.Helper()
	var found logrus.Fields
	for _, e := range hook.AllEntries() {
		if e.Message == message {
			if found != nil {
				t.Errorf("%q is logged twice", message)
			}
			found = e.Data
		}
	}
	return found
}

// A press of play on a title that is the account's, or may become it, gets
// Webtor's link, asked for once and without a plan; any other gets the clip.
// The log says which.
func TestResolveTrialTitle(t *testing.T) {
	for name, c := range map[string]struct {
		titles  *fakeTitles
		want    string
		chosen  int
		outcome string // of the link's line
		try     string // of the clip's
	}{
		"a try is left":           {titles: inState(reward.StateAvailable), want: "webtor", chosen: 1, outcome: reward.TitleStarted},
		"the latest one can move": {titles: movable(), want: "webtor", chosen: 1, outcome: reward.TitleChanged},
		"chosen already":          {titles: inState(reward.StateActive), want: "webtor", outcome: reward.TitleOpen},
		"no tries left":           {titles: inState(reward.StateUsed), want: "clip", try: "used"},
		"not offered":             {titles: inState(reward.StateNone), want: "clip", try: "none"},
	} {
		t.Run(name, func(t *testing.T) {
			hook := test.NewGlobal()
			defer hook.Reset()
			res := webtorLink()
			w := press(t, http.MethodGet, res, c.titles)
			if got := went(w); got != c.want {
				t.Errorf("went to %q, want %q", got, c.want)
			}
			if res.calls != 1 || res.requiresPayment != (c.want == "clip") {
				t.Errorf("asked for the link %d times, a plan required %v", res.calls, res.requiresPayment)
			}
			if len(c.titles.asked) != 1 || c.titles.asked[0] != episode {
				t.Errorf("asked about %q, want the episode once", c.titles.asked)
			}
			if len(c.titles.chosen) != c.chosen || c.chosen > 0 && c.titles.chosen[0] != episode {
				t.Errorf("chosen %q, want the episode %d times", c.titles.chosen, c.chosen)
			}
			link, clip := logged(t, hook, "stremio trial title"), logged(t, hook, "stremio paywall video")
			if c.want == "clip" {
				if link != nil || clip == nil || clip["try"] != c.try {
					t.Errorf("logged %v and %v, want the clip with try %q", link, clip, c.try)
				}
				return
			}
			if want := (logrus.Fields{"hash": testHash, "file_idx": 3, "outcome": c.outcome, "rate": "50M", "method": "GET",
				"user_hash": auth.LogHash(uuid.FromStringOrNil("6ba7b810-9dad-11d1-80b4-00c04fd430c8"))}); clip != nil || !maps.Equal(link, want) {
				t.Errorf("logged %v and %v, want %v", link, clip, want)
			}
		})
	}
}

// Nothing is spent on a link that did not come.
func TestResolveBindsAfterTheLink(t *testing.T) {
	for name, c := range map[string]struct {
		res  *fakeResolver
		want string
	}{
		"a failure":         {&fakeResolver{err: errors.New("rest-api down")}, "Internal Server Error"},
		"no result":         {&fakeResolver{}, "Not Found"},
		"an empty URL":      {&fakeResolver{res: &co.LinkResult{ServiceType: models.StreamingBackendTypeWebtor}}, "Not Found"},
		"a private torrent": {&fakeResolver{err: errors.Wrap(api.ErrPrivateMagnet, "failed to store resource")}, "Not Found"},
		"a private refusal": {&fakeResolver{err: &api.PrivateError{Status: http.StatusForbidden, Code: "private_torrent"}}, "Forbidden"},
	} {
		for _, ts := range []*fakeTitles{inState(reward.StateAvailable), movable()} {
			if got := went(press(t, http.MethodGet, c.res, ts)); got != c.want || len(ts.chosen) != 0 {
				t.Errorf("%s: %q, chosen %q; want %q and nothing chosen", name, got, ts.chosen, c.want)
			}
		}
	}
}

// A file in the account's own backend is not Webtor's to count.
func TestResolveDebridSpendsNothing(t *testing.T) {
	for _, ts := range []*fakeTitles{inState(reward.StateAvailable), movable(), inState(reward.StateActive)} {
		hook := test.NewGlobal()
		res := &fakeResolver{res: &co.LinkResult{URL: debridURL, ServiceType: models.StreamingBackendTypeRealDebrid}}
		if got := went(press(t, http.MethodGet, res, ts)); got != "debrid" || len(ts.chosen) != 0 || res.calls != 1 {
			t.Errorf("%s: %q, chosen %q, %d calls", ts.title.State, got, ts.chosen, res.calls)
		}
		if l := logged(t, hook, "stremio trial title"); l != nil {
			t.Errorf("%s: logged %v", ts.title.State, l)
		}
		hook.Reset()
	}
}

// Stremio sends HEAD by itself. It never chooses a title, so it gets no link for
// one that is not chosen; the one that is plays on.
func TestResolveHeadNeverChooses(t *testing.T) {
	for name, c := range map[string]struct {
		titles *fakeTitles
		want   string
		try    any
	}{
		"a try is left":           {inState(reward.StateAvailable), "clip", "available"},
		"the latest one can move": {movable(), "clip", "used"},
		"no tries left":           {inState(reward.StateUsed), "clip", "used"},
		"chosen already":          {inState(reward.StateActive), "webtor", nil},
	} {
		hook := test.NewGlobal()
		if got := went(press(t, http.MethodHead, webtorLink(), c.titles)); got != c.want || len(c.titles.chosen) != 0 {
			t.Errorf("%s: %q, chosen %q; want %q and nothing chosen", name, got, c.titles.chosen, c.want)
		}
		if l := logged(t, hook, "stremio paywall video"); l["try"] != c.try {
			t.Errorf("%s: logged %v, want try %v", name, l, c.try)
		}
		hook.Reset()
	}
}

// The link of a trial title is made at the trial's speed and for its torrent
// alone; the request's own claims stay as they were.
func TestResolveClaimsCopy(t *testing.T) {
	for name, c := range map[string]struct {
		rate uint64
		want string
	}{"the trial's speed": {50, "50M"}, "no speed of its own": {0, "5M"}} {
		own := &api.Claims{Rate: "5M", Role: "free", SessionID: "s"}
		ts, res := inState(reward.StateActive), webtorLink()
		ts.title.Rate = c.rate
		resolveWith(t, resolveCase{res: res, cid: episode, titles: ts, hash: strings.ToUpper(testHash), apiClaims: own})
		if res.hash != testHash || res.claims.Hash != testHash || res.claims.Rate != c.want || res.claims.Role != "free" || res.claims.SessionID != "s" {
			t.Errorf("%s: a link of %s with %+v, want one of %s at %s", name, res.hash, res.claims, testHash, c.want)
		}
		if own.Rate != "5M" || own.Hash != "" {
			t.Errorf("%s: the request's claims became %+v", name, own)
		}
	}
	// Without a trial the link is asked for as ever.
	own, res := &api.Claims{Rate: "5M"}, webtorLink()
	resolveWith(t, resolveCase{res: res, cid: episode, titles: inState(reward.StateUsed), hash: strings.ToUpper(testHash), apiClaims: own})
	if res.claims != own || res.hash != strings.ToUpper(testHash) || !res.requiresPayment {
		t.Errorf("no trial: a link of %s with %+v", res.hash, res.claims)
	}
}

// A token minted before titles were in it says nothing to spend a try on, and a
// title that cannot be read is not one that plays: the answer of before, both.
func TestResolveWithoutATitle(t *testing.T) {
	failing := inState(reward.StateAvailable)
	failing.err = errors.New("database down")
	for name, c := range map[string]struct {
		cid    string
		titles *fakeTitles
		asked  int
	}{
		"an old token": {"", inState(reward.StateAvailable), 0},
		"not read":     {episode, failing, 1},
	} {
		hook := test.NewGlobal()
		res := webtorLink()
		w := resolveWith(t, resolveCase{res: res, promo: trialPlan, clips: clipsIn(t, "en"), cid: c.cid, titles: c.titles})
		if got := went(w); got != "clip" || len(c.titles.asked) != c.asked || len(c.titles.chosen) != 0 || !res.requiresPayment {
			t.Errorf("%s: %q, asked %q, chosen %q, a plan required %v", name, got, c.titles.asked, c.titles.chosen, res.requiresPayment)
		}
		if l := logged(t, hook, "stremio paywall video"); l["try"] != "" {
			t.Errorf("%s: logged %v, want an empty try", name, l)
		}
		if (logged(t, hook, "failed to read the trial title") != nil) != (c.asked > 0) {
			t.Errorf("%s: a failed read has to be logged, and nothing else", name)
		}
		hook.Reset()
	}
}

// A title that went meanwhile gets the clip, and a choice that could not be
// written gives no link at all: it would play without being counted.
func TestResolveChooseFails(t *testing.T) {
	hook := test.NewGlobal()
	defer hook.Reset()
	gone, broken := inState(reward.StateAvailable), inState(reward.StateAvailable)
	gone.chooseErr, broken.chooseErr = errors.Wrap(reward.ErrUnavailable, "context"), errors.New("database down")
	if got := went(press(t, http.MethodGet, webtorLink(), gone)); got != "clip" {
		t.Errorf("gone: %q, want the clip", got)
	}
	if l := logged(t, hook, "stremio paywall video"); l["try"] != "used" {
		t.Errorf("gone: logged %v, want try used", l)
	}
	if got := went(press(t, http.MethodGet, webtorLink(), broken)); got != "Internal Server Error" {
		t.Errorf("broken: %q, want 500 and no link", got)
	}
	if l := logged(t, hook, "stremio trial title"); l != nil {
		t.Errorf("logged a link: %v", l)
	}
}

type trialCatalog struct{}

func (trialCatalog) Catalog(context.Context) (*payments.Catalog, error) {
	return &payments.Catalog{
		Tiers:  []payments.Tier{{TierID: 2, Name: "silver"}},
		Prices: []payments.Price{{TierID: 2, TierName: "silver", PeriodDays: 30, IsPromo: true, TrialDays: 7}},
	}, nil
}

// configured is an instance with every kind of reward on.
func configured(t *testing.T) *cli.Context {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range reward.RegisterFlags(claims.RegisterClientFlags(auth.RegisterFlags(common.RegisterFlags(nil)))) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--rewards", "--claims-provider-host=cp", "--override-user-email=", "--secret=" + testSecret}); err != nil {
		t.Fatal(err)
	}
	return cli.NewContext(cli.NewApp(), fs, nil)
}

// openRewards is the real service with every kind on.
func openRewards(t *testing.T, db *pg.DB) *reward.Service {
	t.Helper()
	offers := offer.New(trialCatalog{}, func(string, int, bool) string { return "https://checkout.example/" })
	offers.Refresh(context.Background())
	return reward.New(configured(t), pgtest.CS(t, db), offers, false)
}

// An evening with the addon, on the real rewards: whenever Webtor's link goes
// out, the account's one row is on that very title, and no other request
// changes it.
func TestResolveSpendsOneTry(t *testing.T) {
	db := pgtest.Start(t)
	rewards := openRewards(t, db)
	free := claimstest.Free(&proto.Trial{Kind: proto.TrialKind_TRIAL_KIND_STREMIO, Resources: 1, Days: 3, Rate: new(uint64(50))})
	onPlan := &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 2, Name: "silver"}}, Claims: free.Claims}
	u := &models.User{Email: "viewer@example.com"}
	if _, err := db.QueryOne(pg.Scan(&u.UserID), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, u.Email); err != nil {
		t.Fatal(err)
	}
	clips := clipsIn(t, "en")
	debrid := &fakeResolver{res: &co.LinkResult{URL: debridURL, ServiceType: models.StreamingBackendTypeTorbox}}
	paying := &fakeResolver{res: webtorLink().res}
	broken := &fakeResolver{err: errors.New("rest-api down")}
	for _, c := range []struct {
		name   string
		later  time.Duration // since the request before
		method string
		title  string
		res    *fakeResolver // nil: Webtor's link
		d      *claims.Data  // nil: free
		want   string
		on     string // the row's title after it, "" without a row
	}{
		{name: "the probe of a title nobody chose", method: "HEAD", title: "tt1:1:1", want: "clip"},
		{name: "an old link", title: "", want: "clip"},
		{name: "from the account's own backend", title: "tt1:1:1", res: debrid, want: "debrid"},
		{name: "a link that did not come", title: "tt1:1:1", res: broken, want: "Internal Server Error"},
		{name: "on a plan", title: "tt1:1:1", res: paying, d: onPlan, want: "webtor"},
		{name: "the first press", title: "tt1:1:1", want: "webtor", on: "tt1:1:1"},
		{name: "a seek of the player", title: "tt1:1:1", want: "webtor", on: "tt1:1:1"},
		{name: "the probe of the next episode", later: 10 * time.Minute, method: "HEAD", title: "tt1:1:2", want: "clip", on: "tt1:1:1"},
		{name: "another title from the own backend", title: "tt2", res: debrid, want: "debrid", on: "tt1:1:1"},
		{name: "another title, no link", title: "tt2", res: broken, want: "Internal Server Error", on: "tt1:1:1"},
		{name: "another title", title: "tt2", want: "webtor", on: "tt2"},
		{name: "the probe of the first again", method: "HEAD", title: "tt1:1:1", want: "clip", on: "tt2"},
		{name: "another title, late", later: 21 * time.Minute, title: "tt1:1:1", want: "clip", on: "tt2"},
		{name: "the probe of the chosen one", method: "HEAD", title: "tt2", want: "webtor", on: "tt2"},
		{name: "the chosen one on the last day", later: 71 * time.Hour, title: "tt2", want: "webtor", on: "tt2"},
		{name: "the chosen one a day later", later: 24 * time.Hour, title: "tt2", want: "clip", on: "tt2"},
		{name: "the probe of it", method: "HEAD", title: "tt2", want: "clip", on: "tt2"},
		{name: "a plan taken meanwhile", title: "tt3", res: paying, d: onPlan, want: "webtor", on: "tt2"},
	} {
		if _, err := db.Exec(`UPDATE reward SET started_at = started_at - ?0::interval, ends_at = ends_at - ?0::interval`, c.later.String()); err != nil {
			t.Fatal(err)
		}
		if c.res == nil {
			c.res = webtorLink()
		}
		if c.d == nil {
			c.d = free
		}
		got := went(resolveWith(t, resolveCase{res: c.res, promo: trialPlan, clips: clips, method: c.method, cid: c.title, titles: rewards,
			user: u, apiClaims: &api.Claims{Rate: "5M"}, userClaims: c.d}))
		rs, err := models.GetUserRewards(context.Background(), db, u.UserID)
		if err != nil {
			t.Fatal(err)
		}
		on := ""
		for _, r := range rs {
			on += *r.ContentID
		}
		if got != c.want || on != c.on {
			t.Errorf("%s: %q, rows on %q; want %q, on %q", c.name, got, on, c.want, c.on)
		}
	}
}

// A stream list and a press of what it shows, all but the addon and the link on
// the real thing: a stream says "trial" exactly while a press of it gets Webtor's
// link.
func TestStreamListSaysWhatAPressGets(t *testing.T) {
	db := pgtest.Start(t)
	rewards := openRewards(t, db)
	free := claimstest.Free(&proto.Trial{Kind: proto.TrialKind_TRIAL_KIND_STREMIO, Resources: 1, Days: 3, Rate: new(uint64(50))})
	u := &models.User{Email: "viewer@example.com"}
	if _, err := db.QueryOne(pg.Scan(&u.UserID), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, u.Email); err != nil {
		t.Fatal(err)
	}
	addon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"streams":[{"name":"Addon\n1080p","infoHash":"` + testHash + `","fileIdx":3}]}`))
	}))
	defer addon.Close()
	if err := models.CreateStremioAddonUrl(context.Background(), db, u.UserID, addon.URL+"/manifest.json", nil); err != nil {
		t.Fatal(err)
	}
	c, pgc := configured(t), pgtest.CS(t, db)
	h := &Handler{
		b:      stremio.NewBuilder(c, pgc, addon.Client(), nil, nil, nil, nil),
		lr:     lr.New(addon.Client(), pgc, nil, ci.New(c, pgc)),
		titles: rewards,
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/stremio/stream/:type/*id", h.stream)
	list := func(id string) (label, token string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/stremio/stream/series/"+id+".json", nil)
		ctx := context.WithValue(req.Context(), auth.UserContext{}, u)
		ctx = context.WithValue(ctx, claims.Context{}, free)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(ctx))
		var got stremio.StreamsResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Streams) != 1 {
			t.Fatalf("%s: %d %s, %v; want one stream", id, w.Code, w.Body, err)
		}
		label, _, _ = strings.Cut(got.Streams[0].Name, "\n")
		return label, path.Base(got.Streams[0].Url)
	}
	clips := clipsIn(t, "en")
	for _, s := range []struct {
		name  string
		later time.Duration // since the press before
		title string
		label string
		want  string
	}{
		{name: "a try is left", title: "tt1:1:1", label: "[WT trial]", want: "webtor"},
		{name: "chosen", title: "tt1:1:1", label: "[WT trial]", want: "webtor"},
		{name: "the choice can change", later: 10 * time.Minute, title: "tt1:1:2", label: "[WT trial]", want: "webtor"},
		{name: "and no more", later: 21 * time.Minute, title: "tt1:1:1", label: "[P2P]", want: "clip"},
		{name: "the chosen one still", title: "tt1:1:2", label: "[WT trial]", want: "webtor"},
		{name: "until its days end", later: 72 * time.Hour, title: "tt1:1:2", label: "[P2P]", want: "clip"},
	} {
		if _, err := db.Exec(`UPDATE reward SET started_at = started_at - ?0::interval, ends_at = ends_at - ?0::interval`, s.later.String()); err != nil {
			t.Fatal(err)
		}
		label, token := list(s.title)
		got := went(resolveWith(t, resolveCase{res: webtorLink(), promo: trialPlan, clips: clips, token: token, titles: rewards,
			user: u, apiClaims: &api.Claims{Rate: "5M"}, userClaims: free}))
		if label != s.label || got != s.want {
			t.Errorf("%s: %q goes to %q, want %q to %q", s.name, label, got, s.label, s.want)
		}
	}
}

// The addon's card offers what the tier gives, whatever this account has left of
// it, and is today's when nothing is offered here or that could not be read. Terms
// alone are no offer: a closed gate answers "none" with them.
func TestManifestSaysWhatTheTierGives(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ask := func(ts titles) string {
		t.Helper()
		h := &Handler{b: &stremio.Builder{}, titles: ts, tr: i18n.NewHelper(i18n.New(os.DirFS("../../locales")))}
		r := gin.New()
		r.GET("/stremio/manifest.json", h.manifest)
		req := httptest.NewRequest(http.MethodGet, "/stremio/manifest.json", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), auth.UserContext{}, &models.User{})))
		if w.Code != http.StatusOK {
			t.Fatalf("status %d", w.Code)
		}
		return w.Body.String()
	}
	today := ask(nil)
	gives := func(s reward.State, resources int) *fakeTitles {
		f := inState(s)
		f.title.Resources, f.title.Used = resources, min(resources, 1)
		return f
	}
	failing := gives(reward.StateAvailable, 1)
	failing.err = errors.New("database down")
	for name, c := range map[string]struct {
		titles *fakeTitles
		want   string // "": today's manifest
	}{
		"available":        {gives(reward.StateAvailable, 2), "two\u00a0movies or episodes"},
		"running":          {gives(reward.StateActive, 1), "one\u00a0movie or episode"},
		"used":             {gives(reward.StateUsed, 1), "one\u00a0movie or episode"},
		"the gate closed":  {gives(reward.StateNone, 1), ""},
		"running, no more": {gives(reward.StateActive, 0), ""},
		"not read":         {failing, ""},
	} {
		got := ask(c.titles)
		if len(c.titles.asked) != 1 || c.titles.asked[0] != "" {
			t.Errorf("%s: asked about %q, want about no title in particular", name, c.titles.asked)
		}
		if c.want == "" && got != today {
			t.Errorf("%s: not today's manifest: %s", name, got)
		}
		if c.want != "" && (!strings.Contains(got, "Try "+c.want+" without a subscription.") || !strings.Contains(got, `"version":"0.2.0"`)) {
			t.Errorf("%s: no offer of %q in %s", name, c.want, got)
		}
	}
}
