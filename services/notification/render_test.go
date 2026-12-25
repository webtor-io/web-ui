package notification

import (
	"html/template"
	"os"
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"

	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
)

// TestSubscriptionTemplatesRender executes every subscription email against
// the data its sender actually passes.
//
// Nothing else catches a broken one: templates are parsed at send time, in a
// cron job, and a missing field or a helper that isn't in the FuncMap
// surfaces as a mail that never goes out — hours later, in a log.
func TestSubscriptionTemplatesRender(t *testing.T) {
	// No i18n bundle on purpose: the helpers must fall back to returning
	// the message key rather than failing, so a locale gap costs a clumsy
	// email instead of no email.
	s := &Service{templateDir: "../../templates/notification", domain: "https://webtor.io"}

	sub := SubscriptionView{
		ID:             uuid.NewV4(),
		Title:          "The Kettles",
		Season:         3,
		Lang:           "ru",
		UnsubscribeURL: "https://webtor.io/subscription/unsubscribe/token",
	}
	movie := SubscriptionView{ID: uuid.NewV4(), Title: "The Harborview Redemption"}

	for _, tt := range []struct {
		name     string
		template string
		data     any
		want     string
	}{
		{
			name:     "confirmation for a season",
			template: "subscription-on.html",
			data:     s.subscriptionData(sub),
			want:     "email.subscription.on.text",
		},
		{
			name:     "confirmation for a movie",
			template: "subscription-on.html",
			data:     s.subscriptionData(movie),
			want:     "email.subscription.on.text",
		},
		{
			name:     "removal notice",
			template: "subscription-off.html",
			data:     s.subscriptionData(sub),
			want:     "email.subscription.off.text",
		},
		{
			name:     "completion notice",
			template: "subscription-off.html",
			data: func() subscriptionMailData {
				d := s.subscriptionData(sub)
				d.Completed = true
				return d
			}(),
			want: "email.subscription.off.completed",
		},
		{
			name:     "new releases",
			template: "subscription-update.html",
			data: func() subscriptionMailData {
				d := s.subscriptionData(sub)
				d.Releases = []ReleaseView{
					{Name: "The.Kettles.S03E05.1080p", InfoHash: "aa", URL: "https://webtor.io/magnet:?xt=urn:btih:aa", Source: "Tracker.example"},
					// A release whose source is unknown: the row still has
					// to render, without an empty "via" line.
					{Name: "The.Kettles.S03E05.2160p", InfoHash: "bb", URL: "https://webtor.io/magnet:?xt=urn:btih:bb"},
				}
				return d
			}(),
			want: "The.Kettles.S03E05.1080p",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body, err := s.render(tt.template, "ru", tt.data)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			if !strings.Contains(body, tt.want) {
				t.Errorf("rendered body is missing %q:\n%s", tt.want, body)
			}
			if strings.Contains(body, "<no value>") {
				t.Errorf("rendered body has an unresolved field:\n%s", body)
			}
		})
	}
}

// TestSubscriptionUpdateOmitsEmptySource: an addon that gave no label must
// not produce a dangling "via" line.
func TestSubscriptionUpdateOmitsEmptySource(t *testing.T) {
	s := &Service{templateDir: "../../templates/notification", domain: "https://webtor.io"}
	d := s.subscriptionData(SubscriptionView{ID: uuid.NewV4(), Title: "Mesa"})
	d.Releases = []ReleaseView{{Name: "Mesa.2021.1080p", InfoHash: "aa", URL: "https://webtor.io/x"}}

	body, err := s.render("subscription-update.html", "en", d)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if strings.Contains(body, "email.subscription.source") {
		t.Error("a release with no source rendered the source line anyway")
	}
}

// TestVaultTemplatesRenderLocalized drives every vault letter through the
// real templates and the real Russian locale -- the pair of things
// TestSubscriptionTemplatesRender deliberately does not cover (it pins the
// no-bundle fallback instead). One Russian word per template is enough: it
// proves the body went through the bundle, without turning the test into a
// second copy of ru.json.
func TestVaultTemplatesRenderLocalized(t *testing.T) {
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatalf("locales: %v", err)
	}
	defer locales.Close()
	s := &Service{
		templateDir: "../../templates/notification",
		domain:      "https://webtor.io",
		i18n:        i18n.New(locales.FS()),
	}
	res := &vaultModels.Resource{ResourceID: "abc123", Name: "My Torrent"}

	for _, tt := range []struct {
		template string
		data     any
		want     []string
	}{
		{"vaulted.html", s.resourceData(res), []string{"сохранён в Vault", "My Torrent", "https://webtor.io/abc123"}},
		{"expired.html", s.resourceData(res), []string{"истёк", "My Torrent"}},
		{"transfer-timeout.html", func() map[string]any {
			d := s.resourceData(res)
			d["Timeout"] = "2 days"
			return d
		}(), []string{"сидеров", "My Torrent", "2 days"}},
		{"expiring.html", map[string]any{
			"Days":      3,
			"Resources": []expiringResource{{Name: "My Torrent", URL: "https://webtor.io/abc123"}},
			"Domain":    "https://webtor.io",
		}, []string{"исчезнут", "My Torrent"}},
	} {
		t.Run(tt.template, func(t *testing.T) {
			body, err := s.render(tt.template, "ru", tt.data)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			for _, w := range tt.want {
				if !strings.Contains(body, w) {
					t.Errorf("body lacks %q:\n%s", w, body)
				}
			}
			if strings.Contains(body, "email.") {
				t.Errorf("body carries a raw message key -- a key is missing from the bundle:\n%s", body)
			}
		})
	}
}

