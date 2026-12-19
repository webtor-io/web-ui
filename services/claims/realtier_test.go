package claims_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-pg/pg/v10"
	uuid "github.com/satori/go.uuid"
	proto "github.com/webtor-io/claims-provider/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
)

// passWins is an answer whose Silver comes from a gift pass, over the tier
// the account really has.
func passWins(real string) *proto.Context {
	return &proto.Context{
		Tier: &proto.Tier{Id: 2, Name: "silver"},
		Pass: &proto.Pass{
			ExpiresAt: timestamppb.New(time.Now().Add(14 * 24 * time.Hour)),
			RealTier:  &proto.Tier{Name: real},
		},
	}
}

// The middleware writes the tier the account really has to "user".tier, not
// the gift's: a gift over free leaves free in place and is no tier change.
// An answer without a pass (a provider older than Friends Pass) writes its
// tier as before.
func TestMiddlewareWritesTheRealTier(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := pgtest.Start(t)
	cases := []struct {
		name        string
		ctx         *proto.Context
		wantTier    string
		wantUpdated bool
	}{
		{"gift over free", passWins("free"), "free", false},
		{"gift over bronze", passWins("bronze"), "bronze", true},
		{"provider before FP", &proto.Context{Tier: &proto.Tier{Id: 2, Name: "silver"}}, "silver", true},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			var id uuid.UUID
			email := fmt.Sprintf("viewer%d@example.com", i)
			if _, err := db.QueryOne(pg.Scan(&id), `INSERT INTO "user" (email, tier) VALUES (?, 'free') RETURNING user_id`, email); err != nil {
				t.Fatal(err)
			}
			u, err := models.GetUserByID(ctx, db, id)
			if err != nil || u == nil {
				t.Fatalf("load user: %v", err)
			}
			f := &claimstest.Fake{}
			f.Set(func(*proto.GetRequest) *proto.GetResponse { return &proto.GetResponse{Context: tc.ctx} })
			s := claimstest.Serve(t, f, pgtest.CS(t, db))

			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), auth.UserContext{}, u))
			})
			s.RegisterHandler(r)
			var updated bool
			var tier string
			r.GET("/", func(c *gin.Context) {
				updated = claims.GetTierUpdateFromContext(c)
				tier = auth.GetUserFromContext(c).Tier
				c.Status(http.StatusOK)
			})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))

			if w.Code != http.StatusOK {
				t.Fatalf("status %d", w.Code)
			}
			if updated != tc.wantUpdated {
				t.Errorf("tier updated %v, want %v", updated, tc.wantUpdated)
			}
			if tier != tc.wantTier {
				t.Errorf("tier in the request %q, want %q", tier, tc.wantTier)
			}
			got, err := models.GetUserByID(ctx, db, id)
			if err != nil || got == nil {
				t.Fatalf("reload user: %v", err)
			}
			if got.Tier != tc.wantTier {
				t.Errorf(`"user".tier %q, want %q`, got.Tier, tc.wantTier)
			}
		})
	}
}
