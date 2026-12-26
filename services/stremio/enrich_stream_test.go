package stremio

import (
	"context"
	"path"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/link_resolver/common"
	"github.com/webtor-io/web-ui/services/reward"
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

// gatedAvailability answers as LinkResolver does: what only Webtor can serve, an
// account without a plan gets when none is asked for.
type gatedAvailability struct {
	res      *common.CheckAvailabilityResult
	required []bool
}

func (g *gatedAvailability) CheckTorrentAvailability(_ context.Context, cla *claims.Data, _ string, requiresPayment bool) (*common.CheckAvailabilityResult, error) {
	g.required = append(g.required, requiresPayment)
	if g.res.ServiceType == models.StreamingBackendTypeWebtor && requiresPayment && !claims.Paid(cla) {
		return nil, nil
	}
	return g.res, nil
}

func (g *gatedAvailability) CheckAvailability(ctx context.Context, _ uuid.UUID, cla *claims.Data, hash string, _ int, requiresPayment bool) (*common.CheckAvailabilityResult, error) {
	return g.CheckTorrentAvailability(ctx, cla, hash, requiresPayment)
}

// What a stream says of a title: "trial" when a press of play gets Webtor's link
// for it, P2P when the press ends at the paywall. The account's own backends and
// a paid plan are labelled as ever. The label is all a TV shows of it.
func TestTrialTitleLabels(t *testing.T) {
	title := func(s reward.State) *reward.Title { return &reward.Title{Status: &reward.Status{State: s}} }
	movable := title(reward.StateUsed)
	movable.Change = &models.Reward{}
	wt := common.CheckAvailabilityResult{ServiceType: models.StreamingBackendTypeWebtor}
	vaulted := common.CheckAvailabilityResult{ServiceType: models.StreamingBackendTypeWebtor, Cached: true}
	rd := common.CheckAvailabilityResult{ServiceType: models.StreamingBackendTypeRealDebrid, Cached: true}
	tb := common.CheckAvailabilityResult{ServiceType: models.StreamingBackendTypeTorbox, Cached: true}
	const id = "tt9000003:1:5"
	free := claimstest.Free()
	for name, c := range map[string]struct {
		title            *reward.Title
		cla              *claims.Data
		id               string
		required         bool
		wt, vaulted      string
		realDebrid, torb string
	}{
		"a try is left":           {title(reward.StateAvailable), free, id, false, "[WT trial]", "[⚡WT trial]", "[⚡RD]", "[⚡TB]"},
		"the latest one can move": {movable, free, id, false, "[WT trial]", "[⚡WT trial]", "[⚡RD]", "[⚡TB]"},
		"chosen":                  {title(reward.StateActive), free, id, false, "[WT trial]", "[⚡WT trial]", "[⚡RD]", "[⚡TB]"},
		"no tries left":           {title(reward.StateUsed), free, id, true, "[P2P]", "[P2P]", "[⚡RD]", "[⚡TB]"},
		"not offered":             {title(reward.StateNone), free, id, true, "[P2P]", "[P2P]", "[⚡RD]", "[⚡TB]"},
		"not known":               {nil, free, id, true, "[P2P]", "[P2P]", "[⚡RD]", "[⚡TB]"},
		"on a plan":               {title(reward.StateNone), paidClaims(), id, true, "[WT]", "[⚡WT]", "[⚡RD]", "[⚡TB]"},
		// Its link carries no title, so a press gets the clip.
		"an id no link carries": {title(reward.StateAvailable), free, strings.Repeat("x", 129), true, "[P2P]", "[P2P]", "[⚡RD]", "[⚡TB]"},
	} {
		for _, by := range []struct {
			res  common.CheckAvailabilityResult
			want string
		}{{wt, c.wt}, {vaulted, c.vaulted}, {rd, c.realDebrid}, {tb, c.torb}} {
			lr := &gatedAvailability{res: &by.res}
			es := NewEnrichStream(nil, lr, &auth.User{}, c.cla, "https://webtor.io", "tok", "secret")
			es.title = c.title
			for _, fileUnknown := range []bool{false, true} {
				got, err := es.enrichStream(context.Background(), &StreamItem{InfoHash: "8c4adbf9ebdc2c31e4b3d01a9e9c5c0f2a1b3c4d", Name: "Addon\n1080p", FileIdxUnknown: fileUnknown}, c.id)
				if err != nil {
					t.Fatal(err)
				}
				if want := by.want + "\nAddon\n1080p"; got.Name != want || got.Cached != strings.Contains(want, "⚡") {
					t.Errorf("%s: %q, cached %v; want %q", name, got.Name, got.Cached, want)
				}
			}
			if len(lr.required) != 2 || lr.required[0] != c.required || lr.required[1] != c.required {
				t.Errorf("%s: asked with a plan required %v, want %v twice", name, lr.required, c.required)
			}
		}
	}
}
