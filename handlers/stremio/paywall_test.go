package stremio

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	"github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	proto "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	lr "github.com/webtor-io/web-ui/services/link_resolver"
	co "github.com/webtor-io/web-ui/services/link_resolver/common"
	"github.com/webtor-io/web-ui/services/metrics/metricstest"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/web"
)

const testSecret = "test-secret"

const testHash = "13579bdf02468ace13579bdf02468ace13579bdf"

// fakeResolver answers ResolveLink with a fixed result and keeps what the last
// call asked, and the file pickers are never reached: the tokens below carry idx.
type fakeResolver struct {
	res   *co.LinkResult
	err   error
	calls int
	gated bool // as for a free account: ErrPlanRequired when a plan is asked for

	claims          *api.Claims
	hash            string
	requiresPayment bool
}

func (f *fakeResolver) ResolveLink(_ context.Context, _ uuid.UUID, c *api.Claims, _ *claims.Data, hash string, _ int, requiresPayment bool) (*co.LinkResult, error) {
	f.calls++
	f.claims, f.hash, f.requiresPayment = c, hash, requiresPayment
	if f.gated && requiresPayment {
		return nil, lr.ErrPlanRequired
	}
	return f.res, f.err
}

func (f *fakeResolver) PickEpisodeFileIdx(context.Context, *api.Claims, string, int, int) (int, error) {
	return 0, errors.New("not expected")
}

func (f *fakeResolver) PickPrimaryFileIdx(context.Context, *api.Claims, string) (int, error) {
	return 0, errors.New("not expected")
}

type fakePromo struct{ o *offer.Offer }

func (f fakePromo) Promo() *offer.Offer { return f.o }

// trialPlan is the production shape: a plan whose checkout starts a trial.
var trialPlan = &offer.Offer{Tier: "silver", PeriodDays: 30, TrialDays: 7, URL: "https://checkout.example/silver?trial"}