// Without a reward the three Vault letters are what they always were, to the
// byte. With one the first two say what became of the trial copy, in every
// language: until when it is kept, or that it can be taken again (no points were
// spent, none are returned).
func TestVaultLettersTellTheRewardApart(t *testing.T) {
	bundle := i18n.New(os.DirFS("../../locales"))
	res := &vaultModels.Resource{ResourceID: "abc123", Name: "My Torrent"}
	const link = `<a href="https://webtor.io/abc123">https://webtor.io/abc123</a></p>` + "\n"
	ends := time.Date(2026, 12, 30, 18, 4, 0, 0, time.FixedZone("", 3*60*60))
	date := "2026-12-30\u00a015:04\u00a0UTC"

	for _, l := range []struct {
		name  string
		send  func(s *Service, reward bool) error
		plain map[string]string // the body without a reward
		key   string            // what the reward's letter says
		gone  string            // and what it no longer does
	}{
		{"vaulted", func(s *Service, reward bool) error {
			if reward {
				return s.SendVaulted("a@example.com", testUserID, res, &ends)
			}
			return s.SendVaulted("a@example.com", testUserID, res, nil)
		}, map[string]string{
			"en": "<p>Your resource My Torrent has been vaulted!</p>\n<p>You can access it here: " + link,
			"ru": "<p>Ваш ресурс My Torrent сохранён в Vault!</p>\n<p>Он доступен по ссылке: " + link,
		}, "email.vaulted.rewardUntil", ""},
		{"expired", func(s *Service, reward bool) error {
			return s.SendExpired("a@example.com", testUserID, res)
		}, map[string]string{
			"en": "<p>Your resource My Torrent has expired.</p>\n<p>Unfortunately, the torrent has been removed from the Vault. If you still need it, simply pledge again.</p>\n<p>Resource link: " + link,
			"ru": "<p>Срок хранения ресурса My Torrent истёк.</p>\n<p>К сожалению, торрент удалён из Vault. Если он вам ещё нужен, просто внесите пледж снова.</p>\n<p>Ссылка на ресурс: " + link,
		}, "", ""},
		{"transfer timeout", func(s *Service, reward bool) error {
			return s.SendTransferTimeout("a@example.com", testUserID, res, reward)
		}, map[string]string{
			"en": "<p>We were unable to transfer your resource My Torrent to the Vault within 2 days.</p>\n<p>There were no seeders available to download the data from.</p>\n<p>All your Vault points have been returned.</p>\n<p>Resource link: " + link + "<p>Please try to find another torrent or try again later.</p>\n",
			"ru": "<p>Мы не смогли перенести ваш ресурс My Torrent в Vault за 2 days.</p>\n<p>Не нашлось сидеров, у которых можно было бы скачать данные.</p>\n<p>Все ваши очки Vault возвращены.</p>\n<p>Ссылка на ресурс: " + link + "<p>Попробуйте найти другой торрент или повторите попытку позже.</p>\n",
		}, "email.transfer_timeout.rewardReturned", "email.transfer_timeout.points_returned"},
	} {
		for _, lang := range i18n.SupportedLangs {
			store := &mockStore{accountLang: lang}
			s := newTestService(store, &mockMailer{}, "../../templates/notification")
			s.i18n = bundle
			body := func(reward bool) string {
				t.Helper()
				if err := l.send(s, reward); err != nil {
					t.Fatal(err)
				}
				return store.created.Body
			}
			line := func(key string) string {
				return "<p>" + template.HTMLEscapeString(s.T(lang, key, "Date", date)) + "</p>\n"
			}
			plain := body(false)
			if want, ok := l.plain[lang]; ok && plain != want {
				t.Errorf("%s %s without a reward:\n%s\nwant\n%s", l.name, lang, plain, want)
			}
			if l.key == "" {
				continue
			}
			want := plain + line(l.key)
			if l.gone != "" {
				want = strings.Replace(plain, line(l.gone), line(l.key), 1)
			}
			if got := body(true); got != want || got == plain || strings.Contains(got, "email.") || strings.Contains(got, "<no value>") {
				t.Errorf("%s %s with a reward:\n%s\nwant\n%s", l.name, lang, got, want)
			}
		}
	}
}

