package main

import (
	"context"
	"errors"
	"flag"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/notification"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	vService "github.com/webtor-io/web-ui/services/vault"
)

// --- shared fakes for the notification service ---
//
// These let a test in this package drive the real notification.Service
// (via notification.NewWith) instead of a recording mock, which is what
// makes "a feed row was written" an assertion rather than an inference.
// vault_test.go uses them too.

// memJournal is the notification table. GetLastMailedByKeyAndUser only ever
// considers rows with MailedAt set, the same restriction the real SQL
// applies -- a row nobody ever mailed must not look like a duplicate.
type memJournal struct {
	mu   sync.Mutex
	rows []*models.Notification
}

func (j *memJournal) GetLastMailedByKeyAndUser(_ context.Context, key string, userID uuid.UUID) (*models.Notification, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := len(j.rows) - 1; i >= 0; i-- {
		r := j.rows[i]
		if r.Key == key && r.UserID != nil && *r.UserID == userID && r.MailedAt != nil {
			return r, nil
		}
	}
	return nil, nil
}

// GetLastByKeyAndUser is the feed guard's read: the newest row for this key
// and user whether or not it was ever mailed. No MailedAt condition here --
// that is the whole difference from the method above, and dropping it is
// what lets a redelivered event find its existing entry instead of adding a
// second one.
func (j *memJournal) GetLastByKeyAndUser(_ context.Context, key string, userID uuid.UUID) (*models.Notification, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := len(j.rows) - 1; i >= 0; i-- {
		r := j.rows[i]
		if r.Key == key && r.UserID != nil && *r.UserID == userID {
			return r, nil
		}
	}
	return nil, nil
}

func (j *memJournal) Create(_ context.Context, n *models.Notification) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if n.NotificationID == (uuid.UUID{}) {
		n.NotificationID = uuid.NewV4()
	}
	n.CreatedAt = time.Now()
	j.rows = append(j.rows, n)
	return nil
}

func (j *memJournal) ListOwed(context.Context, string, time.Time, time.Time, int) ([]models.Notification, error) {
	return nil, nil
}

func (j *memJournal) ClaimOwed(context.Context, uuid.UUID, time.Time) (bool, error) {
	return false, nil
}

func (j *memJournal) MarkMailed(_ context.Context, id uuid.UUID, to string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	for _, r := range j.rows {
		if r.NotificationID == id {
			r.MailedAt = &now
		}
	}
	return nil
}

func (j *memJournal) CountUnread(_ context.Context, userID uuid.UUID) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := 0
	for _, r := range j.rows {
		if r.UserID != nil && *r.UserID == userID && r.ReadAt == nil {
			n++
		}
	}
	return n, nil
}

