package action

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
	csrf "github.com/utrack/gin-csrf"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"

	sess "github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/web"
)

const (
	filmTorrent = "4000000000000000000000000000000000000001"
	filmFile    = "5000000000000000000000000000000000000001"
	otherID     = "6000000000000000000000000000000000000001"
)

type trialCatalog struct{}

func (trialCatalog) Catalog(context.Context) (*payments.Catalog, error) {
	return &payments.Catalog{
		Tiers:  []payments.Tier{{TierID: 2, Name: "silver", DownloadRate: new(int64(50))}},
		Prices: []payments.Price{{TierID: 2, TierName: "silver", PeriodDays: 30, IsPromo: true, TrialDays: 7}},
	}, nil
}

// filmEnv is the route on a real reward service and Postgres, behind the
// session and its CSRF check, as every page's.
type filmEnv struct {
	db     *pg.DB
	r      *gin.Engine
	token  string
	cookie string
}

func newFilmEnv(t *testing.T) *filmEnv {
	t.Helper()
	e := &filmEnv{db: pgtest.Start(t)}
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range reward.RegisterFlags(claims.RegisterClientFlags(auth.RegisterFlags(sess.RegisterFlags(common.RegisterFlags(nil))))) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--rewards", "--grace-rules-enabled", "--claims-provider-host=cp", "--override-user-email=",
		"--secret=0123456789abcdef0123456789abcdef", "--session-redis-host="}); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	offers := offer.New(trialCatalog{}, func(string, int, bool) string { return "https://checkout.example/" })
	offers.Refresh(context.Background())
	db := pgtest.CS(t, e.db)

	gin.SetMode(gin.TestMode)
	e.r = gin.New()
	e.r.Use(web.ErrorHandler(nil))
	if err := sess.RegisterHandler(c, e.r, nil); err != nil {
		t.Fatal(err)
	}
	e.r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, csrf.GetToken(c)) })
	RegisterFilm(e.r, db, reward.New(c, db, offers, false))

	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	e.token, e.cookie = w.Body.String(), w.Header().Get("Set-Cookie")
	return e
}

// filmUser is who asks: an account, or a guest without an id.
type filmUser struct {
	id uuid.UUID
	d  *claims.Data
}

// filmTerms are the claims of a free account that can try so many files.
func filmTerms(tries uint32) *claims.Data {
	return claimstest.Free(&proto.Trial{Kind: proto.TrialKind_TRIAL_KIND_FILM, Resources: tries, Days: 4, Rate: new(uint64(40))})
}

func (e *filmEnv) user(t *testing.T, d *claims.Data) filmUser {
	t.Helper()
	u := filmUser{d: d}
	if _, err := e.db.QueryOne(pg.Scan(&u.id), `INSERT INTO "user" (email) VALUES (?) RETURNING user_id`, uuid.NewV4().String()+"@example.com"); err != nil {
		t.Fatal(err)
	}
	return u
}

// send is a script's request from u's page.
func (e *filmEnv) send(method, token string, u filmUser, torrent, file string) *httptest.ResponseRecorder {
	form := url.Values{"resource-id": {torrent}, "item-id": {file}}
	req := httptest.NewRequest(method, "/stream-video/film", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Cookie", e.cookie)
	req.Header.Set("X-CSRF-TOKEN", token)
	ctx := context.WithValue(req.Context(), claims.Context{}, u.d)
	if u.id != uuid.Nil {
		ctx = context.WithValue(ctx, auth.UserContext{}, &models.User{UserID: u.id, Email: u.id.String() + "@example.com"})
	}
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req.WithContext(nextstep.WithAssignment(ctx, nextstep.Assignment{Bucket: 3, Arm: nextstep.ArmControl})))
	return w
}

