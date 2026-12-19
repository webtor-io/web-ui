package notification

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/vault"
)

func newPassEndingService(t *testing.T, store *mockStore, mail *mockMailer) *Service {
	t.Helper()
	body, err := os.ReadFile("../../templates/notification/pass-ending.html")
	if err != nil {
		t.Fatal(err)
	}
	svc := newTestService(store, mail, setupTemplateDir(t, map[string]string{"pass-ending.html": string(body)}))
	svc.i18n = i18n.New(os.DirFS("../../locales"))
	return svc
}

var passEndsAt = time.Date(2027, 1, 8, 1, 0, 0, 0, time.UTC)

// fullLetter has everything: the catalog's free cap and a promo plan with a
// trial, and something saved in Vault.
func fullLetter() PassEndingLetter {
	return PassEndingLetter{
		Tier:         "silver",
		ExpiresAt:    passEndsAt,
		FreeRateMbps: 5,
		Promo:        &offer.Offer{Tier: "silver", TrialDays: 7, URL: "https://provider.example/c"},
		Vault:        &vault.VaultSaved{Count: 2, Bytes: 12 << 30, DeleteAfter: 7 * 24 * time.Hour},
	}
}

func TestSendPassEnding_Letter(t *testing.T) {
	store := &mockStore{}
	mail := &mockMailer{}
	svc := newPassEndingService(t, store, mail)

	if written, err := svc.SendPassEnding("r@example.com", testUserID, fullLetter()); err != nil || !written {
		t.Fatal(written, err)
	}
	if store.created == nil || store.created.Key != "pass-ending" {
		t.Fatalf("expected a pass-ending entry, got %+v", store.created)
	}
	if got := store.created.Title; got != "Your Silver gift from a friend ends soon" {
		t.Errorf("subject: %q", got)
	}
	assertBody(t, store.created.Body, []string{
		"Your Silver gift from a friend lasts until " + giftUntil(&passEndsAt),
		"your speed goes back to 5\u00a0Mbps",
		"API, WebDAV, S3 and devices stop working",
		"Silver: 7\u00a0days free on Patreon, cancel anytime.",
		`href="https://webtor.io/trial?from=pass-ending-email&amp;utm_source=webtor&amp;utm_medium=email&amp;utm_campaign=pass-ending"`,
		">Try 7\u00a0days free<",
		"Files you uploaded outside Vault stay",
		"Saved in your Vault: 2 (12\u00a0GB).",
		"7\u00a0days after the gift ends",
		"Files you uploaded to Vault yourself are stored only there.",
		"/support?utm_source=webtor",
	}, []string{"email.", "gift.vault.", "{{", "<no value>", "/donate", "provider.example"})
	if len(mail.calls) != 1 || !store.markMailedCalled {
		t.Errorf("want one letter stamped mailed: mails=%d marked=%v", len(mail.calls), store.markMailedCalled)
	}
}

// Review focus 4: the webhook's catalog is down at 09:00. The letter still
// goes, without the speed and without the trial: a link to /donate.
func TestSendPassEnding_WithoutCatalog(t *testing.T) {
	store := &mockStore{}
	mail := &mockMailer{}
	svc := newPassEndingService(t, store, mail)

	if _, err := svc.SendPassEnding("r@example.com", testUserID, PassEndingLetter{Tier: "silver", ExpiresAt: passEndsAt}); err != nil {
		t.Fatal(err)
	}
	assertBody(t, store.created.Body, []string{
		"After that API, WebDAV, S3 and devices stop working.",
		`href="https://webtor.io/donate?utm_source=webtor&amp;utm_medium=email&amp;utm_campaign=pass-ending"`,
		">Choose a plan<",
		"Files you uploaded outside Vault stay",
	}, []string{"Mbps", "/trial", "Saved in your Vault", "email.", "{{", "<no value>"})
	if len(mail.calls) != 1 {
		t.Errorf("the letter must still go: mails=%d", len(mail.calls))
	}
}

// A promo plan without a trial the checkout can start: no /trial, /donate.
func TestSendPassEnding_PromoWithoutTrial(t *testing.T) {
	store := &mockStore{}
	svc := newPassEndingService(t, store, &mockMailer{})
	l := fullLetter()
	l.Promo.TrialDays = 0

	if _, err := svc.SendPassEnding("r@example.com", testUserID, l); err != nil {
		t.Fatal(err)
	}
	assertBody(t, store.created.Body, []string{"/donate?utm_source=webtor", "5\u00a0Mbps"}, []string{"/trial", "free on Patreon"})
}

func TestSendPassEnding_OncePerAccount(t *testing.T) {
	store := &mockStore{last: &models.Notification{Key: "pass-ending"}}
	mail := &mockMailer{}
	if written, err := newPassEndingService(t, store, mail).SendPassEnding("r@example.com", testUserID, fullLetter()); err != nil || written {
		t.Fatal(written, err)
	}
	if store.createCalls != 0 || len(mail.calls) != 0 {
		t.Errorf("an earlier entry ends it: creates=%d mails=%d", store.createCalls, len(mail.calls))
	}

	// Another pod's insert got there first: the index says so, the letter is theirs.
	store = &mockStore{createErr: uniqueViolation{}}
	mail = &mockMailer{}
	if written, err := newPassEndingService(t, store, mail).SendPassEnding("r@example.com", testUserID, fullLetter()); err != nil || written {
		t.Errorf("a lost claim is not an error, and not this call's letter: %v, %v", written, err)
	}
	if len(mail.calls) != 0 {
		t.Errorf("a lost claim must not mail: %d", len(mail.calls))
	}

	// Any other insert error is one.
	store = &mockStore{createErr: errors.New("db down")}
	if _, err := newPassEndingService(t, store, &mockMailer{}).SendPassEnding("r@example.com", testUserID, fullLetter()); err == nil {
		t.Error("a failed insert must be an error")
	}
}

