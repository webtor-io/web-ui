package thumbnail

import (
	"context"
	"errors"
	"testing"
)

// A link has no frame: Generate says so before it reads anything. The zero
// Service has no database, so without the guard this panics or fails on "no db".
func TestGenerateSkipsLinks(t *testing.T) {
	_, err := (&Service{}).Generate(context.Background(), nil, "a71016d624820123456789abcdef0123456789ab")
	if !errors.Is(err, ErrNoSource) {
		t.Errorf("err = %v, want ErrNoSource", err)
	}
}
