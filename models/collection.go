package models

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-pg/pg/v10"
	"github.com/go-pg/pg/v10/orm"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	"golang.org/x/text/unicode/norm"
)

// A collection (migration 81) is a user's private, flat set of library rows;
// a row may be in any number of them. An item is a whole library row, so a
// row leaving the library leaves every collection by cascade, and nothing
// done to a collection touches the library row or its bytes. Design: product
// research "library-collections-2026-12-12", §4.

// CollectionLimit is how many collections a user may have, on every surface.
// ponytail: counted inside the INSERT, not locked, so two creates racing at
// 99 both pass and leave 101. Harmless at this size; a per-user advisory lock
// (advisory_lock.go) if the cap must ever be exact.
const CollectionLimit = 100

// collectionNameMax is the longest name, in runes after NFC.
const collectionNameMax = 64

// The reasons CollectionName refuses a name, for the site and the API to
// show; ErrCollection* from the other calls.
var (
	ErrCollectionNameEmpty = errors.New("collection name is empty")
	ErrCollectionNameLong  = errors.New("collection name is longer than 64 characters")
	ErrCollectionNameChar  = errors.New(`collection name has "/", "\" or a control character`)
	ErrCollectionNameEdge  = errors.New("collection name starts with a dot or ends with a dot or a space")
	ErrCollectionLimit     = errors.New("collection limit reached")
	ErrCollectionNameTaken = errors.New("another collection has this name")
	ErrCollectionNotFound  = errors.New("collection not found")
)

// CollectionName is the one validator of a collection's name, for every
// surface: a name one of them accepts must be a path segment in WebDAV and a
// prefix in S3, or that collection is out of their reach. It returns the
// name in NFC (macOS sends NFD) and its key, the name lowercased: "kids" and
// "Kids" are one collection. The key is computed here, not by SQL lower(),
// whose result depends on the database's locale. Spaces are not trimmed:
// the site and the API trim, while WebDAV and S3 must refuse a name rather
// than store another one than the client asked for.
func CollectionName(raw string) (name, key string, err error) {
	if !utf8.ValidString(raw) {
		return "", "", ErrCollectionNameChar
	}
	name = norm.NFC.String(raw)
	switch n := utf8.RuneCountInString(name); {
	case n == 0:
		return "", "", ErrCollectionNameEmpty
	case n > collectionNameMax:
		return "", "", ErrCollectionNameLong
	}
	if strings.ContainsFunc(name, func(r rune) bool { return r == '/' || r == '\\' || unicode.IsControl(r) }) {
		return "", "", ErrCollectionNameChar
	}
	// A leading dot hides a folder and makes "." and ".."; Windows drops a
	// trailing dot or space.
	if name[0] == '.' || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return "", "", ErrCollectionNameEdge
	}
	return name, strings.ToLower(name), nil
}

type Collection struct {
	tableName struct{} `pg:"collection"`

	ID        uuid.UUID `pg:"collection_id,pk,type:uuid"`
	UserID    uuid.UUID `pg:"user_id,type:uuid"`
	Name      string    `pg:"name"`
	NameKey   string    `pg:"name_key"`
	CreatedAt time.Time `pg:"created_at"`
	// ItemsCount: the rows in it, read by ListCollections alone ("-": never
	// written, still scanned).
	ItemsCount int `pg:"-"`
}

// ListCollections lists the user's collections by key, with their item
// counts.
func ListCollections(ctx context.Context, db *pg.DB, uID uuid.UUID) ([]*Collection, error) {
	var list []*Collection
	err := db.Model(&list).
		Context(ctx).
		ColumnExpr("?TableColumns").
		ColumnExpr("(SELECT count(*) FROM collection_item ci WHERE ci.collection_id = collection.collection_id) AS items_count").
		Where("collection.user_id = ?", uID).
		OrderExpr("collection.name_key ASC").
		Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to list collections")
	}
	return list, nil
}

// GetCollection returns the user's collection id, or nil when there is none.
// Nil covers both an unknown id and someone else's collection: the caller
// must not tell them apart.
func GetCollection(ctx context.Context, db *pg.DB, uID, id uuid.UUID) (*Collection, error) {
	var c Collection
	err := db.Model(&c).
		Context(ctx).
		Where("collection_id = ? AND user_id = ?", id, uID).
		Select()
	if errors.Is(err, pg.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch collection")
	}
	return &c, nil
}

// CreateCollection creates the user's collection named raw, or, when one
// has its key already, returns that one with created false. A new name past
// CollectionLimit is ErrCollectionLimit; a name taken is never refused.
func CreateCollection(ctx context.Context, db *pg.DB, uID uuid.UUID, raw string) (c *Collection, created bool, err error) {
	name, key, err := CollectionName(raw)
	if err != nil {
		return nil, false, err
	}
	c = &Collection{UserID: uID, Name: name, NameKey: key}
	_, err = db.QueryOneContext(ctx, c, `INSERT INTO collection (user_id, name, name_key)
		SELECT ?0, ?1, ?2 WHERE (SELECT count(*) FROM collection WHERE user_id = ?0) < ?3
		ON CONFLICT (user_id, name_key) DO NOTHING
		RETURNING collection_id, created_at`, uID, name, key, CollectionLimit)
	if err == nil {
		return c, true, nil
	}
	if !errors.Is(err, pg.ErrNoRows) {
		return nil, false, errors.Wrap(err, "failed to create collection")
	}
	// Nothing inserted: the key is taken, or the user is at the limit.
	var old Collection
	err = db.Model(&old).
		Context(ctx).
		Where("user_id = ? AND name_key = ?", uID, key).
		Select()
	if errors.Is(err, pg.ErrNoRows) {
		return nil, false, ErrCollectionLimit
	}
	if err != nil {
		return nil, false, errors.Wrap(err, "failed to fetch collection by name")
	}
	return &old, false, nil
}

