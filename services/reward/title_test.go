package reward

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/nextstep"
)

// titles are the claims of a free account that may choose so many titles.
func titles(n uint32) *claims.Data { return claimstest.Free(terms(KindStremio, n)) }

// chosen is a try on the title started so long ago, over in ends.
func chosen(title string, ago, ends time.Duration) models.Reward {
	return models.Reward{Kind: KindStremio, ContentID: &title, StartedAt: time.Now().Add(-ago), EndsAt: in(ends), Days: 5, Rate: new(uint64(40))}
}

func TestTitle(t *testing.T) {
	db := pgtest.Start(t)
	s := newOpen(t, db)
	const day = 24 * time.Hour
	// plays: a press gets the video; change: only because the latest try may
	// still move here.
	type want struct {
		state         State
		plays, change bool
		left, days    int
		rate          uint64
	}
	free := want{StateAvailable, true, false, 1, 3, 50}
	here, moves, spent := want{StateActive, true, false, 0, 5, 40}, want{StateUsed, true, true, 0, 5, 40}, want{StateUsed, false, false, 0, 3, 50}
	over := want{StateUsed, false, false, 0, 5, 40}
	for _, c := range []struct {
		name  string
		d     *claims.Data
		own   []models.Reward
		alias []models.Reward // taken by another account of the same mailbox
		asked map[string]want
	}{
		{name: "nothing chosen", asked: map[string]want{"tt1": free}},
		{name: "just chosen", own: []models.Reward{chosen("tt1", 10*time.Minute, day)}, asked: map[string]want{"tt1": here, "tt2": moves}},
		{name: "chosen a while ago", own: []models.Reward{chosen("tt1", 31*time.Minute, day)}, asked: map[string]want{"tt1": here, "tt2": spent}},
		{name: "its days are over", own: []models.Reward{chosen("tt1", 5*day, -time.Hour)}, asked: map[string]want{"tt1": over, "tt2": spent}},
		{name: "ended early", own: []models.Reward{chosen("tt1", 10*time.Minute, -time.Minute)}, asked: map[string]want{"tt1": over, "tt2": spent}},
		{name: "chosen by the mailbox's other account", alias: []models.Reward{chosen("tt1", 10*time.Minute, day)}, asked: map[string]want{"tt1": free, "tt2": free}},
		{name: "one of two chosen", d: titles(2), own: []models.Reward{chosen("tt1", 10*time.Minute, day)},
			asked: map[string]want{"tt1": here, "tt2": {StateAvailable, true, false, 1, 3, 50}}},
		// The latest is what moves.
		{name: "two chosen", d: titles(2), own: []models.Reward{chosen("tt1", 50*time.Minute, day), chosen("tt3", 10*time.Minute, day)},
			asked: map[string]want{"tt1": here, "tt2": moves, "tt3": here}},
		// Another try does not move to a title whose own is over: the over one is found first.
		{name: "one over, one just chosen", d: titles(2), own: []models.Reward{chosen("tt1", 5*day, -time.Hour), chosen("tt3", 10*time.Minute, day)},
			asked: map[string]want{"tt1": over, "tt2": moves}},
		{name: "no terms any more", d: noTerms, own: []models.Reward{chosen("tt1", 10*time.Minute, day)},
			asked: map[string]want{"tt1": here, "tt2": {state: StateNone}}},
		{name: "on a plan", d: paid, own: []models.Reward{chosen("tt1", 10*time.Minute, day)},
			asked: map[string]want{"tt1": {state: StateNone}, "tt2": {state: StateNone}}},
	} {
		name := uuid.NewV4().String()
		u, alias := addUser(t, db, name+"@example.com"), addUser(t, db, name+"+1@example.com")
		for _, r := range c.own {
			add(t, db, u, r)
		}
		for _, r := range c.alias {
			add(t, db, alias, r)
		}
		if c.d == nil {
			c.d = titles(1)
		}
		for id, want := range c.asked {
			got, err := s.Title(context.Background(), u, c.d, id)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != want.state || got.Plays() != want.plays || (got.Change != nil) != want.change || got.Left() != want.left ||
				got.Days != want.days || got.Rate != want.rate {
				t.Errorf("%s, %s: %+v, change %+v; want %+v", c.name, id, got.Status, got.Change, want)
			}
			if own := rewardsOf(t, db, u); want.change && got.Change.RewardID != own[len(own)-1].RewardID {
				t.Errorf("%s, %s: %+v moves, want the latest", c.name, id, got.Change)
			}
		}
	}

	var none *Title
	if none.Plays() || none.Left() != 0 || none.ChangeMinutes() != 30 {
		t.Error("a title nobody read must not play")
	}
}

