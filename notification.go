package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/go-pg/pg/v10"
	_ "github.com/go-pg/pg/v10/orm"
	"github.com/pkg/errors"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/handlers/donate"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/notification"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	vService "github.com/webtor-io/web-ui/services/vault"
)

func makeNotificationCMD() cli.Command {
	notificationCMD := cli.Command{
		Name:    "notification",
		Aliases: []string{"n"},
		Usage:   "Notification management commands",
	}
	configureNotification(&notificationCMD)
	return notificationCMD
}

func configureNotification(c *cli.Command) {
	sendCmd := cli.Command{
		Name:    "send",
		Aliases: []string{"s"},
		Usage:   "Sends notifications about expiring resources",
		Action:  sendExpiringNotifications,
	}
	configureNotificationSend(&sendCmd)
	hintCmd := cli.Command{
		Name:   "patreon-link-hint",
		Usage:  "One-off letter to patrons whose Patreon email landed on an unused account (user ids on stdin, one per line; dry run without --send)",
		Flags:  []cli.Flag{cli.BoolFlag{Name: patreonLinkHintSendFlag, Usage: "actually send the letters; without it only print who would get one"}},
		Action: sendPatreonLinkHints,
	}
	configureNotificationSend(&hintCmd)
	c.Subcommands = []cli.Command{sendCmd, hintCmd}
}

func configureNotificationSend(c *cli.Command) {
	c.Flags = cs.RegisterPGFlags(c.Flags)
	c.Flags = common.RegisterFlags(c.Flags)
	c.Flags = api.RegisterFlags(c.Flags)
	c.Flags = claims.RegisterClientFlags(c.Flags)
	c.Flags = vService.RegisterApiFlags(c.Flags)
	c.Flags = vService.RegisterFlags(c.Flags)
	// The pass-ending letters: the webhook host for /pass/ending and the
	// catalog, the Patreon toggle for the trial's checkout.
	c.Flags = payments.RegisterFlags(c.Flags)
	c.Flags = donate.RegisterFlags(c.Flags)
}

func sendExpiringNotifications(c *cli.Context) error {
	ctx := context.Background()

	// Setting DB
	pg := cs.NewPG(c)
	defer pg.Close()

	// Setting Migrations
	m := cs.NewPGMigration(pg)
	err := m.Run()
	if err != nil {
		return errors.Wrap(err, "failed to run migrations")
	}

	db := pg.Get()
	if db == nil {
		return errors.New("db is nil")
	}

	// Setting Notification
	ns := notification.New(c, db, newI18n())

	expirePeriod := c.Duration(vService.VaultResourceExpirePeriodFlag)

	// For the letters that offer the promo plan, once for the run.
	claimsCl := claims.NewClient(c)
	defer claimsCl.Close()
	claimsSvc := claims.New(c, claimsCl, pg)
	// As serve.go: a nil *payments.Client in the interface would not be nil.
	var src offer.Source
	if pc := payments.New(c); pc != nil {
		src = pc
	}
	offers := offer.New(src, donate.Checkout(c))
	if !offers.Refresh(ctx) {
		log.Info("letters: no catalog (USE_PAYMENTS, webhook), they go without the speed and the trial")
	}

	for _, days := range []int{7, 3, 1} {
		err := sendExpiringNotificationsByDays(ctx, db, expirePeriod, ns, days)
		if err != nil {
			log.WithError(err).WithField("days", days).Error("failed to send expiring notifications")
		}
	}

	if err := sendRewardEndings(ctx, db, ns, time.Now(), newRewardEndDeps(claimsSvc, offers.Promo())); err != nil {
		log.WithError(err).Error("failed to send reward-ending letters")
	}

	if sent, err := ns.SendOwedWinBacks(ctx); err != nil {
		log.WithError(err).WithField("sent", sent).Error("failed to send owed winback letters")
	} else if sent > 0 {
		log.WithField("sent", sent).Info("owed winback letters sent")
	}

	sendPassEndings(ctx, c, db, ns, expirePeriod, claimsSvc, offers)

	// Pruning runs after the sending work above, not before: pruning first
	// could delete rows this run still needed (e.g. for the mailed-recently
	// dedupe check inside Send).
	const notificationFeedCap = 100
	if err := ns.PruneKeepingNewest(ctx, notificationFeedCap); err != nil {
		log.WithError(err).Error("failed to prune notifications")
	}

	return nil
}

