package gift

import (
	"bytes"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/handlers/donate"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/web"
)

var unresolvedKey = regexp.MustCompile(`gift\.[a-z]`)

// The real templates/views/gift/get.html with the real locales, under a head
// that puts its blocks where the layout does: <title> (RCDATA) and meta tags.
func TestGiftViewRendersInEveryLocale(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	tpl := template.Must(template.New("page").Funcs(template.FuncMap{
		"t":        h.T,
		"tp":       h.Tp,
		"tn":       h.Tn,
		"tnHTML":   h.TnHTML,
		"tpHTML":   h.TpHTML,
		"langPath": func(lang, p string) string { return "[" + lang + "]" + p },
		"asset":    func(string) template.HTML { return "" },
		"domain":   func() string { return "https://webtor.example" },
		"hasAuth":  func(u *auth.User) bool { return u != nil && u.HasAuth() },
	}).Parse(`<title>{{ template "title" . }}</title>{{ template "description" . }}{{ template "og" . }}{{ template "main" . }}`))
	template.Must(tpl.ParseFiles("../../templates/views/gift/get.html"))

	rate, vp := int64(50), int64(50)
	benefits := donate.TierBenefits("gold", &payments.Tier{TierID: 3, Name: "gold", DownloadRate: &rate, VaultPoints: &vp})
	expires := web.LocalTimeHTML(time.Date(2027, 1, 25, 10, 0, 0, 0, time.UTC), false)
	until := web.LocalTimeHTML(time.Date(2027, 1, 10, 15, 4, 5, 0, time.UTC), true)
	ends := web.LocalTimeHTML(time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC), false)
	quote := func(p page) *page {
		p.Tier, p.Unit, p.N = "Gold", "weeks", 1
		return &p
	}
	views := map[string]*page{
		"anon":    quote(page{View: "anon", LinkState: "active", Code: giftCode, ExpiresHTML: expires, Benefits: benefits}),
		"confirm": quote(page{View: "confirm", LinkState: "active", Code: giftCode, ExpiresHTML: expires, EndsHTML: ends, EmailHTML: emailHTML("viewer@example.com"), Benefits: benefits}),
		"success": quote(page{View: "success", LinkState: "redeemed", UntilHTML: until}),
		"mine":    quote(page{View: "success", LinkState: "redeemed", Mine: true, UntilHTML: until}),
	}
	for _, reason := range []string{"not_found", "expired", "not_new", "already_received", "has_tier", "self", "unavailable"} {
		views["refused "+reason] = &page{View: "refused", Reason: reason, LinkState: "active"}
	}
	user := &auth.User{ID: uuid.NewV4(), Email: "viewer@example.com"}
	if len(i18n.SupportedLangs) != 12 {
		t.Fatalf("locales %q, want all 12", i18n.SupportedLangs)
	}

	for _, lang := range i18n.SupportedLangs {
		for name, p := range views {
			ctx := &web.Context{Lang: lang, CSRF: "tok", Data: p, User: &auth.User{}}
			if p.View == "confirm" || p.View == "success" {
				ctx.User = user
			}
			var buf bytes.Buffer
			if err := tpl.ExecuteTemplate(&buf, "page", ctx); err != nil {
				t.Fatalf("%s %s: %v", lang, name, err)
			}
			out := buf.String()
			for _, bad := range []string{"{{", "<no value>"} {
				if strings.Contains(out, bad) {
					t.Errorf("%s %s: output has %q", lang, name, bad)
				}
			}
			if k := unresolvedKey.FindString(out); k != "" {
				t.Errorf("%s %s: an unresolved key %q", lang, name, k)
			}
			title := out[:strings.Index(out, "</title>")]
			if strings.Contains(title, "&lt;") || strings.Contains(title, "<time") {
				t.Errorf("%s %s: <title> carries markup: %q", lang, name, title)
			}
			for _, want := range []string{
				`data-umami-impression="gift-page-shown"`,
				`data-umami-impression-state="` + p.LinkState + `"`,
				`og:image" content="https://webtor.example/gift-card.png"`,
				`og:image:width" content="1200"`,
				`og:image:height" content="630"`,
				`name="twitter:card" content="summary_large_image"`,
			} {
				if !strings.Contains(out, want) {
					t.Errorf("%s %s: no %s", lang, name, want)
				}
			}
			// A page's header starts with its H1 (docs/uikit.html): nothing
			// badge-like between the section's start and the first <h1>.
			if main := out[strings.Index(out, "<section"):]; !strings.Contains(main, "<h1") || strings.Contains(main[:strings.Index(main, "<h1")], "badge") {
				t.Errorf("%s %s: a badge above the H1, or no H1", lang, name)
			}
			// No full stop right after a date: ru Intl with a year ends on
			// "г." (docs/i18n.md).
			if strings.Contains(out, "</time>.") || strings.Contains(out, "</time>。") {
				t.Errorf("%s %s: a full stop right after a date", lang, name)
			}
			// One main button per screen, pink and full width (spec FP-08 B2).
			const mainBtn = `class="btn btn-pink btn-lg w-full"`
			var wants []string
			switch p.View {
			case "anon":
				wants = []string{`href="[` + lang + `]/gift/` + giftCode + `?sign-in=1" ` + mainBtn, `data-umami-impression-auth="anon"`,
					`<span class="gradient-text">Gold</span>`}
			case "confirm":
				// The pass's end date, in the sentence with the address.
				wants = []string{`action="[` + lang + `]/gift/` + giftCode + `"`, `name="_csrf"`, `value="tok"`, `<button type="submit" ` + mainBtn + ` data-umami-event="gift-activate"`,
					string(ends), `<span class="inline-block max-w-full break-all">viewer@example.com</span>`, `data-umami-impression-auth="user"`}
			case "success":
				wants = []string{`href="[` + lang + `]/" ` + mainBtn + `>` + template.HTMLEscapeString(h.T(lang, "gift.watch")) + `<`,
					`href="[` + lang + `]/profile" class="btn btn-soft w-full"`}
			case "refused":
				wants = []string{`data-umami-impression="gift-refused-shown" data-umami-impression-reason="` + p.Reason + `"`}
			}
			for _, want := range wants {
				if !strings.Contains(out, want) {
					t.Errorf("%s %s: no %s", lang, name, want)
				}
			}
			if n := strings.Count(out, "btn-pink"); p.View != "refused" && n != 1 {
				t.Errorf("%s %s: %d pink buttons, want the main one alone", lang, name, n)
			}
			// The view alone: the real layout prints the path, code included.
			if p.View != "anon" && p.View != "confirm" && strings.Contains(out, giftCode) {
				t.Errorf("%s %s: the view puts the code where no button needs it", lang, name)
			}
		}
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "page", &web.Context{Lang: "ru", Data: views["anon"], User: &auth.User{}}); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); !strings.Contains(out, `og:title" content="Вам подарили 1`+" "+`неделю Gold"`) {
		t.Errorf("ru og:title does not quote the link: %q", out[:min(len(out), 600)])
	}
	buf.Reset()
	if err := tpl.ExecuteTemplate(&buf, "page", &web.Context{Lang: "en", Data: views["anon"], User: &auth.User{}}); err != nil {
		t.Fatal(err)
	}
	// og:description quotes what the link's tier includes (spec: og:title and
	// og:description from the link's gift), after the lead: a messenger shows
	// two lines, and "no card, no subscription" is what they must carry.
	ogDesc := regexp.MustCompile(`og:description" content="([^"]*)"`)
	m := ogDesc.FindStringSubmatch(buf.String())
	if lead := template.HTMLEscapeString(h.T("en", "gift.lead")) + " \u00b7 "; m == nil || !strings.HasPrefix(m[1], lead) || !strings.Contains(m[1][len(lead):], "Download speed up to 50\u00a0Mbps") {
		t.Errorf("en og:description: %q, want the lead, then the tier", m)
	}
	// A refusal's is its text alone.
	buf.Reset()
	if err := tpl.ExecuteTemplate(&buf, "page", &web.Context{Lang: "en", Data: views["refused expired"], User: &auth.User{}}); err != nil {
		t.Fatal(err)
	}
	if m := ogDesc.FindStringSubmatch(buf.String()); m == nil || m[1] != template.HTMLEscapeString(h.T("en", "gift.refused.expired.text")) {
		t.Errorf("en refused og:description: %q", m)
	}
}

// The tier and the address go into a sentence as HTML: escaped.
func TestGiftHTMLPiecesAreEscaped(t *testing.T) {
	if got := (&page{Tier: `<b>Gold</b>`}).TierHTML(); strings.Contains(string(got), "<b>") {
		t.Errorf("TierHTML = %q", got)
	}
	if got := emailHTML(`"<b>"@example.com`); strings.Contains(string(got), "<b>") {
		t.Errorf("emailHTML = %q", got)
	}
}
