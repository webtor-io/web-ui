// Package gift is Friends Pass in web-ui: the gate, the /gift/<code> page,
// the giver block and what the claims say about a gift. See
// docs/friends_pass.md.
package gift

import (
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/vault"
)

const flag = "friends-pass"

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f, cli.BoolFlag{
		Name:   flag,
		Usage:  "let paying members give Friends Pass links and redeem them on /gift",
		EnvVar: "FRIENDS_PASS",
	})
}

// Gifts is the Friends Pass gate, settled at start from the configuration:
// pass is nil whenever any dependency is missing, offers is nil without a
// catalog client, vault is nil without Vault.
type Gifts struct {
	pass   *payments.PassClient
	offers *offer.Service
	vault  *vault.Vault
	domain string
	now    func() time.Time
	noKey  sync.Once
}

// New settles the gate and says at start what keeps any part of it closed.
// offers == nil means there is no catalog client (USE_PAYMENTS is off).
func New(c *cli.Context, pass *payments.PassClient, offers *offer.Service) *Gifts {
	g := &Gifts{
		pass:   pass,
		offers: offers,
		domain: strings.TrimRight(c.String(common.DomainFlag), "/"),
		now:    time.Now,
	}
	if m := missing(c, pass); len(m) > 0 {
		g.pass = nil
		log.WithField("missing", strings.Join(m, ", ")).Info("friends pass is off: /gift answers unavailable, no giver block or announce")
		return g
	}
	if offers == nil {
		log.Info("friends pass: no catalog client (USE_PAYMENTS), giver block and announce hidden")
	}
	return g
}

// SetVault gives the end strip its Vault line (nil: no line). Vault is built
// after the template manager, so it comes late; called before the servers
// start, hence no lock.
func (g *Gifts) SetVault(v *vault.Vault) { g.vault = v }

// missing names the gate's dependencies this instance lacks, by
// configuration.
func missing(c *cli.Context, pass *payments.PassClient) []string {
	var m []string
	if !c.Bool(flag) {
		m = append(m, "FRIENDS_PASS")
	}
	if pass == nil {
		m = append(m, "webhook host (WEBHOOK_SERVICE_HOST)")
	}
	if claims.NewClient(c) == nil {
		m = append(m, "claims provider")
	}
	if auth.SharedAccount(c) {
		m = append(m, "per-user accounts (OVERRIDE_USER_EMAIL is set)")
	}
	return m
}

// On: /gift activates links.
func (g *Gifts) On() bool { return g != nil && g.pass != nil }

// Giving: On, and a catalog client to say what a member gives (the giver
// block and the announce).
func (g *Gifts) Giving() bool { return g.On() && g.offers != nil }

// catalog is the catalog in memory (nil before the first load, or without
// Giving) and its current gift (nil when the catalog has no friends_pass).
// A loaded catalog without the key is warned about once per process; not
// loaded yet is not "no key".
func (g *Gifts) catalog() (*payments.Catalog, *payments.FriendsPass) {
	if !g.Giving() {
		return nil, nil
	}
	cat := g.offers.Catalog()
	if cat == nil {
		return nil, nil
	}
	if cat.FriendsPass == nil {
		g.noKey.Do(func() {
			log.Warn("friends pass: the catalog has no friends_pass, giver block and announce hidden")
		})
	}
	return cat, cat.FriendsPass
}
