package profile

import (
	"bytes"
	"html/template"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/handlers/gift"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/web"
)

type giftTestCtx struct {
	Lang string
	CSRF string
	Data *Data
}

func newGiftRenderer(t *testing.T) *template.Template {
	t.Helper()
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	tmpl, err := template.New("gift.html").Funcs(template.FuncMap{
		"t":        h.T,
		"tp":       h.Tp,
		"tn":       h.Tn,
		"tpHTML":   h.TpHTML,
		"langPath": func(lang, p string) string { return "[" + lang + "]" + p },
		"asset":    func(name string) template.HTML { return template.HTML("[asset:" + name + "]") },
	}).ParseFiles("../../templates/partials/profile/gift.html")
	if err != nil {
		t.Fatal(err)
	}
	return tmpl
}

func renderGift(t *testing.T, tmpl *template.Template, lang string, d *Data) string {
	t.Helper()
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "profile/gift", &giftTestCtx{Lang: lang, CSRF: "csrf-token", Data: d}); err != nil {
		t.Fatalf("lang=%s: %v", lang, err)
	}
	return buf.String()
}

const (
	giftLinkID = "6f1c2a52-4f43-4a3a-9b0e-3c1d9a7e2b10"
	giftURL    = "https://webtor.example/gift/ABCDEFGHIJKLMNOPQRSTUVWXYZ"
)

// giftGiver is an active giver of 2 weeks of Silver with links in every
// state; left and limit as given.
func giftGiver(left, limit int) *gift.GiftGiver {
	day := func(d int) template.HTML {
		return web.LocalTimeHTML(time.Date(2026, 12, d, 10, 0, 0, 0, time.UTC), false)
	}
	return &gift.GiftGiver{
		State: "active", Tier: "Silver", Unit: "weeks", N: 2, Left: left, Limit: limit,
		NextMonthHTML: web.LocalTimeHTML(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), true),
		LinkID:        giftLinkID,
		Links: []gift.GiftLink{
			{State: "active", URL: giftURL, AtHTML: day(30)},
			{State: "redeemed", AtHTML: day(5)},
			{State: "expired", AtHTML: day(1)},
			{State: "revoked"},
		},
	}
}