// RenameCollection renames the user's collection id to raw. A new case of
// the same name ("kids" to "Kids") is the same key and renames; another
// collection's key is ErrCollectionNameTaken. Items stay: they hang on the
// id, not on the name.
func RenameCollection(ctx context.Context, db *pg.DB, uID, id uuid.UUID, raw string) error {
	name, key, err := CollectionName(raw)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `UPDATE collection SET name = ?, name_key = ? WHERE collection_id = ? AND user_id = ?`, name, key, id, uID)
	if isUniqueViolation(err) {
		return ErrCollectionNameTaken
	}
	if err != nil {
		return errors.Wrap(err, "failed to rename collection")
	}
	if res.RowsAffected() == 0 {
		return ErrCollectionNotFound
	}
	return nil
}

// DeleteCollection deletes the user's collection id. Its items go by
// cascade; the library rows they are stay.
func DeleteCollection(ctx context.Context, db *pg.DB, uID, id uuid.UUID) error {
	res, err := db.ExecContext(ctx, `DELETE FROM collection WHERE collection_id = ? AND user_id = ?`, id, uID)
	if err != nil {
		return errors.Wrap(err, "failed to delete collection")
	}
	if res.RowsAffected() == 0 {
		return ErrCollectionNotFound
	}
	return nil
}

// AddCollectionItems puts into the user's collection id those of rIDs that
// are rows of the user's library, and says how many were not there yet. An
// ID outside the library, and a collection that is not the user's, add
// nothing: the caller has the collection from GetCollection or
// CreateCollection already. db is a *pg.DB or, for MoveCollectionItem, a
// *pg.Tx.
func AddCollectionItems(ctx context.Context, db orm.DB, uID, id uuid.UUID, rIDs []string) (int, error) {
	res, err := db.ExecContext(ctx, `INSERT INTO collection_item (collection_id, user_id, resource_id)
		SELECT c.collection_id, c.user_id, l.resource_id
		FROM collection c JOIN library l ON l.user_id = c.user_id
		WHERE c.collection_id = ? AND c.user_id = ? AND l.resource_id = ANY(?::text[])
		ON CONFLICT DO NOTHING`, id, uID, pg.Array(rIDs))
	if err != nil {
		return 0, errors.Wrap(err, "failed to add to collection")
	}
	return res.RowsAffected(), nil
}

// RemoveCollectionItems takes rIDs out of the user's collection id, never out
// of the library, and says how many were in it.
func RemoveCollectionItems(ctx context.Context, db orm.DB, uID, id uuid.UUID, rIDs []string) (int, error) {
	res, err := db.ExecContext(ctx, `DELETE FROM collection_item
		WHERE collection_id = ? AND user_id = ? AND resource_id = ANY(?::text[])`, id, uID, pg.Array(rIDs))
	if err != nil {
		return 0, errors.Wrap(err, "failed to remove from collection")
	}
	return res.RowsAffected(), nil
}

// MoveCollectionItem takes resourceID out of the user's collection from and
// puts it into to, in one transaction (WebDAV MOVE collections/C1/I →
// collections/C2/I), and says whether it was not in to yet. An item no longer
// in from moves nothing: ErrCollectionNotFound, as if from had none.
func MoveCollectionItem(ctx context.Context, db *pg.DB, uID, from, to uuid.UUID, resourceID string) (added bool, err error) {
	err = db.RunInTransaction(ctx, func(tx *pg.Tx) error {
		n, err := RemoveCollectionItems(ctx, tx, uID, from, []string{resourceID})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrCollectionNotFound
		}
		n, err = AddCollectionItems(ctx, tx, uID, to, []string{resourceID})
		added = n == 1
		return err
	})
	return added, err
}

// CollectionsOf lists, by key, the user's collections that hold resourceID:
// the resource page's chips.
func CollectionsOf(ctx context.Context, db *pg.DB, uID uuid.UUID, resourceID string) ([]*Collection, error) {
	var list []*Collection
	err := db.Model(&list).
		Context(ctx).
		Join("JOIN collection_item AS ci ON ci.collection_id = collection.collection_id").
		Where("ci.user_id = ? AND ci.resource_id = ?", uID, resourceID).
		OrderExpr("collection.name_key ASC").
		Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to list collections of a resource")
	}
	return list, nil
}

// CollectionItem is one row of the user's library in one of their
// collections; CreatedAt is when it was put there.
type CollectionItem struct {
	tableName struct{} `pg:"collection_item"`

	CollectionID uuid.UUID `pg:"collection_id,pk,type:uuid"`
	ResourceID   string    `pg:"resource_id,pk"`
	CreatedAt    time.Time `pg:"created_at"`
}

// ListAllCollectionItems lists the items of every collection of the user,
// in the order they were put in: the data export (services/data_export).
func ListAllCollectionItems(ctx context.Context, db *pg.DB, uID uuid.UUID) ([]*CollectionItem, error) {
	var list []*CollectionItem
	err := db.Model(&list).
		Context(ctx).
		Where("user_id = ?", uID).
		OrderExpr("created_at ASC, resource_id ASC").
		Select()
	if err != nil {
		return nil, errors.Wrap(err, "failed to list collection items")
	}
	return list, nil
}
