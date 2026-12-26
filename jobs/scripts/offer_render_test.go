package scripts

import (
	"context"
	"html/template"
	"os"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/payments"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/web"
)

type catalogSource struct{ c *payments.Catalog }

func (s catalogSource) Catalog(context.Context) (*payments.Catalog, error) { return s.c, nil }

func i64p(v int64) *int64 { return &v }

// offerFuncs wires the real offer helper over a catalog (nil = no storefront)
// with the real i18n bundle, the way serve.go does.
func offerFuncs(t *testing.T, c *payments.Catalog, trialCheckout bool) template.FuncMap {
	t.Helper()
	checkout := func(tier string, period int, trial bool) string {
		if trial && !trialCheckout {
			return ""
		}
		if trial {
			return "https://checkout.example/" + tier + "?trial"
		}
		return "https://checkout.example/" + tier
	}
	return offerFuncsWith(t, c, checkout)
}

// offerFuncsWith is offerFuncs with the checkout builder given — nil for a
// deployment without the membership provider.
func offerFuncsWith(t *testing.T, c *payments.Catalog, checkout offer.Checkout) template.FuncMap {
	t.Helper()
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatalf("locales: %v", err)
	}
	t.Cleanup(func() { locales.Close() })
	svc := i18n.New(locales.FS())
	h := i18n.NewHelper(svc)
	var src offer.Source
	if c != nil {
		src = catalogSource{c}
	}
	offers := offer.New(src, checkout)
	offers.Refresh(context.Background())
	oh := offer.NewHelper(offers, func(lang, key string, data map[string]any) string {
		return i18n.TranslateWithLocalizerData(svc.Localizer(lang), key, data)
	})
	return template.FuncMap{
		"t":             h.T,
		"tp":            h.Tp,
		"tn":            h.Tn,
		"langPath":      func(lang, p string) string { return p },
		"promoOffer":    oh.PromoOffer,
		"hasPlans":      oh.HasPlans,
		"downloadPitch": oh.DownloadPitch,
		"speedUp":       oh.SpeedUp,
		"trialURL":      oh.TrialURL,
		"uploadOwned":   uploads.Owned,
		"hasAuth":       (*web.Helper)(nil).HasAuth,
		"signInURL":     web.SignInURL,
		"withContext":   (*web.Helper)(nil).WithContext,
		"hadTrial":      (*web.Helper)(nil).HadTrial,
		"vaultCTA":      oh.VaultCTA,
	}
}

func prodCatalog() *payments.Catalog {
	return &payments.Catalog{
		Prices: []payments.Price{
			{TierID: 1, TierName: "bronze", PeriodDays: 365, AmountUSD: 18},
			{TierID: 2, TierName: "silver", PeriodDays: 30, AmountUSD: 5, TrialDays: 7, IsPromo: true},
			{TierID: 3, TierName: "gold", PeriodDays: 30, AmountUSD: 15},
		},
		Tiers: []payments.Tier{
			{TierID: 0, Name: "free", DownloadRate: i64p(5), VaultPoints: i64p(0)},
			{TierID: 1, Name: "bronze", DownloadRate: i64p(20), VaultPoints: i64p(50)},
			{TierID: 2, Name: "silver", DownloadRate: i64p(50), VaultPoints: i64p(250)},
			{TierID: 3, Name: "gold", DownloadRate: i64p(100), VaultPoints: i64p(1000)},
		},
	}
}

func assertRender(t *testing.T, name, out string, want, banned []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("%s: missing %q:\n%s", name, w, out)
		}
	}
	for _, b := range banned {
		if strings.Contains(out, b) {
			t.Errorf("%s: must not contain %q:\n%s", name, b, out)
		}
	}
}