// expiringRecipients reduces a pledge list to one destination address per
// user -- the set of accounts the expiry run has something to tell.
//
// A pledge whose User did not join is dropped, because there is no account
// to attribute a notification to. An undeliverable address is NOT dropped:
// SendExpiring goes through notification.Service.Send, which writes the
// feed entry unconditionally and decides about mail on its own (it fills
// the To column only for a deliverable address and never opens an SMTP
// connection without one). Filtering here would remove the user from this
// map and so skip the feed entry as well, leaving the self-hosted admin --
// whose address is the sentinel "admin" -- with no warning at all that
// their resources are about to disappear. Do not "restore" a Deliverable
// check here.
//
// Split out of sendExpiringNotificationsByDays so that rule can be tested
// without a database.
func expiringRecipients(pledges []vault.Pledge) map[string]string {
	userEmails := make(map[string]string)
	for _, p := range pledges {
		if p.User == nil {
			continue
		}
		userEmails[p.UserID.String()] = notification.RecipientEmail(p.User.Email, p.User.NotificationEmail)
	}
	return userEmails
}

func sendExpiringNotificationsByDays(ctx context.Context, db *pg.DB, expirePeriod time.Duration, ns *notification.Service, days int) error {
	log.WithField("days", days).Info("processing expiring notifications")

	startTime := time.Now().Add(time.Duration(days-1) * 24 * time.Hour)
	endTime := time.Now().Add(time.Duration(days) * 24 * time.Hour)

	// 1. Get all resources expiring in the range [days-1, days] from now
	// Logic: expire_at + expirePeriod
	var resources []vault.Resource
	err := db.Model(&resources).
		Context(ctx).
		WhereGroup(func(q *pg.Query) (*pg.Query, error) {
			q = q.WhereOr("expired_at IS NOT NULL AND expired_at + ? * interval '1 microsecond' BETWEEN ? AND ?",
				expirePeriod.Microseconds(), startTime, endTime)
			return q, nil
		}).
		Select()

	if err != nil {
		return errors.Wrap(err, "failed to get resources for notification")
	}

	if len(resources) == 0 {
		return nil
	}

	// 2. Get unique users
	resourceIDs := make([]string, len(resources))
	for i, r := range resources {
		resourceIDs[i] = r.ResourceID
	}

	var pledges []vault.Pledge
	err = db.Model(&pledges).
		Context(ctx).
		Relation("User").
		Where("resource_id IN (?)", pg.In(resourceIDs)).
		Select()

	if err != nil {
		return errors.Wrap(err, "failed to get pledges for notification")
	}

	userEmails := expiringRecipients(pledges)

	for userID, email := range userEmails {
		var userPledges []vault.Pledge
		err = db.Model(&userPledges).
			Context(ctx).
			Relation("Resource").
			Where("pledge.user_id = ?", userID).
			WhereGroup(func(q *pg.Query) (*pg.Query, error) {
				q = q.WhereOr("Resource.expired_at IS NOT NULL AND Resource.expired_at + ? * interval '1 microsecond' BETWEEN ? AND ?",
					expirePeriod.Microseconds(), startTime, endTime)
				return q, nil
			}).
			Select()

		if err != nil {
			log.WithError(err).WithField("user_id", userID).Error("failed to get user pledges for notification")
			continue
		}

		if len(userPledges) == 0 {
			continue
		}

		var expiring []vault.Resource
		for _, up := range userPledges {
			if up.Resource != nil {
				expiring = append(expiring, *up.Resource)
			}
		}

		if len(expiring) > 0 {
			uid, perr := uuid.FromString(userID)
			if perr != nil {
				log.WithError(perr).WithField("user_id", userID).Error("invalid user id for notification")
				continue
			}
			err = ns.SendExpiring(email, uid, days, expiring)
			if err != nil {
				log.WithError(err).WithField("email", email).Error("failed to send expiring notification")
			}
		}
	}
	return nil
}

// fetchClaims asks past both caches: the letters go by today's claims.
func fetchClaims(s *claims.Claims) func(u *models.User) (*claims.Data, error) {
	return func(u *models.User) (*claims.Data, error) {
		return s.Fetch(&claims.Request{Email: u.Email, PatreonUserID: u.PatreonUserID})
	}
}

// rewardEndDeps is what the reward-ending letters go by, the same for the whole
// run. No claims: no letters.
type rewardEndDeps struct {
	promo  *offer.Offer
	claims func(u *models.User) (*claims.Data, error)
}

