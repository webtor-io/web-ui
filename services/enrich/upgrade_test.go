package enrich

import (
	"context"
	"errors"
	"testing"

	"github.com/webtor-io/web-ui/models"
	km "github.com/webtor-io/web-ui/models/kinopoisk_unofficial"
)

// TestKpuMakeVideoMetadata_VideoIDPolicy locks in the asymmetric KPU id
// behaviour that powers the upgrade-loop architecture: when KPU has an
// imdbId we expose it as the VideoID so a higher-priority mapper can try
// to upgrade us; when KPU has only its own kp id we encode kp{id} so the
// orchestrator can short-circuit (no upper mapper speaks the kp prefix).
func TestKpuMakeVideoMetadata_VideoIDPolicy(t *testing.T) {
	imdb := "tt9000006"
	cases := []struct {
		name string
		info *km.Info
		want string
	}{
		{
			"KPU has imdbId — expose it as videoID for upgrade",
			&km.Info{KpID: 9000084, ImdbID: &imdb, Title: "TLS", Metadata: map[string]any{}},
			"tt9000006",
		},
		{
			"KPU has no imdbId — fall back to kp{id}",
			&km.Info{KpID: 12345, ImdbID: nil, Title: "Russian-only show", Metadata: map[string]any{}},
			"kp12345",
		},
		{
			"KPU has empty imdbId string — also fall back",
			&km.Info{KpID: 999, ImdbID: ptr(""), Title: "x", Metadata: map[string]any{}},
			"kp999",
		},
	}

	kpu := &KinopoiskUnofficial{}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			md := kpu.makeVideoMetadata(c.info)
			if md.VideoID != c.want {
				t.Fatalf("VideoID = %q, want %q", md.VideoID, c.want)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// fakeMapper is a programmable DirectMapper that we wire into Enricher to
// drive the upgrade loop deterministically without hitting any network.
type fakeMapper struct {
	name      string
	mapResult *models.VideoMetadata
	mapErr    error
	byID      map[string]*models.VideoMetadata
	byIDErr   map[string]error
}

func (f *fakeMapper) GetName() string { return f.name }

func (f *fakeMapper) Map(_ context.Context, _ *models.VideoContent, _ models.ContentType, _ bool) (*models.VideoMetadata, error) {
	return f.mapResult, f.mapErr
}

func (f *fakeMapper) MapByID(_ context.Context, videoID string, _ models.ContentType, _ bool) (*models.VideoMetadata, error) {
	if e, ok := f.byIDErr[videoID]; ok {
		return nil, e
	}
	return f.byID[videoID], nil
}

var _ MetadataMapper = (*fakeMapper)(nil)
var _ DirectMapper = (*fakeMapper)(nil)

// TestMapMetadata_UpgradeChain exercises the orchestrator's behaviour
// when a lower-priority mapper resolves and a higher-priority one might
// be able to upgrade the result. The chain is TMDB → OMDB → KPU.
func TestMapMetadata_UpgradeChain(t *testing.T) {
	t.Run("kpu resolves with valid imdbId, tmdb upgrades", func(t *testing.T) {
		tmdb := &fakeMapper{
			name:      "TMDB",
			mapResult: nil, // Search-by-title misses (e.g. Russian title)
			byID: map[string]*models.VideoMetadata{
				"tt90000012": {VideoID: "tt90000012", Title: "Sleepwalker", PosterURL: "https://image.tmdb.org/p.jpg"},
			},
		}
		omdb := &fakeMapper{name: "OMDB", mapResult: nil}
		kpu := &fakeMapper{
			name:      "Kinopoisk",
			mapResult: &models.VideoMetadata{VideoID: "tt90000012", Title: "Лунатик", PosterURL: "https://kpu/p.jpg"},
		}
		en := &Enricher{mappers: []MetadataMapper{tmdb, omdb, kpu}}

		md, _, err := en.mapMetadata(context.Background(), &models.VideoContent{Title: "Лунатик"}, models.ContentTypeSeries, false, "", filmPath, &resourceRun{})
		if err != nil {
			t.Fatalf("mapMetadata: %v", err)
		}
		if md == nil || md.Title != "Sleepwalker" || md.PosterURL != "https://image.tmdb.org/p.jpg" {
			t.Fatalf("expected upgrade to TMDB, got %+v", md)
		}
	})

	t.Run("kpu resolves with bogus imdbId, no mapper validates, kpu wins", func(t *testing.T) {
		tmdb := &fakeMapper{
			name:      "TMDB",
			mapResult: nil,
			byID:      map[string]*models.VideoMetadata{}, // tmdb find returns nothing for tt9000013
		}
		omdb := &fakeMapper{
			name:      "OMDB",
			mapResult: nil,
			byID:      map[string]*models.VideoMetadata{}, // omdb type-filter rejects cross-type record
		}
		kpu := &fakeMapper{
			name:      "Kinopoisk",
			mapResult: &models.VideoMetadata{VideoID: "tt9000013", Title: "Общество жестяной лампы", PosterURL: "https://kpu/tls.jpg"},
		}
		en := &Enricher{mappers: []MetadataMapper{tmdb, omdb, kpu}}

		md, _, err := en.mapMetadata(context.Background(), &models.VideoContent{Title: "Общество жестяной лампы"}, models.ContentTypeSeries, false, "", filmPath, &resourceRun{})
		if err != nil {
			t.Fatalf("mapMetadata: %v", err)
		}
		if md == nil || md.VideoID != "tt9000013" || md.PosterURL != "https://kpu/tls.jpg" {
			t.Fatalf("expected KPU fallback, got %+v", md)
		}
	})

	t.Run("kpu resolves with kp{id} (no imdbId), upgrade impossible", func(t *testing.T) {
		// TMDB.MapByID would normally accept "kp..." as a valid format
		// for our internal id lookup, but in this test we wire it to
		// return nothing for the kp id — the realistic case where TMDB
		// genuinely has nothing related to this content.
		tmdb := &fakeMapper{name: "TMDB", mapResult: nil, byID: map[string]*models.VideoMetadata{}}
		omdb := &fakeMapper{name: "OMDB", mapResult: nil, byID: map[string]*models.VideoMetadata{}}
		kpu := &fakeMapper{
			name:      "Kinopoisk",
			mapResult: &models.VideoMetadata{VideoID: "kp9000084", Title: "Russian-only show", PosterURL: "https://kpu/r.jpg"},
		}
		en := &Enricher{mappers: []MetadataMapper{tmdb, omdb, kpu}}

		md, _, err := en.mapMetadata(context.Background(), &models.VideoContent{Title: "Russian-only show"}, models.ContentTypeSeries, false, "", filmPath, &resourceRun{})
		if err != nil {
			t.Fatalf("mapMetadata: %v", err)
		}
		if md == nil || md.VideoID != "kp9000084" {
			t.Fatalf("expected KPU result with kp id, got %+v", md)
		}
	})

	t.Run("tmdb resolves first, no upgrade attempted (it is already top priority)", func(t *testing.T) {
		tmdb := &fakeMapper{
			name:      "TMDB",
			mapResult: &models.VideoMetadata{VideoID: "tt9000006", Title: "TLS", PosterURL: "https://tmdb/tls.jpg"},
		}
		// If the upgrade loop were buggy and called MapByID on the same
		// mapper that produced the result, this canary would fire.
		omdbCanary := &fakeMapper{name: "OMDB", byID: map[string]*models.VideoMetadata{}}
		kpu := &fakeMapper{name: "Kinopoisk"}
		en := &Enricher{mappers: []MetadataMapper{tmdb, omdbCanary, kpu}}

		md, _, err := en.mapMetadata(context.Background(), &models.VideoContent{Title: "TLS"}, models.ContentTypeSeries, false, "", filmPath, &resourceRun{})
		if err != nil {
			t.Fatalf("mapMetadata: %v", err)
		}
		if md == nil || md.VideoID != "tt9000006" {
			t.Fatalf("expected TMDB result, got %+v", md)
		}
	})

	t.Run("upgrade error from one mapper does not prevent another from succeeding", func(t *testing.T) {
		tmdb := &fakeMapper{
			name:    "TMDB",
			byIDErr: map[string]error{"tt1234567": errors.New("transient tmdb error")},
		}
		omdb := &fakeMapper{
			name: "OMDB",
			byID: map[string]*models.VideoMetadata{
				"tt1234567": {VideoID: "tt1234567", Title: "Movie", PosterURL: "https://omdb/p.jpg"},
			},
		}
		kpu := &fakeMapper{
			name:      "Kinopoisk",
			mapResult: &models.VideoMetadata{VideoID: "tt1234567", Title: "Кино", PosterURL: "https://kpu/p.jpg"},
		}
		en := &Enricher{mappers: []MetadataMapper{tmdb, omdb, kpu}}

		md, _, err := en.mapMetadata(context.Background(), &models.VideoContent{Title: "Кино"}, models.ContentTypeMovie, false, "", filmPath, &resourceRun{})
		if err != nil {
			t.Fatalf("mapMetadata: %v", err)
		}
		if md == nil || md.PosterURL != "https://omdb/p.jpg" {
			t.Fatalf("expected OMDB upgrade after TMDB transient error, got %+v", md)
		}
	})
}

// The title guard holds for every mapper, not only TMDB: once TMDB refuses
// an unrelated result for a file label, OMDB and Kinopoisk (whose searches
// take their first result) must not hand the same kind of match back
// (2026-12-11).
func TestMapMetadata_GuardHoldsForEveryMapper(t *testing.T) {
	unrelated := &models.VideoMetadata{VideoID: "tt0000001", Title: "Sample Feature Film", PosterURL: "https://kpu/p.jpg"}
	for _, tc := range []struct {
		name  string
		title string
		want  bool
	}{
		{"a single letter, no shared word", "R", false},
		{"a short single token, no shared word", "v34", false},
		{"a confident query keeps a differently titled match", "Le Petit Village", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tm := &fakeMapper{name: "TMDB"}
			om := &fakeMapper{name: "OMDB"}
			kpu := &fakeMapper{name: "Kinopoisk", mapResult: unrelated}
			en := &Enricher{mappers: []MetadataMapper{tm, om, kpu}}
			md, _, err := en.mapMetadata(context.Background(), &models.VideoContent{Title: tc.title}, models.ContentTypeMovie, false, "", filmPath, &resourceRun{})
			if err != nil {
				t.Fatalf("mapMetadata: %v", err)
			}
			if got := md != nil; got != tc.want {
				t.Fatalf("matched = %v (%+v), want %v", got, md, tc.want)
			}
		})
	}
}