// The download nudge sells the promo plan to a free viewer in time, not in
// adjectives, and links to its trial through /trial.
func TestDownloadNudgeRenders(t *testing.T) {
	type ctx struct {
		Lang string
		Data *FileDownload
	}
	const movie = int64(43) << 30 / 10 // 4.3 GiB
	cases := []struct {
		name          string
		cat           *payments.Catalog
		trialCheckout bool
		data          FileDownload
		want, banned  []string
	}{
		// The title names the limit, the button the outcome ("up to": the file
		// is not whole on our side, the swarm may be slower than any plan) and
		// the wait the plan's time as its best case for the same reason, the
		// line under the button the risk remover -- in the status box's grey
		// (.tx-pn, w-sub: 4.5:1 at 11px, where w-muted was 3.6:1).
		{"free, movie", prodCatalog(), true, FileDownload{URL: "u", TierName: "free", RateMbps: 5, SizeBytes: movie},
			[]string{"Download speed is capped at 5\u00a0Mbps", "4.3\u00a0GB takes about 1\u00a0h 57\u00a0min. With a subscription — as little as 12\u00a0min",
				`href="/trial?from=download-nudge"`, "Download up to 10× faster", `text-[11px] text-w-sub leading-tight text-center">7 days free · cancel anytime`,
				`data-umami-event="donate-download"`, `data-umami-event-target="trial"`, "donate-download-shown", "eta: 1"},
			[]string{"ads", "action.", "offer.", "Try free", "checkout.example"}},
		// Already whole on our side: the cap is the only brake, so the full
		// speed-up is a fact, not a ceiling.
		{"free, cached", prodCatalog(), true, FileDownload{URL: "u", TierName: "free", RateMbps: 5, SizeBytes: movie, Cached: true},
			[]string{"Download 10× faster", "With a subscription — about 12\u00a0min"},
			[]string{"up to 10×", "as little as"}},
		// A 3-minute wait still shows the difference, the fast side in seconds.
		{"free, small file", prodCatalog(), true, FileDownload{URL: "u", TierName: "free", RateMbps: 5, SizeBytes: 123 << 20},
			[]string{"123\u00a0MB takes about 3\u00a0min. With a subscription — as little as 20\u00a0s", "Download up to 10× faster", "eta: 1"},
			[]string{"Up to 50"}},
		// Size unknown (a partial archive): the plan's speed instead of a clock.
		{"free, size unknown", prodCatalog(), true, FileDownload{URL: "u", TierName: "free", RateMbps: 5},
			[]string{"Up to 50\u00a0Mbps with a subscription", "Download up to 10× faster", "eta: 0"},
			[]string{"takes about"}},
		// Patreon cannot start the trial: the plan's own checkout, no trial line.
		{"free, no trial checkout", prodCatalog(), false, FileDownload{URL: "u", TierName: "free", RateMbps: 5, SizeBytes: movie},
			[]string{"https://checkout.example/silver", "Download up to 10× faster", `data-umami-event-target="checkout"`},
			[]string{"days free", "?trial", "/trial"}},
		// Viewer rate unknown: no ratio to quote, the outcome without a number.
		{"free, rate unknown", prodCatalog(), true, FileDownload{URL: "u", TierName: "free", SizeBytes: movie},
			[]string{"Download faster", "7 days free"},
			[]string{"×", "Download speed is capped"}},
		{"paying viewer", prodCatalog(), true, FileDownload{URL: "u", TierName: "silver", RateMbps: 50, SizeBytes: movie},
			nil, []string{"donate-download", "Downloading at"}},
		{"no storefront", nil, true, FileDownload{URL: "u", TierName: "free", RateMbps: 5, SizeBytes: movie},
			nil, []string{"donate-download", "Downloading at"}},
	}
	for _, c := range cases {
		tpl, err := template.New("download_file.html").Funcs(offerFuncs(t, c.cat, c.trialCheckout)).
			ParseFiles("../../templates/views/action/download_file.html")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		d := c.data
		assertRender(t, c.name, renderModal(t, tpl, "en", &ctx{Lang: "en", Data: &d}), c.want, c.banned)
		for _, lang := range i18n.SupportedLangs {
			o := renderModal(t, tpl, lang, &ctx{Lang: lang, Data: &d})
			if strings.Contains(o, "action.download.") || strings.Contains(o, "offer.") {
				t.Errorf("%s lang=%s: unresolved key:\n%s", c.name, lang, o)
			}
		}
	}
}

// The copied commands: curl -f retries the limiter's 429 and never saves an
// error body into the file; wget keeps no flag older or BusyBox wget rejects
// (docs/job_wait_ux.md, "The wget and curl commands").
func TestDownloadCommands(t *testing.T) {
	type ctx struct {
		Lang string
		Data *FileDownload
	}
	tpl, err := template.New("download_file.html").Funcs(offerFuncs(t, nil, false)).
		ParseFiles("../../templates/views/action/download_file.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	assertRender(t, "commands", renderModal(t, tpl, "en", &ctx{Lang: "en", Data: &FileDownload{URL: "u"}}),
		[]string{"`wget -c -O \"${file}\" -t 20 \"${url}\"`",
			"`curl -f -o \"${file}\" -C - --retry 20 \"${url}\"`"}, nil)
}

