package models

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-pg/pg/v10"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
)

// One validator for every surface (design §4.2): 1–64 runes after NFC, no
// "/", "\" or control character, no leading dot, no trailing dot or space;
// the key is the NFC name lowercased, so NFD and NFC are one collection.
func TestCollectionName(t *testing.T) {
	const nfd, nfc = "Café", "Café"
	for _, c := range []struct {
		raw, name, key string
		err            error
	}{
		{raw: "Kids", name: "Kids", key: "kids"},
		{raw: "Дети и мультики", name: "Дети и мультики", key: "дети и мультики"},
		{raw: " kids", name: " kids", key: " kids"}, // the site trims, WebDAV keeps
		{raw: "a.b", name: "a.b", key: "a.b"},
		{raw: nfd, name: nfc, key: "café"},
		{raw: strings.Repeat("я", 64), name: strings.Repeat("я", 64), key: strings.Repeat("я", 64)},
		// 128 runes as sent, 64 after NFC.
		{raw: strings.Repeat("é", 64), name: strings.Repeat("é", 64), key: strings.Repeat("é", 64)},
		{raw: "", err: ErrCollectionNameEmpty},
		{raw: strings.Repeat("я", 65), err: ErrCollectionNameLong},
		{raw: "a/b", err: ErrCollectionNameChar},
		{raw: `a\b`, err: ErrCollectionNameChar},
		{raw: "a\x00b", err: ErrCollectionNameChar},
		{raw: "a\tb", err: ErrCollectionNameChar},
		{raw: "a\u0085b", err: ErrCollectionNameChar}, // C1 control
		{raw: "a\xffb", err: ErrCollectionNameChar},   // not UTF-8
		{raw: ".hidden", err: ErrCollectionNameEdge},
		{raw: ".", err: ErrCollectionNameEdge},
		{raw: "..", err: ErrCollectionNameEdge},
		{raw: "kids.", err: ErrCollectionNameEdge},
		{raw: "kids ", err: ErrCollectionNameEdge},
	} {
		name, key, err := CollectionName(c.raw)
		if err != c.err || name != c.name || key != c.key {
			t.Errorf("CollectionName(%q) = %q, %q, %v; want %q, %q, %v", c.raw, name, key, err, c.name, c.key, c.err)
		}
	}
}

// collectionRow puts resource id in the user's library, its torrent_resource
// row only when the resource has none yet (two users may share it).
func collectionRow(t *testing.T, db *pg.DB, uid uuid.UUID, id, name string, created time.Time) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO torrent_resource (resource_id, name, file_count, size_bytes) VALUES (?, ?, 1, 1) ON CONFLICT DO NOTHING`, id, name); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO library (user_id, resource_id, name, created_at) VALUES (?, ?, ?, ?)`, uid, id, name, created); err != nil {
		t.Fatal(err)
	}
}

func mustCreateCollection(t *testing.T, db *pg.DB, uid uuid.UUID, name string) *Collection {
	t.Helper()
	c, created, err := CreateCollection(context.Background(), db, uid, name)
	if err != nil || !created {
		t.Fatalf("create %q: %+v, created %v, %v", name, c, created, err)
	}
	return c
}

func mustAdd(t *testing.T, db *pg.DB, uid, cid uuid.UUID, ids ...string) {
	t.Helper()
	if n, err := AddCollectionItems(context.Background(), db, uid, cid, ids); err != nil || n != len(ids) {
		t.Fatalf("add %v: %d, %v", ids, n, err)
	}
}

// itemCounts is the user's collections as name → items.
func itemCounts(t *testing.T, db *pg.DB, uid uuid.UUID) map[string]int {
	t.Helper()
	list, err := ListCollections(context.Background(), db, uid)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]int{}
	for _, c := range list {
		m[c.Name] = c.ItemsCount
	}
	return m
}

