package gift

import (
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
	proto "github.com/webtor-io/claims-provider/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/vault"
)

var now = time.Date(2027, 1, 7, 12, 0, 0, 0, time.UTC)

// data is a claims answer; p == nil is a claims-provider older than FP.
func data(tier string, id uint32, p *proto.Pass) *claims.Data {
	return &proto.GetResponse{Context: &proto.Context{Tier: &proto.Tier{Id: id, Name: tier}, Pass: p}}
}

func u32(v uint32) *uint32 { return &v }

func ts(t time.Time) *timestamppb.Timestamp { return timestamppb.New(t) }

func TestEndNoticeFor(t *testing.T) {
	soon := now.Add(48 * time.Hour)
	for _, c := range []struct {
		name string
		d    *claims.Data
		want *EndNotice
	}{
		{"claims-provider older than FP", data("free", 0, nil), nil},
		{"no pass fields", data("free", 0, &proto.Pass{}), nil},
		{"ends in 48h", data("silver", 2, &proto.Pass{ExpiresAt: ts(soon)}), &EndNotice{Tier: "Silver"}},
		{"ends in 96h", data("silver", 2, &proto.Pass{ExpiresAt: ts(now.Add(96 * time.Hour))}), nil},
		{"ended a minute ago, cache lag", data("silver", 2, &proto.Pass{ExpiresAt: ts(now.Add(-time.Minute))}), nil},
		{"pays for bronze under the gift", data("silver", 2, &proto.Pass{ExpiresAt: ts(soon), PaidTierId: u32(1)}), nil},
		{"ended 5 days ago", data("free", 0, &proto.Pass{EndedAt: ts(now.Add(-5 * 24 * time.Hour))}), &EndNotice{Ended: true}},
		{"ended 15 days ago", data("free", 0, &proto.Pass{EndedAt: ts(now.Add(-15 * 24 * time.Hour))}), nil},
	} {
		got := EndNoticeFor(c.d, now)
		if (got == nil) != (c.want == nil) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
			continue
		}
		if got == nil {
			continue
		}
		if got.Ended != c.want.Ended || got.Tier != c.want.Tier {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
		html := string(got.AtHTML)
		if !got.Ended && (!strings.Contains(html, `data-localize-date="datetime"`) || !strings.Contains(html, soon.Format(time.RFC3339))) {
			t.Errorf("%s: AtHTML %q", c.name, html)
		}
		if got.Ended && html != "" {
			t.Errorf("%s: an ended gift names no date: %q", c.name, html)
		}
	}
}

func TestRecipientFor(t *testing.T) {
	end := time.Date(2027, 1, 10, 15, 4, 5, 0, time.UTC)
	free := &proto.Tier{Id: 0, Name: "free"}
	for _, c := range []struct {
		name string
		d    *claims.Data
		want *GiftRecipient
	}{
		{"claims-provider older than FP", data("silver", 2, nil), nil},
		{"pass without ExpiresAt", data("silver", 2, &proto.Pass{PaidTierId: u32(2)}), nil},
		{"gift, pays nothing", data("silver", 2, &proto.Pass{ExpiresAt: ts(end), RealTier: free}),
			&GiftRecipient{Tier: "Silver", RealFree: true}},
		{"gift, pays for bronze", data("silver", 2, &proto.Pass{ExpiresAt: ts(end), PaidTierId: u32(1), RealTier: &proto.Tier{Id: 1, Name: "bronze"}}),
			&GiftRecipient{Tier: "Silver", Paying: true}},
		{"gift, real tier without a name", data("silver", 2, &proto.Pass{ExpiresAt: ts(end), RealTier: &proto.Tier{}}),
			&GiftRecipient{Tier: "Silver", RealFree: true}},
	} {
		got := RecipientFor(c.d)
		if (got == nil) != (c.want == nil) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
			continue
		}
		if got == nil {
			continue
		}
		if got.Tier != c.want.Tier || got.Paying != c.want.Paying || got.RealFree != c.want.RealFree {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
		html := string(got.UntilHTML)
		if !strings.Contains(html, end.Format(time.RFC3339)) || !strings.Contains(html, `data-localize-date="datetime"`) {
			t.Errorf("%s: UntilHTML %q", c.name, html)
		}
	}
}

