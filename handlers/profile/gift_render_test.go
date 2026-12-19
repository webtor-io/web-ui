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
	// A test giver: no squares even with a limit to draw.
	unlimited := giftGiver(0, 3)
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
	noURL := giftGiver(2, 3)
	noURL.Links = noURL.Links[1:]
	noLinks := giftGiver(5, 5)
	noLinks.Links = nil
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
			"Осталось 2 из 3",
			"в этом месяце · новые — с",
			"Отправьте её другу",
			"Подарок считается отправленным, как только создана ссылка, — даже если друг ей не воспользуется.",
			`!border-w-pink/30`,
			"Подарите другу 2\u00a0недели Silver", // a no-break space in the term
			"Ждёт друга · до",
			"Друг получил",
			"Истекла",
			"Больше не действует",
			"[asset:profile/gift.js]",
			// The form keeps its width beside a wide counter: the label on one line.
			`<form class="shrink-0" method="post"`,
			// The sent squares' check is thinner than the pills' (the mockup).
			`data-gift-slot="sent"><svg class="w-4 h-4 stroke-2 shrink-0"`,
			// The copy button ships the check hidden and its label in a span:
			// lib/giftCopied.js swaps them after a copy.
			`<svg class="w-3.5 h-3.5 hidden shrink-0"`,
			"<span>Копировать</span></button>",
		}, []string{"отправлены", "disabled"}},
		{"all sent", &Data{Billing: patreonBilling, GiftGiver: giftGiver(0, 3)}, []string{
			"Все 3\u00a0подарка этого месяца отправлены",
			"Новые ссылки — с",
			`datetime="2027-01-01T00:00:00Z"`,
			// btn-soft:disabled is the mockup's grey with a readable label.
			`<button type="button" class="btn btn-soft gap-1.5 w-full sm:w-auto" disabled>`,
		}, []string{`name="link_id"`, "gift-link-create", "Осталось", "в этом месяце", "!border-w-pink"}},
		{"all sent, Gold", &Data{Billing: patreonBilling, GiftGiver: giftGiver(0, 5)}, []string{
			"Все 5\u00a0подарков этого месяца отправлены",
		}, nil},
		{"unlimited", &Data{Billing: patreonBilling, GiftGiver: unlimited}, []string{
			`name="link_id" value="` + giftLinkID + `"`,
			"Без лимита: тестовый аккаунт",
			`!border-w-pink/30`,
		}, []string{"отправлены", "Осталось", "data-gift-slot", "data-gift-squares", "в этом месяце", "Новые ссылки"}},
		{"no link to send", &Data{Billing: patreonBilling, GiftGiver: noURL}, []string{
			"Друг получил",
			"Подарок считается отправленным",
		}, []string{"Отправьте её другу", "webtor.example/gift/", "data-gift-copy"}},
		{"no links", &Data{Billing: patreonBilling, GiftGiver: noLinks}, []string{
			"Подарок считается отправленным",
		}, []string{"Отправьте её другу", "Ваши ссылки"}},
		{"paused", &Data{Billing: patreonBilling, GiftGiver: other("paused")}, []string{
			"Подарки работают, пока у вас активна подписка Silver или выше",
			`href="` + patreonBilling.ManageURL + `"`,
			`data-umami-impression-state="paused"`,
			// Bold, as inside the mockup's h2.
			`<span class="badge badge-sm ml-0.5 font-bold bg-w-card/80 border-white/[.035] text-w-sub">На паузе</span>`,
		}, []string{`name="link_id"`, "Ваши ссылки", "btn-soft", "!border-w-pink"}},
		{"paused with links", &Data{Billing: patreonBilling, GiftGiver: pausedLinks}, []string{
			"Подарки работают",
			"Ваши ссылки",
			"Ждёт друга · до",
			"Друг получил",
			"Истекла",
		}, []string{`name="link_id"`, "data-gift-copy", "/gift/", "Больше не действует", "Отправьте её другу", "btn-soft"}},
		{"paused without a provider", &Data{GiftGiver: other("paused")}, []string{
			"Подарки работают",
		}, []string{"patreon.com"}},
		{"below", &Data{Billing: patreonBilling, GiftGiver: other("below")}, []string{
			"Friends Pass</strong> — подарки друзьям — доступен на Silver и выше.",
			`href="` + patreonBilling.ManageURL + `"`,
		}, []string{`name="link_id"`, "откроется"}},
		{"trial", &Data{Billing: patreonBilling, GiftGiver: other("trial")}, []string{
			"Friends Pass</strong> откроется после первого платежа: вы сможете дарить друзьям 2\u00a0недели Silver.",
		}, []string{"patreon.com", `name="link_id"`, "доступен на"}},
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
		// No pink buttons in the profile (docs/uikit.html: btn-pink is for
		// the homepage and the tools).
		if strings.Contains(out, "btn-pink") {
			t.Errorf("%s: btn-pink in the profile:\n%s", c.name, out)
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

// The quota squares: one a link of the month, the sent ones filled, the rest
// dashed; none without a limit to draw (unlimited, or more than 10).
func TestGiftBlockQuotaSquares(t *testing.T) {
	unlimited := giftGiver(0, 3)
	unlimited.Unlimited = true
	tmpl := newGiftRenderer(t)
	for _, c := range []struct {
		name       string
		g          *gift.GiftGiver
		sent, left int
	}{
		{"1 of 3 left", giftGiver(1, 3), 2, 1},
		{"4 of 5 left", giftGiver(4, 5), 1, 4},
		{"all sent", giftGiver(0, 3), 3, 0},
		{"none sent", giftGiver(5, 5), 0, 5},
		{"a limit of 10", giftGiver(3, 10), 7, 3},
		{"past 10", giftGiver(3, 11), 0, 0},
		{"unlimited", unlimited, 0, 0},
	} {
		out := renderGift(t, tmpl, "ru", &Data{GiftGiver: c.g})
		sent, left := strings.Count(out, `data-gift-slot="sent"`), strings.Count(out, `data-gift-slot="left"`)
		if sent != c.sent || left != c.left {
			t.Errorf("%s: %d sent, %d left, want %d, %d", c.name, sent, left, c.sent, c.left)
		}
		if c.sent+c.left == 0 && strings.Contains(out, "data-gift-squares") {
			t.Errorf("%s: an empty squares row:\n%s", c.name, out)
		}
		if c.sent+c.left > 0 && !strings.Contains(out, `aria-hidden="true" data-gift-squares`) {
			t.Errorf("%s: the squares are not hidden from screen readers:\n%s", c.name, out)
		}
		// Sent first on screen: the dashed ones lead the markup of a row
		// drawn reversed (templates cannot subtract).
		if c.sent > 0 && c.left > 0 {
			if !strings.Contains(out, `class="flex flex-row-reverse gap-1.5" aria-hidden="true" data-gift-squares`) ||
				strings.LastIndex(out, `data-gift-slot="left"`) > strings.Index(out, `data-gift-slot="sent"`) {
				t.Errorf("%s: the sent squares do not come first:\n%s", c.name, out)
			}
		}
	}
}

// A redeemed, expired or revoked link shows no address, even if one came:
// the webhook gives the code only for an active link, and a dead one is no
// use to the giver.
func TestGiftBlockDeadLinksShowNoAddress(t *testing.T) {
	g := giftGiver(2, 3)
	for i := range g.Links[1:] {
		g.Links[i+1].URL = "https://webtor.example/gift/DEAD" + g.Links[i+1].State
	}
	out := renderGift(t, newGiftRenderer(t), "ru", &Data{GiftGiver: g})
	if strings.Contains(out, "/gift/DEAD") {
		t.Errorf("a dead link with its address:\n%s", out)
	}
	if strings.Count(out, "data-gift-copy=") != 1 || strings.Count(out, "<input readonly") != 1 {
		t.Errorf("want one address and one copy button, the active link's:\n%s", out)
	}
}

// Every status pill grows with its text (badge-sm alone is a fixed 20 px, and
// a long one spills over its border on a narrow phone), and the waiting one
// wraps together with its copy button, never leaving the button alone.
func TestGiftBlockLinkRows(t *testing.T) {
	out := renderGift(t, newGiftRenderer(t), "ru", &Data{GiftGiver: giftGiver(2, 3)})
	if n := strings.Count(out, `class="badge badge-sm h-auto min-h-5 py-0.5 text-left `); n != 4 {
		t.Errorf("%d of 4 pills can grow:\n%s", n, out)
	}
	pair := strings.Index(out, `<div class="flex items-center gap-3">`)
	pill, btn := strings.Index(out, "Ждёт друга"), strings.Index(out, "data-gift-copy=")
	if pair < 0 || !(pair < pill && pill < btn) || strings.Contains(out[pair:btn], "</div>") {
		t.Errorf("the waiting pill and its copy button are not one pair:\n%s", out)
	}
}
