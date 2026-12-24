package vault

import (
	"context"
	"strings"
	"testing"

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