// Asked about no title: how many may still be chosen, and once none may, the try
// that runs, whatever closes the offers.
func TestTitleOfNoneInParticular(t *testing.T) {
	db := pgtest.Start(t)
	s := newOpen(t, db)
	const day = 24 * time.Hour
	run, run3, over := chosen("tt1", 10*time.Minute, day), chosen("tt3", 10*time.Minute, day), chosen("tt1", 5*day, -time.Hour)
	for _, c := range []struct {
		name  string
		guest bool
		d     *claims.Data
		own   []models.Reward
		state State
		title string // of Reward
		left  int
	}{
		{name: "a guest", guest: true, state: StateAvailable, left: 1},
		{name: "nothing chosen", state: StateAvailable, left: 1},
		{name: "running", own: []models.Reward{run}, state: StateActive, title: "tt1"},
		{name: "running, no terms", d: noTerms, own: []models.Reward{run}, state: StateActive, title: "tt1"},
		{name: "over", own: []models.Reward{over}, state: StateUsed},
		{name: "one of two is over", d: titles(2), own: []models.Reward{over}, state: StateAvailable, left: 1},
		// What a press on another title does: it spends the try that is left.
		{name: "one of two is running", d: titles(2), own: []models.Reward{run}, state: StateAvailable, left: 1},
		{name: "two of two, one running", d: titles(2), own: []models.Reward{over, run3}, state: StateActive, title: "tt3"},
		{name: "on a plan", d: paid, own: []models.Reward{run}, state: StateNone},
	} {
		u := &auth.User{}
		if !c.guest {
			u = addUser(t, db, uuid.NewV4().String()+"@example.com")
		}
		for _, r := range c.own {
			add(t, db, u, r)
		}
		if c.d == nil {
			c.d = titles(1)
		}
		got, err := s.Title(context.Background(), u, c.d, "")
		if err != nil {
			t.Fatal(err)
		}
		title := ""
		if got.Reward != nil {
			title = *got.Reward.ContentID
		}
		if got.State != c.state || title != c.title || got.Change != nil || got.Left() != c.left {
			t.Errorf("%s: %+v on %q, want %s on %q, %d left", c.name, got.Status, title, c.state, c.title, c.left)
		}
	}

	exec(t, db, `ALTER TABLE reward RENAME TO gone`)
	if got, err := s.Title(context.Background(), &auth.User{ID: uuid.NewV4()}, titles(1), "tt1"); err == nil {
		t.Errorf("what cannot be read is %+v, want an error", got)
	}
}

