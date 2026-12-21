package profile

import (
	"testing"
	"time"

	proto "github.com/webtor-io/claims-provider/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/webtor-io/web-ui/services/claims"
	web "github.com/webtor-io/web-ui/services/web"
)

func TestTierCard(t *testing.T) {
	at := time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC)
	const manage = "https://www.patreon.com/settings/memberships"
	answer := func(tier uint32, p *proto.Pass, tp *proto.TierPeriod, pd *proto.PaymentDeclined) *claims.Data {
		return &proto.GetResponse{Context: &proto.Context{
			Tier: &proto.Tier{Id: tier}, Pass: p, TierPeriod: tp, PaymentDeclined: pd,
		}}
	}
	period := func(source, state string, member bool) *proto.TierPeriod {
		return &proto.TierPeriod{Source: source, State: state, At: timestamppb.New(at), PatreonMember: member}
	}
	declined := &proto.PaymentDeclined{Charge: "first", PatreonUserId: "777"}
	pass := &proto.Pass{ExpiresAt: timestamppb.New(at)}

	for _, c := range []struct {
		name          string
		cl            *claims.Data
		manageURL     string
		wantKey       string // "" = no TierPeriod
		wantWithTime  bool
		wantNoDate    bool // a line without a moment
		wantDeclined  *Declined
		wantElsewhere bool
	}{
		{name: "no claims", cl: nil, manageURL: manage},
		{name: "provider without the new fields", cl: answer(2, nil, nil, nil), manageURL: manage},

		{name: "renewing: the date alone", cl: answer(2, nil, period("patreon", "renewing", true), nil),
			manageURL: manage, wantKey: "profile.period.renewing"},
		{name: "cancelled: with the time", cl: answer(2, nil, period("patreon", "cancelled", true), nil),
			wantKey: "profile.period.cancelled", wantWithTime: true},
		{name: "trial: with the time", cl: answer(2, nil, period("patreon", "trial", true), nil),
			wantKey: "profile.period.trial", wantWithTime: true},
		{name: "prepaid crypto, no patreon row", cl: answer(2, nil, period("crypto", "prepaid", false), nil),
			wantKey: "profile.period.prepaid", wantWithTime: true, wantElsewhere: true},
		{name: "fixed manual, no patreon row", cl: answer(2, nil, period("manual", "fixed", false), nil),
			wantKey: "profile.period.fixed", wantWithTime: true, wantElsewhere: true},

		{name: "the pass gave the tier", cl: answer(2, pass, period("patreon", "renewing", true), nil)},
		{name: "a pass that did not win", cl: answer(2, &proto.Pass{}, period("patreon", "renewing", true), nil),
			wantKey: "profile.period.renewing"},

		{name: "unknown state", cl: answer(2, nil, period("patreon", "paused", true), nil)},
		{name: "no honest date", cl: answer(2, nil, &proto.TierPeriod{Source: "patreon", PatreonMember: true}, nil)},
		{name: "renewing without a moment", cl: answer(2, nil, &proto.TierPeriod{Source: "patreon", State: "renewing", PatreonMember: true}, nil)},

		{name: "crypto with a patreon row keeps the patreon block",
			cl: answer(2, nil, period("crypto", "prepaid", true), nil), wantKey: "profile.period.prepaid", wantWithTime: true},
		{name: "unknown source keeps the patreon block",
			cl: answer(2, nil, &proto.TierPeriod{}, nil)},
		{name: "manual without a date, no patreon row: no end, no patreon block",
			cl:      answer(2, nil, &proto.TierPeriod{Source: "manual"}, nil),
			wantKey: "profile.period.perpetual", wantNoDate: true, wantElsewhere: true},
		{name: "manual without a date beside a patreon row",
			cl:      answer(2, nil, &proto.TierPeriod{Source: "manual", PatreonMember: true}, nil),
			wantKey: "profile.period.perpetual", wantNoDate: true},
		{name: "manual without a date, but a moment came: not the no-end line",
			cl: answer(2, nil, &proto.TierPeriod{Source: "manual", At: timestamppb.New(at)}, nil), wantElsewhere: true},
		{name: "the pass gave the tier over a manual without a date",
			cl: answer(2, pass, &proto.TierPeriod{Source: "manual"}, nil), wantElsewhere: true},

		{name: "declined on free", cl: answer(0, nil, nil, declined), manageURL: manage,
			wantDeclined: &Declined{Charge: "first"}},
		{name: "declined without a place to fix it", cl: answer(0, nil, nil, declined), manageURL: ""},
		{name: "declined on a paid tier", cl: answer(2, nil, nil, declined), manageURL: manage},
	} {
		t.Run(c.name, func(t *testing.T) {
			tp, dec, elsewhere := tierCard(c.cl, c.manageURL)
			switch {
			case c.wantKey == "" && tp != nil:
				t.Errorf("TierPeriod = %+v, want nil", tp)
			case c.wantKey != "" && tp == nil:
				t.Errorf("TierPeriod = nil, want %s", c.wantKey)
			case c.wantKey != "":
				if tp.Key != c.wantKey {
					t.Errorf("Key = %q, want %q", tp.Key, c.wantKey)
				}
				want := web.LocalTimeHTML(at, c.wantWithTime)
				if c.wantNoDate {
					want = ""
				}
				if tp.AtHTML != want {
					t.Errorf("AtHTML = %s, want %s", tp.AtHTML, want)
				}
			}
			switch {
			case c.wantDeclined == nil && dec != nil:
				t.Errorf("Declined = %+v, want nil", dec)
			case c.wantDeclined != nil && (dec == nil || *dec != *c.wantDeclined):
				t.Errorf("Declined = %+v, want %+v", dec, c.wantDeclined)
			}
			if elsewhere != c.wantElsewhere {
				t.Errorf("BillingElsewhere = %v, want %v", elsewhere, c.wantElsewhere)
			}
		})
	}
}
