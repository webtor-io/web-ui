package web

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"
	claimsproto "github.com/webtor-io/claims-provider/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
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

// TestViewer: Umami's viewer is one word for who is looking. Without an
// account it is "guest" whatever the claims say; a gift outranks what the
// account has under it; only a running trial is "trial", and a tier whose
// period says anything else, or was not read, is "paid".
func TestViewer(t *testing.T) {
	signedIn := &auth.User{ID: uuid.NewV4()}
	free := &claimsproto.Tier{Id: 0, Name: "free"}
	silver := &claimsproto.Tier{Id: 2, Name: "silver"}
	pass := &claimsproto.Pass{ExpiresAt: timestamppb.New(time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC)), RealTier: free}
	period := func(state string) *claims.Data {
		return &claims.Data{Context: &claimsproto.Context{Tier: silver, TierPeriod: &claimsproto.TierPeriod{Source: "patreon", State: state}}}
	}
	giftOverTrial := period("trial")
	giftOverTrial.Context.Pass = pass
	h := &Helper{}
	for _, tc := range []struct {
		name string
		u    *auth.User
		c    *claims.Data
		want string
	}{
		{"no account", &auth.User{}, &claims.Data{Context: &claimsproto.Context{Tier: free}}, "guest"},
		{"no account, whatever the claims", &auth.User{}, period("renewing"), "guest"},
		{"free", signedIn, &claims.Data{Context: &claimsproto.Context{Tier: free}}, "free"},
		{"free after a trial", signedIn, &claims.Data{Context: &claimsproto.Context{Tier: free, HadTrial: true}}, "former"},
		{"running trial", signedIn, period("trial"), "trial"},
		{"renewing plan", signedIn, period("renewing"), "paid"},
		{"cancelled plan until its end", signedIn, period("cancelled"), "paid"},
		{"plan without an honest date", signedIn, period(""), "paid"},
		{"plan, period not read", signedIn, &claims.Data{Context: &claimsproto.Context{Tier: silver}}, "paid"},
		{"gift", signedIn, &claims.Data{Context: &claimsproto.Context{Tier: silver, Pass: pass}}, "gift"},
		{"gift over a trial", signedIn, giftOverTrial, "gift"},
		{"no account, a gift in the claims", &auth.User{}, giftOverTrial, "guest"},
		{"no claims to read, as tier", signedIn, nil, "free"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := h.Viewer(tc.u, tc.c); got != tc.want {
				t.Errorf("Viewer = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestViewerWithoutProviderOrAccounts: nobody pays where nothing sells plans.
// The claims made up there carry tier 1 named "free" (claims.Fetch and the
// administrator's), so the name decides and not the id: a signed-in viewer is
// "free", as Umami's tier says, and one who is not is a "guest".
func TestViewerWithoutProviderOrAccounts(t *testing.T) {
	viewer := func(s *claims.Claims, u *models.User, admin bool) string {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx := context.WithValue(context.Background(), auth.IsAdminContext{}, admin)
		if u != nil {
			ctx = context.WithValue(ctx, auth.UserContext{}, u)
		}
		c.Request = httptest.NewRequest("GET", "/", nil).WithContext(ctx)
		d, err := s.MakeUserClaimsFromContext(c)
		if err != nil {
			t.Fatal(err)
		}
		return (&Helper{}).Viewer(auth.GetUserFromContext(c), d)
	}
	account := &models.User{UserID: uuid.NewV4(), Email: "admin"}
	noProvider := claims.New(nil, nil, nil)
	for _, tc := range []struct {
		name  string
		s     *claims.Claims
		u     *models.User
		admin bool
		want  string
	}{
		{"no provider, an account", noProvider, account, false, "free"},
		{"no provider, no account", noProvider, nil, false, "guest"},
		{"no accounts: the administrator", noProvider, account, true, "free"},
		// Never dialled: the administrator's claims are not the provider's.
		{"no accounts, a provider", claims.New(nil, &claims.Client{}, nil), account, true, "free"},
	} {
		if got := viewer(tc.s, tc.u, tc.admin); got != tc.want {
			t.Errorf("%s: Viewer = %q, want %q", tc.name, got, tc.want)
		}
	}
}
