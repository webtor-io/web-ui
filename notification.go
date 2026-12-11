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
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/notification"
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

	for _, days := range []int{7, 3, 1} {
		err := sendExpiringNotificationsByDays(ctx, db, expirePeriod, ns, days)
		if err != nil {
			log.WithError(err).WithField("days", days).Error("failed to send expiring notifications")
		}
	}

	if sent, err := ns.SendOwedWinBacks(ctx); err != nil {
		log.WithError(err).WithField("sent", sent).Error("failed to send owed winback letters")
	} else if sent > 0 {
		log.WithField("sent", sent).Info("owed winback letters sent")
	}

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