func TestChooseTitle(t *testing.T) {
	db := pgtest.Start(t)
	s := newOpen(t, db)
	// The bucket of a player's request is not the account's browser's.
	ctx := nextstep.WithAssignment(context.Background(), nextstep.Assignment{Bucket: 7, Arm: nextstep.ArmControl})
	choose := func(u *auth.User, d *claims.Data, title, want string) {
		t.Helper()
		got, err := s.ChooseTitle(ctx, u, d, title)
		if got != want || (want == "") != errors.Is(err, ErrUnavailable) || want != "" && err != nil {
			t.Errorf("%s: %q, %v; want %q", title, got, err, want)
		}
	}
	// on checks the account's rows, by title and in the order they began.
	on := func(u *auth.User, want ...string) []models.Reward {
		t.Helper()
		rs := rewardsOf(t, db, u)
		if len(rs) != len(want) {
			t.Fatalf("rows %+v, want on %q", rs, want)
		}
		for i, r := range rs {
			if r.Kind != KindStremio || r.ResourceID != nil || r.ContentID == nil || *r.ContentID != want[i] {
				t.Errorf("row %+v, want on %s", r, want[i])
			}
		}
		return rs
	}
	age := func(u *auth.User, by string) {
		exec(t, db, `UPDATE reward SET started_at = started_at - ?::interval, ends_at = ends_at - ?::interval WHERE user_id = ?`, by, by, u.ID)
	}

	u := addUser(t, db, "a@example.com")
	choose(u, titles(1), "tt1", TitleStarted)
	r := on(u, "tt1")[0]
	if r.Days != 3 || deref(r.Rate) != 50 || r.NxBucket != nil || r.EndsAt == nil || (time.Until(*r.EndsAt)-72*time.Hour).Abs() > time.Minute {
		t.Errorf("row %+v, want 3 days from now at 50, no bucket", r)
	}
	choose(u, titles(1), "tt1", TitleOpen)
	on(u, "tt1")
	age(u, "10 minutes")
	before := on(u, "tt1")[0]
	choose(u, titles(1), "tt2", TitleChanged)
	if after := on(u, "tt2")[0]; !after.StartedAt.Equal(before.StartedAt) || !after.EndsAt.Equal(*before.EndsAt) {
		t.Errorf("moved: %+v, was %+v; want the same days", after, before)
	}
	// Back and forth as often as one likes, inside the same half an hour.
	choose(u, titles(1), "tt1", TitleChanged)
	age(u, "21 minutes")
	choose(u, titles(1), "tt2", "")
	choose(u, titles(1), "tt1", TitleOpen)
	on(u, "tt1")

	// A try that is left goes before the latest one moves.
	two := addUser(t, db, "two@example.com")
	choose(two, titles(2), "tt1", TitleStarted)
	age(two, "10 minutes")
	choose(two, titles(2), "tt2", TitleStarted)
	on(two, "tt1", "tt2")
	choose(two, titles(2), "tt3", TitleChanged)
	on(two, "tt1", "tt3")

	// An account on another address of the same mailbox has a try of its own.
	other := addUser(t, db, "a+1@example.com")
	choose(other, titles(1), "tt1", TitleStarted)
	on(other, "tt1")
	plan := addUser(t, db, "plan@example.com")
	choose(plan, paid, "tt1", "")
	on(plan)
	if got, err := s.ChooseTitle(ctx, plan, titles(1), ""); err == nil || errors.Is(err, ErrUnavailable) {
		t.Errorf("on nothing: %q, %v; want an error of its own", got, err)
	}
	on(plan)
	if _, err := newService(t, open, &cs.PG{}, promo(7), true).ChooseTitle(ctx, u, titles(1), "tt1"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("without a database: %v, want ErrUnavailable", err)
	}
}

// Requests at once, of one press or of two: one row, and everybody is told what
// became of theirs.
func TestChooseTitleUnderARace(t *testing.T) {
	db := pgtest.Start(t)
	s := newOpen(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, c := range []struct {
		name   string
		titles [2]string
		second string
	}{
		{"one title", [2]string{"tt1", "tt1"}, TitleOpen},
		{"two titles", [2]string{"tt1", "tt2"}, TitleChanged},
	} {
		u := addUser(t, db, uuid.NewV4().String()+"@example.com")
		// Both have read that the title is to be had before either writes.
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := models.AdvisoryXactLock(ctx, tx, "reward:"+u.ID.String()); err != nil {
			t.Fatal(err)
		}
		got := map[string]int{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, title := range c.titles {
			wg.Go(func() {
				outcome, err := s.ChooseTitle(ctx, u, titles(1), title)
				if err != nil {
					t.Errorf("%s: %s: %v", c.name, title, err)
				}
				mu.Lock()
				defer mu.Unlock()
				got[outcome]++
			})
		}
		for waiting := 0; waiting < 2; time.Sleep(5 * time.Millisecond) {
			if _, err := db.QueryOneContext(ctx, pg.Scan(&waiting),
				`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`); err != nil {
				t.Fatalf("%s: the requests never waited: %v", c.name, err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if len(got) != 2 || got[TitleStarted] != 1 || got[c.second] != 1 {
			t.Errorf("%s: %v, want started and %s", c.name, got, c.second)
		}
		if rs := rewardsOf(t, db, u); len(rs) != 1 {
			t.Errorf("%s: rows %+v, want one", c.name, rs)
		}
	}
}