// newRewardEndDeps: without a provider Fetch answers made-up free claims.
func newRewardEndDeps(claimsSvc *claims.Claims, promo *offer.Offer) rewardEndDeps {
	if !claimsSvc.HasProvider() {
		return rewardEndDeps{}
	}
	return rewardEndDeps{promo: promo, claims: fetchClaims(claimsSvc)}
}

// sendRewardEndings warns the accounts whose trial copy is deleted between a day
// and two from now. The run is daily, and the hour its window starts from leaves
// no gap between two runs that start some minutes apart. A copy the account
// keeps gets no letter (vault.RewardStays). One account's failure is a Warn.
func sendRewardEndings(ctx context.Context, db *pg.DB, ns *notification.Service, now time.Time, d rewardEndDeps) error {
	if d.claims == nil {
		log.Info("reward-ending letters: claims provider is not configured (CLAIMS_PROVIDER_SERVICE_HOST)")
		return nil
	}
	hour := now.Truncate(time.Hour)
	rs, err := models.GetVaultRewardsEnding(ctx, db, hour.Add(24*time.Hour), hour.Add(48*time.Hour))
	if err != nil {
		return err
	}
	for i := range rs {
		if err := sendRewardEnding(ctx, db, ns, &rs[i], d); err != nil {
			log.WithError(err).WithField("user_id", rs[i].UserID).Warn("failed to send reward-ending letter")
		}
	}
	return nil
}

func sendRewardEnding(ctx context.Context, db *pg.DB, ns *notification.Service, r *models.Reward, d rewardEndDeps) error {
	if stays, err := vService.RewardStays(ctx, db, r); err != nil || stays {
		return err
	}
	res, err := vault.GetResource(ctx, db, *r.ResourceID)
	if err != nil || res == nil {
		return err
	}
	u, err := models.GetUserByID(ctx, db, r.UserID)
	if err != nil || u == nil {
		return err
	}
	to := notification.RecipientEmail(u.Email, u.NotificationEmail)
	l := notification.RewardEndingLetter{ResourceID: res.ResourceID, Name: res.Name, EndsAt: *r.EndsAt, OwnEmail: to == u.Email}
	// The claims decide only how to keep the copy: unread, the letter still says
	// when it goes.
	if cl, err := d.claims(u); err != nil {
		log.WithError(err).WithField("user_id", u.UserID).Warn("reward-ending letter: failed to read claims, it goes without a way to keep the copy")
	} else if !claims.Paid(cl) {
		l.Plan = offer.VaultCTAOf(d.promo, claims.HadTrial(cl), offer.FromRewardEndEmail, res.RequiredVP)
	} else {
		points := vService.PointsFromClaims(cl)
		l.Room = points == nil || *points >= res.RequiredVP
	}
	return ns.SendRewardEnding(to, u.UserID, l)
}

// passEndingLead: a gift ending within this much of a run gets its letter.
// The run is daily, so a pass is in the window on three runs: a missed run or
// a failed claims read is caught up the next day, and the unique index keeps
// it to one letter. Hence "ends soon" in the subject, not "in 3 days".
const passEndingLead = 72 * time.Hour

type passEndingDeps struct {
	ending func(ctx context.Context, from, to time.Time) ([]payments.PassEnding, error)
	user   func(ctx context.Context, id uuid.UUID) (*models.User, error) // nil, nil: no such account
	claims func(u *models.User) (*claims.Data, error)
	saved  func(ctx context.Context, id uuid.UUID) (*vService.VaultSaved, error)
	send   func(to string, id uuid.UUID, l notification.PassEndingLetter) (bool, error)
	// letter carries what is the same for the whole run: FreeRateMbps, Promo.
	letter notification.PassEndingLetter
}

