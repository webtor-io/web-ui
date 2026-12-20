package models

import (
	"context"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/webtor-io/web-ui/models/pgtest"
)

// A run killed mid-way (deploy, OOM, a deadline) leaves its row Processing;
// past the expire bound the next call takes it, as it takes a Done row. A
// fresh Processing row stays the run's own.
func TestTryInsertOrLockMediaInfoStaleProcessing(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	const expire = 24 * time.Hour

	put := func(id string, st MediaInfoStatus, age time.Duration) {
		t.Helper()
		// The trigger moves updated_at on UPDATE only: an INSERT keeps the age.
		if _, err := db.Exec(`INSERT INTO media_info (resource_id, status, updated_at) VALUES (?, ?, now() - ?::interval)`,
			id, int16(st), age.String()); err != nil {
			t.Fatal(err)
		}
	}
	lock := func(id string) *MediaInfo {
		t.Helper()
		mi, err := TryInsertOrLockMediaInfo(ctx, db, id, expire, false)
		if err != nil {
			t.Fatalf("lock %s: %v", id, err)
		}
		return mi
	}

	if lock("new") == nil {
		t.Fatal("a new resource: not locked")
	}
	if lock("new") != nil {
		t.Fatal("a run in progress was taken a second time")
	}

	put("stale", MediaInfoStatusProcessing, 25*time.Hour)
	if mi := lock("stale"); mi == nil || mi.Status != int16(MediaInfoStatusProcessing) {
		t.Fatalf("a Processing row 25h old: got %+v, want locked", mi)
	}
	var secs float64
	if _, err := db.QueryOne(pg.Scan(&secs), `SELECT extract(epoch FROM now() - updated_at) FROM media_info WHERE resource_id = 'stale'`); err != nil {
		t.Fatal(err)
	}
	if age := time.Duration(secs * float64(time.Second)); age > time.Minute {
		t.Errorf("updated_at of the taken row is %v old, want fresh", age)
	}
	if lock("stale") != nil {
		t.Error("the taken row was taken again")
	}

	put("running", MediaInfoStatusProcessing, 23*time.Hour)
	if lock("running") != nil {
		t.Error("a Processing row 23h old was taken")
	}

	put("done", MediaInfoStatusDone, 25*time.Hour)
	if lock("done") == nil {
		t.Error("a Done row 25h old: not locked")
	}

	// A lifted ban sends no event: a Forbidden row is retried daily, not on
	// every call while the ban holds.
	put("forbidden-young", MediaInfoStatusForbidden, 23*time.Hour)
	if lock("forbidden-young") != nil {
		t.Error("a Forbidden row 23h old was taken")
	}
	put("forbidden-old", MediaInfoStatusForbidden, 25*time.Hour)
	if lock("forbidden-old") == nil {
		t.Error("a Forbidden row 25h old: not locked")
	}
}