// press is the popup's button.
func (e *filmEnv) press(t *testing.T, u filmUser, torrent, file string, want int) {
	t.Helper()
	if w := e.send(http.MethodPost, e.token, u, torrent, file); w.Code != want || w.Body.Len() != 0 {
		t.Errorf("%s of %s: %d %q, want %d and no body", file, torrent, w.Code, w.Body, want)
	}
}

func (e *filmEnv) rows(t *testing.T) []models.Reward {
	t.Helper()
	var rs []models.Reward
	if err := e.db.Model(&rs).Order("started_at").Select(); err != nil {
		t.Fatal(err)
	}
	return rs
}

func startedLines(hook *logtest.Hook) (lines []*log.Entry) {
	for _, e := range hook.AllEntries() {
		if e.Message == "reward started" {
			lines = append(lines, e)
		}
	}
	return lines
}

// One press is one try, on the file it was pressed for: its days run from now
// at the terms' speed, whichever arm the browser is in, since only the offer
// asks the arm. The same press again changes nothing, though another try is
// left; another file is another try.
func TestFilmStart(t *testing.T) {
	e := newFilmEnv(t)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	u := e.user(t, filmTerms(2))
	e.press(t, u, filmTorrent, filmFile, http.StatusNoContent)
	rs := e.rows(t)
	if len(rs) != 1 {
		t.Fatalf("rows %+v, want one", rs)
	}
	r := rs[0]
	if r.UserID != u.id || r.Kind != reward.KindFilm || r.ResourceID == nil || *r.ResourceID != filmTorrent || r.ContentID == nil || *r.ContentID != filmFile ||
		r.Days != 4 || r.Rate == nil || *r.Rate != 40 || r.NxBucket == nil || *r.NxBucket != 3 {
		t.Errorf("row %+v", r)
	}
	if r.EndsAt == nil || (time.Until(*r.EndsAt)-4*24*time.Hour).Abs() > time.Minute {
		t.Errorf("ends at %v, want 4 days from now", r.EndsAt)
	}
	lines := startedLines(hook)
	if len(lines) != 1 {
		t.Fatalf("%d lines in the log, want one", len(lines))
	}
	if d := lines[0].Data; lines[0].Level != log.InfoLevel || len(d) != 3 || d["kind"] != reward.KindFilm || d["surface"] != "grace" || d["user_id"] != u.id {
		t.Errorf("logged %v %v", lines[0].Level, d)
	}

	e.press(t, u, filmTorrent, filmFile, http.StatusNoContent)
	if rs := e.rows(t); len(rs) != 1 || len(startedLines(hook)) != 1 {
		t.Errorf("pressed again: rows %+v, %d lines", rs, len(startedLines(hook)))
	}
	e.press(t, u, filmTorrent, otherID, http.StatusNoContent)
	if rs := e.rows(t); len(rs) != 2 {
		t.Errorf("the second try: rows %+v, want 2", rs)
	}
	e.press(t, u, otherID, filmFile, http.StatusConflict)
	if rs := e.rows(t); len(rs) != 2 {
		t.Errorf("no tries left: rows %+v, want 2", rs)
	}
}

// Presses at once, a double one or two tabs: they wait for each other and take
// one try, though the terms give more, and none is told it was refused.
func TestFilmPressesAtOnce(t *testing.T) {
	e := newFilmEnv(t)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	u := e.user(t, filmTerms(3))
	ctx := context.Background()
	tx, err := e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Close() }()
	if err := models.AdvisoryXactLock(ctx, tx, "reward:"+u.id.String()+"@example.com"); err != nil {
		t.Fatal(err)
	}
	const presses = 3
	codes := make(chan int, presses)
	for range presses {
		go func() { codes <- e.send(http.MethodPost, e.token, u, filmTorrent, filmFile).Code }()
	}
	for deadline, n := time.Now().Add(20*time.Second), 0; n != presses; time.Sleep(10 * time.Millisecond) {
		if _, err := e.db.QueryOne(pg.Scan(&n), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d presses wait for the address", n, presses)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for range presses {
		if code := <-codes; code != http.StatusNoContent {
			t.Errorf("%d, want 204", code)
		}
	}
	if rs := e.rows(t); len(rs) != 1 || len(startedLines(hook)) != 1 {
		t.Errorf("rows %+v, %d lines; want one of each", rs, len(startedLines(hook)))
	}
}