func (j *memJournal) ListByUser(_ context.Context, userID uuid.UUID, limit int) ([]models.Notification, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []models.Notification
	for i := len(j.rows) - 1; i >= 0 && len(out) < limit; i-- {
		if r := j.rows[i]; r.UserID != nil && *r.UserID == userID {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (j *memJournal) MarkAllRead(_ context.Context, userID uuid.UUID) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	for _, r := range j.rows {
		if r.UserID != nil && *r.UserID == userID && r.ReadAt == nil {
			r.ReadAt = &now
		}
	}
	return nil
}

func (j *memJournal) PruneKeepingNewest(_ context.Context, _ int) error { return nil }

// AccountLang is not exercised by this package's tests -- they assert on
// the send/dedupe wiring, not on letter language -- but the type still has
// to satisfy notificationStore.
func (j *memJournal) AccountLang(_ context.Context, _ uuid.UUID) string { return "" }

// recordingMailer is the SMTP transport, minus the SMTP. Configured reports
// true so that a message the service declines to send is the service's own
// decision about the address, not a missing mail server.
type recordingMailer struct {
	mu   sync.Mutex
	sent []string
}

func (m *recordingMailer) Send(to, _, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, to)
	return nil
}

// --- tests for expiringRecipients ---

func expiringPledge(userID uuid.UUID, user *models.User) vaultModels.Pledge {
	return vaultModels.Pledge{
		PledgeID:   uuid.NewV4(),
		ResourceID: "res1",
		UserID:     userID,
		Amount:     1.0,
		Funded:     true,
		User:       user,
	}
}

// The expiry cron's recipient set keeps an account whose address cannot be
// mailed. Dropping it here is what used to make the whole run invisible to
// a self-hosted admin: the address is the sentinel "admin", so the account
// would be filtered out before anything was sent, and with it went the feed
// entry that is the only warning such an instance ever gets.
func TestExpiringRecipientsKeepsUndeliverableAddress(t *testing.T) {
	adminID := uuid.NewV4()
	userID := uuid.NewV4()

	got := expiringRecipients([]vaultModels.Pledge{
		expiringPledge(adminID, &models.User{UserID: adminID, Email: "admin"}),
		expiringPledge(userID, &models.User{UserID: userID, Email: "viewer@example.com"}),
	})

	if len(got) != 2 {
		t.Fatalf("recipients: got %d, want 2 — an unmailable account is still owed a feed entry: %v", len(got), got)
	}
	if got[adminID.String()] != "admin" {
		t.Errorf("admin address: got %q, want %q", got[adminID.String()], "admin")
	}
	if got[userID.String()] != "viewer@example.com" {
		t.Errorf("viewer address: got %q", got[userID.String()])
	}
}

// A pledge with no account joined is still dropped: there is no user to
// attribute a notification to, so there is nothing to write.
func TestExpiringRecipientsDropsPledgeWithoutUser(t *testing.T) {
	got := expiringRecipients([]vaultModels.Pledge{expiringPledge(uuid.NewV4(), nil)})
	if len(got) != 0 {
		t.Fatalf("recipients: got %v, want none — a pledge without an account has no recipient", got)
	}
}

// A confirmed notification address wins over the account address, the same
// choice notification.RecipientEmail makes everywhere else.
func TestExpiringRecipientsPrefersNotificationAddress(t *testing.T) {
	adminID := uuid.NewV4()
	notify := "ops@example.com"

	got := expiringRecipients([]vaultModels.Pledge{
		expiringPledge(adminID, &models.User{UserID: adminID, Email: "admin", NotificationEmail: &notify}),
	})

	if got[adminID.String()] != notify {
		t.Errorf("address: got %q, want the confirmed notification address %q", got[adminID.String()], notify)
	}
}

// End to end for the site: the address expiringRecipients kept is handed to
// the real notification service, and a feed row comes out of it. This is
// what the caller-side guard used to prevent -- not a letter (there was
// never going to be one), but the entry itself.
func TestExpiringNotificationReachesTheFeedForUndeliverableAddress(t *testing.T) {
	adminID := uuid.NewV4()
	mail := &recordingMailer{}
	ns := notification.NewWith(&memJournal{}, mail, nil, "https://webtor.io", "templates/notification")

	recipients := expiringRecipients([]vaultModels.Pledge{
		expiringPledge(adminID, &models.User{UserID: adminID, Email: "admin"}),
	})
	addr, ok := recipients[adminID.String()]
	if !ok {
		t.Fatalf("the unmailable account was filtered out of the recipient set")
	}

	resources := []vaultModels.Resource{{ResourceID: "res1", Name: "Sample Movie"}}
	if err := ns.SendExpiring(addr, adminID, 3, resources, nil); err != nil {
		t.Fatalf("send expiring: %v", err)
	}

	rows, err := ns.ListByUser(context.Background(), adminID, 10)
	if err != nil {
		t.Fatalf("list notifications: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("feed rows: got %d, want 1 — the entry IS the notification when there is no mailbox", len(rows))
	}
	if rows[0].Key != "expiring-3" {
		t.Errorf("feed row key: got %q, want %q", rows[0].Key, "expiring-3")
	}
	if rows[0].UserID == nil || *rows[0].UserID != adminID {
		t.Errorf("feed row is not attributed to the user: %v", rows[0].UserID)
	}
	if rows[0].To != nil {
		t.Errorf("feed row carries To=%q; an undeliverable address must not be recorded as a destination", *rows[0].To)
	}
	if !strings.Contains(rows[0].Body, "Sample Movie") {
		t.Errorf("feed row body does not name the expiring resource:\n%s", rows[0].Body)
	}
	if len(mail.sent) != 0 {
		t.Errorf("letters sent: %v, want none — there is no address to send to", mail.sent)
	}
}

// The expiring letter offers the promo plan only to the free account whose copy,
// its free days over, is in that letter. Everybody else's, and one whose claims
// or reward cannot be read, is the ordinary letter to the byte.
func TestExpiringLetterOffersTheTrialOnlyForTheReward(t *testing.T) {
	const week = 7 * 24 * time.Hour
	db := pgtest.Start(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// res1, the reward's, goes in 7 days, res2 in 3. Both accounts pledged
	// both; the reward is the first one's.
	exec(`INSERT INTO vault.resource (resource_id, required_vp, vaulted, vaulted_at, expired, expired_at, name) VALUES
		('res1', 1, true, now(), true, now() - interval '1 hour', 'Sample One'),
		('res2', 1, true, now(), true, now() - interval '97 hours', 'Sample Two')`)
	rewarded, other := uuid.NewV4(), uuid.NewV4()
	for _, id := range []uuid.UUID{rewarded, other} {
		exec(`INSERT INTO "user" (user_id, email) VALUES (?, ?)`, id, id.String()+"@example.com")
		exec(`INSERT INTO vault.pledge (user_id, resource_id, amount, funded) VALUES (?, 'res1', 1, false), (?, 'res2', 1, false)`, id, id)
	}
	exec(`INSERT INTO reward (user_id, kind, resource_id, email_norm, days, ends_at) VALUES (?, 'vault', 'res1', '', 3, now() - interval '1 hour')`, rewarded)

	var asked []string
	account := func(tier uint32, former bool, err error) func(*models.User) (*claims.Data, error) {
		return func(u *models.User) (*claims.Data, error) {
			asked = append(asked, u.Email)
			return &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: tier}, HadTrial: former}}, err
		}
	}
	trial := &offer.Offer{Tier: "silver", PeriodDays: 30, TrialDays: 7, HasVault: true, VaultPoints: 50}
	letters := func(days int, d rewardEndDeps) map[uuid.UUID]string {
		t.Helper()
		asked = nil
		j := &memJournal{}
		ns := notification.NewWith(j, &recordingMailer{}, nil, "https://webtor.io", "templates/notification")
		if err := sendExpiringNotificationsByDays(context.Background(), db, week, ns, days, d); err != nil {
			t.Fatal(err)
		}
		if len(j.rows) != 2 {
			t.Fatalf("%d letters, want one per account", len(j.rows))
		}
		m := map[uuid.UUID]string{}
		for _, r := range j.rows {
			m[*r.UserID] = r.Body
		}
		return m
	}
	ordinary := map[int]string{
		7: "<p>email.expiring.heading</p>\n<ul>\n    \n    <li><a href=\"https://webtor.io/res1\">Sample One</a></li>\n    \n</ul>\n",
		3: "<p>email.expiring.heading</p>\n<ul>\n    \n    <li><a href=\"https://webtor.io/res2\">Sample Two</a></li>\n    \n</ul>\n",
	}
	mails := []string{rewarded.String() + "@example.com"}

	for _, c := range []struct {
		name  string
		days  int
		d     rewardEndDeps
		asked []string
		link  string // what the block has, "" for the ordinary letter
	}{
		{"free", 7, rewardEndDeps{promo: trial, claims: account(0, false, nil)}, mails, "https://webtor.io/trial?from=email-reward-end&amp;"},
		{"had a trial", 7, rewardEndDeps{promo: trial, claims: account(0, true, nil)}, mails, "https://webtor.io/donate?"},
		{"Patreon can be linked", 7, rewardEndDeps{promo: trial, linkPatreon: true, claims: account(0, false, nil)}, mails, "https://webtor.io/profile/patreon/link?"},
		{"the copy is not in this letter", 3, rewardEndDeps{promo: trial, claims: account(0, false, nil)}, nil, ""},
		{"paying", 7, rewardEndDeps{promo: trial, claims: account(2, false, nil)}, mails, ""},
		{"claims not read", 7, rewardEndDeps{promo: trial, claims: account(0, false, errors.New("claims down"))}, mails, ""},
		{"no trial to start", 7, rewardEndDeps{promo: &offer.Offer{Tier: "silver", HasVault: true, VaultPoints: 50}, claims: account(0, false, nil)}, nil, ""},
		{"nothing configured", 7, rewardEndDeps{}, nil, ""},
	} {
		got := letters(c.days, c.d)
		if !slices.Equal(asked, c.asked) {
			t.Errorf("%s: claims asked about %q, want %q", c.name, asked, c.asked)
		}
		if got[other] != ordinary[c.days] {
			t.Errorf("%s: the other account's letter:\n%s\nwant\n%s", c.name, got[other], ordinary[c.days])
		}
		block, ok := strings.CutPrefix(got[rewarded], ordinary[c.days])
		if !ok || (block == "") != (c.link == "") || !strings.Contains(block, c.link) {
			t.Errorf("%s: want %q after the ordinary letter:\n%s", c.name, c.link, got[rewarded])
		}
	}

	// The read of the reward failed: the letter goes, a Warn says why, without
	// the address.
	exec(`ALTER TABLE reward RENAME TO away`)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	got := letters(7, rewardEndDeps{promo: trial, claims: account(0, false, nil)})
	if got[rewarded] != ordinary[7] || got[other] != ordinary[7] {
		t.Errorf("an unread reward changed the letters: %q", got)
	}
	warned := 0
	for _, e := range hook.AllEntries() {
		if e.Level == log.WarnLevel && e.Data["user_id"] != nil {
			warned++
		}
		if line, _ := e.String(); strings.Contains(line, "@example.com") {
			t.Errorf("an address in the log: %s", line)
		}
	}
	if warned != 2 {
		t.Errorf("%d warnings, want one per account", warned)
	}
}

