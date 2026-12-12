package main

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
)

// enrich link-kinds asks rest-api once, in order, for each library link
// without a kind, and for nothing else: not a link no library holds, not a
// link with a kind, not a torrent. A dry run writes nothing; a 404 and a
// failed lookup leave NULL without asking again in the same run.
func TestBackfillLinkKinds(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	const (
		failing  = "a71016d624820000000000000000000000000000"
		clip     = "a71016d624820000000000000000000000000001"
		unknown  = "a71016d624820000000000000000000000000002"
		orphan   = "a71016d624820000000000000000000000000003" // in no library
		kinded   = "a71016d624820000000000000000000000000004"
		aTorrent = "0123456789abcdef0123456789abcdef01234567"
	)
	var u uuid.UUID
	if _, err := db.QueryOne(pg.Scan(&u), `INSERT INTO "user" (email) VALUES ('link-kinds@example.com') RETURNING user_id`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{failing, clip, unknown, orphan, kinded, aTorrent} {
		if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, 'x', 1, 1)`, id); err != nil {
			t.Fatal(err)
		}
		if id == orphan {
			continue
		}
		if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name) VALUES (?, ?, 'x')`, u, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE torrent_resource SET link_kind = 'direct' WHERE resource_id = ?`, kinded); err != nil {
		t.Fatal(err)
	}

	var asked []string
	get := func(_ context.Context, id string) (*api.Resource, error) {
		asked = append(asked, id)
		switch id {
		case failing:
			return nil, errors.New("rest-api is down")
		case clip:
			return &api.Resource{Link: &api.ResourceLink{Kind: api.LinkKindClip, Host: "v.example"}}, nil
		}
		return nil, nil // 404
	}
	run := func(dry bool, want ...string) {
		t.Helper()
		asked = nil
		if err := backfillLinkKinds(ctx, db, get, dry); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(asked, want) {
			t.Errorf("dry %v: asked %v, want %v", dry, asked, want)
		}
	}
	kinds := func() string {
		t.Helper()
		var s string
		if _, err := db.QueryOne(pg.Scan(&s), `SELECT string_agg(coalesce(link_kind, '-') || ' ' || coalesce(link_host, '-'), ', ' ORDER BY resource_id)
			FROM torrent_resource WHERE resource_id LIKE 'a71016d62482%'`); err != nil {
			t.Fatal(err)
		}
		return s
	}
	const before = "- -, - -, - -, - -, direct -"

	run(true, failing, clip, unknown)
	if got := kinds(); got != before {
		t.Errorf("a dry run wrote: %s", got)
	}
	run(false, failing, clip, unknown)
	if got, want := kinds(), "- -, clip v.example, - -, - -, direct -"; got != want {
		t.Errorf("kinds %s, want %s", got, want)
	}
	run(false, failing, unknown)
}
