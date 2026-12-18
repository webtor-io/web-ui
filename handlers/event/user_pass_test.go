package event

import (
	"fmt"
	"strings"
	"testing"
	"time"

	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
)

// giftOver makes an answer's tier come from a gift pass that runs for a
// week more, over the tier the account really has.
func giftOver(real string) func(*proto.GetResponse) {
	return func(r *proto.GetResponse) {
		r.Context.Pass = &proto.Pass{
			ExpiresAt: timestamppb.New(time.Now().Add(7 * 24 * time.Hour)),
			RealTier:  &proto.Tier{Name: real},
		}
	}
}

// A Patreon membership that starts during a gift: the account gets the tier
// it pays for, in "user".tier and in its welcome, not the gift's. Without a
// pass in the answer (a provider older than Friends Pass) it is as before.
func TestPatreonDuringAGiftWelcomesTheRealTier(t *testing.T) {
	db := pgtest.Start(t)
	cases := []struct {
		name     string
		edit     func(*proto.GetResponse)
		wantKey  string
		wantTier string
	}{
		{"same tier: no gift in the answer", nil, "tier-welcome-silver", "silver"},
		{"lower tier under the gift", giftOver("bronze"), "tier-welcome-bronze", "bronze"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			email := fmt.Sprintf("patron%d@example.com", i)
			id := newUser(t, db, email)
			p := &fakeClaimsProvider{ids: map[string]string{}}
			p.set("silver", email, "")
			p.setEdit(tc.edit)
			journal := &memJournal{}
			h := &Handler{
				pg:     pgtest.CS(t, db),
				claims: claimstest.Serve(t, p, &cs.PG{}),
				ns:     newTestNotificationService(t, journal, &recordingMailer{}),
			}

			if err := h.userUpdated([]byte(`{"email":"` + email + `","source":"patreon"}`)); err != nil {
				t.Fatal(err)
			}
			if got := reloadUser(t, db, id).Tier; got != tc.wantTier {
				t.Errorf("tier %q, want %q", got, tc.wantTier)
			}
			var keys []string
			journal.mu.Lock()
			for _, n := range journal.rows {
				if n.UserID != nil && *n.UserID == id && strings.HasPrefix(n.Key, "tier-welcome-") {
					keys = append(keys, n.Key)
				}
			}
			journal.mu.Unlock()
			if len(keys) != 1 || keys[0] != tc.wantKey {
				t.Errorf("tier welcomes %q, want exactly %q", keys, tc.wantKey)
			}
		})
	}
}