// Review focus 5: SMTP refused. The entry stays and holds "one per account":
// the next run mails nothing and does not fail (no retry, plan decision).
func TestSendPassEnding_MailFailureKeepsClaim(t *testing.T) {
	store := &mockStore{}
	mail := &mockMailer{sendErr: errors.New("smtp down")}
	svc := newPassEndingService(t, store, mail)

	if _, err := svc.SendPassEnding("r@example.com", testUserID, fullLetter()); err == nil {
		t.Fatal("a failed send must be reported")
	}
	if store.createCalls != 1 || store.markMailedCalled {
		t.Fatalf("the entry stays, unmailed: creates=%d marked=%v", store.createCalls, store.markMailedCalled)
	}

	store.last = store.created
	mail.sendErr = nil
	if _, err := svc.SendPassEnding("r@example.com", testUserID, fullLetter()); err != nil {
		t.Errorf("second run: %v", err)
	}
	if len(mail.calls) != 1 || store.createCalls != 1 {
		t.Errorf("second run must not mail or write: mails=%d creates=%d", len(mail.calls), store.createCalls)
	}
}

// No deliverable address: the entry is the notification, nothing is mailed.
func TestSendPassEnding_UndeliverableKeepsTheFeedEntry(t *testing.T) {
	store := &mockStore{}
	mail := &mockMailer{}
	if _, err := newPassEndingService(t, store, mail).SendPassEnding("admin", testUserID, fullLetter()); err != nil {
		t.Fatal(err)
	}
	if store.created == nil || store.created.To != nil || len(mail.calls) != 0 {
		t.Errorf("want a feed entry without an address and no mail: %+v, mails=%d", store.created, len(mail.calls))
	}
}

func TestSendPassEnding_AllLocales(t *testing.T) {
	for _, lang := range []string{"cs", "de", "en", "es", "fr", "it", "nl", "pl", "pt", "ru", "tr", "zh"} {
		t.Run(lang, func(t *testing.T) {
			for _, l := range []PassEndingLetter{fullLetter(), {Tier: "silver", ExpiresAt: passEndsAt}} {
				store := &mockStore{accountLang: lang}
				if _, err := newPassEndingService(t, store, &mockMailer{}).SendPassEnding("r@example.com", testUserID, l); err != nil {
					t.Fatal(err)
				}
				body, title := store.created.Body, store.created.Title
				for _, s := range []string{body, title} {
					for _, bad := range []string{"email.", "gift.vault.", "{{", "<no value>"} {
						if strings.Contains(s, bad) {
							t.Errorf("unresolved %q:\n%s", bad, s)
						}
					}
				}
				if !strings.Contains(title, "Silver") {
					t.Errorf("subject must name the tier: %q", title)
				}
				want := []string{giftUntil(&passEndsAt), "API", "WebDAV", "S3"}
				if l.Vault != nil {
					want = append(want, "5\u00a0", "7\u00a0", "12\u00a0GB", "/trial?from=pass-ending-email")
				}
				for _, w := range want {
					if !strings.Contains(body, w) {
						t.Errorf("body lacks %q:\n%s", w, body)
					}
				}
			}
			if lang == "ru" {
				store := &mockStore{accountLang: lang}
				if _, err := newPassEndingService(t, store, &mockMailer{}).SendPassEnding("r@example.com", testUserID, fullLetter()); err != nil {
					t.Fatal(err)
				}
				assertBody(t, store.created.Body, []string{
					"Подарок Silver от друга действует до " + giftUntil(&passEndsAt),
					"скорость вернётся к 5\u00a0Мбит/с",
					"Silver: 7\u00a0дней бесплатно на Patreon",
					"Попробовать 7\u00a0дней бесплатно",
					"Файлы, загруженные не в Vault, останутся.",
				}, nil)
				if store.created.Title != "Подарок Silver от друга скоро закончится" {
					t.Errorf("ru subject: %q", store.created.Title)
				}
			}

			raw, err := os.ReadFile("../../locales/" + lang + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var keys map[string]any
			if err := json.Unmarshal(raw, &keys); err != nil {
				t.Fatal(err)
			}
			if until, _ := keys["email.passEnding.until"].(string); strings.Contains(until, "{{.Date}}.") {
				t.Errorf("a full stop right after the date: %q", until)
			}
		})
	}
}

func TestPreviewPassEndingRendersWithoutSending(t *testing.T) {
	store := &mockStore{}
	mail := &mockMailer{}
	subject, html, err := newPassEndingService(t, store, mail).PreviewPassEnding("en", fullLetter())
	if err != nil {
		t.Fatal(err)
	}
	if subject != "Your Silver gift from a friend ends soon" || !strings.Contains(html, "<html>") || !strings.Contains(html, "12\u00a0GB") {
		t.Errorf("preview: subject %q\n%s", subject, html)
	}
	if store.createCalls != 0 || len(mail.calls) != 0 {
		t.Error("preview must not journal or send")
	}
}

// Without a bundle tn says the key, as t and tp do, rather than panic.
func TestTnWithoutBundleReturnsTheKey(t *testing.T) {
	svc := newTestService(nil, nil, setupTemplateDir(t, map[string]string{"n.html": `{{ tn "gift.vault.deleteAfter" 3 "X" 1 }}`}))
	got, err := svc.render("n.html", "en", nil)
	if err != nil || got != "gift.vault.deleteAfter" {
		t.Errorf("got %q, %v", got, err)
	}
}
