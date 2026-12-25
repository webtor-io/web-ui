package vault

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"

	"github.com/webtor-io/web-ui/models/pgtest"
)

// RepairFunding counts funded_vp from the funded pledges and takes the expired
// mark off what they cover, and touches nothing else.
func TestRepairFunding(t *testing.T) {
	db := pgtest.Start(t)
	if _, err := db.Exec(`
		INSERT INTO "user" (email) SELECT n || '@example.com' FROM generate_series(1, 3) n;
		INSERT INTO vault.resource (resource_id, name, required_vp, funded_vp, funded, expired, expired_at, funded_at) VALUES
			('paid',    '', 5.1, 0,    false, true,  now(), NULL),
			('short',   '', 5.1, 5.1,  true,  false, NULL, '2026-01-01'),
			('left',    '', 5.1, 10.2, true,  false, NULL, '2026-01-01'),
			('right',   '', 5.1, 5.1,  true,  false, NULL, '2026-01-01'),
			('marked',  '', 5.1, 5.1,  false, true,  now(), NULL),
			('part',    '', 5.1, 0,    false, true,  now(), NULL),
			('lost',    '', 5.1, 5.1,  false, true,  now(), NULL),
			('nobody',  '', 5.1, 0,    false, true,  now(), NULL),
			('ghost',   '', 5.1, 5.1,  true,  false, NULL, '2026-01-01');
		INSERT INTO vault.pledge (resource_id, user_id, amount, funded)
			SELECT r, u.user_id, CASE r WHEN 'part' THEN 1 ELSE 5.1 END, f
			FROM (VALUES ('paid', 1, true), ('paid', 2, false), ('short', 1, true), ('short', 2, true), ('short', 3, false),
				('left', 1, true), ('marked', 1, true), ('right', 1, true), ('part', 1, true), ('lost', 1, false), ('ghost', 1, false)) x(r, n, f)
			JOIN "user" u ON u.email = x.n || '@example.com'`); err != nil {
		t.Fatal(err)
	}
	ids, err := RepairFunding(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ids, " "); got != "left marked paid part short" {
		t.Errorf("repaired %q, want left marked paid part short", got)
	}
	var got string
	if _, err := db.QueryOne(pg.Scan(&got), `
		SELECT string_agg(concat_ws(' ', resource_id, funded_vp, CASE WHEN funded THEN 'funded' END, CASE WHEN expired THEN 'expired' END,
			CASE WHEN expired_at IS NOT NULL THEN 'dated' END, CASE WHEN funded_at = '2026-01-01' THEN 'old' WHEN funded_at IS NOT NULL THEN 'new' END), '; ' ORDER BY resource_id)
		FROM vault.resource`); err != nil {
		t.Fatal(err)
	}
	want := "ghost 5.1 funded old; left 5.1 funded old; lost 5.1 expired dated; marked 5.1 funded new; nobody 0 expired dated; paid 5.1 funded new; part 1 expired dated; right 5.1 funded old; short 10.2 funded old"
	if got != want {
		t.Errorf("after:\n%s\nwant\n%s", got, want)
	}
	if ids, err := RepairFunding(context.Background(), db); err != nil || len(ids) != 0 {
		t.Errorf("again: repaired %v, %v; want nothing", ids, err)
	}
}

// Two clicks on one torrent at once both make its row: the second gets the
// first one's as it is, not an error.
func TestCreateResourceTwice(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	const hash = "0123456789abcdef0123456789abcdef01234567"
	if r, err := CreateResource(ctx, db, hash, 1, "first"); err != nil || r.RequiredVP != 1 || r.Name != "first" {
		t.Fatalf("%+v, %v", r, err)
	}
	if _, err := db.Exec(`UPDATE vault.resource SET funded_vp = 1, funded = true`); err != nil {
		t.Fatal(err)
	}
	r, err := CreateResource(ctx, db, hash, 2, "second")
	if err != nil {
		t.Fatal(err)
	}
	if r.RequiredVP != 1 || r.Name != "first" || !r.Funded {
		t.Errorf("%+v, want the first row", r)
	}
}

// What goes at the end of a trial's days, besides what the periods take: a copy
// with no pledge left whose trial is over, whether the pledge ended with it or
// was removed by hand before. A pledge of anybody's keeps it, and one removed
// after somebody's trial had ended leaves the ordinary day.
func TestGetExpiredResourcesFreeCopy(t *testing.T) {
	db := pgtest.Start(t)
	if _, err := db.Exec(`
		INSERT INTO "user" (email) VALUES ('a@example.com'), ('b@example.com');
		INSERT INTO vault.resource (resource_id, name, required_vp, funded_vp, vaulted, expired, expired_at)
			SELECT id, '', 1, 0, true, expired_at IS NOT NULL, expired_at FROM (VALUES
			('ended with its pledge', now() - interval '1 minute'),
			('removed before the end', now() - interval '2 hours'),
			('its days still run', now() - interval '2 hours'),
			('a paid one removed later', now() - interval '1 hour'),
			('still on its way', now() - interval '2 hours'),
			('another kind of reward', now() - interval '2 hours'),
			('somebody waits for points', now() - interval '2 hours'),
			('paid for', NULL::timestamptz),
			('the ordinary day is over', now() - interval '25 hours')) r(id, expired_at);
		INSERT INTO reward (user_id, kind, resource_id, email_norm, days, ends_at)
			SELECT user_id, kind, id, '', 3, ends_at FROM "user", (VALUES
			('ended with its pledge', 'vault', now() - interval '1 minute'),
			('removed before the end', 'vault', now() - interval '1 minute'),
			('its days still run', 'vault', now() + interval '1 hour'),
			('a paid one removed later', 'vault', now() - interval '25 hours'),
			('still on its way', 'vault', NULL),
			('another kind of reward', 'film', now() - interval '1 minute'),
			('somebody waits for points', 'vault', now() - interval '1 minute'),
			('paid for', 'vault', now() - interval '1 minute')) r(id, kind, ends_at)
			WHERE email = 'a@example.com';
		INSERT INTO vault.pledge (resource_id, user_id, amount, funded)
			SELECT id, user_id, 1, funded FROM "user", (VALUES ('somebody waits for points', false), ('paid for', true)) p(id, funded)
			WHERE email = 'b@example.com'`); err != nil {
		t.Fatal(err)
	}
	rs, err := GetExpiredResources(context.Background(), db, 7*24*time.Hour, 24*time.Hour, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rs {
		got = append(got, r.ResourceID)
	}
	slices.Sort(got)
	want := []string{"ended with its pledge", "removed before the end", "the ordinary day is over"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
