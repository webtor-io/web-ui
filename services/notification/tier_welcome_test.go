package notification

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
)

func newTierWelcomeService(t *testing.T, store *mockStore, mail *mockMailer) *Service {
	t.Helper()
	// The real template, not a stand-in: the test is about which lines the
	// data switches on and off.
	body, err := os.ReadFile("../../templates/notification/tier-welcome.html")
	if err != nil {
		t.Fatal(err)
	}
	svc := newTestService(store, mail, setupTemplateDir(t, map[string]string{"tier-welcome.html": string(body)}))
	// The real bundle too: an unresolved key in the rendered body is a
	// missing translation, which this test then catches for every line.
	svc.i18n = i18n.New(os.DirFS("../../locales"))
	return svc
}

func TestSendTierWelcome_KeyPerTierAndAllLines(t *testing.T) {
	store := &mockStore{}
	svc := newTierWelcomeService(t, store, &mockMailer{})

	err := svc.SendTierWelcome("user@example.com", testUserID, TierWelcome{
		Tier: "silver",
		Benefits: []offer.Benefit{
			{Key: "donate.tier.vaultGB", VP: 250},
			{Key: "donate.tier.speed", Rate: 50},
		},
		ShowStremio:  true,
		ShowDiscover: true,
		ShowVault:    true,
		Billing: Billing{
			Provider:       "Patreon",
			ManageURL:      "https://www.patreon.com/settings/memberships",
			CancelGuideURL: "https://support.patreon.com/hc/en-us/articles/360005502572-Canceling-a-paid-membership",
			TrialDays:      7,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if store.created == nil {
		t.Fatal("expected a feed entry")
	}
	if store.created.Key != "tier-welcome-silver" {
		t.Errorf("key: got %q", store.created.Key)
	}
	for _, want := range []string{
		"https://webtor.io/stremio/configure",
		"https://webtor.io/vault",
		"https://www.patreon.com/settings/memberships",
		"through Patreon",
		"free trial",
		"Silver",
		// Benefit lines come from the donate card's copy, numbers from
		// the catalog.
		"250 Vault Points (250\u00a0GB)",
		"up to 50\u00a0Mbps",
		// Links carry labels, never raw URLs as text.
		">Connect Stremio<", ">Open Vault<", ">Open Discover<", ">Pick a series to follow<", ">Manage or cancel on Patreon<",
		"support.patreon.com", ">How to cancel, step by step<",
		"/support?utm_source=webtor",
		"utm_campaign=tier-welcome",
	} {
		if !strings.Contains(store.created.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, store.created.Body)
		}
	}
	if strings.Contains(store.created.Body, "email.tierWelcome.") || strings.Contains(store.created.Body, "donate.tier.") {
		t.Errorf("unresolved translation key in body:\n%s", store.created.Body)
	}
	if strings.Contains(store.created.Body, ">https://") {
		t.Errorf("a raw URL is used as link text:\n%s", store.created.Body)
	}
	if !strings.Contains(store.created.Title, "Silver") || strings.Contains(store.created.Title, "email.") {
		t.Errorf("subject must name the tier in words, got %q", store.created.Title)
	}
}

// What the account already did, and what this deployment cannot say about
// billing, must not appear — a welcome that tells you to do what you did, or
// points at a provider that is not there, is noise.
func TestSendTierWelcome_OmitsDoneStepsAndAbsentBilling(t *testing.T) {
	store := &mockStore{}
	svc := newTierWelcomeService(t, store, &mockMailer{})

	err := svc.SendTierWelcome("user@example.com", testUserID, TierWelcome{Tier: "gold"})
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"/stremio/configure", "/vault", ">Open Discover<", "Patreon", "free trial", "statement", "<ul>"} {
		if strings.Contains(store.created.Body, banned) {
			t.Errorf("body must not contain %q:\n%s", banned, store.created.Body)
		}
	}
	if !strings.Contains(store.created.Body, "Gold") {
		t.Errorf("heading must still name the tier:\n%s", store.created.Body)
	}
	// Subscriptions are always worth a mention — nothing tells us whether
	// the account has any.
	if !strings.Contains(store.created.Body, ">Pick a series to follow<") {
		t.Errorf("subscriptions line must always render:\n%s", store.created.Body)
	}
}

// Billing without a trial says where to manage the membership but nothing
// about trials — the trial sentence is only true where a trial exists.
func TestSendTierWelcome_BillingWithoutTrial(t *testing.T) {
	store := &mockStore{}
	svc := newTierWelcomeService(t, store, &mockMailer{})

	err := svc.SendTierWelcome("user@example.com", testUserID, TierWelcome{
		Tier:    "bronze",
		Billing: Billing{Provider: "Acme", ManageURL: "https://provider.example/manage"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(store.created.Body, "https://provider.example/manage") {
		t.Errorf("manage link missing:\n%s", store.created.Body)
	}
	if strings.Contains(store.created.Body, "free trial") {
		t.Errorf("trial sentence must not appear without a trial:\n%s", store.created.Body)
	}
}

// The preview is the same letter as the one that goes out — subject and
// wrapped body — with nothing journaled or sent.
func TestPreviewTierWelcomeRendersWithoutSending(t *testing.T) {
	store := &mockStore{}
	mail := &mockMailer{}
	svc := newTierWelcomeService(t, store, mail)

	subject, html, err := svc.PreviewTierWelcome("en", TierWelcome{Tier: "gold", ShowStremio: true, Billing: Billing{Provider: "Patreon", ManageURL: "https://p/manage"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(subject, "Gold") {
		t.Errorf("subject: %q", subject)
	}
	for _, want := range []string{"<html>", ">Connect Stremio<", "https://p/manage", "Best regards"} {
		if !strings.Contains(html, want) {
			t.Errorf("preview lacks %q", want)
		}
	}
	if store.created != nil || store.createCalls != 0 {
		t.Error("preview must not journal a notification")
	}
}

// A patron whose Patreon email landed on an unused account is told which
// email the membership is on and how to move it to the account they use.
func TestSendTierWelcome_UnlinkedBlock(t *testing.T) {
	store := &mockStore{}
	svc := newTierWelcomeService(t, store, &mockMailer{})

	if err := svc.SendTierWelcome("b@example.com", testUserID, TierWelcome{Tier: "silver", Unlinked: true, PatreonEmail: "b@example.com"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"b@example.com", ">Link Patreon<", "/profile/patreon/link?utm_source=webtor"} {
		if !strings.Contains(store.created.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, store.created.Body)
		}
	}
	if strings.Contains(store.created.Body, "email.patreonLink.") {
		t.Errorf("unresolved translation key in body:\n%s", store.created.Body)
	}
}

func TestSendTierWelcome_NoUnlinkedBlockByDefault(t *testing.T) {
	store := &mockStore{}
	svc := newTierWelcomeService(t, store, &mockMailer{})

	if err := svc.SendTierWelcome("b@example.com", testUserID, TierWelcome{Tier: "silver"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(store.created.Body, "/profile/patreon/link") {
		t.Errorf("block without Unlinked:\n%s", store.created.Body)
	}
}

// With the membership facts on the event, the letter states them: a trial
// names the day it converts, a paid member the next charge — and the
// conditional "if you started with a trial" sentence goes away.
func TestSendTierWelcome_StatesKnownTrialAndChargeDate(t *testing.T) {
	store := &mockStore{}
	svc := newTierWelcomeService(t, store, &mockMailer{})
	next := time.Date(2026, 9, 9, 0, 0, 0, 0, time.UTC)
	billing := Billing{Provider: "Patreon", ManageURL: "https://p/manage", TrialDays: 7}

	yes := true
	if err := svc.SendTierWelcome("u@example.com", testUserID, TierWelcome{Tier: "silver", Billing: billing, IsFreeTrial: &yes, NextCharge: &next}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(store.created.Body, "trial ends on 2026-09-09") || strings.Contains(store.created.Body, "If you started with a free trial") {
		t.Errorf("known trial must name the date and drop the conditional:\n%s", store.created.Body)
	}

	store = &mockStore{}
	svc = newTierWelcomeService(t, store, &mockMailer{})
	no := false
	if err := svc.SendTierWelcome("u@example.com", testUserID, TierWelcome{Tier: "silver", Billing: billing, IsFreeTrial: &no, NextCharge: &next}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(store.created.Body, "Next charge: 2026-09-09") || strings.Contains(store.created.Body, "trial") {
		t.Errorf("known non-trial must name the next charge and say nothing about trials:\n%s", store.created.Body)
	}
}

// A Friends Pass recipient gets the welcome under its own key, with the gift's
// heading — the tier's brand and the moment the gift ends, in UTC — and
// without anything about paying: whatever the caller passed in Billing or
// Unlinked, the recipient paid nothing and has no membership to manage.
func TestSendGiftWelcome_GiftHeadingAndNoBilling(t *testing.T) {
	until := time.Date(2027, 1, 8, 4, 0, 0, 0, time.FixedZone("UTC+3", 3*3600)) // = 01:00 UTC
	store := &mockStore{}
	svc := newTierWelcomeService(t, store, &mockMailer{})

	err := svc.SendGiftWelcome("r@example.com", testUserID, TierWelcome{
		Tier:      "silver",
		GiftUntil: &until,
		ShowVault: true,
		Billing: Billing{
			Provider:  "Patreon",
			ManageURL: "https://www.patreon.com/settings/memberships",
			TrialDays: 7,
		},
		Unlinked:     true,
		PatreonEmail: "p@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	if store.created == nil {
		t.Fatal("expected a feed entry")
	}
	if store.created.Key != "gift-welcome" {
		t.Errorf("key: got %q", store.created.Key)
	}
	if store.created.Title != "A friend gave you Silver" {
		t.Errorf("subject: got %q", store.created.Title)
	}
	for _, want := range []string{
		"A friend gave you Silver until 2027-01-08\u00a001:00\u00a0UTC",
		"Vault included",
		"https://webtor.io/vault",
		"utm_campaign=gift-welcome",
	} {
		if !strings.Contains(store.created.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, store.created.Body)
		}
	}
	for _, banned := range []string{
		"patreon.com", "through Patreon", "/profile/patreon/link", "p@example.com",
		"Thank you for supporting", "Backer", "email.giftWelcome.",
		"utm_campaign=tier-welcome",
	} {
		if strings.Contains(store.created.Body, banned) {
			t.Errorf("body must not contain %q:\n%s", banned, store.created.Body)
		}
	}
}

// Every locale has the gift's subject and heading, names the tier by its
// brand and the end as the same UTC moment, and puts no full stop right after
// the date.
func TestGiftWelcomeInEveryLocale(t *testing.T) {
	until := time.Date(2027, 1, 8, 4, 0, 0, 0, time.FixedZone("UTC+3", 3*3600))
	for _, lang := range []string{"cs", "de", "en", "es", "fr", "it", "nl", "pl", "pt", "ru", "tr", "zh"} {
		t.Run(lang, func(t *testing.T) {
			store := &mockStore{accountLang: lang}
			svc := newTierWelcomeService(t, store, &mockMailer{})
			if err := svc.SendGiftWelcome("r@example.com", testUserID, TierWelcome{Tier: "silver", GiftUntil: &until}); err != nil {
				t.Fatal(err)
			}
			body, title := store.created.Body, store.created.Title
			for _, want := range []string{"2027-01-08\u00a001:00\u00a0UTC", "Silver"} {
				if !strings.Contains(body, want) {
					t.Errorf("body lacks %q:\n%s", want, body)
				}
			}
			if strings.Contains(body, "email.giftWelcome.") || strings.Contains(body, "{{") {
				t.Errorf("unresolved key or placeholder in body:\n%s", body)
			}
			if !strings.Contains(title, "Silver") || strings.Contains(title, "email.") || strings.Contains(title, "{{") {
				t.Errorf("subject must name the tier: %q", title)
			}
			if lang == "ru" && !strings.Contains(body, "Друг подарил вам Silver до 2027-01-08") {
				t.Errorf("ru heading:\n%s", body)
			}

			raw, err := os.ReadFile("../../locales/" + lang + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var keys map[string]any
			if err := json.Unmarshal(raw, &keys); err != nil {
				t.Fatal(err)
			}
			if heading, _ := keys["email.giftWelcome.heading"].(string); strings.Contains(heading, "{{.Date}}.") {
				t.Errorf("a full stop right after the date: %q", heading)
			}
		})
	}
}