// Without a claims provider every account reads as free, so the run has nothing
// to offer by, whatever the catalog says.
func TestLettersOfferNothingWithoutAClaimsProvider(t *testing.T) {
	promo := &offer.Offer{Tier: "silver", TrialDays: 7}
	for _, host := range []string{"", "claims.invalid"} {
		app := cli.NewApp()
		app.Flags = claims.RegisterClientFlags(auth.RegisterFlags(nil))
		app.Action = func(c *cli.Context) error {
			d := newRewardEndDeps(c, &cs.PG{}, claims.New(c, claims.NewClient(c), &cs.PG{}), promo)
			if on := host != ""; (d.promo == promo) != on || (d.claims != nil) != on || !on && d.linkPatreon {
				t.Errorf("claims provider %q: %+v", host, d)
			}
			return nil
		}
		if err := app.Run([]string{"x", "--claims-provider-host=" + host}); err != nil {
			t.Fatal(err)
		}
	}
}

// The command's flags are registered once each, or it dies at start; the ones
// that say whether Patreon can be linked are among them.
func TestNotificationSendFlags(t *testing.T) {
	cmd := cli.Command{}
	configureNotificationSend(&cmd)
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	for _, f := range cmd.Flags {
		f.Apply(fs)
	}
	for _, name := range []string{auth.PatreonClientIDFlag, auth.PatreonClientSecretFlag} {
		if fs.Lookup(name) == nil {
			t.Errorf("no --%s", name)
		}
	}
}