// runPassEndings writes the letter for every gift that ends within
// passEndingLead of now, and returns how many letters this run wrote. Only
// the list can fail the run; a failure for one recipient is a Warn and a
// skip, and the window brings the pass back tomorrow.
func runPassEndings(ctx context.Context, now time.Time, d passEndingDeps) (int, error) {
	passes, err := d.ending(ctx, now, now.Add(passEndingLead))
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, p := range passes {
		lg := log.WithField("user_id", p.RecipientUserID)
		id, err := uuid.FromString(p.RecipientUserID)
		if err != nil {
			lg.WithError(err).Warn("pass-ending letter: bad recipient id")
			continue
		}
		u, err := d.user(ctx, id)
		if err != nil {
			lg.WithError(err).Warn("pass-ending letter: failed to load the account")
			continue
		}
		if u == nil {
			continue // the account is gone: nobody to tell
		}
		cl, err := d.claims(u)
		if err != nil {
			lg.WithError(err).Warn("pass-ending letter: failed to read claims")
			continue
		}
		// As the end strip (gift.EndNoticeFor): the gift still gives the
		// tier and the recipient pays for none under it. Patreon on the
		// gift's tier takes the pass's place (no expires_at); a lower paid
		// tier under it is paid_tier_id > 0.
		if claims.PassExpiresAt(cl) == nil || claims.PaidTierID(cl) != 0 {
			continue
		}
		saved, err := d.saved(ctx, id)
		if err != nil {
			lg.WithError(err).Warn("pass-ending letter: failed to read Vault")
			continue
		}
		l := d.letter
		l.Tier, l.ExpiresAt, l.Vault = p.TierName, p.PassExpiresAt, saved
		written, err := d.send(notification.RecipientEmail(u.Email, u.NotificationEmail), id, l)
		if err != nil {
			lg.WithError(err).Warn("pass-ending letter: failed to send")
			continue
		}
		if written {
			sent++
		}
	}
	return sent, nil
}

// sendPassEndings is the letter step of the daily run. It needs the webhook's
// pass API (the list) and a claims provider (who still has the gift and pays
// for nothing): without either it says so and writes nothing. The catalog and
// Vault are optional: without the catalog the letters go without the speed
// and the trial, without Vault without its line. FRIENDS_PASS does not gate
// it: with giving turned off, the gifts already given still end.
func sendPassEndings(ctx context.Context, c *cli.Context, db *pg.DB, ns *notification.Service, expirePeriod time.Duration, claimsSvc *claims.Claims, offers *offer.Service) {
	passCl := payments.NewPass(c)
	if passCl == nil {
		log.Info("pass-ending letters: webhook pass client is not configured (WEBHOOK_SERVICE_HOST)")
		return
	}
	if !claimsSvc.HasProvider() {
		log.Info("pass-ending letters: claims provider is not configured (CLAIMS_PROVIDER_SERVICE_HOST)")
		return
	}
	saved := func(context.Context, uuid.UUID) (*vService.VaultSaved, error) { return nil, nil }
	if vService.Configured(c) {
		saved = func(ctx context.Context, id uuid.UUID) (*vService.VaultSaved, error) {
			return vService.LoadSaved(ctx, db, id, expirePeriod)
		}
	}
	sent, err := runPassEndings(ctx, time.Now(), passEndingDeps{
		ending: passCl.Ending,
		user: func(ctx context.Context, id uuid.UUID) (*models.User, error) {
			return models.GetUserByID(ctx, db, id)
		},
		claims: fetchClaims(claimsSvc),
		saved:  saved,
		send:   ns.SendPassEnding,
		letter: notification.PassEndingLetter{FreeRateMbps: offers.FreeRateMbps(), Promo: offers.Promo()},
	})
	if err != nil {
		log.WithError(err).Error("failed to send pass-ending letters")
		return
	}
	log.WithField("sent", sent).Info("pass-ending letters sent")
}

const patreonLinkHintSendFlag = "send"

// patreonLinkHintSkip decides whether the letter goes to an account: it
// returns the reason to skip, or "" to send. Pure, so it is tested without a
// database. tier is the tier the claims provider reports for the account's
// Patreon email; linkedTo is the account the patron's Patreon id is linked to
// with the button, uuid.Nil when none.
func patreonLinkHintSkip(u *models.User, unused bool, tier string, linkedTo uuid.UUID) string {
	switch {
	case u == nil:
		return "no such user"
	case u.PatreonLinkedAt != nil:
		return "already linked"
	case linkedTo != uuid.Nil && linkedTo != u.UserID:
		return "patreon linked elsewhere"
	case !unused:
		return "account in use"
	case tier == "" || tier == "free":
		return "free tier"
	}
	return ""
}

// maskEmail keeps the first character and the domain: the output of the
// command is pasted into a chat.
func maskEmail(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at < 1 {
		return "***"
	}
	return email[:1] + "***" + email[at:]
}

type patreonLinkHintDeps struct {
	// load returns the user (nil when missing), whether the account is
	// unused, the tier the claims provider reports, and the account the
	// patron's Patreon id is linked to (uuid.Nil when none). An error means
	// "skip this user": it is never read as "free".
	load func(ctx context.Context, id uuid.UUID) (*models.User, bool, string, uuid.UUID, error)
	send func(ctx context.Context, to string, id uuid.UUID, tier string) (bool, error)
}