func TestAnnounce(t *testing.T) {
	withPass := func(fp payments.FriendsPass, extra ...payments.Tier) *payments.Catalog {
		return &payments.Catalog{Tiers: append(tiers(), extra...), FriendsPass: &fp}
	}
	silver14 := payments.FriendsPass{TierID: 2, TierName: "silver", Days: 14}
	paying := func(name string, id uint32) *claims.Data {
		return data(name, id, &proto.Pass{PaidTierId: u32(id)})
	}
	want := &Announce{Tier: "Silver", Unit: "weeks", N: 2}
	open := giving(withPass(silver14), true)
	noCatalogClient := giving(withPass(silver14), true)
	noCatalogClient.offers = nil
	closed := giving(withPass(silver14), true)
	closed.pass = nil
	for _, c := range []struct {
		name string
		g    *Gifts
		d    *claims.Data
		want *Announce
	}{
		{"catalog not loaded", giving(withPass(silver14), false), paying("silver", 2), nil},
		{"catalog without friends_pass", giving(&payments.Catalog{Tiers: tiers()}, true), paying("silver", 2), nil},
		{"pays for silver", open, paying("silver", 2), want},
		{"pays for gold", open, paying("gold", 3), want},
		{"pays for bronze", open, paying("bronze", 1), nil},
		{"a gift, pays nothing", open, data("silver", 2, &proto.Pass{ExpiresAt: ts(now.Add(5 * 24 * time.Hour))}), nil},
		{"claims-provider older than FP", open, data("silver", 2, nil), want},
		{"pays for silver, the gift is gold", giving(withPass(payments.FriendsPass{TierID: 3, TierName: "gold", Days: 7}), true), paying("silver", 2), nil},
		{"pays for a tier that is neither silver nor gold", giving(withPass(silver14, payments.Tier{TierID: 4, Name: "platinum"}), true), paying("platinum", 4), nil},
		{"no catalog client", noCatalogClient, paying("silver", 2), nil},
		{"gate closed", closed, paying("silver", 2), nil},
	} {
		got := c.g.Announce(c.d)
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	// The gold gift reads in its own term.
	if got := giving(withPass(payments.FriendsPass{TierID: 3, TierName: "gold", Days: 10}), true).Announce(paying("gold", 3)); got == nil || *got != (Announce{Tier: "Gold", Unit: "days", N: 10}) {
		t.Errorf("gold 10 days: %+v", got)
	}
}

// The template helper reads the strip at the Gifts clock.
func TestHelperStripUsesTheClock(t *testing.T) {
	h := NewHelper(&Gifts{now: func() time.Time { return now }}, nil)
	if got := h.GiftStrip(data("silver", 2, &proto.Pass{ExpiresAt: ts(now.Add(48 * time.Hour))})); got == nil || got.Tier != "Silver" {
		t.Errorf("GiftStrip = %+v", got)
	}
	if got := h.GiftAnnounce(data("silver", 2, nil)); got != nil {
		t.Errorf("GiftAnnounce on a closed gate = %+v", got)
	}
}

// The end strip's Vault line reads only for a signed-in user where Vault is
// configured. pg is nil in both cases, so a database read would panic.
func TestGiftVaultSavedWithoutVault(t *testing.T) {
	h := NewHelper(&Gifts{}, nil)
	if s := h.GiftVaultSaved(&auth.User{ID: uuid.NewV4()}); s != nil {
		t.Errorf("no Vault: %+v, want nil", s)
	}
	if s := h.GiftVaultSaved(nil); s != nil {
		t.Errorf("no user: %+v, want nil", s)
	}
	// An anonymous visitor is a User with no ID.
	h = NewHelper(&Gifts{vault: &vault.Vault{}}, nil)
	if s := h.GiftVaultSaved(&auth.User{}); s != nil {
		t.Errorf("anonymous: %+v, want nil", s)
	}
}
