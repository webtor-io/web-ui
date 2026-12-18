package web

import (
	"testing"
	"time"

	claimsproto "github.com/webtor-io/claims-provider/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/webtor-io/web-ui/services/claims"
)

// TestTierSource: Umami's tier_source is "pass" only when a pass gave this
// answer's tier (claims.PassExpiresAt); a pass without an end, no claims and
// claims from a provider older than friends passes have none.
func TestTierSource(t *testing.T) {
	answer := func(p *claimsproto.Pass) *claims.Data {
		return &claims.Data{Context: &claimsproto.Context{Tier: &claimsproto.Tier{Id: 2, Name: "silver"}, Pass: p}}
	}
	h := &Helper{}
	for _, tc := range []struct {
		name string
		c    *claims.Data
		want string
	}{
		{"pass with an end", answer(&claimsproto.Pass{ExpiresAt: timestamppb.New(time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC))}), "pass"},
		{"pass without an end", answer(&claimsproto.Pass{}), ""},
		{"no claims", nil, ""},
		{"provider older than friends pass", answer(nil), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := h.TierSource(tc.c); got != tc.want {
				t.Errorf("TierSource = %q, want %q", got, tc.want)
			}
		})
	}
}