func TestPatreonLinkHintSkips(t *testing.T) {
	now := time.Now()
	listed, other := uuid.NewV4(), uuid.NewV4()
	cases := []struct {
		name     string
		u        *models.User
		unused   bool
		tier     string
		linkedTo uuid.UUID
		want     string
	}{
		{"missing", nil, true, "silver", uuid.Nil, "no such user"},
		{"linked", &models.User{PatreonLinkedAt: &now}, true, "silver", uuid.Nil, "already linked"},
		// The patron already linked this Patreon id to the account they
		// use; the letter would tell them to do it again, and following it
		// on this account would move the link away from that one.
		{"linked elsewhere", &models.User{UserID: listed}, true, "silver", other, "patreon linked elsewhere"},
		{"used", &models.User{}, false, "silver", uuid.Nil, "account in use"},
		{"free", &models.User{}, true, "free", uuid.Nil, "free tier"},
		{"send", &models.User{}, true, "silver", uuid.Nil, ""},
		{"send, id linked to this account", &models.User{UserID: listed}, true, "silver", listed, ""},
	}
	for _, tc := range cases {
		if got := patreonLinkHintSkip(tc.u, tc.unused, tc.tier, tc.linkedTo); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestMaskEmail(t *testing.T) {
	for in, want := range map[string]string{
		"alice@example.com": "a***@example.com",
		"a@example.com":     "a***@example.com",
		"nonsense":          "***",
		"":                  "***",
	} {
		if got := maskEmail(in); got != want {
			t.Errorf("maskEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRunPatreonLinkHint(t *testing.T) {
	sendID, usedID, errID, dupID := uuid.NewV4(), uuid.NewV4(), uuid.NewV4(), uuid.NewV4()
	deps := patreonLinkHintDeps{
		load: func(_ context.Context, id uuid.UUID) (*models.User, bool, string, uuid.UUID, error) {
			switch id {
			case errID:
				return &models.User{Email: "e@example.com"}, true, "", uuid.Nil, errors.New("claims error: boom")
			case usedID:
				return &models.User{Email: "u@example.com"}, false, "gold", uuid.Nil, nil
			case sendID, dupID:
				return &models.User{UserID: id, Email: "alice@example.com"}, true, "silver", uuid.Nil, nil
			}
			return nil, false, "", uuid.Nil, nil
		},
	}
	var sentTo []string
	deps.send = func(_ context.Context, to string, id uuid.UUID, _ string) (bool, error) {
		sentTo = append(sentTo, to)
		return id != dupID, nil
	}
	in := "\n  " + sendID.String() + "  \n\nnot-an-id\n" + usedID.String() + "\n" + errID.String() + "\n" + dupID.String() + "\n"

	var out strings.Builder
	err := runPatreonLinkHint(context.Background(), strings.NewReader(in), &out, false, deps)
	if err == nil || !strings.Contains(err.Error(), "1 ") {
		t.Fatalf("want an error counting the 1 failed user, got %v", err)
	}
	if len(sentTo) != 0 {
		t.Fatalf("dry run sent: %v", sentTo)
	}
	got := out.String()
	for _, want := range []string{
		sendID.String() + " send a***@example.com",
		"not-an-id skip bad id",
		usedID.String() + " skip account in use",
		errID.String() + " skip claims error: boom",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "alice@") {
		t.Errorf("unmasked email in output:\n%s", got)
	}

	out.Reset()
	_ = runPatreonLinkHint(context.Background(), strings.NewReader(in), &out, true, deps)
	if len(sentTo) != 2 || sentTo[0] != "alice@example.com" {
		t.Fatalf("send: %v", sentTo)
	}
	if !strings.Contains(out.String(), dupID.String()+" skip already-sent") {
		t.Errorf("no already-sent line:\n%s", out.String())
	}
}

// --- the letter before a Friends Pass gift ends ---

var passRunAt = time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC)

// giftClaims is a claims answer for a Silver gift: expires nil — the pass
// does not win (or there is none), paid nil — the provider does not say.
func giftClaims(expires *time.Time, paid *uint32) *claims.Data {
	p := &proto.Pass{PaidTierId: paid}
	if expires != nil {
		p.ExpiresAt = timestamppb.New(*expires)
	}
	return &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 2, Name: "silver"}, Pass: p}}
}

func u32(v uint32) *uint32 { return &v }

type sentPassEnding struct {
	to     string
	id     uuid.UUID
	letter notification.PassEndingLetter
}

// The window is [now, now+72h): a pass is in it on three daily runs, the
// first one mails, the unique index stops the rest.
func TestRunPassEndingsWindow(t *testing.T) {
	var from, to time.Time
	sent, err := runPassEndings(context.Background(), passRunAt, passEndingDeps{
		ending: func(_ context.Context, f, tt time.Time) ([]payments.PassEnding, error) {
			from, to = f, tt
			return nil, nil
		},
	})
	if err != nil || sent != 0 {
		t.Fatalf("sent=%d err=%v", sent, err)
	}
	if !from.Equal(passRunAt) || !to.Equal(passRunAt.Add(72*time.Hour)) {
		t.Errorf("window [%v, %v), want [%v, +72h)", from, to, passRunAt)
	}
}

// Review focus 3: a recipient who started paying during the gift gets no
// letter, as no strip — Patreon on the gift's tier (the pass no longer wins:
// no expires_at) or a lower tier under it (paid_tier_id > 0). Nor does one
// whose claims show no gift at all (free, no pass): the webhook's list is not
// the word on what the account has. Every other failure skips its own row
// and leaves the rest of the list to go.
func TestRunPassEndingsSkipsPayingRecipients(t *testing.T) {
	ends := passRunAt.Add(40 * time.Hour)
	ids := map[string]uuid.UUID{}
	for _, n := range []string{"no-account", "user-err", "claims-err", "old-provider", "no-gift-free", "patreon-same-tier", "bronze-under", "saved-err", "good"} {
		ids[n] = uuid.NewV4()
	}
	byID := map[uuid.UUID]string{}
	for n, id := range ids {
		byID[id] = n
	}
	var list []payments.PassEnding
	for _, n := range []string{"bad-uuid", "no-account", "user-err", "claims-err", "old-provider", "no-gift-free", "patreon-same-tier", "bronze-under", "saved-err", "good"} {
		id := "bad-uuid"
		if n != "bad-uuid" {
			id = ids[n].String()
		}
		list = append(list, payments.PassEnding{RecipientUserID: id, PassExpiresAt: ends, TierName: "silver"})
	}
	notify := "n@example.com"
	vault := &vService.VaultSaved{Count: 2, Bytes: 12 << 30, DeleteAfter: 7 * 24 * time.Hour}
	run := notification.PassEndingLetter{FreeRateMbps: 5, Promo: &offer.Offer{Tier: "silver", TrialDays: 7}}
	var got []sentPassEnding

	sent, err := runPassEndings(context.Background(), passRunAt, passEndingDeps{
		ending: func(context.Context, time.Time, time.Time) ([]payments.PassEnding, error) { return list, nil },
		user: func(_ context.Context, id uuid.UUID) (*models.User, error) {
			switch byID[id] {
			case "no-account":
				return nil, nil
			case "user-err":
				return nil, errors.New("db down")
			case "good":
				return &models.User{UserID: id, Email: "good@example.com", NotificationEmail: &notify}, nil
			}
			return &models.User{UserID: id, Email: byID[id] + "@example.com"}, nil
		},
		claims: func(u *models.User) (*claims.Data, error) {
			switch byID[u.UserID] {
			case "claims-err":
				return nil, errors.New("provider down")
			case "old-provider":
				return &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 2, Name: "silver"}}}, nil
			case "no-gift-free":
				return &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 0, Name: "free"}}}, nil
			case "patreon-same-tier":
				return giftClaims(nil, u32(2)), nil
			case "bronze-under":
				return giftClaims(&ends, u32(1)), nil
			}
			return giftClaims(&ends, u32(0)), nil
		},
		saved: func(_ context.Context, id uuid.UUID) (*vService.VaultSaved, error) {
			if byID[id] == "saved-err" {
				return nil, errors.New("db down")
			}
			return vault, nil
		},
		send: func(to string, id uuid.UUID, l notification.PassEndingLetter) (bool, error) {
			got = append(got, sentPassEnding{to, id, l})
			return true, nil
		},
		letter: run,
	})
	if err != nil || sent != 1 {
		t.Fatalf("sent=%d err=%v", sent, err)
	}
	if len(got) != 1 {
		t.Fatalf("want one letter, got %d: %+v", len(got), got)
	}
	g := got[0]
	if g.id != ids["good"] || g.to != notification.RecipientEmail("good@example.com", &notify) {
		t.Errorf("letter to %s <%s>", g.id, g.to)
	}
	l := g.letter
	if l.Tier != "silver" || !l.ExpiresAt.Equal(ends) || l.Vault != vault || l.FreeRateMbps != 5 || l.Promo != run.Promo {
		t.Errorf("letter %+v", l)
	}
}

