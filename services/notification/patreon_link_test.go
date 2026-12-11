package notification

import (
	"os"
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/i18n"
)

func newPatreonLinkService(t *testing.T, store *mockStore, mail *mockMailer) *Service {
	t.Helper()
	body, err := os.ReadFile("../../templates/notification/patreon-link-hint.html")
	if err != nil {
		t.Fatal(err)
	}
	svc := newTestService(store, mail, setupTemplateDir(t, map[string]string{"patreon-link-hint.html": string(body)}))
	svc.i18n = i18n.New(os.DirFS("../../locales"))
	return svc
}

func TestSendPatreonLinkHintOncePerAccount(t *testing.T) {
	store := &mockStore{}
	mail := &mockMailer{}
	svc := newPatreonLinkService(t, store, mail)

	sent, err := svc.SendPatreonLinkHint(t.Context(), "patron@example.com", testUserID, "silver")
	if err != nil {
		t.Fatal(err)
	}
	if !sent {
		t.Fatal("first call: want sent")
	}
	if store.created == nil || store.created.Key != "patreon-link-hint" {
		t.Fatalf("created: %+v", store.created)
	}
	for _, want := range []string{"/profile/patreon/link", ">Link Patreon<", "Silver", "patron@example.com", "utm_campaign=patreon-link-hint"} {
		if !strings.Contains(store.created.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, store.created.Body)
		}
	}
	if len(mail.calls) != 1 {
		t.Fatalf("mail calls: %d", len(mail.calls))
	}
	if mail.calls[0].subject != "Link your Patreon to your Webtor account" {
		t.Errorf("subject: %q", mail.calls[0].subject)
	}

	// A letter that already left ends it, whenever it was sent.
	mailedAt := time.Now().Add(-90 * 24 * time.Hour)
	store2 := &mockStore{last: &models.Notification{Key: PatreonLinkHintKey, CreatedAt: mailedAt, MailedAt: &mailedAt}}
	mail2 := &mockMailer{}
	svc2 := newPatreonLinkService(t, store2, mail2)
	sent, err = svc2.SendPatreonLinkHint(t.Context(), "patron@example.com", testUserID, "silver")
	if err != nil || sent {
		t.Fatalf("mailed entry: sent=%v err=%v", sent, err)
	}
	if store2.created != nil || len(mail2.calls) != 0 {
		t.Error("mailed entry: nothing may be created or mailed")
	}
}

func TestSendPatreonLinkHintRetriesUnmailedEntry(t *testing.T) {
	id := uuid.NewV4()
	prev := &models.Notification{NotificationID: id, Key: PatreonLinkHintKey, Title: "T", Body: "stored body", CreatedAt: time.Now().Add(-time.Hour)}
	store := &mockStore{last: prev}
	mail := &mockMailer{}
	svc := newPatreonLinkService(t, store, mail)

	sent, err := svc.SendPatreonLinkHint(t.Context(), "patron@example.com", testUserID, "silver")
	if err != nil || !sent {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
	if store.createCalls != 0 {
		t.Error("a second row was created")
	}
	if len(mail.calls) != 1 || !strings.Contains(mail.calls[0].body, "stored body") {
		t.Fatalf("mail calls: %+v", mail.calls)
	}
	if !store.markMailedCalled || store.markMailedID != id {
		t.Error("the existing entry was not marked mailed")
	}
}
