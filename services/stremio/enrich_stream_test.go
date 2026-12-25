package stremio

import (
	"context"
	"path"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/webtor-io/web-ui/services/auth"
)

func lib(name string, cached bool) StreamItem {
	return StreamItem{
		Name:   name,
		Cached: cached,
		BehaviorHints: &StreamBehaviorHints{
			BingeGroup: libraryBingeGroupPrefix + "deadbeef",
		},
	}
}

func addon(name string, cached bool) StreamItem {
	return StreamItem{Name: name, Cached: cached}
}

func assertOrder(t *testing.T, got []StreamItem, want []string) {
	t.Helper()
	g := streamNames(got)
	if len(g) != len(want) {
		t.Fatalf("order = %v, want %v", g, want)
	}
	for i := range want {
		if g[i] != want[i] {
			t.Fatalf("order = %v, want %v", g, want)
		}
	}
}

// A non-cached library stream must stay above a cached addon stream when they
// share a resolution bucket. Sorting on Cached alone (the old behavior) let
// the cached addon overtake it, re-inverting PreferredStream's library-first
// ordering.
func TestSortVaultFirstByResolution_LibraryBeatsCachedAddon(t *testing.T) {
	streams := []StreamItem{
		lib("lib 1080p", false),
		addon("addon-cached 1080p", true),
		addon("addon-plain 1080p", false),
	}
	sortVaultFirstByResolution(streams)
	assertOrder(t, streams, []string{"lib 1080p", "addon-cached 1080p", "addon-plain 1080p"})
}

// Within the same origin tier, cached items still float ahead of non-cached.
func TestSortVaultFirstByResolution_CachedFirstWithinTier(t *testing.T) {
	streams := []StreamItem{
		addon("addon-plain 720p", false),
		addon("addon-cached 720p", true),
	}
	sortVaultFirstByResolution(streams)
	assertOrder(t, streams, []string{"addon-cached 720p", "addon-plain 720p"})
}

// Streams in different resolution buckets are not reordered across buckets —
// only the global resolution order set upstream is preserved.
func TestSortVaultFirstByResolution_NoCrossBucketMove(t *testing.T) {
	streams := []StreamItem{
		addon("addon 1080p", false),
		lib("lib 720p", false),
	}
	sortVaultFirstByResolution(streams)
	// Different resolutions → each is its own singleton bucket → no movement.
	assertOrder(t, streams, []string{"addon 1080p", "lib 720p"})
}

// Every link of a list says which title it was listed for, whether its source
// named the file or not: a try is spent on the title.
func TestEnrichTokenCarriesTheTitle(t *testing.T) {
	inner := &mockStreamService{response: &StreamsResponse{Streams: []StreamItem{
		{InfoHash: "8c4adbf9ebdc2c31e4b3d01a9e9c5c0f2a1b3c4d", FileIdx: 3},
		{InfoHash: "2222222222222222222222222222222222222222", FileIdxUnknown: true},
	}}}
	longest := "tt" + strings.Repeat("1", 126)
	for id, want := range map[string]any{
		"tt9000003:1:5": "tt9000003:1:5",
		"tt9000009":     "tt9000009",
		longest:         longest,
		longest + "1":   nil,
		"":              nil,
	} {
		resp, err := NewEnrichStream(inner, stubAvailability{}, &auth.User{}, nil, "https://webtor.io", "tok", "secret").
			GetStreams(context.Background(), "series", id)
		if err != nil || len(resp.Streams) != 2 {
			t.Fatalf("%q: %+v, %v; want two streams", id, resp, err)
		}
		for _, s := range resp.Streams {
			token, _, err := jwt.NewParser().ParseUnverified(path.Base(s.Url), jwt.MapClaims{})
			if err != nil {
				t.Fatal(err)
			}
			c := token.Claims.(jwt.MapClaims)
			if got, ok := c["cid"]; got != want || ok != (want != nil) {
				t.Errorf("%q: cid %v (there %v), want %v", id, got, ok, want)
			}
			if _, ok := c["idx"]; ok != (s.InfoHash[0] == '8') || c["hash"] != s.InfoHash {
				t.Errorf("%q: claims %v: the file or the torrent changed", id, c)
			}
		}
	}
}