func countRows(t *testing.T, db *pg.DB, query string, params ...any) int {
	t.Helper()
	var n int
	if _, err := db.QueryOne(pg.Scan(&n), query, params...); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCollections(t *testing.T) {
	ctx := context.Background()
	db := startTestPostgres(t)
	now := time.Now()
	const (
		r1 = "3000000000000000000000000000000000000001"
		r2 = "3000000000000000000000000000000000000002"
		r3 = "3000000000000000000000000000000000000003"
		up = "9c5db5752b7c3000000000000000000000000004"
	)

	t.Run("create, list, get", func(t *testing.T) {
		uid := createTestUser(t, db, "coll-create@example.com")
		kids := mustCreateCollection(t, db, uid, "Kids")
		mustCreateCollection(t, db, uid, "anime")
		// Another case of a name is the same collection, returned as it is.
		again, created, err := CreateCollection(ctx, db, uid, "kids")
		if err != nil || created || again.ID != kids.ID || again.Name != "Kids" {
			t.Errorf(`create "kids" after "Kids": %+v, created %v, %v; want the "Kids" collection`, again, created, err)
		}
		if _, _, err := CreateCollection(ctx, db, uid, "a/b"); !errors.Is(err, ErrCollectionNameChar) {
			t.Errorf("create a bad name: %v", err)
		}
		list, err := ListCollections(ctx, db, uid)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, c := range list {
			names = append(names, c.Name)
		}
		if !reflect.DeepEqual(names, []string{"anime", "Kids"}) {
			t.Errorf("list: %v, want by key", names)
		}
		if c, err := GetCollection(ctx, db, uid, kids.ID); err != nil || c == nil || c.Name != "Kids" || c.NameKey != "kids" || c.CreatedAt.IsZero() {
			t.Errorf("get: %+v, %v", c, err)
		}
		if c, err := GetCollection(ctx, db, uid, uuid.NewV4()); err != nil || c != nil {
			t.Errorf("get an unknown id: %+v, %v; want nil", c, err)
		}
	})

	t.Run("rename keeps items", func(t *testing.T) {
		uid := createTestUser(t, db, "coll-rename@example.com")
		const one = "3000000000000000000000000000000000000031"
		collectionRow(t, db, uid, one, "One", now)
		kids := mustCreateCollection(t, db, uid, "kids")
		films := mustCreateCollection(t, db, uid, "Films")
		mustAdd(t, db, uid, kids.ID, one)
		if err := RenameCollection(ctx, db, uid, kids.ID, "Kids"); err != nil {
			t.Fatalf(`rename "kids" to "Kids": %v`, err)
		}
		if got := itemCounts(t, db, uid); !reflect.DeepEqual(got, map[string]int{"Kids": 1, "Films": 0}) {
			t.Errorf("after the rename: %v", got)
		}
		if err := RenameCollection(ctx, db, uid, films.ID, "KIDS"); !errors.Is(err, ErrCollectionNameTaken) {
			t.Errorf("rename onto another collection's key: %v, want taken", err)
		}
		if err := RenameCollection(ctx, db, uid, films.ID, ".x"); !errors.Is(err, ErrCollectionNameEdge) {
			t.Errorf("rename to a bad name: %v", err)
		}
		// NFD (macOS) and NFC are one key.
		cafe := mustCreateCollection(t, db, uid, "Café")
		if c, created, err := CreateCollection(ctx, db, uid, "café"); err != nil || created || c.ID != cafe.ID {
			t.Errorf("NFC after NFD: %+v, created %v, %v; want the same collection", c, created, err)
		}
	})

	t.Run("limit", func(t *testing.T) {
		uid := createTestUser(t, db, "coll-limit@example.com")
		var first *Collection
		for i := 0; i < CollectionLimit; i++ {
			c := mustCreateCollection(t, db, uid, "c"+string(rune('a'+i/26))+string(rune('a'+i%26)))
			if first == nil {
				first = c
			}
		}
		if c, _, err := CreateCollection(ctx, db, uid, "one more"); !errors.Is(err, ErrCollectionLimit) {
			t.Errorf("collection %d: %+v, %v; want the limit", CollectionLimit+1, c, err)
		}
		// At the limit a taken name still answers with its collection.
		if c, created, err := CreateCollection(ctx, db, uid, "CAA"); err != nil || created || c.ID != first.ID {
			t.Errorf("a taken name at the limit: %+v, created %v, %v", c, created, err)
		}
		if err := DeleteCollection(ctx, db, uid, first.ID); err != nil {
			t.Fatal(err)
		}
		mustCreateCollection(t, db, uid, "one more")
	})

	t.Run("items and rows", func(t *testing.T) {
		uid := createTestUser(t, db, "coll-items@example.com")
		// Added to the library newest first r3, r2, r1; to the collection
		// r1, then r3, then r2: the collection's own order.
		collectionRow(t, db, uid, r1, "B one", now.Add(-3*time.Hour))
		collectionRow(t, db, uid, r2, "C two", now.Add(-2*time.Hour))
		collectionRow(t, db, uid, r3, "A three", now.Add(-time.Hour))
		// r2 has a picture (a thumbnail media_info still knows).
		if _, err := db.Exec(`INSERT INTO media_info (resource_id, status) VALUES (?, ?)`, r2, MediaInfoStatusDone); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO thumbnail (resource_id, path, source_kind, hash, format, size) VALUES (?, 'p', 2, ?, 'jpg', 1)`, r2, r2); err != nil {
			t.Fatal(err)
		}
		kids := mustCreateCollection(t, db, uid, "Kids")
		other := mustCreateCollection(t, db, uid, "Other")
		mustAdd(t, db, uid, other.ID, r2)

		// Only rows of the library are added; a repeat adds nothing.
		if n, err := AddCollectionItems(ctx, db, uid, kids.ID, []string{r1, "not-in-library", r1}); err != nil || n != 1 {
			t.Fatalf("add r1 and an unknown id: %d, %v; want 1", n, err)
		}
		if n, err := AddCollectionItems(ctx, db, uid, kids.ID, []string{r1}); err != nil || n != 0 {
			t.Errorf("add r1 again: %d, %v; want 0", n, err)
		}
		if _, err := db.Exec(`UPDATE collection_item SET created_at = now() - interval '1 minute' WHERE collection_id = ?`, kids.ID); err != nil {
			t.Fatal(err)
		}
		mustAdd(t, db, uid, kids.ID, r3)
		if _, err := db.Exec(`UPDATE collection_item SET created_at = now() - interval '30 seconds' WHERE collection_id = ? AND resource_id = ?`, kids.ID, r3); err != nil {
			t.Fatal(err)
		}
		mustAdd(t, db, uid, kids.ID, r2)

		for sort, want := range map[SortType][]string{
			SortTypeRecentlyAdded: {r2, r3, r1},
			SortTypeName:          {r3, r1, r2},
		} {
			ls, err := GetCollectionRows(ctx, db, uid, kids.ID, sort)
			if got := libraryIDs(t, ls, err); !reflect.DeepEqual(got, want) {
				t.Errorf("rows by %s: %v, want %v", sort, got, want)
			}
			for _, l := range ls {
				if l.HasPicture != (l.ResourceID == r2) || l.Torrent == nil {
					t.Errorf("row %s: picture %v, torrent %v", l.ResourceID, l.HasPicture, l.Torrent)
				}
			}
		}
		if ls, err := GetCollectionRows(ctx, db, uid, other.ID, SortTypeRecentlyAdded); !reflect.DeepEqual(libraryIDs(t, ls, err), []string{r2}) {
			t.Errorf("rows of the other collection: %v", libraryIDs(t, ls, err))
		}

		ofR2, err := CollectionsOf(ctx, db, uid, r2)
		if err != nil {
			t.Fatal(err)
		}
		if len(ofR2) != 2 || ofR2[0].ID != kids.ID || ofR2[1].ID != other.ID {
			t.Errorf("collections of r2: %+v, want Kids, Other", ofR2)
		}

		if n, err := RemoveCollectionItems(ctx, db, uid, kids.ID, []string{r2, "not-in-it"}); err != nil || n != 1 {
			t.Errorf("remove r2: %d, %v; want 1", n, err)
		}
		if got := itemCounts(t, db, uid); !reflect.DeepEqual(got, map[string]int{"Kids": 2, "Other": 1}) {
			t.Errorf("after removing r2 from Kids: %v", got)
		}
	})

	// Another user's collection id is never readable, renamable, deletable
	// or fillable, and its rows never show; nor are another user's library
	// rows ever added to one's own collection.
	t.Run("isolation", func(t *testing.T) {
		a := createTestUser(t, db, "coll-a@example.com")
		b := createTestUser(t, db, "coll-b@example.com")
		const (
			shared = "3000000000000000000000000000000000000011" // in a's collection
			loose  = "3000000000000000000000000000000000000012" // in both libraries, no collection
			onlyB  = "3000000000000000000000000000000000000013"
		)
		for _, uid := range []uuid.UUID{a, b} {
			collectionRow(t, db, uid, shared, "Shared", now)
			collectionRow(t, db, uid, loose, "Loose", now)
		}
		collectionRow(t, db, b, onlyB, "B's", now)
		ca := mustCreateCollection(t, db, a, "Kids")
		mustAdd(t, db, a, ca.ID, shared)
		cb := mustCreateCollection(t, db, b, "Kids")
		if cb.ID == ca.ID {
			t.Fatal("one collection for two users")
		}

		if c, err := GetCollection(ctx, db, b, ca.ID); err != nil || c != nil {
			t.Errorf("get: %+v, %v; want nil", c, err)
		}
		if err := RenameCollection(ctx, db, b, ca.ID, "Mine"); !errors.Is(err, ErrCollectionNotFound) {
			t.Errorf("rename: %v, want not found", err)
		}
		if err := DeleteCollection(ctx, db, b, ca.ID); !errors.Is(err, ErrCollectionNotFound) {
			t.Errorf("delete: %v, want not found", err)
		}
		if n, err := AddCollectionItems(ctx, db, b, ca.ID, []string{shared, loose, onlyB}); err != nil || n != 0 {
			t.Errorf("add to it: %d, %v; want 0", n, err)
		}
		if n, err := RemoveCollectionItems(ctx, db, b, ca.ID, []string{shared}); err != nil || n != 0 {
			t.Errorf("remove from it: %d, %v; want 0", n, err)
		}
		if ls, err := GetCollectionRows(ctx, db, b, ca.ID, SortTypeRecentlyAdded); len(libraryIDs(t, ls, err)) != 0 {
			t.Errorf("its rows: %v, want none", libraryIDs(t, ls, err))
		}
		if cs, err := CollectionsOf(ctx, db, b, shared); err != nil || len(cs) != 0 {
			t.Errorf("collections of the shared row: %+v, %v; want none", cs, err)
		}
		if n, err := AddCollectionItems(ctx, db, a, ca.ID, []string{onlyB}); err != nil || n != 0 {
			t.Errorf("add another user's row: %d, %v; want 0", n, err)
		}
		// The schema itself never lets an item cross users: a's collection,
		// b's library row.
		if _, err := db.Exec(`INSERT INTO collection_item (collection_id, user_id, resource_id) VALUES (?, ?, ?)`, ca.ID, b, onlyB); err == nil {
			t.Error("an item of b's row in a's collection was stored")
		}
		if got := itemCounts(t, db, a); !reflect.DeepEqual(got, map[string]int{"Kids": 1}) {
			t.Errorf("a's collections: %v", got)
		}
		if got := itemCounts(t, db, b); !reflect.DeepEqual(got, map[string]int{"Kids": 0}) {
			t.Errorf("b's collections: %v", got)
		}
		// The export's read: each user's items alone.
		for uid, want := range map[uuid.UUID][]string{a: {shared}, b: nil} {
			items, err := ListAllCollectionItems(ctx, db, uid)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, it := range items {
				got = append(got, it.ResourceID)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("all items of %v: %v, want %v", uid, got, want)
			}
		}
	})

	// Design test 5: a row leaving the library leaves every collection, by
	// any path; so does an account.
	t.Run("library deletes cascade", func(t *testing.T) {
		a := createTestUser(t, db, "coll-cascade-a@example.com")
		b := createTestUser(t, db, "coll-cascade-b@example.com")
		const removed, banned, kept = "3000000000000000000000000000000000000021", "3000000000000000000000000000000000000022", "3000000000000000000000000000000000000023"
		for _, id := range []string{removed, banned, kept} {
			collectionRow(t, db, a, id, id, now)
		}
		collectionRow(t, db, b, banned, banned, now)
		ca := mustCreateCollection(t, db, a, "Kids")
		cb := mustCreateCollection(t, db, b, "Kids")
		mustAdd(t, db, a, ca.ID, removed, banned, kept)
		mustAdd(t, db, b, cb.ID, banned)

		if err := RemoveFromLibrary(ctx, db, a, removed); err != nil {
			t.Fatalf("remove from the library: %v", err)
		}
		if err := PurgeResourceByID(ctx, db, banned); err != nil {
			t.Fatalf("purge: %v", err)
		}
		ls, err := GetCollectionRows(ctx, db, a, ca.ID, SortTypeName)
		if got := libraryIDs(t, ls, err); !reflect.DeepEqual(got, []string{kept}) {
			t.Errorf("a's collection: %v, want only the kept row", got)
		}
		if n := countRows(t, db, `SELECT count(*) FROM collection_item WHERE resource_id IN (?, ?)`, removed, banned); n != 0 {
			t.Errorf("%d items of removed rows left", n)
		}

		if _, err := db.Exec(`DELETE FROM "user" WHERE user_id = ?`, a); err != nil {
			t.Fatalf("delete the account: %v", err)
		}
		if n := countRows(t, db, `SELECT count(*) FROM collection WHERE user_id = ?`, a); n != 0 {
			t.Errorf("%d collections of a deleted account left", n)
		}
	})

	// Design test 11: taking an item out and deleting a collection leave
	// the library row and an upload's reserve as they were.
	t.Run("collection deletes keep the library", func(t *testing.T) {
		uid := createTestUser(t, db, "coll-keep@example.com")
		collectionRow(t, db, uid, r1, "Film", now)
		collectionRow(t, db, uid, up, "Photos", now)
		if _, err := db.Exec(`INSERT INTO upload_reserve (user_id, resource_id, reserved_bytes) VALUES (?, ?, 100)`, uid, up); err != nil {
			t.Fatal(err)
		}
		kids := mustCreateCollection(t, db, uid, "Kids")
		mustAdd(t, db, uid, kids.ID, r1, up)
		intact := func(step string) {
			t.Helper()
			if n := countRows(t, db, `SELECT count(*) FROM library WHERE user_id = ?`, uid); n != 2 {
				t.Errorf("%s: %d library rows, want 2", step, n)
			}
			if n := countRows(t, db, `SELECT count(*) FROM upload_reserve WHERE user_id = ? AND reserved_bytes = 100`, uid); n != 1 {
				t.Errorf("%s: %d upload reserves, want 1", step, n)
			}
		}

		if n, err := RemoveCollectionItems(ctx, db, uid, kids.ID, []string{up}); err != nil || n != 1 {
			t.Fatalf("remove the upload: %d, %v", n, err)
		}
		intact("after removing an item")
		if err := DeleteCollection(ctx, db, uid, kids.ID); err != nil {
			t.Fatalf("delete: %v", err)
		}
		intact("after deleting the collection")
		if c, err := GetCollection(ctx, db, uid, kids.ID); err != nil || c != nil {
			t.Errorf("deleted collection: %+v, %v", c, err)
		}
		if n := countRows(t, db, `SELECT count(*) FROM collection_item WHERE collection_id = ?`, kids.ID); n != 0 {
			t.Errorf("%d items of a deleted collection left", n)
		}
		if err := DeleteCollection(ctx, db, uid, kids.ID); !errors.Is(err, ErrCollectionNotFound) {
			t.Errorf("delete twice: %v, want not found", err)
		}
	})

	// WebDAV's MOVE between collections: out of one and into the other, or
	// neither. An item that is not in the first (taken out meanwhile) adds
	// nothing to the second.
	t.Run("move between collections", func(t *testing.T) {
		uid := createTestUser(t, db, "coll-move@example.com")
		collectionRow(t, db, uid, r1, "Film", now)
		collectionRow(t, db, uid, r2, "Show", now)
		a := mustCreateCollection(t, db, uid, "A")
		b := mustCreateCollection(t, db, uid, "B")
		mustAdd(t, db, uid, a.ID, r1)
		mustAdd(t, db, uid, b.ID, r2)
		if added, err := MoveCollectionItem(ctx, db, uid, a.ID, b.ID, r1); err != nil || !added {
			t.Fatalf("move: added %v, %v", added, err)
		}
		if got := itemCounts(t, db, uid); !reflect.DeepEqual(got, map[string]int{"A": 0, "B": 2}) {
			t.Errorf("after the move: %v", got)
		}
		if added, err := MoveCollectionItem(ctx, db, uid, a.ID, b.ID, r2); !errors.Is(err, ErrCollectionNotFound) || added {
			t.Errorf("move of an item not in the source: added %v, %v; want not found", added, err)
		}
		if _, err := MoveCollectionItem(ctx, db, uid, b.ID, a.ID, r2); err != nil {
			t.Fatal(err)
		}
		mustAdd(t, db, uid, b.ID, r2)
		if added, err := MoveCollectionItem(ctx, db, uid, a.ID, b.ID, r2); err != nil || added {
			t.Errorf("move onto a member: added %v, %v; want taken out of A only", added, err)
		}
		if got := itemCounts(t, db, uid); !reflect.DeepEqual(got, map[string]int{"A": 0, "B": 2}) {
			t.Errorf("after the moves: %v", got)
		}
		if n := countRows(t, db, `SELECT count(*) FROM library WHERE user_id = ?`, uid); n != 2 {
			t.Errorf("%d library rows, want 2", n)
		}
	})
}