func TestGiftBlockRendersEveryState(t *testing.T) {
	unlimited := giftGiver(0, 0)
	unlimited.Unlimited = true
	other := func(state string) *gift.GiftGiver {
		return &gift.GiftGiver{State: state, Tier: "Silver", Unit: "weeks", N: 2}
	}
	refused := giftGiver(0, 3)
	// Paused with the links sent: what the webhook answers is listed, but a
	// waiting link has no address (handlers/gift Giver).
	pausedLinks := other("paused")
	pausedLinks.Links = giftGiver(0, 3).Links[:3]
	pausedLinks.Links[0].URL = ""
	cases := []struct {
		name   string
		d      *Data
		want   []string // ru
		absent []string // ru
	}{
		{"active", &Data{Billing: patreonBilling, GiftGiver: giftGiver(2, 3)}, []string{
			`name="link_id" value="` + giftLinkID + `"`,
			`name="_csrf" value="csrf-token"`,
			`action="[ru]/profile/gift/link"`,
			`data-async-target="#gift"`,
			`data-umami-event="gift-link-create"`,
			`data-umami-impression="gift-block-shown" data-umami-impression-state="active"`,
			`data-gift-copy="` + giftURL + `"`,
			`data-copied-text="Скопировано"`,
			"Осталось 2 из 3 в этом месяце",
			"Подарите другу 2\u00a0недели Silver", // a no-break space in the term
			"Ждёт друга · до",
			"Друг получил",
			"Истекла",
			"Больше не действует",
			"[asset:profile/gift.js]",
		}, []string{"Все подарки этого месяца"}},
		{"all sent", &Data{Billing: patreonBilling, GiftGiver: giftGiver(0, 3)}, []string{
			"Все подарки этого месяца отправлены",
			`datetime="2027-01-01T00:00:00Z"`,
		}, []string{`name="link_id"`, "gift-link-create"}},
		{"unlimited", &Data{Billing: patreonBilling, GiftGiver: unlimited}, []string{
			`name="link_id" value="` + giftLinkID + `"`,
			"Без лимита: тестовый аккаунт",
		}, []string{"Все подарки", "Осталось"}},
		{"paused", &Data{Billing: patreonBilling, GiftGiver: other("paused")}, []string{
			"Подарки работают, пока у вас активна подписка Silver или выше",
			`href="` + patreonBilling.ManageURL + `"`,
			`data-umami-impression-state="paused"`,
		}, []string{`name="link_id"`, "Ваши ссылки"}},
		{"paused with links", &Data{Billing: patreonBilling, GiftGiver: pausedLinks}, []string{
			"Подарки работают",
			"Ваши ссылки",
			"Ждёт друга · до",
			"Друг получил",
			"Истекла",
		}, []string{`name="link_id"`, "data-gift-copy", "/gift/", "Больше не действует"}},
		{"paused without a provider", &Data{GiftGiver: other("paused")}, []string{
			"Подарки работают",
		}, []string{"patreon.com"}},
		{"below", &Data{Billing: patreonBilling, GiftGiver: other("below")}, []string{
			"Friends Pass — подарки друзьям — доступен на Silver и выше",
			`href="` + patreonBilling.ManageURL + `"`,
		}, []string{`name="link_id"`}},
		{"trial", &Data{Billing: patreonBilling, GiftGiver: other("trial")}, []string{
			"Friends Pass — подарки друзьям — доступен на Silver и выше",
		}, []string{"patreon.com", `name="link_id"`}},
		{"unavailable", &Data{Billing: patreonBilling, GiftGiver: &gift.GiftGiver{State: "unavailable"}, ErrKey: "profile.gift.unavailable"}, []string{
			"Friends Pass временно недоступен",
		}, []string{`name="link_id"`, "Подарите"}},
		{"refused by the limit", &Data{Billing: patreonBilling, GiftGiver: refused, ErrKey: "profile.gift.refused.limit"}, []string{
			"Ссылки на этот месяц закончились",
		}, nil},
		{"refused, not paying", &Data{Billing: patreonBilling, GiftGiver: other("paused"), ErrKey: "profile.gift.refused.notPaying"}, []string{
			"Создавать ссылки можно на Silver и выше",
		}, nil},
		{"another section's error", &Data{Billing: patreonBilling, GiftGiver: giftGiver(2, 3), ErrKey: "profile.email.tooOften"}, nil, []string{"role=\"alert\""}},
	}
	tmpl := newGiftRenderer(t)
	for _, c := range cases {
		out := renderGift(t, tmpl, "ru", c.d)
		for _, s := range c.want {
			if !strings.Contains(out, s) {
				t.Errorf("%s: lacks %q:\n%s", c.name, s, out)
			}
		}
		for _, s := range c.absent {
			if strings.Contains(out, s) {
				t.Errorf("%s: has %q:\n%s", c.name, s, out)
			}
		}
		// Paused: the list comes under the box that says why.
		if c.name == "paused with links" && strings.Index(out, "Подарки работают") > strings.Index(out, "Ваши ссылки") {
			t.Errorf("paused: the links above the paused box:\n%s", out)
		}
		// "unavailable" is said once, by the state, not again by the error.
		if c.name == "unavailable" && strings.Count(out, "временно недоступен") != 1 {
			t.Errorf("unavailable said %d times:\n%s", strings.Count(out, "временно недоступен"), out)
		}
		for _, lang := range i18n.SupportedLangs {
			out := renderGift(t, tmpl, lang, c.d)
			for _, bad := range []string{"{{", "<no value>", "profile.gift."} {
				if strings.Contains(out, bad) {
					t.Errorf("%s, lang=%s: %q in\n%s", c.name, lang, bad, out)
				}
			}
		}
	}
}
