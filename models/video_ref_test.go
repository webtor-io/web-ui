package models

import (
	"context"
	"testing"
)

// The file's own row decides, also when it has no link: the length check
// took it, and a row without a path must not bring the film back.
func TestResolveVideoFromResourcePath_OwnRowDecides(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	const played = "/Quiet Ferry 2001.mkv"
	entry := func(videoID string) any {
		if videoID == "" {
			return nil
		}
		id, err := UpsertMovieMetadata(ctx, db, &VideoMetadata{VideoID: videoID, Title: "Quiet Ferry"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	for id, tc := range map[string]struct {
		own, noPath string // the video id of each row, "" unlinked, "-" no row
		want        string
	}{
		"own":            {"tt9000911", "-", "tt9000911"},
		"own unlinked":   {"", "-", ""},
		"no path":        {"-", "tt9000912", "tt9000912"},
		"both":           {"tt9000911", "tt9000912", "tt9000911"},
		"both, unlinked": {"", "tt9000912", ""},
	} {
		path := played
		if tc.own != "-" {
			insertTestMovie(t, db, id, "own", &path)
			if _, err := db.Exec(`UPDATE movie SET movie_metadata_id = ? WHERE resource_id = ? AND path IS NOT NULL`, entry(tc.own), id); err != nil {
				t.Fatal(err)
			}
		}
		if tc.noPath != "-" {
			insertTestMovie(t, db, id, "no path", nil)
			if _, err := db.Exec(`UPDATE movie SET movie_metadata_id = ? WHERE resource_id = ? AND path IS NULL`, entry(tc.noPath), id); err != nil {
				t.Fatal(err)
			}
		}
		ref, err := ResolveVideoFromResourcePath(ctx, db, id, played)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if ref != nil {
			got = ref.VideoID
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", id, got, tc.want)
		}
	}

	// Two rows of one kind: a linked one wins.
	insertTestMovie(t, db, "two", "no path", nil)
	insertTestMovie(t, db, "two", "no path, linked", nil)
	if _, err := db.Exec(`UPDATE movie SET movie_metadata_id = ? WHERE title = 'no path, linked'`, entry("tt9000912")); err != nil {
		t.Fatal(err)
	}
	if ref, err := ResolveVideoFromResourcePath(ctx, db, "two", played); err != nil || ref == nil || ref.VideoID != "tt9000912" {
		t.Errorf("two rows without a path: %+v, %v; want the linked one's", ref, err)
	}
}
