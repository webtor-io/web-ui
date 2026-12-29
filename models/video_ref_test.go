package models

import (
	"context"
	"testing"

	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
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

// An unpacked disc has a row for one of its streams, and the others are of the
// same film. A row of the stream's own still decides.
func TestDiscStreamsShareRow(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	const id = "disc"
	for path, videoID := range map[string]string{
		"/Box/Quiet Ferry/VIDEO_TS/VTS_01_1.VOB": "tt9000921",
		"/Box/Low Water/BDMV/STREAM/00002.m2ts":  "tt9000922", // two, as before discFiles
		"/Box/Low Water/BDMV/STREAM/00003.m2ts":  "",
		"/Box/Slack Tide/VTS_01_1.VOB":           "tt9000923",
		"/Box/Slack Tide/Vessel.mkv":             "tt9000924",
		"/Box/Harbour/Vessel.mkv":                "tt9000925",
	} {
		insertTestMovie(t, db, id, path, &path)
		if videoID == "" {
			continue
		}
		md, err := UpsertMovieMetadata(ctx, db, &VideoMetadata{VideoID: videoID, Title: videoID})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE movie SET movie_metadata_id = ? WHERE resource_id = ? AND path = ?`, md, id, path); err != nil {
			t.Fatal(err)
		}
	}
	for played, want := range map[string]string{
		"/Box/Quiet Ferry/VIDEO_TS/VTS_01_1.VOB": "tt9000921",
		"/Box/Quiet Ferry/VIDEO_TS/VTS_01_3.VOB": "tt9000921",
		"/Box/Low Water/BDMV/STREAM/00002.m2ts":  "tt9000922",
		"/Box/Low Water/BDMV/STREAM/00004.m2ts":  "",
		"/Box/Low Water/BDMV/STREAM/00003.m2ts":  "",
		"/Box/Slack Tide/VTS_02_1.VOB":           "tt9000923",
		"/Box/Slack Tide/Vestige.mkv":            "",
		"/Box/Harbour/VIDEO_TS/VTS_01_1.VOB":     "",
		"/Box/Harbour/VTS_01_1.VOB":              "",
	} {
		ref, err := ResolveVideoFromResourcePath(ctx, db, id, played)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if ref != nil {
			got = ref.VideoID
		}
		if got != want {
			t.Errorf("%s: %q, want %q", played, got, want)
		}
		m, err := GetMovieWithMetadataByResourceIDAndPath(ctx, db, id, played)
		if err != nil {
			t.Fatal(err)
		}
		if got = ""; m != nil && m.MovieMetadata != nil {
			got = m.MovieMetadata.VideoID
		}
		if got != want {
			t.Errorf("%s: the row of %q, want %q", played, got, want)
		}
	}
}

// The second disc of a film has no row, and the lone row is about it too. A
// trailer beside the film does not mark it watched, as before.
func TestSecondDiscIsTheFilms(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	path := "/Quiet Ferry/Disc 1/BDMV/STREAM/00001.m2ts"
	insertTestMovie(t, db, "two discs", "Quiet Ferry", &path)
	md, err := UpsertMovieMetadata(ctx, db, &VideoMetadata{VideoID: "tt9000931", Title: "Quiet Ferry"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE movie SET movie_metadata_id = ?`, md); err != nil {
		t.Fatal(err)
	}
	if ref, err := ResolveVideoFromResourcePath(ctx, db, "two discs", "/Quiet Ferry/Disc 2/BDMV/STREAM/00001.m2ts"); err != nil || ref == nil || ref.VideoID != "tt9000931" {
		t.Errorf("disc 2: %+v, %v", ref, err)
	}
	if ref, err := ResolveVideoFromResourcePath(ctx, db, "two discs", "/Quiet Ferry/trailer.mkv"); err != nil || ref != nil {
		t.Errorf("a trailer: %+v, %v; want none", ref, err)
	}
}

// The mark of a disc's film goes to each of its streams the user played, not
// to another disc's.
func TestSetWatchedForDisc(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	var user uuid.UUID
	if _, err := db.QueryOne(pg.Scan(&user), `INSERT INTO "user" (email) VALUES ('disc@example.com') RETURNING user_id`); err != nil {
		t.Fatal(err)
	}
	const id, other = "0000000000000000000000000000000000000001", "/Box/Low Water/VIDEO_TS/VTS_01_2.VOB"
	path := "/Box/Quiet Ferry/VIDEO_TS/VTS_01_1.VOB"
	insertTestMovie(t, db, id, "Quiet Ferry", &path)
	md, err := UpsertMovieMetadata(ctx, db, &VideoMetadata{VideoID: "tt9000941", Title: "Quiet Ferry"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE movie SET movie_metadata_id = ?`, md); err != nil {
		t.Fatal(err)
	}
	played := []string{path, "/Box/Quiet Ferry/VIDEO_TS/VTS_01_2.VOB", other}
	for _, p := range played {
		if _, err := db.Exec(`INSERT INTO watch_history (user_id, resource_id, path, position, duration) VALUES (?, ?, ?, 5, 100)`, user, id, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetWatchedForMovie(ctx, db, user, "tt9000941", true); err != nil {
		t.Fatal(err)
	}
	var unwatched []string
	if _, err := db.Query(&unwatched, `SELECT path FROM watch_history WHERE NOT watched`); err != nil || len(unwatched) != 1 || unwatched[0] != other {
		t.Errorf("not marked: %q, %v; want %q alone", unwatched, err, other)
	}
}