// runPatreonLinkHint reads user ids from in, one per line, and prints one line
// per id. Without send nothing is mailed. It returns an error when any user
// could not be decided or sent to, so the exit code shows it.
func runPatreonLinkHint(ctx context.Context, in io.Reader, out io.Writer, send bool, d patreonLinkHintDeps) error {
	var nSend, nSkip, nFail int
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		id, err := uuid.FromString(line)
		if err != nil {
			_, _ = fmt.Fprintf(out, "%s skip bad id\n", line)
			nSkip++
			continue
		}
		u, unused, tier, linkedTo, err := d.load(ctx, id)
		if err != nil {
			_, _ = fmt.Fprintf(out, "%s skip %s\n", line, err.Error())
			nFail++
			continue
		}
		if reason := patreonLinkHintSkip(u, unused, tier, linkedTo); reason != "" {
			_, _ = fmt.Fprintf(out, "%s skip %s\n", line, reason)
			nSkip++
			continue
		}
		if !notification.Deliverable(u.Email) {
			_, _ = fmt.Fprintf(out, "%s skip undeliverable email\n", line)
			nSkip++
			continue
		}
		if send {
			sent, err := d.send(ctx, u.Email, id, tier)
			if err != nil {
				_, _ = fmt.Fprintf(out, "%s skip send error: %s\n", line, err.Error())
				nFail++
				continue
			}
			if !sent {
				_, _ = fmt.Fprintf(out, "%s skip already-sent\n", line)
				nSkip++
				continue
			}
		}
		_, _ = fmt.Fprintf(out, "%s send %s\n", line, maskEmail(u.Email))
		nSend++
	}
	if err := sc.Err(); err != nil {
		return errors.Wrap(err, "failed to read ids")
	}
	mode := "dry run, nothing sent"
	if send {
		mode = "sent"
	}
	_, _ = fmt.Fprintf(out, "total: send %d (%s), skip %d, errors %d\n", nSend, mode, nSkip, nFail)
	if nFail > 0 {
		return errors.Errorf("%d users failed, see the lines above", nFail)
	}
	return nil
}

func sendPatreonLinkHints(c *cli.Context) error {
	ctx := context.Background()
	send := c.Bool(patreonLinkHintSendFlag)

	pg := cs.NewPG(c)
	defer pg.Close()
	db := pg.Get()
	if db == nil {
		return errors.New("db is nil")
	}

	ns := notification.New(c, db, newI18n())
	// Before stdin is read: a --send that cannot mail must not look like a run.
	if send && !ns.MailConfigured() {
		return errors.New("mail is not configured (SMTP host), refusing --send")
	}

	claimsCl := claims.NewClient(c)
	defer claimsCl.Close()
	claimsSvc := claims.New(c, claimsCl, pg)
	// Without a provider Fetch answers made-up free-tier claims; every user
	// would be a quiet "free tier" skip.
	if !claimsSvc.HasProvider() {
		return errors.New("claims provider is not configured")
	}

	return runPatreonLinkHint(ctx, os.Stdin, c.App.Writer, send, patreonLinkHintDeps{
		load: func(ctx context.Context, id uuid.UUID) (*models.User, bool, string, uuid.UUID, error) {
			u, err := models.GetUserByID(ctx, db, id)
			if err != nil {
				return nil, false, "", uuid.Nil, err
			}
			if u == nil {
				return nil, false, "", uuid.Nil, nil
			}
			unused, err := models.AccountUnused(ctx, db, id)
			if err != nil {
				return nil, false, "", uuid.Nil, err
			}
			cl, err := claimsSvc.Get(&claims.Request{Email: u.Email, PatreonUserID: u.PatreonUserID})
			if err != nil {
				return nil, false, "", uuid.Nil, errors.Errorf("claims error: %v", err)
			}
			tier := ""
			if cl.GetContext().GetTier() != nil {
				tier = cl.GetContext().GetTier().GetName()
			}
			// The id claims found by this email, the same one pickAccount
			// routes events by: the patron may have linked it to the account
			// they use since the list was made.
			linkedTo := uuid.Nil
			if pid := cl.GetContext().GetPatreonUserId(); pid != "" {
				lu, err := models.GetUserByLinkedPatreonID(ctx, db, pid)
				if err != nil {
					return nil, false, "", uuid.Nil, err
				}
				if lu != nil {
					linkedTo = lu.UserID
				}
			}
			return u, unused, tier, linkedTo, nil
		},
		send: ns.SendPatreonLinkHint,
	})
}
