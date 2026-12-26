package web

import (
	"testing"

	claimsproto "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/services/claims"
)

// A past trial means something on a free answer only.
func TestHadTrial(t *testing.T) {
	answer := func(tier uint32, hadTrial bool) *claims.Data {
		return &claims.Data{Context: &claimsproto.Context{Tier: &claimsproto.Tier{Id: tier}, HadTrial: hadTrial}}
	}
	for _, c := range []struct {
		name string
		d    *claims.Data
		want bool
	}{
		{"free, had a trial", answer(0, true), true},
		{"free", answer(0, false), false},
		{"on a plan, had a trial", answer(2, true), false},
		{"no claims", nil, false},
	} {
		if got := (&Helper{}).HadTrial(c.d); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
