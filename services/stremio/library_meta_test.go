package stremio

import (
	"context"
	"testing"

	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
)

// Stremio keeps library items in its own library after they are removed
// here and keeps asking for their meta by wt- id. That is "not found", the
// answer an unknown video id gets, not an error (it was a 500). A type the
// addon does not serve is not found either, rather than a nil item.
func TestLibraryMetaForMissingItem(t *testing.T) {
	db := pgtest.Start(t)
	lib := NewLibrary("https://example.com", db, &auth.User{ID: uuid.NewV4()}, nil, nil)
	for _, ct := range []string{"movie", "series", "tv"} {
		resp, err := lib.GetMeta(context.Background(), ct, idPrefix+uuid.NewV4().String())
		if err != nil || resp != nil {
			t.Errorf("%s: resp=%v err=%v, want nothing found", ct, resp, err)
		}
	}
}