// Nothing but an account's own press on a file spends its try: every other
// request is answered without a row, and a try already spent stays the only one.
func TestFilmStartSpendsNothingElse(t *testing.T) {
	e := newFilmEnv(t)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	spent := func(t *testing.T, u filmUser, file, ends string) filmUser {
		if _, err := e.db.Exec(`INSERT INTO reward (user_id, kind, resource_id, content_id, email_norm, days, rate, ends_at)
			VALUES (?0, 2, ?1, ?2, ?0::text || '@example.com', 4, 40, now() + ?3::interval)`, u.id, filmTorrent, file, ends); err != nil {
			t.Fatal(err)
		}
		return u
	}
	onPlan := filmTerms(1)
	onPlan.Context.Tier.Id = 2
	free := e.user(t, filmTerms(1))
	for _, c := range []struct {
		name          string
		u             filmUser
		method, token string // "": the page's own
		torrent, file string // "": the file's own
		want          int
	}{
		{name: "a guest", u: filmUser{d: filmTerms(1)}, want: http.StatusUnauthorized},
		{name: "an account on a plan", u: e.user(t, onPlan), want: http.StatusNoContent},
		{name: "an account whose claims are not known", u: e.user(t, nil), want: http.StatusNoContent},
		{name: "no terms", u: e.user(t, claimstest.Free()), want: http.StatusConflict},
		{name: "an item that is none", u: free, file: "item-1", want: http.StatusBadRequest},
		{name: "no item", u: free, file: " ", want: http.StatusBadRequest},
		{name: "a torrent that is none", u: free, torrent: "torrent", want: http.StatusBadRequest},
		{name: "an id no start asks about", u: free, torrent: strings.ToUpper("a" + filmTorrent[1:]), want: http.StatusBadRequest},
		{name: "a link to the route", u: free, method: http.MethodGet, want: http.StatusNotFound},
		{name: "a form of another site", u: free, token: "forged", want: http.StatusBadRequest},
		{name: "its days are over", u: spent(t, e.user(t, filmTerms(2)), filmFile, "-1 hour"), want: http.StatusConflict},
		{name: "running on another file", u: spent(t, e.user(t, filmTerms(1)), otherID, "1 day"), want: http.StatusConflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			or := func(v, own string) string {
				if v == "" {
					return own
				}
				return v
			}
			before := len(e.rows(t))
			w := e.send(or(c.method, http.MethodPost), or(c.token, e.token), c.u, or(c.torrent, filmTorrent), or(c.file, filmFile))
			if w.Code != c.want {
				t.Errorf("%d, want %d", w.Code, c.want)
			}
			if after := len(e.rows(t)); after != before || len(startedLines(hook)) != 0 {
				t.Errorf("%d rows, were %d; %d lines", after, before, len(startedLines(hook)))
			}
		})
	}
	// The account of the refused requests still has its try.
	e.press(t, free, filmTorrent, filmFile, http.StatusNoContent)

	// What cannot be read is an error, not a spent try.
	if _, err := e.db.Exec(`ALTER TABLE reward RENAME TO gone`); err != nil {
		t.Fatal(err)
	}
	hook.Reset()
	e.press(t, free, filmTorrent, filmFile, http.StatusInternalServerError)
	if es := hook.AllEntries(); len(es) != 1 || es[0].Level != log.ErrorLevel {
		t.Errorf("logged %v, want one error", es)
	}

	// Without a database there are no tries at all.
	bare := gin.New()
	RegisterFilm(bare, &cs.PG{}, nil)
	e.r = bare
	e.press(t, free, filmTorrent, filmFile, http.StatusNotFound)
}