// Only a letter this run wrote counts; an earlier one (written false) and a
// failed send do not, and neither stops the run.
func TestRunPassEndingsCountsOnlyNewLetters(t *testing.T) {
	ends := passRunAt.Add(10 * time.Hour)
	var list []payments.PassEnding
	for i := 0; i < 3; i++ {
		list = append(list, payments.PassEnding{RecipientUserID: uuid.NewV4().String(), PassExpiresAt: ends, TierName: "silver"})
	}
	calls := 0
	sent, err := runPassEndings(context.Background(), passRunAt, passEndingDeps{
		ending: func(context.Context, time.Time, time.Time) ([]payments.PassEnding, error) { return list, nil },
		user: func(_ context.Context, id uuid.UUID) (*models.User, error) {
			return &models.User{UserID: id, Email: "r@example.com"}, nil
		},
		claims: func(*models.User) (*claims.Data, error) { return giftClaims(&ends, u32(0)), nil },
		saved:  func(context.Context, uuid.UUID) (*vService.VaultSaved, error) { return nil, nil },
		send: func(string, uuid.UUID, notification.PassEndingLetter) (bool, error) {
			calls++
			switch calls {
			case 1:
				return false, nil // an earlier run's letter
			case 2:
				return true, errors.New("smtp down")
			}
			return true, nil
		},
	})
	if err != nil || sent != 1 || calls != 3 {
		t.Errorf("sent=%d calls=%d err=%v", sent, calls, err)
	}
}

func TestRunPassEndingsListError(t *testing.T) {
	called := false
	_, err := runPassEndings(context.Background(), passRunAt, passEndingDeps{
		ending: func(context.Context, time.Time, time.Time) ([]payments.PassEnding, error) {
			return nil, errors.New("pass ending: status=503")
		},
		send: func(string, uuid.UUID, notification.PassEndingLetter) (bool, error) {
			called = true
			return true, nil
		},
	})
	if err == nil || called {
		t.Errorf("err=%v send called=%v", err, called)
	}
}
