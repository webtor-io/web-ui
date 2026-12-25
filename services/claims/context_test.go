package claims

import (
	"testing"
	"time"

	proto "github.com/webtor-io/claims-provider/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func resp(tier uint32, name string, p *proto.Pass) *Data {
	return &proto.GetResponse{Context: &proto.Context{Tier: &proto.Tier{Id: tier, Name: name}, Pass: p}}
}

func u32(v uint32) *uint32 { return &v }

var passEnd = time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC)

func TestPaidTierID(t *testing.T) {
	for _, c := range []struct {
		name string
		d    *Data
		want uint32
	}{
		{"no answer", nil, 0},
		{"provider older than friends pass", resp(2, "silver", nil), 2},
		{"paid tier known", resp(2, "silver", &proto.Pass{PaidTierId: u32(1)}), 1},
		{"pays nothing", resp(2, "silver", &proto.Pass{PaidTierId: u32(0)}), 0},
		{"pass won, paid unknown", resp(2, "silver", &proto.Pass{ExpiresAt: timestamppb.New(passEnd)}), 0},
		{"paid unknown, pass did not win", resp(2, "silver", &proto.Pass{}), 2},
	} {
		if got := PaidTierID(c.d); got != c.want {
			t.Errorf("%s: PaidTierID = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestRealTierName(t *testing.T) {
	for _, c := range []struct {
		name string
		p    *proto.Pass
		want string
	}{
		{"pass won", &proto.Pass{ExpiresAt: timestamppb.New(passEnd), RealTier: &proto.Tier{Id: 1, Name: "bronze"}}, "bronze"},
		{"pass won without real tier", &proto.Pass{ExpiresAt: timestamppb.New(passEnd)}, "silver"},
		{"real tier without a winning pass", &proto.Pass{RealTier: &proto.Tier{Id: 1, Name: "bronze"}}, "silver"},
		{"empty pass", &proto.Pass{}, "silver"},
		{"no pass", nil, "silver"},
	} {
		if got := RealTierName(resp(2, "silver", c.p)); got != c.want {
			t.Errorf("%s: RealTierName = %q, want %q", c.name, got, c.want)
		}
	}
}

// An absent timestamp must read as nil, never as 1970 (AsTime on nil).
func TestPassTimes(t *testing.T) {
	for _, p := range []*proto.Pass{nil, {}} {
		d := resp(2, "silver", p)
		if got := PassExpiresAt(d); got != nil {
			t.Errorf("pass %v: PassExpiresAt = %v, want nil", p, got)
		}
		if got := PassEndedAt(d); got != nil {
			t.Errorf("pass %v: PassEndedAt = %v, want nil", p, got)
		}
	}
	ended := passEnd.Add(-time.Hour)
	d := resp(0, "free", &proto.Pass{ExpiresAt: timestamppb.New(passEnd), EndedAt: timestamppb.New(ended)})
	if got := PassExpiresAt(d); got == nil || !got.Equal(passEnd) {
		t.Errorf("PassExpiresAt = %v, want %v", got, passEnd)
	}
	if got := PassEndedAt(d); got == nil || !got.Equal(ended) {
		t.Errorf("PassEndedAt = %v, want %v", got, ended)
	}
}

func TestPassUnknown(t *testing.T) {
	for _, c := range []struct {
		name string
		d    *Data
		want bool
	}{
		{"no answer", nil, false},
		{"provider older than friends pass", resp(2, "silver", nil), false},
		{"empty pass", resp(2, "silver", &proto.Pass{}), false},
		{"pass not read", resp(2, "silver", &proto.Pass{Unknown: true}), true},
	} {
		if got := PassUnknown(c.d); got != c.want {
			t.Errorf("%s: PassUnknown = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHadTrial(t *testing.T) {
	free := &proto.Tier{Id: 0, Name: "free"}
	for _, c := range []struct {
		name string
		d    *Data
		want bool
	}{
		{"no answer", nil, false},
		{"no context", &Data{}, false},
		{"provider older than the field", resp(0, "free", nil), false},
		{"no provider (makeAdminClaims)", (&Claims{}).makeAdminClaims(), false},
		{"free, had a trial", &Data{Context: &proto.Context{Tier: free, HadTrial: true}}, true},
	} {
		if got := HadTrial(c.d); got != c.want {
			t.Errorf("%s: HadTrial = %v, want %v", c.name, got, c.want)
		}
	}
}

// Terms are those of the kind asked for, and there are none without an answer,
// in an answer older than the field and in the made-up one.
func TestTrialTerms(t *testing.T) {
	film := &proto.Trial{Kind: proto.TrialKind_TRIAL_KIND_FILM, Resources: 2, Days: 5}
	both := &Data{Claims: &proto.Claims{Trials: []*proto.Trial{{Kind: proto.TrialKind_TRIAL_KIND_VAULT, Resources: 1, Days: 3}, film}}}
	for _, c := range []struct {
		name string
		d    *Data
		want *proto.Trial
	}{
		{"no answer", nil, nil},
		{"no claims", &Data{}, nil},
		{"no terms", &Data{Claims: &proto.Claims{}}, nil},
		{"no provider", (&Claims{}).makeAdminClaims(), nil},
		{"another kind", &Data{Claims: &proto.Claims{Trials: both.Claims.Trials[:1]}}, nil},
		{"two kinds", both, film},
	} {
		if got := TrialTerms(c.d, proto.TrialKind_TRIAL_KIND_FILM); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