// The expiring letter lists what goes and offers nothing, a trial copy or not:
// the bytes it always had.
func TestExpiringLetter(t *testing.T) {
	list := []vaultModels.Resource{{ResourceID: "abc123", Name: `My <b>"Torrent"</b>`}, {ResourceID: "def456", Name: "Other"}}
	const items = "<ul>\n    \n    <li><a href=\"https://webtor.io/abc123\">My &lt;b&gt;&#34;Torrent&#34;&lt;/b&gt;</a></li>\n    \n    <li><a href=\"https://webtor.io/def456\">Other</a></li>\n    \n</ul>\n"
	for lang, want := range map[string]string{
		"en": "<p>Your resources will disappear in 7 days:</p>\n" + items,
		"ru": "<p>Ваши ресурсы исчезнут через 7\u00a0дн.:</p>\n" + items,
	} {
		store := &mockStore{accountLang: lang}
		s := newTestService(store, &mockMailer{}, "../../templates/notification")
		s.i18n = i18n.New(os.DirFS("../../locales"))
		if err := s.SendExpiring("a@example.com", testUserID, 7, list); err != nil {
			t.Fatal(err)
		}
		if got := store.created.Body; got != want {
			t.Errorf("%s:\n%s\nwant\n%s", lang, got, want)
		}
	}
}

// Every form of the letter before a trial copy is deleted, in every language:
// all its words are there, and none names a plan.
func TestRewardEndingLetterInEveryLocale(t *testing.T) {
	bundle := i18n.New(os.DirFS("../../locales"))
	h := i18n.NewHelper(bundle)
	ends := time.Date(2026, 12, 30, 18, 4, 0, 0, time.FixedZone("", 3*60*60))
	const date, utm = "2026-12-30\u00a015:04\u00a0UTC", "utm_source=webtor&amp;utm_medium=email&amp;utm_campaign=reward-ending"
	promo := &offer.Offer{Tier: "silver", TrialDays: 7, HasVault: true, VaultPoints: 50, MonthlyUSD: "5"}
	plan := func(former bool, size float64) *offer.VaultCTA {
		return offer.VaultCTAOf(promo, former, offer.FromRewardEndEmail, size)
	}
	for _, lang := range i18n.SupportedLangs {
		p := func(text string) string { return "<p>" + template.HTMLEscapeString(text) }
		link := func(url, text string) string {
			return "<br><a href=\"https://webtor.io" + url + utm + "\">" + template.HTMLEscapeString(text) + "</a></p>\n"
		}
		keep, same := p(h.T(lang, "email.rewardEnding.keep")), p(h.T(lang, "email.rewardEnding.sameEmail"))+"</p>\n"
		subject := h.Tp(lang, "email.rewardEnding.subject", "Name", "My Torrent")
		head := "<p><a href=\"https://webtor.io/abc123\">" + template.HTMLEscapeString(subject) + "</a></p>\n" +
			p(h.Tp(lang, "email.rewardEnding.until", "Date", date)) + "</p>\n"
		for name, c := range map[string]struct {
			l    RewardEndingLetter
			want string
		}{
			"trial": {RewardEndingLetter{Plan: plan(false, 2), OwnEmail: true},
				keep + link("/trial?from=email-reward-end&amp;", h.Tn(lang, "vault.plan.trial", 7, "GB", int64(50))) + same},
			"former": {RewardEndingLetter{Plan: plan(true, 2), OwnEmail: true},
				keep + link("/donate?", h.Tp(lang, "vault.plan.price", "GB", int64(50), "Amount", "5")) + same},
			"larger than the plan": {RewardEndingLetter{Plan: plan(false, 60), OwnEmail: true},
				keep + link("/donate?", h.T(lang, "vault.dashboard.upsellCTA")) + same},
			"another address": {RewardEndingLetter{Plan: plan(true, 60)}, keep + link("/donate?", h.T(lang, "vault.dashboard.upsellCTA"))},
			"room":            {RewardEndingLetter{Room: true}, p(h.T(lang, "email.rewardEnding.room")) + link("/vault?", h.T(lang, "vault.dashboard.title"))},
			"nothing":         {RewardEndingLetter{OwnEmail: true}, ""},
		} {
			store := &mockStore{accountLang: lang}
			s := newTestService(store, &mockMailer{}, "../../templates/notification")
			s.i18n = bundle
			c.l.ResourceID, c.l.Name, c.l.EndsAt = "abc123", "My Torrent", ends
			if err := s.SendRewardEnding("a@example.com", testUserID, c.l); err != nil {
				t.Fatal(err)
			}
			got := store.created.Body
			if got != head+c.want || store.created.Title != subject {
				t.Errorf("%s %s: %q\n%s\nwant\n%s", lang, name, store.created.Title, got, head+c.want)
			}
			for _, bad := range []string{"{{", "<no value>", "email.", "vault.", "Silver", "silver"} {
				if strings.Contains(got, bad) || strings.Contains(store.created.Title, bad) {
					t.Errorf("%s %s: %s in\n%s", lang, name, bad, got)
				}
			}
		}
	}
}