// clipsIn writes stand-in clips for langs into a temporary pub/stremio.
func clipsIn(t *testing.T, langs ...string) *paywallClips {
	t.Helper()
	dir := t.TempDir()
	for _, l := range langs {
		if err := os.WriteFile(filepath.Join(dir, "paywall-"+l+".mp4"), []byte("clip "+l), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Not a clip: must be ignored rather than read as language "xx".
	if err := os.WriteFile(filepath.Join(dir, "paywall-xx.webm"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := loadPaywallClips(dir, "https://webtor.io")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// playbackToken is a link's token as the stream list mints it: for a title,
// or for "" as it was before titles were in it.
func playbackToken(t *testing.T, hash, cid string) string {
	t.Helper()
	c := jwt.MapClaims{
		"hash": hash,
		"idx":  3,
		"exp":  time.Now().Add(time.Hour).Unix(),
	}
	if cid != "" {
		c["cid"] = cid
	}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type resolveCase struct {
	res         *fakeResolver
	promo       *offer.Offer
	clips       *paywallClips
	accountLang *string
	method      string

	hash       string // "": testHash
	cid        string
	token      string // "": one of hash and cid
	titles     titles
	user       *models.User // nil: an account of its own
	apiClaims  *api.Claims
	userClaims *claims.Data
	gone       bool // the player closed the connection
}

// resolveWith mounts resolve the way RegisterHandler does, behind a
// signed-in addon user whose settings carry accountLang.
func resolveWith(t *testing.T, rc resolveCase) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	h := &Handler{secret: testSecret, res: rc.res, offers: fakePromo{rc.promo}, clips: rc.clips, titles: rc.titles}
	r := gin.New()
	if rc.gone {
		r.Use(web.ErrorHandler(nil)) // no page to render for a client that left
	}
	r.Use(func(c *gin.Context) {
		web.SetUserSettings(c, &models.UserSettings{Lang: rc.accountLang})
		c.Next()
	})
	r.Match([]string{http.MethodGet, http.MethodHead}, "/stremio/resolve/*data", h.resolve)
	method := rc.method
	if method == "" {
		method = http.MethodGet
	}
	hash, user, token := rc.hash, rc.user, rc.token
	if hash == "" {
		hash = testHash
	}
	if token == "" {
		token = playbackToken(t, hash, rc.cid)
	}
	if user == nil {
		user = &models.User{UserID: uuid.FromStringOrNil("6ba7b810-9dad-11d1-80b4-00c04fd430c8"), Email: "viewer@example.com"}
	}
	req := httptest.NewRequest(method, "/stremio/resolve/"+token, nil)
	ctx := context.WithValue(req.Context(), auth.UserContext{}, user)
	ctx = context.WithValue(ctx, api.ClaimsContext{}, rc.apiClaims)
	ctx = context.WithValue(ctx, claims.Context{}, rc.userClaims)
	if rc.gone {
		var leave context.CancelFunc
		ctx, leave = context.WithCancel(ctx)
		leave()
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req.WithContext(ctx))
	return w
}

func lang(s string) *string { return &s }

func paywalled() *fakeResolver { return &fakeResolver{err: lr.ErrPlanRequired} }

func TestPaywallRedirectsToTheClipInTheAccountLanguage(t *testing.T) {
	clips := clipsIn(t, "en", "ru")
	before := metricstest.Counter(t, "webui_stremio_paywall_video_total", map[string]string{"lang": "ru", "method": "GET"})

	w := resolveWith(t, resolveCase{res: paywalled(), promo: trialPlan, clips: clips, accountLang: lang("ru")})

	if w.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302 to the clip", w.Code)
	}
	loc := w.Header().Get("Location")
	if !strings.HasPrefix(loc, "https://webtor.io/pub/stremio/paywall-ru.mp4?v=") {
		t.Errorf("Location = %q, want the absolute URL of the Russian clip", loc)
	}
	after := metricstest.Counter(t, "webui_stremio_paywall_video_total", map[string]string{"lang": "ru", "method": "GET"})
	if after != before+1 {
		t.Errorf("paywall counter moved by %v, want 1", after-before)
	}
}

// Accounts that never browsed a prefixed page have no language stored, and
// a language nobody rendered a clip for must not 404: both get English.
func TestPaywallFallsBackToEnglish(t *testing.T) {
	clips := clipsIn(t, "en", "ru")
	for name, l := range map[string]*string{"no language stored": nil, "empty": lang(""), "no clip for it": lang("de"), "unknown": lang("zz")} {
		t.Run(name, func(t *testing.T) {
			w := resolveWith(t, resolveCase{res: paywalled(), promo: trialPlan, clips: clips, accountLang: l})
			if loc := w.Header().Get("Location"); w.Code != http.StatusFound || !strings.HasPrefix(loc, "https://webtor.io/pub/stremio/paywall-en.mp4?v=") {
				t.Errorf("%d %q, want 302 to the English clip", w.Code, loc)
			}
		})
	}
}

// A viewer whose free trial is spent is not invited to another one: their clip
// says "choose a plan", in their language or in English.
func TestPaywallOfAFormerTrialist(t *testing.T) {
	former := &claims.Data{Context: &proto.Context{Tier: &proto.Tier{}, HadTrial: true}}
	for name, c := range map[string]struct {
		clips *paywallClips
		want  string
	}{
		"in their language": {clipsIn(t, "en", "ru", "en-plan", "ru-plan"), "https://webtor.io/pub/stremio/paywall-ru-plan.mp4?v="},
		"in English":        {clipsIn(t, "en", "ru", "en-plan"), "https://webtor.io/pub/stremio/paywall-en-plan.mp4?v="},
	} {
		w := resolveWith(t, resolveCase{res: paywalled(), promo: trialPlan, clips: c.clips, accountLang: lang("ru"), userClaims: former})
		if loc := w.Header().Get("Location"); w.Code != http.StatusFound || !strings.HasPrefix(loc, c.want) {
			t.Errorf("%s: %d %q, want 302 to %s", name, w.Code, loc, c.want)
		}
	}
	if w := resolveWith(t, resolveCase{res: paywalled(), promo: trialPlan, clips: clipsIn(t, "en"), userClaims: former}); w.Code != http.StatusNotFound {
		t.Errorf("no such clip: %d %q, want 404 rather than the free trial", w.Code, w.Header().Get("Location"))
	}
}

// Stremio probes the next episode's URL with HEAD before binge-playing it;
// the probe must see the same redirect, or binge drops to source selection.
func TestPaywallAnswersTheHEADProbe(t *testing.T) {
	w := resolveWith(t, resolveCase{res: paywalled(), promo: trialPlan, clips: clipsIn(t, "en"), method: http.MethodHead})
	if loc := w.Header().Get("Location"); w.Code != http.StatusFound || !strings.HasPrefix(loc, "https://webtor.io/pub/stremio/paywall-en.mp4") {
		t.Errorf("HEAD: %d %q, want the same 302 as GET", w.Code, loc)
	}
}

// Nothing on sale (no catalog: self-hosted), or a plan with no trial the
// clip could honestly invite to, or no clip at all: the 404 of before.
func TestPaywallWithoutAnOfferIsThe404OfBefore(t *testing.T) {
	cases := map[string]resolveCase{
		"no offer":                {promo: nil, clips: clipsIn(t, "en")},
		"a plan without a trial":  {promo: &offer.Offer{Tier: "silver", PeriodDays: 30, URL: "https://checkout.example/silver"}, clips: clipsIn(t, "en")},
		"a trial with no clip":    {promo: trialPlan, clips: clipsIn(t)},
		"only a clip in another":  {promo: trialPlan, clips: clipsIn(t, "ru"), accountLang: lang("de")},
		"no clips directory read": {promo: trialPlan, clips: nil},
	}
	for name, rc := range cases {
		t.Run(name, func(t *testing.T) {
			rc.res = paywalled()
			w := resolveWith(t, rc)
			if w.Code != http.StatusNotFound {
				t.Errorf("status = %d (Location %q), want 404", w.Code, w.Header().Get("Location"))
			}
		})
	}
}

// Everything that is not the paywall keeps its answer: a paid (or debrid)
// link redirects to the backend, an empty one is a 404 — not the clip, even
// with a plan on sale — and a failure is a 500.
func TestNonPaywallOutcomesAreUnchanged(t *testing.T) {
	clips := clipsIn(t, "en")
	t.Run("resolved", func(t *testing.T) {
		w := resolveWith(t, resolveCase{res: &fakeResolver{res: &co.LinkResult{URL: "https://seeder.example/file.mkv"}}, promo: trialPlan, clips: clips})
		if w.Code != http.StatusFound || w.Header().Get("Location") != "https://seeder.example/file.mkv" {
			t.Errorf("%d %q, want 302 to the backend URL", w.Code, w.Header().Get("Location"))
		}
	})
	t.Run("resolved under HEAD", func(t *testing.T) {
		w := resolveWith(t, resolveCase{res: &fakeResolver{res: &co.LinkResult{URL: "https://seeder.example/file.mkv"}}, promo: trialPlan, clips: clips, method: http.MethodHead})
		if w.Code != http.StatusFound || w.Header().Get("Location") != "https://seeder.example/file.mkv" {
			t.Errorf("%d %q, want 302 to the backend URL", w.Code, w.Header().Get("Location"))
		}
	})
	for name, res := range map[string]*fakeResolver{
		"no result":    {},
		"an empty URL": {res: &co.LinkResult{}},
	} {
		t.Run(name, func(t *testing.T) {
			w := resolveWith(t, resolveCase{res: res, promo: trialPlan, clips: clips})
			if w.Code != http.StatusNotFound {
				t.Errorf("status = %d (Location %q), want 404", w.Code, w.Header().Get("Location"))
			}
		})
	}
	t.Run("a failure", func(t *testing.T) {
		w := resolveWith(t, resolveCase{res: &fakeResolver{err: errors.New("rest-api down")}, promo: trialPlan, clips: clips})
		if w.Code != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", w.Code)
		}
	})
	// A stream's magnet is the bare infohash, and rest-api refuses a bare
	// magnet of a private torrent it has not stored (api.ErrPrivateMagnet):
	// nothing to play, the client's condition and not our fault -- 404 and a
	// warning, not the 500 and "failed to resolve link" error of an outage.
	t.Run("a private torrent", func(t *testing.T) {
		hook := test.NewGlobal()
		defer hook.Reset()
		refusal := errors.Wrap(errors.Wrap(fmt.Errorf("%w url=%v", api.ErrPrivateMagnet, "http://rest-api.invalid/resource"),
			"failed to ensure resource"), "failed to generate webtor link")
		w := resolveWith(t, resolveCase{res: &fakeResolver{err: refusal}, promo: trialPlan, clips: clips})
		if w.Code != http.StatusNotFound {
			t.Errorf("status = %d (Location %q), want 404", w.Code, w.Header().Get("Location"))
		}
		for _, e := range hook.AllEntries() {
			if e.Level <= logrus.ErrorLevel || e.Message == "failed to resolve link" {
				t.Errorf("logged %s %q, want a warning", e.Level, e.Message)
			}
		}
		if e := hook.LastEntry(); e == nil || e.Level != logrus.WarnLevel {
			t.Errorf("last entry %v, want a warning", e)
		}
	})
	t.Run("a wrapped paywall is still the paywall", func(t *testing.T) {
		w := resolveWith(t, resolveCase{res: &fakeResolver{err: errors.Wrap(lr.ErrPlanRequired, "context")}, promo: trialPlan, clips: clips})
		if w.Code != http.StatusFound {
			t.Errorf("status = %d, want 302 to the clip", w.Code)
		}
	})
}

// What a resolve that failed for no fault of ours is recorded as: a player
// that left is 499, a magnet nobody has is 404, neither is an error line. A
// cancellation with the player still there is ours: the 500 of before.
func TestResolveFailuresThatAreNotOurs(t *testing.T) {
	canceled := errors.Wrap(errors.Wrap(context.Canceled, "failed to ensure resource"), "failed to generate webtor link")
	for _, c := range []struct {
		name  string
		err   error
		gone  bool
		code  int
		level logrus.Level
	}{
		{"the player left", canceled, true, web.StatusClientClosedRequest, logrus.InfoLevel},
		{"no metadata", errors.Wrap(co.ErrNoMetadata, "failed to ensure resource"), false, http.StatusNotFound, logrus.WarnLevel},
		{"canceled with the player there", canceled, false, http.StatusInternalServerError, logrus.ErrorLevel},
		{"a failure and the player left", errors.New("rest-api down"), true, http.StatusInternalServerError, logrus.ErrorLevel},
	} {
		t.Run(c.name, func(t *testing.T) {
			hook := test.NewGlobal()
			defer hook.Reset()
			w := resolveWith(t, resolveCase{res: &fakeResolver{err: c.err}, promo: trialPlan, clips: clipsIn(t, "en"), gone: c.gone})
			if w.Code != c.code {
				t.Errorf("status = %d, want %d", w.Code, c.code)
			}
			if e := hook.LastEntry(); e == nil || e.Level != c.level {
				t.Errorf("last entry %v, want level %s", e, c.level)
			}
		})
	}
}

// rest-api's refusal of a private torrent is a decision about this user, not
// an outage: a 403 and a warning. A coded private_magnet stays the 404 above.
func TestStremioResolvePrivateRefusalIs403(t *testing.T) {
	for name, c := range map[string]struct {
		err  *api.PrivateError
		want int
	}{
		"private_torrent": {&api.PrivateError{Status: http.StatusForbidden, Code: "private_torrent", Reason: "no_record"}, http.StatusForbidden},
		"private_magnet":  {&api.PrivateError{Status: http.StatusUnprocessableEntity, Code: "private_magnet"}, http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			hook := test.NewGlobal()
			defer hook.Reset()
			w := resolveWith(t, resolveCase{res: &fakeResolver{err: errors.Wrap(c.err, "failed to look up resource")}, promo: trialPlan, clips: clipsIn(t, "en")})
			if w.Code != c.want {
				t.Errorf("status = %d (Location %q), want %d", w.Code, w.Header().Get("Location"), c.want)
			}
			for _, e := range hook.AllEntries() {
				if e.Level <= logrus.ErrorLevel {
					t.Errorf("logged %s %q, want a warning", e.Level, e.Message)
				}
			}
		})
	}
}

// A re-rendered clip must be a new URL, or the CDN keeps serving the old
// one: the query carries a digest of the file.
func TestClipURLChangesWithTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "paywall-en.mp4")
	url := func() string {
		p, err := loadPaywallClips(dir, "https://webtor.io/")
		if err != nil {
			t.Fatal(err)
		}
		u, _, ok := p.pick(trialPlan, "en", false)
		if !ok {
			t.Fatal("no clip picked")
		}
		return u
	}
	if err := os.WriteFile(path, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := url()
	if err := os.WriteFile(path, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	if second := url(); second == first {
		t.Errorf("both renders give %q", first)
	}
	if !strings.HasPrefix(first, "https://webtor.io/pub/stremio/paywall-en.mp4?v=") {
		t.Errorf("URL = %q: the domain's trailing slash must not double", first)
	}
}

func TestMissingClipsDirectoryIsNoClips(t *testing.T) {
	p, err := loadPaywallClips(filepath.Join(t.TempDir(), "absent"), "https://webtor.io")
	if err != nil {
		t.Fatalf("a deployment without clips must start: %v", err)
	}
	if _, _, ok := p.pick(trialPlan, "en", false); ok {
		t.Error("picked a clip that does not exist")
	}
}