// The download card's events tell the viewer's own upload from a torrent
// (prop own): copying a link to one's own file is the share the counts are
// for. Every copy button and the download link carry it.
func TestDownloadEventsTellOwnUpload(t *testing.T) {
	type ctx struct {
		Lang string
		Data *FileDownload
	}
	tpl, err := template.New("download_file.html").Funcs(offerFuncs(t, nil, false)).
		ParseFiles("../../templates/views/action/download_file.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	const upload = "9c5db5752b7c0123456789abcdef0123456789ab" // an upload of kind 0
	for _, c := range []struct {
		name, id, want, banned string
	}{
		{"own upload", upload, `data-umami-event-own="true"`, `data-umami-event-own="false"`},
		{"torrent", "0123456789abcdef0123456789abcdef01234567", `data-umami-event-own="false"`, `data-umami-event-own="true"`},
	} {
		out := renderModal(t, tpl, "en", &ctx{Lang: "en", Data: &FileDownload{URL: "u", ResourceID: c.id}})
		events := strings.Count(out, `data-umami-event="download-copy"`) + strings.Count(out, `data-umami-event="download-start"`)
		if events != 4 {
			t.Fatalf("%s: %d download events, want 4 (wget, curl, URL, download)", c.name, events)
		}
		if n := strings.Count(out, c.want); n != events {
			t.Errorf("%s: %d of %d events carry %s:\n%s", c.name, n, events, c.want, out)
		}
		assertRender(t, c.name, out, nil, []string{c.banned})
	}
}

// The modal's title says which of the two it is: the plan's cap on a file
// already on our side (checkCachedRateLimit) is "not enough speed for smooth
// playback" -- not "download speed is too low", which is the swarm's
// (buildSlowDownloadData).
func TestSlowDownloadTitle(t *testing.T) {
	type ctx struct {
		Lang string
		Data *SlowDownloadData
	}
	tpl, err := template.New("slow_download.html").Funcs(offerFuncs(t, prodCatalog(), true)).
		ParseFiles("../../templates/views/action/errors/slow_download.html", "../../templates/partials/icons.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	cases := []struct {
		lang         string
		limited      bool
		want, banned string
	}{
		{"en", true, "Not enough speed for smooth playback", "Download speed is too low for streaming"},
		{"en", false, "Download speed is too low for streaming", "Not enough speed for smooth playback"},
		{"ru", true, "Не хватает скорости для плавного просмотра", "Скорость скачивания слишком низкая для стриминга"},
		{"ru", false, "Скорость скачивания слишком низкая для стриминга", "Не хватает скорости для плавного просмотра"},
	}
	for _, c := range cases {
		d := &SlowDownloadData{MeasuredSpeedMbps: 5, RequiredSpeedMbps: 9, IsRateLimited: c.limited, TierName: "free"}
		if c.limited {
			d.RateLimitMbps = 5
		}
		out := renderModal(t, tpl, c.lang, &ctx{Lang: c.lang, Data: d})
		assertRender(t, c.lang, out, []string{c.want}, []string{c.banned})
	}
	// Every language has both titles.
	for _, lang := range i18n.SupportedLangs {
		for _, limited := range []bool{true, false} {
			d := &SlowDownloadData{IsRateLimited: limited, TierName: "free"}
			if o := renderModal(t, tpl, lang, &ctx{Lang: lang, Data: d}); strings.Contains(o, "action.slow.") {
				t.Errorf("lang=%s limited=%v: unresolved key", lang, limited)
			}
		}
	}
}

// Under a plan cap: a free viewer is sold the promo plan's trial, a paying
// one is sent to compare plans, and nothing is sold without a storefront.
func TestSlowDownloadUpsellRenders(t *testing.T) {
	type ctx struct {
		Lang string
		Data *SlowDownloadData
	}
	base := SlowDownloadData{MeasuredSpeedMbps: 5, RequiredSpeedMbps: 9, IsRateLimited: true, RateLimitMbps: 5}
	cases := []struct {
		name         string
		cat          *payments.Catalog
		tier         string
		limited      bool
		want, banned []string
	}{
		{"free capped", prodCatalog(), "free", true,
			[]string{`href="/trial?from=limit-modal"`, "Watch without the speed cap", "7 days free · cancel anytime", `data-umami-event="donate-slow-download"`, `data-umami-event-target="trial"`},
			[]string{"Upgrade plan", "Try free", "checkout.example"}},
		{"paid capped", prodCatalog(), "bronze", true,
			[]string{"Upgrade plan", `href="/donate"`}, []string{"Try free", "checkout.example", "/trial"}},
		{"not a cap", prodCatalog(), "free", false,
			nil, []string{"donate-slow-download"}},
		{"no storefront", nil, "free", true,
			nil, []string{"donate-slow-download"}},
		{"no storefront, paid", nil, "bronze", true,
			nil, []string{"donate-slow-download"}},
	}
	for _, c := range cases {
		tpl, err := template.New("slow_download.html").Funcs(offerFuncs(t, c.cat, true)).
			ParseFiles("../../templates/views/action/errors/slow_download.html", "../../templates/partials/icons.html")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		d := base
		d.TierName, d.IsRateLimited = c.tier, c.limited
		assertRender(t, c.name, renderModal(t, tpl, "en", &ctx{Lang: "en", Data: &d}), c.want, c.banned)
		for _, lang := range i18n.SupportedLangs {
			if o := renderModal(t, tpl, lang, &ctx{Lang: lang, Data: &d}); strings.Contains(o, "offer.") {
				t.Errorf("%s lang=%s: unresolved key", c.name, lang)
			}
		}
	}
}
