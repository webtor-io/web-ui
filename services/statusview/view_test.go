package statusview

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	goi18n "github.com/nicksnyder/go-i18n/v2/i18n"

	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/offer"
)

var i18nSvc = i18n.New(os.DirFS("../../locales"))

func loc(lang string) *goi18n.Localizer { return i18nSvc.Localizer(lang) }

// fakeOffers is the storefront of 2026-09-24: silver (50 Mbps, 7-day trial)
// is the promo plan, gold (100) the fastest plan on sale.
type fakeOffers struct {
	promo  *offer.Offer
	faster func(float64) bool
}

func (f fakeOffers) Promo() *offer.Offer { return f.promo }
func (f fakeOffers) FasterOnSale(r float64) bool {
	if f.faster == nil {
		return false
	}
	return f.faster(r)
}

func liveOffers() fakeOffers {
	return fakeOffers{
		promo:  &offer.Offer{Tier: "silver", PeriodDays: 30, RateMbps: 50, TrialDays: 7, URL: "https://pay.example/silver"},
		faster: func(r float64) bool { return r < 100 },
	}
}

// mbpsBytes is a swarm rate in bytes a second that reads v Mbps.
func mbpsBytes(v float64) float64 { return v * mbit / 8 }

// gb12 is the design's "1,2 ГБ" file.
const gb12 = 1288490189

// chain renders the chain the way the design reads: nodes by name and value,
// "(tone)" and "~" for dimmed; segments as [tone(+ when the sweep runs)
// speed · note]. Hidden slots -- the ones not on the chain -- are left out.
func chain(v *View) string {
	var parts []string
	node := func(n Node) {
		if !n.Show {
			return
		}
		s := n.Name
		if n.Value != "" {
			s += " " + n.Value
		}
		if n.Tone != "" {
			s += " (" + n.Tone + ")"
		}
		if n.Dim {
			s += "~"
		}
		parts = append(parts, s)
	}
	seg := func(g Seg) {
		if !g.Show {
			return
		}
		s := "[" + g.Tone
		if g.On {
			s += "+"
		}
		if g.Dots {
			s += " …"
		}
		if g.Speed != "" {
			s += " " + g.Speed
		}
		if g.Note != "" {
			s += " · " + g.Note
		}
		parts = append(parts, s+"]")
	}
	node(v.Nodes[0])
	seg(v.Segs[0])
	node(v.Nodes[1])
	seg(v.Segs[1])
	node(v.Nodes[2])
	return strings.ReplaceAll(strings.Join(parts, " "), "\u00a0", " ")
}

// badge renders the badge the way the design reads: "tone icon(+ when it
// pulses) label extra".
func badge(v *View) string {
	b := v.Badge
	s := b.Tone + " " + b.Icon
	if b.Pulse {
		s += "+"
	}
	s += " " + b.Label
	if b.Extra != "" {
		s += " " + b.Extra
	}
	return nb(s)
}

func nb(s string) string { return strings.ReplaceAll(s, "\u00a0", " ") }

func caching(pct float64, seeders int, rate float64) Torrent {
	return Torrent{State: "caching", Progress: pct, Seeders: seeders, SwarmKnown: true, RateBps: mbpsBytes(rate), Pieces: true}
}

// leechers is a caching torrent whose swarm is peers and no seeder, with
// nothing known missing: the leechers' pieces are all it sends.
func leechers(pct float64, peers int, rate float64) Torrent {
	t := caching(pct, 0, rate)
	t.Peers, t.Leechers = peers, peers
	return t
}

// holes is a caching torrent whose swarm has 12 peers, no seeder, and 73%
// of the torrent between them and us: some pieces nobody connected has.
func holes(state string, pct float64) Torrent {
	return Torrent{State: state, Progress: pct, Peers: 12, SwarmKnown: true, Pieces: true,
		AvailabilityKnown: true, Availability: 0.73, Missing: true, WantedMissing: 5}
}

// The viewer's readings as the meter gives them: on the chain (their
// requests are open) with bytes flowing, at the cap, or waiting; and zero --
// numbers arrive and say no request of theirs is open, so nothing goes to
// them.
func flowing(v float64) Viewer { return Viewer{Known: true, Present: true, Mbps: v, CapMbps: 5} }

var zero = Viewer{Known: true, CapMbps: 5}

// atCap is the viewer at the cap long enough for the plan box (the
// design's rows); capFact the first seconds of it, the pink link and no box
// yet; boxHeld the box's hold, the cap gone and the viewer still
// downloading under it.
var atCap = Viewer{Known: true, Present: true, Mbps: 5, Limited: true, PlanBox: true, CapMbps: 5}
var capFact = Viewer{Known: true, Present: true, Mbps: 5, Limited: true, CapMbps: 5}
var boxHeld = Viewer{Known: true, Present: true, Mbps: 2.5, PlanBox: true, CapMbps: 5}
var stalled = Viewer{Known: true, Present: true, Stalled: true, CapMbps: 5}

// The pitch for the design's file at 5 Mbps against silver's 50.
func eta(t *testing.T) string {
	p := offer.PitchWith(liveOffers().promo, gb12, 5, func(k string, d map[string]any) string {
		return i18n.TranslateWithLocalizerData(loc("ru"), k, d)
	})
	if p == nil {
		t.Fatal("no pitch")
	}
	return nb(fmt.Sprintf("%s — около %s. С подпиской — около %s", p.Size, p.Slow, p.Fast))
}

// anonFree is the design's viewer: anonymous, free, at a cap of 5 Mbps, the
// live storefront, the design's 1.2 GB file.
func anonFree(tr Torrent, v Viewer) Input {
	return Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: v, ClaimCapMbps: 5, Offers: liveOffers(), SizeBytes: gb12}
}

// linkT is a link's side of the status: the sample host, the cache's share,
// the source's read rate (Mbps) and its state.
func linkT(state string, pct, rate float64, src string) Torrent {
	return Torrent{Link: true, Host: "files.example.org", State: state, Progress: pct, RateBps: mbpsBytes(rate), SourceState: src}
}

// linkBar is a link whose frames carried its pieces (link-seeder's `pieces`),
// one of them complete.
func linkBar(t Torrent) Torrent {
	t.Pieces, t.PiecesDone = true, 1
	return t
}

// designKeys reads the state keys of a design page.
func designKeys(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range strings.Split(string(b), `class="ts-key">`)[1:] {
		out = append(out, m[:strings.Index(m, "<")])
	}
	return out
}

// Every row of docs/transfer_status.html, with the design's sample numbers
// and its Russian copy. tier_dl, stream_ok, stream_stall and stream_over are
// one server state (KeyTier) — the page picks the variant by what its player
// does and what the stream job knows of its file — so they are checked
// against the variants of one plan. A row is
// either the chain (something moves, or the viewer waits: only its
// participants drawn) or the badge (nothing moves: the badge the page had
// before the chain, with the bar and the hint under it).
func TestBuild_EveryStateOfTheDesign(t *testing.T) {
	missing := holes("caching", 43)
	missing.ReaderMissing = 3
	vaultMissing := holes("vaulting", 58)
	paused := Torrent{State: "caching", Progress: 43, Seeders: 14, SwarmKnown: true, Paused: true, Pieces: true}
	cases := []struct {
		design string // the row's key in docs/transfer_status.html
		in     Input
		key    string
		chain  string // the chain, for a chain row
		badge  string // the badge, for a badge row
		bar    Bar
		hint   string
		// info: what the pill's "i" opens (Badge.Info); "" -- no "i" -- on
		// every row but a link's copy in Vault.
		info  string
		vault bool // the hint offers Vault
		check func(t *testing.T, v *View)
	}{
		{design: "active", in: anonFree(caching(43.4, 14, 38), flowing(12)), key: KeyActive,
			chain: "Рой 14 сидов [flow+ 38 Мбит/с] Кэш раздачи 43% [flow+ 12 Мбит/с] Вы",
			bar:   Bar{Mode: "pieces", Tone: "flow"}},
		{design: "tier_dl", in: anonFree(caching(61, 31, 38), atCap), key: KeyTier,
			chain: "Рой 31 сид [flow+ 38 Мбит/с] Кэш раздачи 61% [plan+ 5 Мбит/с · потолок] Вы",
			bar:   Bar{Mode: "pieces", Tone: "flow"},
			check: func(t *testing.T, v *View) {
				b := v.Plan.Download.Box
				if b == nil {
					t.Fatal("no download box")
				}
				if nb(b.Title) != "Скорость скачивания ограничена: 5 Мбит/с" {
					t.Errorf("title %q", b.Title)
				}
				// Literally: the design's "около 32 мин" priced 1.2e9
				// bytes at 10^6 bits a megabit; the cap's megabit is 2^20
				// (32.8 min), and sizes keep the site's one format
				// (docs/i18n.md, helpers.Bytes). The plan's time is its
				// best case, "от": the swarm still sends the rest, and may
				// be slower than the plan -- the button's "до" for the
				// same reason.
				if nb(b.Sub) != "1.2 GB — около 33 мин. С подпиской — от 3 мин" {
					t.Errorf("sub %q", nb(b.Sub))
				}
				want := CTA{Label: "Скачать до 10 раз быстрее", URL: "/ru/trial?from=status-bar", Note: "7 дней бесплатно · отмена в любой момент", Target: "trial"}
				if b.CTA != want {
					t.Errorf("cta %+v, want %+v", b.CTA, want)
				}
			}},
		{design: "stream_ok", in: anonFree(caching(61, 31, 38), atCap), key: KeyTier,
			chain: "Рой 31 сид [flow+ 38 Мбит/с] Кэш раздачи 61% [plan+ 5 Мбит/с · потолок] Вы",
			bar:   Bar{Mode: "pieces", Tone: "flow"},
			check: func(t *testing.T, v *View) {
				if nb(v.Plan.Fact) != "Без подписки — до 5 Мбит/с. Видео идёт без остановок." {
					t.Errorf("fact %q", v.Plan.Fact)
				}
			}},
		{design: "stream_stall", in: func() Input { in := anonFree(caching(61, 31, 38), atCap); in.BitrateMbps = 8; return in }(), key: KeyTier,
			chain: "Рой 31 сид [flow+ 38 Мбит/с] Кэш раздачи 61% [plan+ 5 Мбит/с · потолок] Вы",
			bar:   Bar{Mode: "pieces", Tone: "flow"},
			check: func(t *testing.T, v *View) {
				b := v.Plan.Stream.Box
				if b == nil {
					t.Fatal("no stream box")
				}
				if b.Title != "Видео подгружается медленнее, чем играет" || nb(b.Sub) != "Без подписки — до 5 Мбит/с, а файлу нужно 8 Мбит/с" {
					t.Errorf("box %q / %q", b.Title, nb(b.Sub))
				}
				if b.CTA.Label != "Смотреть без ограничения скорости" || b.CTA.URL != "/ru/trial?from=status-bar" || b.CTA.Note == "" {
					t.Errorf("cta %+v", b.CTA)
				}
			}},
		// The page's player playing a file the stream job marked over the
		// cap: the same stream box as at a stall (the page shows it before
		// the first one; lib/transferStatus.js present).
		{design: "stream_over", in: anonFree(caching(61, 31, 38), atCap), key: KeyTier,
			chain: "Рой 31 сид [flow+ 38 Мбит/с] Кэш раздачи 61% [plan+ 5 Мбит/с · потолок] Вы",
			bar:   Bar{Mode: "pieces", Tone: "flow"},
			check: func(t *testing.T, v *View) {
				b := v.Plan.Stream.Box
				if b == nil || b.Title != "Видео подгружается медленнее, чем играет" || b.CTA.Label != "Смотреть без ограничения скорости" {
					t.Fatalf("stream box %+v", b)
				}
			}},
		{design: "swarm", in: anonFree(caching(8, 2, 1.2), flowing(1.2)), key: KeySwarm,
			chain: "Рой 2 сида [swarm+ 1,2 Мбит/с · мало сидов] Кэш раздачи 8% [flow+ 1,2 Мбит/с] Вы",
			bar:   Bar{Mode: "pieces", Tone: "flow"},
			hint:  "Скорость ограничивают раздающие — их сейчас 2."},
		{design: "stalled", in: anonFree(caching(43, 14, 38), stalled), key: KeyStalled,
			chain: "Рой 14 сидов [flow+ 38 Мбит/с] Кэш раздачи 43% [swarm 0 Мбит/с · ждём данные] Вы",
			bar:   Bar{Mode: "pieces", Tone: "flow"},
			hint:  "Ждём от раздающих нужный кусок файла."},
		{design: "missing", in: anonFree(missing, stalled), key: KeyMissing,
			chain: "Рой 12 пиров · 0 сидов [swarm 0 Мбит/с · нет нужных кусков] Кэш раздачи 43% [swarm 0 Мбит/с · ждём данные] Вы",
			bar:   Bar{Mode: "pieces", Tone: "flow"},
			hint:  "12 пиров на связи, но нужных кусков нет ни у кого — у всех неполные копии. В рое есть 73% раздачи, остальное появится только с полным сидом.",
			vault: true},
		{design: "caching_only", in: anonFree(caching(43, 14, 38), zero), key: KeyCachingOnly,
			chain: "Рой 14 сидов [flow+ 38 Мбит/с] Кэш раздачи 43%",
			bar:   Bar{Mode: "pieces", Tone: "flow"}},
		{design: "cached_flow", in: anonFree(Torrent{State: "cached", Progress: 100}, flowing(24)), key: KeyCachedFlow,
			chain: "Кэш раздачи (cached) [flow+ 24 Мбит/с] Вы",
			bar:   Bar{Mode: "divider"}},
		{design: "cached_tier", in: anonFree(Torrent{State: "cached", Progress: 100}, atCap), key: KeyCachedTier,
			chain: "Кэш раздачи (cached) [plan+ 5 Мбит/с · потолок] Вы",
			bar:   Bar{Mode: "divider"},
			check: func(t *testing.T, v *View) {
				b := v.Plan.Download.Box
				if nb(b.Sub) != "Файл уже у нас целиком. "+eta(t) {
					t.Errorf("sub %q", nb(b.Sub))
				}
				if b.CTA.Label != "Скачать в 10 раз быстрее" {
					t.Errorf("cached: the cap is the only brake, %q", b.CTA.Label)
				}
			}},
		{design: "checking", in: anonFree(Torrent{State: "caching", Progress: 43, Seeders: 14, SwarmKnown: true, Checking: true, Pieces: true}, zero), key: KeyChecking,
			badge: "cyan dots Проверяем активность…",
			bar:   Bar{Mode: "pieces", Tone: "flow"}},
		{design: "paused", in: anonFree(paused, zero), key: KeyPaused,
			badge: "warn pause Кэширование на паузе 43% (14 сидов)",
			bar:   Bar{Mode: "pieces", Tone: "flow"},
			hint:  "Сейчас это никто не скачивает — кэширование продолжится, как только кто-нибудь начнёт смотреть."},
		{design: "noseed", in: anonFree(Torrent{State: "caching", Progress: 43, SwarmKnown: true, NoSeeders: true, Pieces: true}, zero), key: KeyNoSeed,
			badge: "err noseed Нет сидов · 43%",
			bar:   Bar{Mode: "pieces", Tone: "flow"},
			hint:  "Сейчас этот торрент никто не раздаёт; кэширование продолжится, как только появится сид."},
		{design: "missing_idle", in: anonFree(holes("caching", 43), zero), key: KeyMissingIdle,
			badge: "warn warn Нет нужных кусков · 43% (12 пиров, 0 сидов)",
			bar:   Bar{Mode: "pieces", Tone: "flow"},
			hint:  "12 пиров на связи, но у всех неполные копии: в рое есть 73% раздачи, остальное появится только с полным сидом.",
			vault: true},
		{design: "idle_torrent", in: anonFree(Torrent{State: "idle", Seeders: 14, SwarmKnown: true}, zero), key: KeyIdleTorrent,
			badge: "muted idle Ожидает (14 сидов)",
			bar:   Bar{Mode: "divider"}},
		{design: "cached", in: anonFree(Torrent{State: "cached", Progress: 100}, zero), key: KeyCached,
			badge: "ok check В кэше",
			bar:   Bar{Mode: "divider"}},
		{design: "status_unknown", in: anonFree(Torrent{State: "unknown"}, zero), key: KeyUnknown,
			badge: "muted unknown Статус недоступен",
			bar:   Bar{Mode: "divider"},
			hint:  "Не удалось получить статус торрента — о самой раздаче это ничего не говорит."},
		{design: "caching_idle", in: anonFree(caching(43, 14, 0), zero), key: KeyCachingIdle,
			badge: "cyan down+ Кэширование 43% (14 сидов)",
			bar:   Bar{Mode: "pieces", Tone: "flow"}},
		{design: "vaulting", in: anonFree(Torrent{State: "vaulting", Progress: 64, Seeders: 9, SwarmKnown: true, RateBps: mbpsBytes(22), Pieces: true}, flowing(12)), key: KeyVaulting,
			chain: "Рой 9 сидов [vault+ 22 Мбит/с] Vault 64% (vault) [flow+ 12 Мбит/с] Вы",
			bar:   Bar{Mode: "pieces", Tone: "vault"},
			hint:  "Раздача сохраняется в Vault — потом будет доступна и без сидов."},
		{design: "vaulting_only", in: anonFree(Torrent{State: "vaulting", Progress: 64, Seeders: 9, SwarmKnown: true, RateBps: mbpsBytes(22), Pieces: true}, zero), key: KeyVaultingOnly,
			chain: "Рой 9 сидов [vault+ 22 Мбит/с] Vault 64% (vault)",
			bar:   Bar{Mode: "pieces", Tone: "vault"},
			hint:  "Раздача сохраняется в Vault — потом будет доступна и без сидов."},
		{design: "vaulted", in: anonFree(Torrent{State: "vaulted"}, flowing(24)), key: KeyVaulted,
			chain: "Vault хранится (vault) [flow+ 24 Мбит/с] Вы",
			bar:   Bar{Mode: "divider"}},
		{design: "vaulted_tier", in: anonFree(Torrent{State: "vaulted"}, atCap), key: KeyVaultedTier,
			chain: "Vault хранится (vault) [plan+ 5 Мбит/с · потолок] Вы",
			bar:   Bar{Mode: "divider"},
			check: func(t *testing.T, v *View) {
				b := v.Plan.Download.Box
				if nb(b.Sub) != "Отдаём из Vault без сидов. "+eta(t) || b.CTA.Label != "Скачать в 10 раз быстрее" {
					t.Errorf("box %q / %q", nb(b.Sub), b.CTA.Label)
				}
			}},
		{design: "vaulted_idle", in: anonFree(Torrent{State: "vaulted"}, zero), key: KeyVaultedIdle,
			badge: "vault vault Хранится в Vault",
			bar:   Bar{Mode: "divider"}},
		// The bar is what the cache holds, in Vault's purple (as approved).
		{design: "vault_waiting", in: anonFree(Torrent{State: "vault_waiting", SwarmKnown: true, Pieces: true}, zero), key: KeyVaultWait,
			badge: "vault clock+ Ждём сидов",
			bar:   Bar{Mode: "pieces", Tone: "vault"},
			hint:  "Vault пока нечего скачивать — сидов онлайн нет. Он продолжает проверять и вернёт очки, если сиды не появятся."},
		{design: "vault_missing", in: anonFree(vaultMissing, zero), key: KeyVaultMissing,
			badge: "vault clock+ Ждём недостающие куски · 58%",
			bar:   Bar{Mode: "pieces", Tone: "vault"},
			hint:  "Vault ждёт недостающие куски: у 12 пиров на связи есть только 73% раздачи. Он продолжает проверять и вернёт очки, если куски не появятся."},
		{design: "vault_failed", in: anonFree(Torrent{State: "vault_failed", Progress: 37, Seeders: 3, SwarmKnown: true, Pieces: true}, zero), key: KeyVaultFailed,
			badge: "warn warn Перенос не удался, повторяем 37%",
			bar:   Bar{Mode: "pieces", Tone: "vault"},
			hint:  "Последняя попытка сохранить раздачу в Vault не прошла. Vault продолжает пробовать; ничего не потеряно."},
		{design: "vaulting_idle", in: anonFree(Torrent{State: "vaulting", Progress: 64, Seeders: 9, SwarmKnown: true, Pieces: true}, zero), key: KeyVaultingIdle,
			badge: "vault up+ Сохраняется 64% (9 сидов)",
			bar:   Bar{Mode: "pieces", Tone: "vault"},
			hint:  "Раздача сохраняется в Vault — потом будет доступна и без сидов."},
		// A link's (Torrent.Link), added after the approval.
		{design: "source_caching", in: anonFree(linkBar(linkT("caching", 43, 26, "ok")), flowing(9)), key: KeySourceCaching,
			chain: "Источник [flow+ 26 Мбит/с] Кэш 43% [flow+ 9 Мбит/с] Вы", bar: Bar{Mode: "pieces", Tone: "flow"}},
		{design: "source_cached", in: anonFree(linkBar(linkT("caching", 43, 0, "ok")), zero), key: KeySourceCached,
			badge: "muted down В кэше 43%", bar: Bar{Mode: "pieces", Tone: "flow"}},
		{design: "source_unavailable", in: anonFree(linkBar(linkT("caching", 43, 0, "unreachable")), zero), key: KeySourceUnavailable,
			badge: "err warn Источник недоступен · сайт не отвечает", bar: Bar{Mode: "pieces", Tone: "flow"}, hint: "Сайт не ответил."},
		// The whole file kept, its pieces known: a torrent's «В кэше» and its
		// divider (owner, 2026-12-13).
		{design: "link_cached", in: anonFree(linkBar(linkT("cached", 100, 0, "ok")), zero), key: KeyCached,
			badge: "ok check В кэше", bar: Bar{Mode: "divider"}},
		// Nothing moves, nothing kept: a torrent's "Idle", seen (owner,
		// 2026-12-13), with no swarm in brackets.
		{design: "link_idle", in: anonFree(linkT("idle", 0, 0, "ok"), zero), key: KeyIdleTorrent,
			badge: "muted idle Ожидает", bar: Bar{Mode: "divider"}},
		// A link's copy in Vault (url-import Э3), added after the approval.
		{design: "link_copying", in: anonFree(linkT("vaulting", 40, 0, "ok"), zero), key: KeyLinkCopying,
			badge: "vault up+ Сохраняем копию в Vault", bar: Bar{Mode: "divider"}},
		{design: "link_copied", in: anonFree(func() Torrent { tr := linkT("vaulted", 0, 0, "gone"); tr.VaultedOn = "2026-12-20"; return tr }(), zero), key: KeyLinkCopied,
			// The words are the pill's "i" now, not a line under the bar
			// (owner, 2026-12-14).
			badge: "vault vault Копия в Vault от 2026-12-20", bar: Bar{Mode: "divider"},
			info: "Файл открывается из копии, даже если источник его изменит или удалит."},
		{design: "link_copy_failed", in: anonFree(linkT("vault_failed", 37, 0, "ok"), zero), key: KeyLinkCopyFailed,
			badge: "warn warn Перенос не удался, повторяем", bar: Bar{Mode: "divider"},
			hint: "Копию сделать не удалось: источник не отдал файл. Vault повторит попытку."},
	}
	seen := map[string]bool{}
	for _, c := range cases {
		t.Run(c.design, func(t *testing.T) {
			seen[c.design] = true
			v := Build(c.in)
			if v.Key != c.key {
				t.Fatalf("key %q, want %q", v.Key, c.key)
			}
			if (c.chain != "") == (c.badge != "") {
				t.Fatal("a row is either the chain or the badge")
			}
			switch {
			case c.chain != "":
				if v.Mode != ModeChain || !v.Sticky {
					t.Errorf("mode %q sticky %v, want the chain", v.Mode, v.Sticky)
				}
				if got := chain(v); got != c.chain {
					t.Errorf("chain\n got %s\nwant %s", got, c.chain)
				}
			default:
				if v.Mode != ModeBadge || v.Sticky {
					t.Errorf("mode %q sticky %v, want the badge", v.Mode, v.Sticky)
				}
				if got := badge(v); got != c.badge {
					t.Errorf("badge\n got %s\nwant %s", got, c.badge)
				}
			}
			if v.Bar != c.bar {
				t.Errorf("bar %+v, want %+v", v.Bar, c.bar)
			}
			if nb(v.Hint) != c.hint {
				t.Errorf("hint %q, want %q", nb(v.Hint), c.hint)
			}
			if nb(v.Badge.Info) != c.info {
				t.Errorf("info %q, want %q", nb(v.Badge.Info), c.info)
			}
			if v.Vault != c.vault {
				t.Errorf("vault %v, want %v", v.Vault, c.vault)
			}
			if isTierKey(c.key) != (v.Plan != nil) {
				t.Errorf("plan %+v for key %s", v.Plan, c.key)
			}
			if v.Plan != nil && v.Hint != "" {
				t.Error("a hint next to the plan box")
			}
			// The source node is on every chain, and the chain row's height
			// with it: the badge takes the same row (partials/resource/
			// status.html), so switching between them never moves the card.
			if !v.Nodes[1].Show {
				t.Error("the source node is off the chain")
			}
			if c.check != nil {
				c.check(t, v)
			}
		})
	}
	// The design's own list: a row added there without one here fails.
	for _, k := range designKeys(t, "../../docs/transfer_status.html") {
		if !seen[k] {
			t.Errorf("docs/transfer_status.html has state %q, not covered here", k)
		}
	}
}

// Every state Build can say has a row in the design, and the page's own
// refinements of the tier state too: a state the code emits without a
// picture has nothing to be checked against. (The other direction is the
// table above.)
func TestDesignHasEveryState(t *testing.T) {
	have := map[string]bool{}
	for _, k := range designKeys(t, "../../docs/transfer_status.html") {
		have[k] = true
	}
	for _, k := range []string{KeyActive, KeyChecking, KeySwarm, KeyStalled, KeyMissing, KeyCachingOnly, KeyCachingIdle,
		KeyCachedFlow, KeyCachedTier, KeyCached, KeyPaused, KeyNoSeed, KeyMissingIdle, KeyIdleTorrent, KeyUnknown,
		KeyVaulting, KeyVaultingOnly, KeyVaultingIdle, KeyVaulted, KeyVaultedTier, KeyVaultedIdle, KeyVaultWait,
		KeyVaultMissing, KeyVaultFailed, KeySourceCaching, KeySourceCached, KeySourceUnavailable,
		KeyLinkCopying, KeyLinkCopied, KeyLinkCopyFailed,
		// KeyTier is never shown as it is: the page refines it.
		"tier_dl", "stream_ok", "stream_stall", "stream_over"} {
		if !have[k] {
			t.Errorf("state %q has no row in docs/transfer_status.html", k)
		}
	}
}

// The design the owner approved is kept as it was, frozen (approved
// 2026-09-24, revised 2026-09-25: the chain only while something moves and
// only its participants, the old badge otherwise): the living page may add
// rows, never lose one of the approved.
func TestDesignKeepsTheApprovedStates(t *testing.T) {
	approved := designKeys(t, "../../docs/transfer_status.approved.html")
	living := map[string]bool{}
	for _, k := range designKeys(t, "../../docs/transfer_status.html") {
		living[k] = true
	}
	if len(approved) != 25 {
		t.Errorf("%d states in the approved design, it has 25", len(approved))
	}
	for _, k := range approved {
		if !living[k] {
			t.Errorf("approved state %q is gone from docs/transfer_status.html", k)
		}
	}
}

// The chain draws only who takes part: the swarm while it sends (or while
// the viewer waits for it), the viewer while bytes go to them (or while
// they wait). The source is always on it.
func TestBuild_OnlyParticipants(t *testing.T) {
	cases := []struct {
		name  string
		tr    Torrent
		v     Viewer
		key   string
		chain string
	}{
		{"the swarm moves, nothing goes to the viewer: no «you»", caching(43, 14, 38), zero, KeyCachingOnly,
			"Рой 14 сидов [flow+ 38 Мбит/с] Кэш раздачи 43%"},
		{"the swarm moves, the viewer unknown: no «you»", caching(43, 14, 38), Viewer{}, KeyCachingOnly,
			"Рой 14 сидов [flow+ 38 Мбит/с] Кэш раздачи 43%"},
		{"from the cache: no swarm", Torrent{State: "cached", Seeders: 14, SwarmKnown: true}, flowing(24), KeyCachedFlow,
			"Кэш раздачи (cached) [flow+ 24 Мбит/с] Вы"},
		{"a paused swarm, the viewer reads an incomplete cache: the route stays", Torrent{State: "caching", Progress: 43, Paused: true, Seeders: 14, SwarmKnown: true}, flowing(4), KeyActive,
			"Рой 14 сидов [pause пауза] Кэш раздачи 43% [flow+ 4 Мбит/с] Вы"},
		{"from Vault at the cap: no swarm", Torrent{State: "vaulted", Seeders: 3, SwarmKnown: true}, atCap, KeyVaultedTier,
			"Vault хранится (vault) [plan+ 5 Мбит/с · потолок] Вы"},
		{"the viewer waits on a still swarm: the swarm is on the chain", caching(43, 14, 0), stalled, KeyStalled,
			"Рой 14 сидов [flow — Мбит/с] Кэш раздачи 43% [swarm 0 Мбит/с · ждём данные] Вы"},
		{"a stall on cached content: nothing to blame on a swarm", Torrent{State: "cached"}, stalled, KeyCachedFlow,
			"Кэш раздачи (cached) [off 0 Мбит/с · ждём данные] Вы"},
		{"the swarm into Vault, the viewer idle: the Vault node", Torrent{State: "vaulting", Progress: 64, Seeders: 9, SwarmKnown: true, RateBps: mbpsBytes(22)}, zero, KeyVaultingOnly,
			"Рой 9 сидов [vault+ 22 Мбит/с] Vault 64% (vault)"},
		{"Vault waits, the cache serves the viewer: no Vault as the source", Torrent{State: "vault_waiting", SwarmKnown: true, CacheProgress: 43}, flowing(3), KeyVaultWait,
			"Кэш раздачи 43% [flow+ 3 Мбит/с] Вы"},
		{"Vault retries, the cache serves the viewer", Torrent{State: "vault_failed", Progress: 30, Seeders: 2, SwarmKnown: true, CacheProgress: 61}, flowing(3), KeyVaultFailed,
			"Кэш раздачи 61% [flow+ 3 Мбит/с] Вы"},
		{"nothing cached, the viewer waits on pieces nobody has: the swarm is why", func() Torrent { t := holes("idle", 0); t.ReaderMissing = 2; return t }(), stalled, KeyMissing,
			"Рой 12 пиров · 0 сидов [swarm 0 Мбит/с · нет нужных кусков] Кэш раздачи 0% [swarm 0 Мбит/с · ждём данные] Вы"},
		{"nothing cached, the viewer waits on the first piece: the swarm is why", Torrent{State: "idle", Seeders: 14, SwarmKnown: true}, stalled, KeyStalled,
			"Рой 14 сидов [flow — Мбит/с] Кэш раздачи [swarm 0 Мбит/с · ждём данные] Вы"},
		// Their request has just opened: they are there, and no word next
		// to the cache says anyone is "waiting" for a viewer.
		{"nothing cached, the viewer's request just opened", Torrent{State: "idle", Seeders: 14, SwarmKnown: true}, Viewer{Known: true, Present: true, CapMbps: 5}, KeyIdleTorrent,
			"Кэш раздачи [off — Мбит/с] Вы"},
		{"nothing cached, no stats, the viewer's request open", Torrent{State: "idle"}, Viewer{Known: true, Present: true, CapMbps: 5}, KeyIdleTorrent,
			"Кэш раздачи [off — Мбит/с] Вы"},
	}
	for _, c := range cases {
		v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: c.tr, Viewer: c.v, ClaimCapMbps: 5, Offers: liveOffers()})
		if v.Key != c.key || v.Mode != ModeChain || chain(v) != c.chain {
			t.Errorf("%s:\n got %s %s %s\nwant %s chain %s", c.name, v.Key, v.Mode, chain(v), c.key, c.chain)
		}
		// The details say what the chain says: no row for who is not on it.
		if v.Details.Rows[0].Show != v.Nodes[0].Show || v.Details.Rows[2].Show != v.Nodes[2].Show {
			t.Errorf("%s: details rows %+v", c.name, v.Details.Rows)
		}
	}
}

// Nothing verified yet and the viewer's request waits: a cold start on a
// slow swarm (the first 8 MiB piece at 1.2 Mbps is ~53 s). Nothing is
// cached that could keep them waiting, so the wait is the swarm's, said as
// one piece in -- the swarm on the chain, and the hint.
func TestBuild_IdleWaitIsTheSwarms(t *testing.T) {
	v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: Torrent{State: "idle", Seeders: 14, SwarmKnown: true}, Viewer: stalled, ClaimCapMbps: 5})
	if v.Key != KeyStalled || v.Mode != ModeChain || chain(v) != "Рой 14 сидов [flow — Мбит/с] Кэш раздачи [swarm 0 Мбит/с · ждём данные] Вы" ||
		nb(v.Hint) != "Ждём от раздающих нужный кусок файла." || !v.Details.Rows[0].Show {
		t.Errorf("%s %s %s %q", v.Key, v.Mode, chain(v), nb(v.Hint))
	}
}

// No data from the proxy: the viewer's segment and node are not drawn at
// all -- and a known zero is not either: nothing goes to them, so they are
// not on the chain (the dimmed «you» and "—" of 2026-09-24 are gone).
func TestBuild_ViewerOnlyWhileBytesGoOrTheyWait(t *testing.T) {
	for _, v := range []Viewer{{}, zero} {
		for _, tr := range []Torrent{caching(43, 14, 38), {State: "cached"}, {State: "vaulted"}, {State: "unknown"}} {
			b := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: v, Offers: liveOffers(), ClaimCapMbps: 5})
			if b.Nodes[2].Show || b.Segs[1].Show || b.Details.Rows[2].Show {
				t.Errorf("%s %+v: viewer drawn: %s", tr.State, v, chain(b))
			}
			if b.Plan != nil {
				t.Errorf("%s: a plan without bytes at the cap", tr.State)
			}
		}
	}
	for _, v := range []Viewer{flowing(3), atCap, stalled} {
		if b := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: Torrent{State: "cached"}, Viewer: v, ClaimCapMbps: 5}); !b.Nodes[2].Show || !b.Segs[1].Show || b.Mode != ModeChain {
			t.Errorf("%+v: the viewer is off the chain: %s", v, chain(b))
		}
	}
}

// Nothing moves: the badge, whatever the state -- and the chain the moment
// anything moves again.
func TestBuild_ModeFollowsMovement(t *testing.T) {
	cases := []struct {
		name string
		tr   Torrent
		v    Viewer
		mode string
	}{
		{"cached, nobody downloads", Torrent{State: "cached"}, zero, ModeBadge},
		{"cached, no reading", Torrent{State: "cached"}, Viewer{}, ModeBadge},
		{"cached, bytes to the viewer", Torrent{State: "cached"}, flowing(0.1), ModeChain},
		{"idle torrent", Torrent{State: "idle", Seeders: 2, SwarmKnown: true}, zero, ModeBadge},
		{"the page before its first status", Torrent{State: "idle", Pending: true}, Viewer{}, ModeBadge},
		{"a swarm below any label (0.04 Mbps)", caching(43, 14, 0.04), zero, ModeBadge},
		{"a swarm at 0.1 Mbps", caching(43, 14, 0.1), zero, ModeChain},
		{"vault failed, the viewer receives", Torrent{State: "vault_failed"}, flowing(2), ModeChain},
		{"no seeders, the viewer waits", Torrent{State: "caching", NoSeeders: true, SwarmKnown: true}, stalled, ModeChain},
	}
	for _, c := range cases {
		v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: c.tr, Viewer: c.v, ClaimCapMbps: 5})
		if v.Mode != c.mode || v.Sticky != (c.mode == ModeChain) {
			t.Errorf("%s: mode %q sticky %v, want %q (%s)", c.name, v.Mode, v.Sticky, c.mode, v.Key)
		}
	}
}

// Pieces arrive in bursts: a swarm that just stopped stays on the chain
// through the hold (Input.HeldBps, from Hold) drawn as it last moved -- its
// last speed, its sweep, the key that went with it -- never with a badge
// key's pause, dash or hint (the look the owner rejected for «you»), and the
// badge takes over only once the hold is over.
func TestBuild_HeldSwarmIsDrawnAsItLastMoved(t *testing.T) {
	paused := Torrent{State: "caching", Progress: 43, Seeders: 14, SwarmKnown: true, Paused: true, Pieces: true}
	still := caching(43, 14, 0)
	fewStill := caching(8, 2, 0)
	cases := []struct {
		name  string
		tr    Torrent
		v     Viewer
		held  float64 // Mbps
		key   string
		chain string
		hint  string
	}{
		{"paused within the hold", paused, zero, 38, KeyCachingOnly, "Рой 14 сидов [flow+ 38 Мбит/с] Кэш раздачи 43%", ""},
		{"a gap between pieces", still, zero, 38, KeyCachingOnly, "Рой 14 сидов [flow+ 38 Мбит/с] Кэш раздачи 43%", ""},
		{"a gap, bytes to the viewer", still, flowing(2), 38, KeyActive, "Рой 14 сидов [flow+ 38 Мбит/с] Кэш раздачи 43% [flow+ 2 Мбит/с] Вы", ""},
		{"a gap in a few slow seeders", fewStill, flowing(1.2), 1.2, KeySwarm, "Рой 2 сида [swarm+ 1,2 Мбит/с · мало сидов] Кэш раздачи 8% [flow+ 1,2 Мбит/с] Вы",
			"Скорость ограничивают раздающие — их сейчас 2."},
		{"pieces nobody has, within the hold", holes("caching", 43), zero, 2, KeyCachingOnly, "Рой 12 пиров [flow+ 2 Мбит/с] Кэш раздачи 43%", ""},
		{"no seeders called within the hold", Torrent{State: "caching", Progress: 43, SwarmKnown: true, NoSeeders: true, Pieces: true}, zero, 5, KeyCachingOnly,
			"Рой 0 сидов [flow+ 5 Мбит/с] Кэш раздачи 43%", ""},
		{"into Vault, within the hold", Torrent{State: "vaulting", Progress: 64, Seeders: 9, SwarmKnown: true}, zero, 22, KeyVaultingOnly,
			"Рой 9 сидов [vault+ 22 Мбит/с] Vault 64% (vault)", "Раздача сохраняется в Vault — потом будет доступна и без сидов."},
	}
	for _, c := range cases {
		v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: c.tr, Viewer: c.v, ClaimCapMbps: 5, HeldBps: mbpsBytes(c.held)})
		if v.Key != c.key || v.Mode != ModeChain || !v.Sticky || chain(v) != c.chain || nb(v.Hint) != c.hint {
			t.Errorf("%s:\n got %s %s %s %q\nwant %s chain %s %q", c.name, v.Key, v.Mode, chain(v), nb(v.Hint), c.key, c.chain, c.hint)
		}
		if s := chain(v); strings.Contains(s, "—") || strings.Contains(s, "пауза") || strings.Contains(s, "pause") {
			t.Errorf("%s: a still look on the held chain: %s", c.name, s)
		}
	}
	// The hold over: the badge, and the state's own story.
	if v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: paused, Viewer: zero}); v.Key != KeyPaused || v.Mode != ModeBadge || v.Hint == "" {
		t.Errorf("paused, the hold over: %s %s %q", v.Key, v.Mode, v.Hint)
	}
	if v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: holes("caching", 43), Viewer: zero}); v.Key != KeyMissingIdle || v.Mode != ModeBadge || !v.Vault {
		t.Errorf("missing, the hold over: %s %s", v.Key, v.Mode)
	}
	// Moving now: its own rate, whatever the hold remembers.
	if v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: caching(43, 14, 12), Viewer: zero, HeldBps: mbpsBytes(38)}); chain(v) != "Рой 14 сидов [flow+ 12 Мбит/с] Кэш раздачи 43%" {
		t.Errorf("moving, a stale hold: %s", chain(v))
	}
	// Held or not, the swarm is on the chain only where it sends anything:
	// a torrent that is cached now has none.
	if v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: Torrent{State: "cached"}, Viewer: zero, HeldBps: mbpsBytes(38)}); v.Mode != ModeBadge || v.Nodes[0].Show {
		t.Errorf("cached, held: %s %s", v.Mode, chain(v))
	}
}

// The availability counts only once the seeder knows it, only with peers
// around and no seeder among them -- anything else is another story.
func TestBuild_MissingNeedsAKnownSwarmWithoutASeeder(t *testing.T) {
	cases := []struct {
		name string
		tr   func(Torrent) Torrent
		v    Viewer
		key  string
	}{
		{"the case itself", func(t Torrent) Torrent { return t }, zero, KeyMissingIdle},
		{"the case, the viewer waiting on it", func(t Torrent) Torrent { t.ReaderMissing = 2; return t }, stalled, KeyMissing},
		{"not known yet: a lower bound", func(t Torrent) Torrent { t.AvailabilityKnown = false; return t }, zero, KeyCachingIdle},
		{"not known, the viewer waiting", func(t Torrent) Torrent { t.AvailabilityKnown = false; t.ReaderMissing = 2; return t }, stalled, KeyStalled},
		{"a seeder is there", func(t Torrent) Torrent { t.Seeders = 1; return t }, zero, KeyCachingIdle},
		{"nobody is there", func(t Torrent) Torrent { t.Peers = 0; return t }, zero, KeyCachingIdle},
		{"only wanted pieces missing", func(t Torrent) Torrent { t.Missing = false; return t }, zero, KeyMissingIdle},
		{"only unwanted pieces missing", func(t Torrent) Torrent { t.WantedMissing = 0; return t }, zero, KeyMissingIdle},
		{"nothing missing", func(t Torrent) Torrent { t.Missing, t.WantedMissing = false, 0; return t }, zero, KeyCachingIdle},
		{"the viewer waits, but not on a missing piece", func(t Torrent) Torrent { return t }, stalled, KeyStalled},
		{"the swarm moves: something comes", func(t Torrent) Torrent { t.RateBps = mbpsBytes(2); return t }, zero, KeyCachingOnly},
		{"paused, and pieces nobody has: the missing ones are the story", func(t Torrent) Torrent { t.Paused = true; return t }, zero, KeyMissingIdle},
	}
	for _, c := range cases {
		v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: c.tr(holes("caching", 43)), Viewer: c.v, ClaimCapMbps: 5})
		if v.Key != c.key {
			t.Errorf("%s: %s, want %s", c.name, v.Key, c.key)
		}
		if v.Vault != (c.key == KeyMissing || c.key == KeyMissingIdle) {
			t.Errorf("%s: vault %v", c.name, v.Vault)
		}
	}
	// Vault's transfer: the same condition, its own words.
	if k := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: func() Torrent { t := holes("vaulting", 58); t.AvailabilityKnown = false; return t }(), Viewer: zero}).Key; k != KeyVaultingIdle {
		t.Errorf("vault, not known: %s", k)
	}
}

// Before a single piece is cached the swarm's holes are the story too: the
// head of a file nobody connected has keeps a torrent at 0% for good, and a
// viewer waiting on it was told "Waiting" with no reason and no way out.
func TestBuild_MissingBeforeAnythingIsCached(t *testing.T) {
	idle := holes("idle", 0)
	waiting := idle
	waiting.ReaderMissing = 3
	v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: waiting, Viewer: stalled, ClaimCapMbps: 5})
	if v.Key != KeyMissing || v.Mode != ModeChain || !v.Vault || !v.Nodes[0].Show || v.Bar != (Bar{Mode: "pieces", Tone: "flow"}) {
		t.Errorf("waiting: %s %s %s vault %v bar %+v", v.Key, v.Mode, chain(v), v.Vault, v.Bar)
	}
	v = Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: idle, Viewer: zero, ClaimCapMbps: 5})
	if v.Key != KeyMissingIdle || v.Mode != ModeBadge || !v.Vault || badge(v) != "warn warn Нет нужных кусков · 0% (12 пиров, 0 сидов)" || v.Bar != (Bar{Mode: "pieces", Tone: "flow"}) {
		t.Errorf("nobody waiting: %s %s %q vault %v bar %+v", v.Key, v.Mode, badge(v), v.Vault, v.Bar)
	}
	// Not known, or a seeder there: the old "Waiting (N)".
	for _, tr := range []Torrent{
		func() Torrent { t := idle; t.AvailabilityKnown = false; return t }(),
		func() Torrent { t := idle; t.Seeders = 1; return t }(),
	} {
		if v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: zero}); v.Key != KeyIdleTorrent || v.Vault {
			t.Errorf("%+v: %s", tr, v.Key)
		}
	}
	// Without holes to hatch, an idle torrent draws no bar.
	if v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: Torrent{State: "idle", Seeders: 14, SwarmKnown: true, Pieces: true}, Viewer: zero}); v.Bar != (Bar{Mode: "divider"}) {
		t.Errorf("idle, no holes: bar %+v", v.Bar)
	}
}

// The first seconds of a status stream: nothing of the swarm arrived yet,
// and a swarm that is downloading has not had the time to show it. The
// pieces nobody has are not blamed then -- that read "needed pieces
// missing" and offered Vault for the second or two before the first piece
// of every such page load.
func TestBuild_MissingNotBlamedWhileSettling(t *testing.T) {
	for _, c := range []struct {
		tr   Torrent
		want string
	}{
		{holes("caching", 43), KeyCachingIdle},
		{holes("vaulting", 58), KeyVaultingIdle},
		{holes("idle", 0), KeyIdleTorrent},
	} {
		c.tr.Settling = true
		v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: c.tr, Viewer: zero})
		if v.Key != c.want || v.Vault {
			t.Errorf("%s settling: %s vault %v, want %s", c.tr.State, v.Key, v.Vault, c.want)
		}
		c.tr.Settling = false
		if v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: c.tr, Viewer: zero}); !isMissing(v.Key) {
			t.Errorf("%s settled: %s", c.tr.State, v.Key)
		}
	}
	// A viewer who already waits on a missing piece is told at once.
	tr := holes("caching", 43)
	tr.Settling, tr.ReaderMissing = true, 2
	if v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: stalled}); v.Key != KeyMissing {
		t.Errorf("settling, the viewer waiting on it: %s", v.Key)
	}
}

// Russian's "one" is 1, 21, 31, 101…: the hint for one peer must read right
// for 21 of them -- no "у него", no "его копия".
func TestBuild_MissingHintPluralsReadForTwentyOne(t *testing.T) {
	for _, n := range []int{1, 21, 31, 101, 2, 5, 11} {
		for _, c := range []struct {
			tr Torrent
			v  Viewer
		}{
			{func() Torrent { t := holes("caching", 43); t.Peers, t.ReaderMissing = n, 2; return t }(), stalled},
			{func() Torrent { t := holes("caching", 43); t.Peers = n; return t }(), zero},
		} {
			h := nb(Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: c.tr, Viewer: c.v}).Hint)
			// Every copy is incomplete: "nobody has", "everyone has only".
			if !strings.HasPrefix(h, fmt.Sprintf("%d пир", n)) || strings.Contains(h, "у него") || strings.Contains(h, "его копия") ||
				!(strings.Contains(h, "ни у кого") || strings.Contains(h, "у всех")) {
				t.Errorf("%d peers: %q", n, h)
			}
		}
	}
}

// No seeder and slow peers: the swarm is why, as with a few seeders, and the
// words say who sends -- not "the seeders limit the speed, there are 0 right
// now", nor "few seeders" next to "6 peers".
func TestBuild_NoSeederSwarmSaysThePeers(t *testing.T) {
	v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: leechers(8, 6, 1.2), Viewer: flowing(1.2), ClaimCapMbps: 5})
	if v.Key != KeySwarm || chain(v) != "Рой 6 пиров [swarm+ 1,2 Мбит/с · без сидов] Кэш раздачи 8% [flow+ 1,2 Мбит/с] Вы" {
		t.Errorf("%s %s", v.Key, chain(v))
	}
	if v.Hint != "Раздающих с полной копией сейчас нет — куски идут от 6 пиров на связи, и скорость ограничена роем." {
		t.Errorf("hint %q", v.Hint)
	}
	if b := badge(v); b != "cyan down+ Кэширование 8% (6 пиров)" {
		t.Errorf("badge %q", b)
	}
	if r := v.Details.Rows[0]; r.Sub != "" {
		t.Errorf("the details' swarm row counts seeders: %+v", r)
	}
	// Faster than the cap: not the swarm's doing.
	if k := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: leechers(8, 6, 12), Viewer: flowing(4), ClaimCapMbps: 5}).Key; k != KeyActive {
		t.Errorf("fast peers: %s", k)
	}
	// No cap (an unlimited plan): nothing to call the peers slow against,
	// as before the owner's rule -- not "the swarm limits the speed".
	if k := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: leechers(8, 400, 200), Viewer: Viewer{Known: true, Present: true, Mbps: 80}}).Key; k != KeyActive {
		t.Errorf("no cap, fast peers: %s", k)
	}
	for n, want := range map[int]string{1: "от 1 пира", 21: "от 21 пира", 2: "от 2 пиров", 5: "от 5 пиров", 11: "от 11 пиров", 22: "от 22 пиров"} {
		h := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: leechers(8, n, 1.2), Viewer: flowing(1.2), ClaimCapMbps: 5}).Hint
		if !strings.Contains(h, want+" на связи") {
			t.Errorf("%d peers: %q", n, h)
		}
	}
	for _, lang := range i18n.SupportedLangs {
		v := Build(Input{Lang: lang, Loc: loc(lang), Torrent: leechers(8, 6, 1.2), Viewer: flowing(1.2), ClaimCapMbps: 5})
		if v.Key != KeySwarm || !strings.Contains(v.Hint, "6") || strings.Contains(v.Hint, "0") {
			t.Errorf("%s: %s %q", lang, v.Key, v.Hint)
		}
		few := Build(Input{Lang: lang, Loc: loc(lang), Torrent: caching(8, 2, 1.2), Viewer: flowing(1.2), ClaimCapMbps: 5})
		if v.Segs[0].Note == few.Segs[0].Note || v.Hint == few.Hint {
			t.Errorf("%s: no seeder reads as a few: %q %q", lang, v.Segs[0].Note, v.Hint)
		}
	}
	// "a prędkość ogranicza rój", "a rychlost omezuje roj": the plain word
	// order reads "the speed limits the swarm" -- the swarm is the agent.
	for lang, end := range map[string]string{"pl": ", a to rój ogranicza prędkość.", "cs": " a rychlost je omezena rojem."} {
		if h := Build(Input{Lang: lang, Loc: loc(lang), Torrent: leechers(8, 6, 1.2), Viewer: flowing(1.2), ClaimCapMbps: 5}).Hint; !strings.HasSuffix(h, end) {
			t.Errorf("%s: %q", lang, h)
		}
	}
}

// "В рое есть 73% раздачи": the seeder's float32 share, never rounded up.
func TestBuild_AvailabilityPercent(t *testing.T) {
	for _, c := range []struct {
		a    float64
		want string
	}{{float64(float32(0.73)), "73%"}, {float64(float32(0.29)), "29%"}, {0.999, "99%"}, {0.5, "50%"}} {
		tr := holes("caching", 43)
		tr.Availability = c.a
		if h := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: zero}).Hint; !strings.Contains(h, "есть "+c.want+" раздачи") {
			t.Errorf("%v: %q", c.a, h)
		}
	}
}

// A share short of the whole is never "100%": from 20009 pieces a float32
// of one piece short rounds to 1.0 at two decimals, and "100%" stood next
// to "needed pieces missing".
func TestAvailPct(t *testing.T) {
	for _, c := range []struct {
		a    float64
		want int
	}{
		{float64(float32(65535.0 / 65536)), 99},
		// The first torrent where one piece short rounds to 1.0, and the
		// one before it, which reads 99 without the clamp.
		{float64(float32(20008.0 / 20009)), 99},
		{float64(float32(19984.0 / 19985)), 99},
		{1, 100},
		{float64(float32(0.29)), 29},
	} {
		if got := availPct(c.a); got != c.want {
			t.Errorf("availPct(%v) = %d, want %d", c.a, got, c.want)
		}
	}
}

// The badge is the one the page had before the chain: its colour, icon and
// words, the swarm in brackets where it had them -- the seeders, without
// "· N leechers" (owner, 2026-09-25: "(14 сидов)"), the peers without one.
func TestBuild_BadgeSwarm(t *testing.T) {
	for _, c := range []struct {
		tr   Torrent
		want string
	}{
		{Torrent{State: "idle", Seeders: 14, Leechers: 9, Peers: 23, SwarmKnown: true}, "(14 сидов)"},
		{Torrent{State: "idle", Seeders: 0, Leechers: 3, Peers: 3, SwarmKnown: true}, "(3 пира)"},
		{Torrent{State: "idle", Seeders: 14, SwarmKnown: true}, "(14 сидов)"},
		{Torrent{State: "idle", Peers: 5, SwarmKnown: true}, "(5 пиров)"},
		{Torrent{State: "idle"}, ""},
	} {
		if got := nb(Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: c.tr, Viewer: zero}).Badge.Extra); got != c.want {
			t.Errorf("%+v: %q, want %q", c.tr, got, c.want)
		}
	}
	// Answers carry no swarm: cached and vaulted play whoever is around.
	for _, st := range []string{"cached", "vaulted", "unknown", "vault_waiting"} {
		if e := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: Torrent{State: st, Seeders: 4, SwarmKnown: true}, Viewer: zero}).Badge.Extra; e != "" {
			t.Errorf("%s: %q", st, e)
		}
	}
	// A failed transfer with nothing stored says no percent.
	if l := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: Torrent{State: "vault_failed"}, Viewer: zero}).Badge.Label; l != "Перенос не удался, повторяем" {
		t.Errorf("vault failed at 0: %q", l)
	}
}

// Nothing is sold where a plan would not help, where nothing faster exists,
// or where nothing is on sale at all.
func TestBuild_NoCTA(t *testing.T) {
	base := func(tr Torrent, v Viewer) Input {
		return Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: v, ClaimCapMbps: 5, Offers: liveOffers(), SizeBytes: gb12}
	}
	// States that carry no plan at all, even with the viewer at the cap.
	for name, in := range map[string]Input{
		"pause":       base(Torrent{State: "caching", Progress: 43, Seeders: 14, SwarmKnown: true, Paused: true}, zero),
		"no seeders":  base(Torrent{State: "caching", Progress: 43, SwarmKnown: true, NoSeeders: true}, atCap),
		"few seeders": base(caching(8, 2, 1.2), flowing(1.2)),
		// Reading what is cached at the cap while the rest waits for two
		// slow seeders: "10× faster, about 3 min" would be false.
		"few seeders, the viewer at the cap": base(caching(40, 2, 1.2), atCap),
		"one seeder, the viewer at the cap":  base(caching(40, 1, 0.3), atCap),
		// The two seeders still past the swarm's hold: a swarm whose speed
		// is not known now is not a fast one.
		"few seeders standing still, the viewer at the cap": base(caching(40, 2, 0), atCap),
		// 4.96 reads "5 Mbps", and is still under the cap.
		"few seeders just under the cap, the viewer at the cap": base(caching(40, 2, 4.96), atCap),
		// No seeder and peers slower than the cap count as a few seeders
		// (owner, 2026-10-06): the rest waits for the leechers either way.
		"no seeder, slow peers, the viewer at the cap":           base(leechers(40, 6, 1.2), atCap),
		"no seeder, one slow peer, the viewer at the cap":        base(leechers(40, 1, 0.3), atCap),
		"no seeder, peers standing still, the viewer at the cap": base(leechers(40, 6, 0), atCap),
		"no seeder, slow peers, the box held":                    base(leechers(40, 6, 1.2), boxHeld),

		"stall":          base(caching(43, 14, 38), stalled),
		"missing pieces": base(func() Torrent { t := holes("caching", 43); t.ReaderMissing = 1; return t }(), stalled),
		// Pieces nobody connected has, the viewer at the cap on what is
		// here: the file cannot finish with a plan or without one, and an
		// ETA for it would be sold on a wait it cannot keep.
		"missing pieces, the viewer at the cap":                  base(holes("caching", 43), atCap),
		"missing pieces under the reader, the viewer at the cap": base(func() Torrent { t := holes("caching", 43); t.ReaderMissing = 1; return t }(), atCap),
		// Holes past the reader's window in the same file: the seeder does
		// not want them yet (wanted_missing 0), and the file still does not
		// finish.
		"missing pieces ahead of the reader, the viewer at the cap": base(func() Torrent { t := holes("caching", 43); t.WantedMissing = 0; return t }(), atCap),
		"vault failed": base(Torrent{State: "vault_failed", Seeders: 3, SwarmKnown: true}, atCap),
		"checking":     base(Torrent{State: "caching", Checking: true}, atCap),
	} {
		if v := Build(in); v.Plan != nil {
			t.Errorf("%s (%s): plan %+v", name, v.Key, v.Plan)
		}
	}
	// Two seeders faster than the cap: the cap is the brake, and sold.
	if v := Build(base(caching(40, 2, 12), atCap)); v.Key != KeyTier || v.Plan == nil || v.Plan.Download.Box == nil {
		t.Errorf("two fast seeders at the cap: %s %+v", v.Key, v.Plan)
	}
	// So are peers without a seeder, faster than the cap together.
	if v := Build(base(leechers(40, 6, 12), atCap)); v.Key != KeyTier || v.Plan == nil || v.Plan.Download.Box == nil {
		t.Errorf("no seeder, fast peers at the cap: %s %+v", v.Key, v.Plan)
	}
	// Nobody connected and the bytes still coming (a web seed): the
	// decision is about peers, and this one sells as before.
	if v := Build(base(caching(40, 0, 1.2), atCap)); v.Key != KeyTier || v.Plan == nil || v.Plan.Download.Box == nil {
		t.Errorf("no seeder and no peer, slow, at the cap: %s %+v", v.Key, v.Plan)
	}
	// Only the sale goes there: the viewer's link still says the cap.
	if v := Build(base(holes("caching", 43), atCap)); v.Segs[1].Tone != "plan" {
		t.Errorf("missing pieces at the cap: the viewer's link %+v", v.Segs[1])
	}
	// Plan-limited, but no box: the fact alone.
	gold := base(caching(61, 31, 380), Viewer{Known: true, Present: true, Mbps: 100, Limited: true, PlanBox: true, CapMbps: 100})
	gold.Tier, gold.SignedIn = "gold", true
	noCatalog := base(caching(61, 31, 38), atCap)
	noCatalog.Offers = nil
	slowPromo := base(caching(61, 31, 38), Viewer{Known: true, Present: true, Mbps: 50, Limited: true, PlanBox: true, CapMbps: 50})
	emptyCatalog := base(caching(61, 31, 38), atCap)
	emptyCatalog.Offers = fakeOffers{}
	for name, in := range map[string]Input{
		"top tier: nothing faster on sale": gold,
		"no offer catalog":                 noCatalog,
		"catalog without a promo plan":     emptyCatalog,
		"promo no faster than the cap":     slowPromo,
	} {
		v := Build(in)
		if v.Plan == nil {
			t.Fatalf("%s: no plan at all", name)
		}
		if v.Plan.Download.Box != nil || v.Plan.Stream.Box != nil {
			t.Errorf("%s: a box %+v / %+v", name, v.Plan.Download.Box, v.Plan.Stream.Box)
		}
		if v.Plan.Download.Hint == "" || v.Plan.Stream.Hint == "" || v.Plan.Fact == "" {
			t.Errorf("%s: the fact must still be said: %+v", name, v.Plan)
		}
	}
	if h := nb(Build(gold).Plan.Download.Hint); h != "Скорость скачивания ограничена: 100 Мбит/с" {
		t.Errorf("gold download hint %q", h)
	}
}

// The cap in two steps (owner, 2026-09-25). The fact first: the pink link,
// the cap tag, the key that says the cap is the cause and the fact line for
// a player that plays -- and nothing sold, not even the box's line, until
// the cap has held for PlanBoxAfter (Viewer.PlanBox). Then the box, which
// outlives a dip under the cap for PlanBoxHold: the link says the speed as
// it is, the box stays put. The honesty rules take a held box down at once.
func TestBuild_FactBeforeTheBox(t *testing.T) {
	build := func(tr Torrent, v Viewer) *View {
		return Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: v, ClaimCapMbps: 5, Offers: liveOffers(), SizeBytes: gb12})
	}
	cases := []struct {
		name  string
		tr    Torrent
		key   string
		chain string
	}{
		{"caching", caching(61, 31, 38), KeyTier, "Рой 31 сид [flow+ 38 Мбит/с] Кэш раздачи 61% [plan+ 5 Мбит/с · потолок] Вы"},
		{"cached", Torrent{State: "cached", Progress: 100}, KeyCachedTier, "Кэш раздачи (cached) [plan+ 5 Мбит/с · потолок] Вы"},
		{"vaulted", Torrent{State: "vaulted"}, KeyVaultedTier, "Vault хранится (vault) [plan+ 5 Мбит/с · потолок] Вы"},
	}
	for _, c := range cases {
		v := build(c.tr, capFact)
		if v.Key != c.key || chain(v) != c.chain {
			t.Errorf("%s, the fact: %s %s, want %s %s", c.name, v.Key, chain(v), c.key, c.chain)
		}
		if v.Plan == nil || v.Plan.Fact == "" || v.Plan.Cap == "" {
			t.Fatalf("%s, the fact: no fact to say %+v", c.name, v.Plan)
		}
		if v.Plan.Download != (Variant{}) || v.Plan.Stream != (Variant{}) {
			t.Errorf("%s, the fact: something sold before the box is due: %+v / %+v", c.name, v.Plan.Download, v.Plan.Stream)
		}
		if r := v.Details.Rows[2]; r.Tag == "" || r.Value != "5\u00a0Мбит/с" {
			t.Errorf("%s, the fact: the details' row %+v", c.name, r)
		}
		full := build(c.tr, atCap)
		if full.Key != c.key || chain(full) != c.chain || full.Plan.Download.Box == nil || full.Plan.Stream.Box == nil {
			t.Errorf("%s, the box: %s %s %+v", c.name, full.Key, chain(full), full.Plan)
		}
		if full.Plan.Fact != v.Plan.Fact || full.Plan.Cap != v.Plan.Cap {
			t.Errorf("%s: the fact changed with the box", c.name)
		}
	}
	// Held through a dip: the cause is still the cap, the box as it was, the
	// link and the details the speed as it is.
	v, want := build(caching(61, 31, 38), boxHeld), build(caching(61, 31, 38), atCap)
	if v.Key != KeyTier || chain(v) != "Рой 31 сид [flow+ 38 Мбит/с] Кэш раздачи 61% [flow+ 2,5 Мбит/с] Вы" {
		t.Errorf("held: %s %s", v.Key, chain(v))
	}
	if !reflect.DeepEqual(v.Plan, want.Plan) {
		t.Errorf("held: the box is not the one that was up:\n got %+v\nwant %+v", v.Plan, want.Plan)
	}
	if r := v.Details.Rows[2]; r.Tag != "" {
		t.Errorf("held: the cap tag on a link under the cap: %+v", r)
	}
	// Nothing held for a viewer who is not there, and no CTA on a stall,
	// few seeders or a Vault failure, box or not.
	for name, c := range map[string]struct {
		tr Torrent
		v  Viewer
	}{
		"the box held, the viewer waits":  {caching(43, 14, 38), Viewer{Known: true, Present: true, Stalled: true, PlanBox: true, CapMbps: 5}},
		"the box held, a stall on cached": {Torrent{State: "cached", Progress: 100}, Viewer{Known: true, Present: true, Stalled: true, PlanBox: true, CapMbps: 5}},
		"the box held, few slow seeders":  {caching(40, 2, 1.2), boxHeld},
		"the box held, Vault failed":      {Torrent{State: "vault_failed", Seeders: 3, SwarmKnown: true}, boxHeld},
		"the box held, the viewer gone":   {Torrent{State: "cached", Progress: 100}, Viewer{Known: true, PlanBox: true, CapMbps: 5}},
	} {
		if v := build(c.tr, c.v); v.Plan != nil || isTierKey(v.Key) {
			t.Errorf("%s: %s %+v", name, v.Key, v.Plan)
		}
	}
	// The page's own player keeps a held box's viewer on the chain too.
	if p := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: Torrent{State: "cached", Progress: 100}, Viewer: zero,
		LastViewer: Viewer{Known: true, Present: true, PlanBox: true, CapMbps: 5}, ClaimCapMbps: 5, Offers: liveOffers()}).Playing; p == nil || p.Key != KeyCachedTier {
		t.Errorf("the player's view of a held box: %+v", p)
	}
}

// An anonymous or free viewer has no plan to call theirs; a paying one is
// sent to compare plans, never to a trial.
func TestBuild_Wording(t *testing.T) {
	anon := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: caching(61, 31, 38), Viewer: atCap, Offers: liveOffers(), SizeBytes: gb12})
	bronze := Build(Input{Lang: "ru", Loc: loc("ru"), Tier: "bronze", SignedIn: true, Torrent: caching(61, 31, 380),
		Viewer: Viewer{Known: true, Present: true, Mbps: 20, Limited: true, PlanBox: true, CapMbps: 20}, Offers: liveOffers(), SizeBytes: gb12})
	for _, v := range []*View{anon, bronze} {
		b, _ := json.Marshal(v)
		if strings.Contains(strings.ToLower(string(b)), "ваш тариф") {
			t.Errorf("%s: says \"ваш тариф\": %s", v.Tier, b)
		}
	}
	if nb(anon.Plan.Fact) != "Без подписки — до 5 Мбит/с. Видео идёт без остановок." || anon.Auth != "anon" || anon.Tier != "free" {
		t.Errorf("anon: %q %s %s", anon.Plan.Fact, anon.Auth, anon.Tier)
	}
	if nb(bronze.Plan.Fact) != "Ваша подписка — до 20 Мбит/с. Видео идёт без остановок." || bronze.Auth != "user" {
		t.Errorf("bronze: %q %s", bronze.Plan.Fact, bronze.Auth)
	}
	want := CTA{Label: "Улучшить тариф", URL: "/ru/donate", Target: "donate"}
	if bronze.Plan.Download.Box == nil || bronze.Plan.Download.Box.CTA != want || bronze.Plan.Stream.Box.CTA != want {
		t.Errorf("bronze cta: %+v", bronze.Plan)
	}
	if bronze.Plan.Download.Box.Sub != "" {
		t.Errorf("a subscriber is not told \"with a subscription\": %q", bronze.Plan.Download.Box.Sub)
	}
	if row := bronze.Details.Rows[3]; row.Label != "Ваша подписка" || nb(row.Value) != "до 20 Мбит/с" {
		t.Errorf("bronze cap row %+v", row)
	}
	// The swarm, the missing pieces and Vault's wait say only the cause:
	// never what a subscription would or would not do.
	for _, in := range []Input{
		{Torrent: caching(8, 2, 1.2), Viewer: flowing(1.2)},
		{Torrent: leechers(8, 6, 1.2), Viewer: flowing(1.2)},
		{Torrent: func() Torrent { t := holes("caching", 43); t.ReaderMissing = 1; return t }(), Viewer: stalled},
		{Torrent: holes("caching", 43), Viewer: zero},
		{Torrent: holes("vaulting", 58), Viewer: zero},
	} {
		for _, lang := range i18n.SupportedLangs {
			in.Lang, in.Loc, in.ClaimCapMbps, in.Offers = lang, loc(lang), 5, liveOffers()
			v := Build(in)
			if h := strings.ToLower(v.Hint); v.Hint == "" || strings.Contains(h, "подписк") || strings.Contains(h, "subscri") {
				t.Errorf("%s %s: hint %q", lang, v.Key, v.Hint)
			}
		}
	}
}

// Where the button leads when the promo plan has no trial the checkout can
// start: its checkout; without that, /donate. No trial — no trial note.
func TestBuild_CTATargets(t *testing.T) {
	for _, c := range []struct {
		promo  offer.Offer
		url    string
		target string
	}{
		{offer.Offer{Tier: "silver", RateMbps: 50, URL: "https://pay.example/silver"}, "https://pay.example/silver", "checkout"},
		{offer.Offer{Tier: "silver", RateMbps: 50}, "/ru/donate", "donate"},
		{offer.Offer{Tier: "silver", RateMbps: 0, TrialDays: 7}, "/ru/trial?from=status-bar", "trial"},
	} {
		p := c.promo
		v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: caching(61, 31, 38), Viewer: atCap, Offers: fakeOffers{promo: &p}, SizeBytes: gb12})
		cta := v.Plan.Download.Box.CTA
		if cta.URL != c.url || cta.Target != c.target || (cta.Note != "") != (p.TrialDays > 0) {
			t.Errorf("%+v: %+v", c.promo, cta)
		}
	}
	// An unlimited promo plan: no multiple to quote.
	p := offer.Offer{Tier: "silver", RateMbps: 0, TrialDays: 7}
	v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: caching(61, 31, 38), Viewer: atCap, Offers: fakeOffers{promo: &p}})
	if v.Plan.Download.Box.CTA.Label != "Скачать быстрее" || v.Plan.Download.Box.Sub != "С подпиской — без ограничения скорости" {
		t.Errorf("unlimited promo: %+v", v.Plan.Download.Box)
	}
}

// Nothing is stored yet while Vault waits or retries: the source row does
// not say "a stored copy, no seeders needed" next to a hint that says the
// opposite -- and while bytes go to the viewer then, the source they come
// from is Webtor's cache, and so is the row.
func TestBuild_DetailsVaultNotStoredYet(t *testing.T) {
	for _, lang := range []string{"ru", "en"} {
		for _, c := range []struct {
			st   string
			v    Viewer
			want string
		}{
			{"vault_waiting", zero, "resource.status.details.vaultPendingSub"},
			{"vault_failed", zero, "resource.status.details.vaultPendingSub"},
			{"vault_waiting", flowing(2), "resource.status.details.webtorSub"},
			{"vault_failed", flowing(2), "resource.status.details.webtorSub"},
			{"vaulted", flowing(2), "resource.status.details.vaultSub"},
		} {
			v := Build(Input{Lang: lang, Loc: loc(lang), Torrent: Torrent{State: c.st, SwarmKnown: true, Seeders: 3}, Viewer: c.v})
			if got, w := v.Details.Rows[1].Sub, i18n.TranslateWithLocalizer(loc(lang), c.want); got != w || got == "" {
				t.Errorf("%s %s %+v: source sub %q, want %q", lang, c.st, c.v, got, w)
			}
		}
	}
}

// A transfer into Vault under way: part of it is stored, the rest still
// comes from the swarm. The Vault row says what Vault has so far -- never
// "a stored copy, no seeders needed" next to the swarm's row and a hint
// that says "later available without seeders".
func TestBuild_DetailsVaultTransferIsNotAStoredCopy(t *testing.T) {
	for _, lang := range []string{"ru", "en"} {
		for _, c := range []struct {
			tr  Torrent
			v   Viewer
			key string
		}{
			{Torrent{State: "vaulting", Progress: 64, Seeders: 9, SwarmKnown: true, RateBps: mbpsBytes(22)}, flowing(12), KeyVaulting},
			{Torrent{State: "vaulting", Progress: 64, Seeders: 9, SwarmKnown: true, RateBps: mbpsBytes(22)}, zero, KeyVaultingOnly},
			{Torrent{State: "vaulting", Progress: 64, Seeders: 9, SwarmKnown: true}, zero, KeyVaultingIdle},
			{holes("vaulting", 58), zero, KeyVaultMissing},
		} {
			v := Build(Input{Lang: lang, Loc: loc(lang), Torrent: c.tr, Viewer: c.v, ClaimCapMbps: 5})
			if v.Key != c.key {
				t.Fatalf("%s: key %s, want %s", lang, v.Key, c.key)
			}
			row, want := v.Details.Rows[1], i18n.TranslateWithLocalizer(loc(lang), "resource.status.details.vaultSavingSub")
			if row.Label != "Vault" || row.Sub != want || want == "" || row.Sub == i18n.TranslateWithLocalizer(loc(lang), "resource.status.details.vaultSub") {
				t.Errorf("%s %s: source row %+v, want sub %q", lang, c.key, row, want)
			}
			if row.Value != strconv.Itoa(pct(c.tr.Progress))+"%" {
				t.Errorf("%s %s: source value %q", lang, c.key, row.Value)
			}
		}
	}
}

// Vault waiting for seeders, or retrying, has stored nothing it could send:
// bytes that reach the viewer then come from Webtor's cache, and the chain
// names the cache as their source -- never Vault ("Vault ▸ you" read as
// Vault serving them). What Vault is doing stays the hint's.
func TestBuild_VaultWaitWithAViewerDrawsTheCache(t *testing.T) {
	waiting := Torrent{State: "vault_waiting", SwarmKnown: true, CacheProgress: 43.7}
	failed := Torrent{State: "vault_failed", Progress: 30, Seeders: 2, SwarmKnown: true, CacheProgress: 100}
	for _, c := range []struct {
		name  string
		tr    Torrent
		v     Viewer
		key   string
		chain string
	}{
		{"waiting, bytes to the viewer", waiting, flowing(3), KeyVaultWait, "Кэш раздачи 43% [flow+ 3 Мбит/с] Вы"},
		{"waiting, the viewer waits", waiting, stalled, KeyVaultWait, "Кэш раздачи 43% [swarm 0 Мбит/с · ждём данные] Вы"},
		{"waiting, at the cap", waiting, atCap, KeyVaultWait, "Кэш раздачи 43% [plan+ 5 Мбит/с · потолок] Вы"},
		{"retrying, the whole file cached", failed, flowing(3), KeyVaultFailed, "Кэш раздачи (cached) [flow+ 3 Мбит/с] Вы"},
		{"no seeder numbers: nothing to quote", Torrent{State: "vault_waiting"}, flowing(3), KeyVaultWait, "Кэш раздачи [flow+ 3 Мбит/с] Вы"},
	} {
		v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: c.tr, Viewer: c.v, ClaimCapMbps: 5})
		if v.Key != c.key || v.Mode != ModeChain || chain(v) != c.chain || v.Nodes[1].Kind != "cache" || v.Hint == "" {
			t.Errorf("%s:\n got %s %s %s (%s) %q\nwant %s chain %s", c.name, v.Key, v.Mode, chain(v), v.Nodes[1].Kind, v.Hint, c.key, c.chain)
		}
	}
	// Nothing to the viewer: the badge, and Vault's own node behind it.
	for _, tr := range []Torrent{waiting, failed} {
		if v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: zero}); v.Mode != ModeBadge || v.Nodes[1].Kind != "vault" {
			t.Errorf("%s, nothing moving: %s %s", tr.State, v.Mode, v.Nodes[1].Kind)
		}
	}
}

// A request waiting with nothing arriving is amber -- the swarm -- only
// while the content comes from the swarm; whole on our side it is drawn
// neutral, with no seeder to blame.
func TestBuild_StallBlamesTheSwarmOnlyWhenItIsTheSource(t *testing.T) {
	for st, tone := range map[string]string{
		"caching": "swarm", "vaulting": "swarm", "vault_failed": "swarm",
		"cached": "off", "vaulted": "off",
	} {
		tr := Torrent{State: st, Seeders: 3, SwarmKnown: true}
		v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: stalled})
		if s := v.Segs[1]; s.Tone != tone || nb(s.Note) != "ждём данные" || !s.Show {
			t.Errorf("%s: %s", st, chain(v))
		}
	}
}

// A file whose estimate is under the cap still gets the stream box: the page
// shows it only at a real stall, and a stall while thp's limiter holds the
// requests is the cap's doing whatever the estimate said (a series, marked
// "fits" at 4.34, stalled four times in 180 s at 5M with no box on the
// page, 2026-09-26). Its line is the cap alone -- never "up to 5 Mbps, and
// this file needs 3", nor "needs 4.6".
func TestBuild_FileUnderTheCapStillHasTheStreamBox(t *testing.T) {
	for _, need := range []float64{3, 4.34, 5} {
		in := Input{Lang: "ru", Loc: loc("ru"), Torrent: caching(61, 31, 38), Viewer: atCap, ClaimCapMbps: 5, Offers: liveOffers(), SizeBytes: gb12, BitrateMbps: need}
		p := Build(in).Plan
		if p.Stream.Box == nil || nb(p.Stream.Box.Sub) != "Без подписки — до 5 Мбит/с" || p.Stream.Hint != "" || p.Download.Box == nil {
			t.Errorf("needs %v: %+v", need, p)
		}
		if got := nb(StallSub(loc("ru"), "ru", false, 5, need)); got != "Без подписки — до 5 Мбит/с" {
			t.Errorf("needs %v: stall sub %q", need, got)
		}
	}
	if p := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: caching(61, 31, 38), Viewer: atCap, ClaimCapMbps: 5, Offers: liveOffers()}).Plan; nb(p.Cap) != "Без подписки — до 5 Мбит/с" {
		t.Errorf("plan cap %q", p.Cap)
	}
}

// "Fits" is said only with FitsMargin to spare; "over" as the labels say
// them. Between the two -- a file within the margin of the cap -- neither:
// its player gets the fact while it plays and the box at a real stall, like
// a file of unknown bitrate.
func TestFitsCapAndOverCap(t *testing.T) {
	for _, c := range []struct {
		name       string
		cap, need  float64
		fits, over bool
	}{
		{"well under", 5, 3, true, false},
		{"Sintel from nginx-vod (1.11)", 5, 1.105, true, false},
		{"just in the margin (4.1 x 1.2 = 4.92)", 5, 4.1, true, false},
		{"in the margin (4.2 x 1.2 = 5.04)", 5, 4.2, false, false},
		{"the recorded series, at 1.16x its estimate", 5, 4.344, false, false},
		{"reads 5, the cap", 5, 4.96, false, false},
		{"reads 5.2", 5, 5.2, false, true},
		{"the owner's file", 5, 8.65, false, true},
		{"paid, in the margin", 20, 17, false, false},
		{"paid, over", 20, 30, false, true},
		{"paid, fits", 20, 16, true, false},
		{"unknown bitrate", 5, 0, false, false},
		{"no cap", 0, 3, false, false},
		{"no cap, heavy", 0, 8, false, false},
	} {
		if got := FitsCap(c.cap, c.need); got != c.fits {
			t.Errorf("%s: FitsCap(%v, %v) = %v", c.name, c.cap, c.need, got)
		}
		if got := OverCap(c.cap, c.need); got != c.over {
			t.Errorf("%s: OverCap(%v, %v) = %v", c.name, c.cap, c.need, got)
		}
	}
	// Never both, anywhere on the scale.
	for _, capMbps := range []float64{0.5, 1, 2.5, 5, 10, 20, 50, 100} {
		for need := 0.0; need <= 2*capMbps; need += capMbps / 400 {
			if FitsCap(capMbps, need) && OverCap(capMbps, need) {
				t.Fatalf("%v at a %v cap: fits and over", need, capMbps)
			}
		}
	}
}

// The ETA in every language, for every unit a wait can end in: one full
// stop where an abbreviation ends the sentence ("34 Min." not "34 Min..").
func TestBuild_ETAEndsOnce(t *testing.T) {
	const gib = int64(1) << 30
	for _, lang := range i18n.SupportedLangs {
		for _, size := range []int64{5 << 20, 123 << 20, gb12, 4 * gib, 43 * gib / 10, 101 * gib, 200 * gib} {
			v := Build(Input{Lang: lang, Loc: loc(lang), Torrent: caching(61, 31, 38), Viewer: atCap, ClaimCapMbps: 5, Offers: liveOffers(), SizeBytes: size})
			if sub := v.Plan.Download.Box.Sub; strings.Contains(strings.ReplaceAll(sub, "...", ""), "..") {
				t.Errorf("%s %d: %q", lang, size, sub)
			}
		}
	}
}

// The details popover of the design, row by row.
func TestBuild_Details(t *testing.T) {
	v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: caching(61, 31, 38), Viewer: atCap, ClaimCapMbps: 5, Offers: liveOffers(), SizeBytes: gb12})
	if v.Details.Title != "Где узкое место" {
		t.Errorf("title %q", v.Details.Title)
	}
	want := [4]Row{
		{Show: true, Key: "swarm", Label: "Из торрент-сети", Sub: "31 сид в раздаче", Value: "38 Мбит/с"},
		{Show: true, Key: "source", Label: "Кэш раздачи", Sub: "что уже скачано к нам", Value: "61%"},
		{Show: true, Key: "you", Label: "К вам", Tag: "потолок", Sub: "≈ 0,6 МБ/с — так же покажет загрузчик браузера", Value: "5 Мбит/с"},
		{Show: true, Key: "cap", Label: "Без подписки", Sub: "на все загрузки одновременно", Value: "до 5 Мбит/с"},
	}
	for i, r := range v.Details.Rows {
		r.Sub, r.Value = nb(r.Sub), nb(r.Value)
		if r != want[i] {
			t.Errorf("row %d\n got %+v\nwant %+v", i, r, want[i])
		}
	}
	// No cap (an unlimited plan) — no cap row; no reading — no "to you".
	v = Build(Input{Lang: "ru", Loc: loc("ru"), Tier: "sparkling", Torrent: caching(61, 31, 38)})
	if v.Details.Rows[3].Show || v.Details.Rows[2].Show {
		t.Errorf("rows %+v", v.Details.Rows)
	}
}

// The sticky mirror, and the details popover with it, exist only with the
// chain: something moves, or the viewer waits.
func TestBuild_Sticky(t *testing.T) {
	cases := []struct {
		name string
		in   Input
		want bool
	}{
		{"swarm moving", Input{Torrent: caching(43, 14, 38)}, true},
		{"viewer receiving from the cache", Input{Torrent: Torrent{State: "cached"}, Viewer: flowing(12)}, true},
		{"plan-limited", Input{Torrent: Torrent{State: "vaulted"}, Viewer: atCap}, true},
		{"the viewer waits", Input{Torrent: caching(43, 14, 0), Viewer: stalled}, true},
		{"paused, viewer idle", Input{Torrent: Torrent{State: "caching", Paused: true, Seeders: 3, SwarmKnown: true}, Viewer: zero}, false},
		{"cached, no reading", Input{Torrent: Torrent{State: "cached"}}, false},
		{"idle torrent", Input{Torrent: Torrent{State: "idle"}, Viewer: zero}, false},
	}
	for _, c := range cases {
		c.in.Lang, c.in.Loc = "ru", loc("ru")
		if got := Build(c.in).Sticky; got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// Precedence: the swarm's absence outranks the plan (no CTA on no seeders);
// a paused swarm while the viewer still receives is not "nobody downloads".
func TestBuild_KeyPrecedence(t *testing.T) {
	noseed := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: Torrent{State: "caching", NoSeeders: true, SwarmKnown: true}, Viewer: atCap, Offers: liveOffers()})
	if noseed.Key != KeyNoSeed || noseed.Plan != nil {
		t.Errorf("no seeders at the cap: %s", noseed.Key)
	}
	pausedButReceiving := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: Torrent{State: "caching", Paused: true, Seeders: 14, SwarmKnown: true}, Viewer: flowing(4)})
	if pausedButReceiving.Key != KeyActive || !pausedButReceiving.Nodes[0].Show {
		t.Errorf("paused swarm, viewer receiving: %s %s", pausedButReceiving.Key, chain(pausedButReceiving))
	}
	// Many seeders but slow: not "few seeders".
	if k := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: caching(8, 14, 1.2), Viewer: flowing(1.2), ClaimCapMbps: 5}).Key; k != KeyActive {
		t.Errorf("14 slow seeders: %s", k)
	}
	// Few seeders, but faster than the cap: the swarm is not the limit.
	if k := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: caching(8, 2, 12), Viewer: flowing(4), ClaimCapMbps: 5}).Key; k != KeyActive {
		t.Errorf("2 fast seeders: %s", k)
	}
	// Few slow seeders and nothing to the viewer: nothing of theirs is slow.
	if k := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: caching(8, 2, 1.2), Viewer: zero, ClaimCapMbps: 5}).Key; k != KeyCachingOnly {
		t.Errorf("2 slow seeders, the viewer idle: %s", k)
	}
	// SSR before the first status: "checking", not "idle".
	if v := Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: Torrent{State: "idle", Pending: true}}); v.Key != KeyChecking || v.Nodes[0].Value != "" || v.Nodes[1].Value != "" || v.Mode != ModeBadge {
		t.Errorf("pending: %s %s", v.Key, chain(v))
	}
}

// English: a dot, "Mbps", the unit behind a no-break space.
func TestBuild_English(t *testing.T) {
	v := Build(Input{Lang: "en", Loc: loc("en"), Torrent: caching(8, 2, 1.2), Viewer: flowing(1.2), ClaimCapMbps: 5})
	if v.Segs[0].Speed != "1.2\u00a0Mbps" || v.Segs[0].Note != "few seeders" || v.Nodes[0].Value != "2 seeders" {
		t.Errorf("%q %q %q", v.Segs[0].Speed, v.Segs[0].Note, v.Nodes[0].Value)
	}
	v = Build(Input{Lang: "en", Loc: loc("en"), Torrent: leechers(8, 6, 1.2), Viewer: flowing(1.2), ClaimCapMbps: 5})
	if v.Segs[0].Note != "no seeders" || v.Nodes[0].Value != "6 peers" ||
		v.Hint != "No seeder with the whole torrent right now — the pieces come from 6 connected peers, and the swarm limits the speed." {
		t.Errorf("no seeder: %q %q %q", v.Segs[0].Note, v.Nodes[0].Value, v.Hint)
	}
	// Vault's node says the badge's verb, "Stored in Vault" (owner,
	// 2026-12-13): not "saved", the word of the Save to Vault button next to it.
	v = Build(Input{Lang: "en", Loc: loc("en"), Torrent: Torrent{State: "vaulted"}, Viewer: flowing(24)})
	if v.Mode != ModeChain || v.Nodes[1].Name != "Vault" || v.Nodes[1].Value != "stored" {
		t.Errorf("vaulted: %s", chain(v))
	}
}

// Every locale renders every state without a raw key leaking through.
func TestBuild_AllLocalesAllStates(t *testing.T) {
	missing := holes("caching", 43)
	missing.ReaderMissing = 2
	states := []Input{
		{Torrent: caching(43, 14, 38), Viewer: flowing(12)},
		{Torrent: caching(43, 14, 38), Viewer: zero},
		{Torrent: caching(43, 14, 0), Viewer: zero},
		{Torrent: caching(61, 31, 38), Viewer: atCap, BitrateMbps: 8, SizeBytes: gb12},
		{Torrent: Torrent{State: "cached"}, Viewer: atCap, SizeBytes: gb12},
		{Torrent: Torrent{State: "cached"}, Viewer: flowing(3)},
		{Torrent: Torrent{State: "cached"}, Viewer: zero},
		{Torrent: Torrent{State: "vaulted"}, Viewer: atCap, SizeBytes: gb12},
		{Torrent: Torrent{State: "vaulted"}, Viewer: zero},
		{Torrent: caching(8, 2, 1.2), Viewer: flowing(1.2)},
		{Torrent: leechers(8, 1, 1.2), Viewer: flowing(1.2)},
		{Torrent: leechers(8, 3, 1.2), Viewer: flowing(1.2)},
		{Torrent: leechers(8, 6, 1.2), Viewer: flowing(1.2)},
		{Torrent: caching(43, 3, 38), Viewer: stalled},
		{Torrent: missing, Viewer: stalled},
		{Torrent: holes("caching", 43), Viewer: zero},
		{Torrent: holes("vaulting", 58), Viewer: zero},
		{Torrent: Torrent{State: "caching", Paused: true, SwarmKnown: true, Seeders: 1}, Viewer: zero},
		{Torrent: Torrent{State: "caching", NoSeeders: true, SwarmKnown: true}, Viewer: zero},
		{Torrent: Torrent{State: "caching", Checking: true}, Viewer: zero},
		{Torrent: Torrent{State: "vaulting", Progress: 3, Seeders: 1, SwarmKnown: true, RateBps: 1e6}, Viewer: zero},
		{Torrent: Torrent{State: "vaulting", Progress: 3, Seeders: 1, SwarmKnown: true, RateBps: 1e6}, Viewer: flowing(2)},
		{Torrent: Torrent{State: "vaulting", Progress: 3, Seeders: 1, SwarmKnown: true}, Viewer: zero},
		{Torrent: Torrent{State: "vault_waiting", SwarmKnown: true}, Viewer: zero},
		{Torrent: Torrent{State: "vault_failed", Progress: 4}, Viewer: zero},
		{Torrent: Torrent{State: "unknown"}, Viewer: zero},
		{Torrent: Torrent{State: "idle", SwarmKnown: true, Seeders: 21, Leechers: 2}, Viewer: zero},
		{Torrent: linkT("vaulting", 40, 0, "ok"), Viewer: zero},
		{Torrent: func() Torrent { tr := linkT("vaulted", 0, 0, "gone"); tr.VaultedOn = "2026-12-20"; return tr }(), Viewer: zero},
		{Torrent: linkT("vault_failed", 37, 0, "ok"), Viewer: zero},
	}
	for _, lang := range i18n.SupportedLangs {
		for _, in := range states {
			in.Lang, in.Loc, in.Offers, in.ClaimCapMbps = lang, loc(lang), liveOffers(), 5
			v := Build(in)
			b, _ := json.Marshal(v)
			if strings.Contains(string(b), "resource.status.") || strings.Contains(string(b), "offer.") || strings.Contains(string(b), "action.") || strings.Contains(string(b), "link.vault") {
				t.Errorf("%s %s: a raw key: %s", lang, v.Key, b)
			}
			if v.Badge.Label == "" {
				t.Errorf("%s %s: a badge without words", lang, v.Key)
			}
		}
	}
}

// The middle node is the cache (owner, 2026-09-25): "Рой ▸ Кэш ▸ Вы", a
// torrent's named "Кэш раздачи" (its share is of the whole torrent; the
// phone's caption the short word, in the same case, 2026-12). Its
// share while caching, the green check once the whole torrent is there (no
// word next to it), and Vault's own node with its share while the torrent is
// saved to Vault -- with the viewer downloading too, not "Webtor → Vault".
// The details' row reads the same: "Кэш: 61%".
func TestBuild_CacheNode(t *testing.T) {
	build := func(tr Torrent, v Viewer) *View {
		return Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: v, ClaimCapMbps: 5})
	}
	cache := func(value string) Node {
		return Node{Show: true, Kind: "cache", Icon: "cloud", Name: "Кэш раздачи", Caption: "Кэш", Value: value, Short: value}
	}
	whole := Node{Show: true, Kind: "cache", Icon: "check", Name: "Кэш раздачи", Caption: "Кэш", Tone: "cached"}
	vault := func(value string) Node {
		return Node{Show: true, Kind: "vault", Icon: "vault", Name: "Vault", Caption: "Vault", Value: value, Short: value, Tone: "vault"}
	}
	vaulting := Torrent{State: "vaulting", Progress: 64, Seeders: 9, SwarmKnown: true, RateBps: mbpsBytes(22), Pieces: true}
	for _, c := range []struct {
		name  string
		v     *View
		node  Node
		value string // the details' source row
	}{
		{"caching", build(caching(43.4, 14, 38), flowing(12)), cache("43%"), "43%"},
		{"caching, nothing to the viewer", build(caching(61, 31, 38), zero), cache("61%"), "61%"},
		{"whole in the cache", build(Torrent{State: "cached", Progress: 100}, flowing(24)), whole, "100%"},
		{"whole in the cache, at the cap", build(Torrent{State: "cached", Progress: 100}, atCap), whole, "100%"},
		{"into Vault, the viewer downloading", build(vaulting, flowing(12)), vault("64%"), "64%"},
		{"into Vault only", build(vaulting, zero), vault("64%"), "64%"},
		{"Vault waits, the cache serves the viewer", build(Torrent{State: "vault_waiting", SwarmKnown: true, CacheProgress: 43.7}, flowing(3)), cache("43%"), "43%"},
		{"Vault retries, the whole torrent cached", build(Torrent{State: "vault_failed", Progress: 30, SwarmKnown: true, CacheProgress: 100}, flowing(3)), whole, "100%"},
	} {
		n := c.node
		if got := c.v.Nodes[1]; got != n {
			t.Errorf("%s: node\n got %+v\nwant %+v", c.name, got, n)
		}
		if r := c.v.Details.Rows[1]; r.Label != n.Name || r.Value != c.value {
			t.Errorf("%s: details row %q %q, want %q %q", c.name, r.Label, r.Value, n.Name, c.value)
		}
	}
	// Every language names it; none by the brand.
	for _, lang := range i18n.SupportedLangs {
		for _, v := range []*View{
			Build(Input{Lang: lang, Loc: loc(lang), Torrent: caching(43, 14, 38), Viewer: flowing(12)}),
			Build(Input{Lang: lang, Loc: loc(lang), Torrent: Torrent{State: "cached", Progress: 100}, Viewer: flowing(12)}),
		} {
			n := v.Nodes[1]
			if n.Name == "" || n.Caption == "" || n.Name == "Webtor" || n.Caption == "Webtor" || strings.Contains(n.Name+n.Caption, "resource.") {
				t.Errorf("%s: the cache node %+v", lang, n)
			}
			if n.Icon == "check" && n.Value != "" {
				t.Errorf("%s: whole in the cache, and a word next to the check: %q", lang, n.Value)
			}
		}
	}
	if n := Build(Input{Lang: "en", Loc: loc("en"), Torrent: caching(43, 14, 38), Viewer: flowing(12)}).Nodes[1]; n.Name != "Torrent cache" || n.Caption != "Cache" || n.Value != "43%" {
		t.Errorf("en: %+v", n)
	}
}

// The viewer is on the chain while their requests are open -- the proxy's
// connection count, debounced by the meter (Viewer.Present) -- and never by
// the speed: a reading that says no request of theirs is open draws nobody,
// whatever number the proxy's five-second window still carries after the
// requests closed, and an open request with no number yet draws the viewer
// with a dash.
func TestBuild_PresenceNotSpeed(t *testing.T) {
	build := func(tr Torrent, v Viewer) *View {
		return Build(Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: v, ClaimCapMbps: 5, Offers: liveOffers(), SizeBytes: gb12})
	}
	cached := Torrent{State: "cached", Progress: 100}
	// Requests closed: the window's tail, and a plan verdict still in hand.
	for name, gone := range map[string]Viewer{
		"the window's tail":  {Known: true, Mbps: 19, CapMbps: 5},
		"a verdict in hand":  {Known: true, Mbps: 5, Limited: true, PlanBox: true, CapMbps: 5},
		"a held box in hand": {Known: true, Mbps: 2.5, PlanBox: true, CapMbps: 5},
		"a stall in hand":    {Known: true, Stalled: true, CapMbps: 5},
	} {
		for _, tr := range []Torrent{cached, {State: "vaulted"}, caching(43, 14, 0), caching(43, 14, 38)} {
			v, want := build(tr, gone), build(tr, zero)
			if v.Nodes[2].Show || v.Plan != nil || !reflect.DeepEqual(v, want) {
				t.Errorf("%s, %s: %s %s %s, want %s %s", name, tr.State, v.Key, v.Mode, chain(v), want.Key, chain(want))
			}
		}
	}
	// A request open, no number yet: on the chain, the number a dash.
	conn := Viewer{Known: true, Present: true, CapMbps: 5}
	for _, c := range []struct {
		tr    Torrent
		key   string
		chain string
	}{
		{cached, KeyCachedFlow, "Кэш раздачи (cached) [off — Мбит/с] Вы"},
		{caching(43, 14, 38), KeyActive, "Рой 14 сидов [flow+ 38 Мбит/с] Кэш раздачи 43% [off — Мбит/с] Вы"},
		{caching(43, 14, 0), KeyActive, "Рой 14 сидов [flow — Мбит/с] Кэш раздачи 43% [off — Мбит/с] Вы"},
		{Torrent{State: "vaulted"}, KeyVaulted, "Vault хранится (vault) [off — Мбит/с] Вы"},
	} {
		v := build(c.tr, conn)
		if v.Key != c.key || v.Mode != ModeChain || chain(v) != c.chain {
			t.Errorf("%s, connected: %s %s %s, want %s %s", c.tr.State, v.Key, v.Mode, chain(v), c.key, c.chain)
		}
	}
	// A paused swarm, the viewer connected: someone is downloading this.
	paused := Torrent{State: "caching", Progress: 43, Seeders: 14, SwarmKnown: true, Paused: true, Pieces: true}
	if v := build(paused, stalled); v.Key != KeyStalled || v.Mode != ModeChain {
		t.Errorf("paused, the viewer waits: %s %s", v.Key, chain(v))
	}
}

// HLS fetches its segments in bursts, and between them the proxy counts no
// request of the viewer's open -- honestly. The server cannot see the page's
// player, so for a viewer whose requests read closed it sends, next to the
// view, the whole view with the viewer on the chain at their last reading
// (View.Playing): the page draws that while its own player plays or buffers,
// and the chain does not fall to the badge in every gap.
func TestBuild_PlayingAlternative(t *testing.T) {
	cached := Torrent{State: "cached", Progress: 100}
	base := func(tr Torrent, now, last Viewer) Input {
		return Input{Lang: "ru", Loc: loc("ru"), Torrent: tr, Viewer: now, LastViewer: last, ClaimCapMbps: 5, Offers: liveOffers(), SizeBytes: gb12}
	}
	in := base(cached, zero, flowing(24))
	v := Build(in)
	if v.Key != KeyCached || v.Mode != ModeBadge || v.Nodes[2].Show {
		t.Errorf("the view itself: nobody's requests are open: %s %s", v.Key, v.Mode)
	}
	p := v.Playing
	if p == nil || p.Key != KeyCachedFlow || p.Mode != ModeChain || !p.Sticky || chain(p) != "Кэш раздачи (cached) [flow+ 24 Мбит/с] Вы" {
		t.Fatalf("the player's view: %+v", p)
	}
	alt := in
	alt.Viewer, alt.LastViewer = flowing(24), Viewer{}
	if want := build(alt); !reflect.DeepEqual(p, want) {
		t.Errorf("the player's view is not the view of the last reading:\n got %+v\nwant %+v", p, want)
	}
	if p.Playing != nil {
		t.Error("the alternative nests")
	}
	// The swarm moving: the view keeps its chain, the alternative adds the viewer.
	if v := Build(base(caching(43, 14, 38), zero, flowing(12))); v.Key != KeyCachingOnly || v.Playing == nil ||
		chain(v.Playing) != "Рой 14 сидов [flow+ 38 Мбит/с] Кэш раздачи 43% [flow+ 12 Мбит/с] Вы" {
		t.Errorf("caching: %s / %+v", v.Key, v.Playing)
	}
	// At the cap: the plan comes with it, for the page to pick its variant.
	if v := Build(base(cached, zero, atCap)); v.Plan != nil || v.Playing == nil || v.Playing.Key != KeyCachedTier || v.Playing.Plan == nil {
		t.Errorf("at the cap: %+v", v.Playing)
	}
	// Nothing to add, or nothing to say.
	for name, c := range map[string]Input{
		"on the chain now":                 base(cached, flowing(3), flowing(24)),
		"no reading: we do not know":       base(cached, Viewer{}, flowing(24)),
		"no last reading":                  base(cached, zero, Viewer{}),
		"the last reading had no number":   base(cached, zero, Viewer{Known: true, Present: true, CapMbps: 5}),
		"the last reading was not present": base(cached, zero, Viewer{Known: true, Mbps: 12, CapMbps: 5}),
	} {
		if v := Build(c); v.Playing != nil {
			t.Errorf("%s: an alternative %+v", name, v.Playing)
		}
	}
}

// A link's status: no swarm and no Vault, the source it reads from in the
// swarm's slot, and the source's refusal before anything the cache holds.
func TestBuild_Link(t *testing.T) {
	pending := linkT("idle", 0, 0, "")
	pending.Pending = true
	for _, c := range []struct {
		name              string
		in                Input
		key, chain, badge string
		hint              string
	}{
		{"the source refuses, the viewer waits", anonFree(linkT("caching", 43, 0, "unreachable"), stalled), KeySourceUnavailable,
			"Источник недоступен (err) [off] Кэш 43% [swarm 0 Мбит/с · ждём данные] Вы", "", "Сайт не ответил."},
		// Mockup 7: the red source on the chain whenever the viewer is on it,
		// the whole file in the cache too -- link-seeder serves it only after
		// the source confirms its version.
		{"whole, the source refuses, the viewer waits", anonFree(linkT("cached", 100, 0, "unreachable"), stalled), KeySourceUnavailable,
			"Источник недоступен (err) [off] Кэш (cached) [off 0 Мбит/с · ждём данные] Вы", "", "Сайт не ответил."},
		{"waiting for the source", anonFree(linkT("caching", 43, 0, "ok"), stalled), KeyStalled,
			"Источник [flow — Мбит/с] Кэш 43% [swarm 0 Мбит/с · ждём данные] Вы", "", "Ждём от сайта-источника нужную часть файла."},
		{"read, nothing kept", anonFree(linkT("caching", 0, 26, "ok"), zero), KeySourceCaching, "Источник [flow+ 26 Мбит/с] Кэш 0%", "", ""},
		{"whole, nobody watching", anonFree(linkT("cached", 100, 0, "ok"), zero), KeyCached, "", "ok check В кэше", ""},
		{"whole, the viewer watching", anonFree(linkT("cached", 100, 0, "ok"), flowing(9)), KeyCachedFlow,
			"Кэш (cached) [flow+ 9 Мбит/с] Вы", "", ""}, // approved mockup 3: no origin node, as a torrent's cached_flow
		{"whole, the source refuses", anonFree(linkT("cached", 100, 0, "gone"), zero), KeySourceUnavailable, "",
			"err warn Источник недоступен · файл изменился или удалён", "Сайт больше не отдаёт этот файл."},
		{"a class web-ui does not know", anonFree(linkT("caching", 43, 0, "quota"), zero), KeySourceUnavailable, "",
			"err warn Источник недоступен", "Ресурс временно недоступен."},
		{"old link-seeder", anonFree(linkT("unknown", 0, 0, ""), zero), KeyUnknown, "", "muted unknown Статус недоступен", ""},
		{"the page before its stream", anonFree(pending, Viewer{}), KeyChecking, "", "cyan dots Проверяем активность…", ""},
		{"nothing in the cache", anonFree(linkT("idle", 0, 0, "ok"), zero), KeyIdleTorrent, "", "muted idle Ожидает", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := Build(c.in)
			if v.Key != c.key {
				t.Fatalf("key %q, want %q", v.Key, c.key)
			}
			if c.chain != "" && (v.Mode != ModeChain || chain(v) != c.chain) {
				t.Errorf("%s chain\n got %s\nwant %s", v.Mode, chain(v), c.chain)
			}
			if c.badge != "" && (v.Mode != ModeBadge || badge(v) != c.badge) {
				t.Errorf("%s badge\n got %s\nwant %s", v.Mode, badge(v), c.badge)
			}
			if nb(v.Hint) != c.hint {
				t.Errorf("hint %q, want %q", nb(v.Hint), c.hint)
			}
		})
	}
}

func TestBuild_LinkSourceNode(t *testing.T) {
	v := Build(anonFree(linkT("caching", 43, 26, "ok"), flowing(9)))
	if want := (Node{Show: true, Kind: "origin", Icon: "globe", Name: "Источник", Caption: "Источник", Host: "files.example.org"}); v.Nodes[0] != want {
		t.Errorf("origin %+v, want %+v", v.Nodes[0], want)
	}
	r := v.Details.Rows[0]
	if r.Key != "origin" || r.Label != "Источник" || r.Sub != "files.example.org — доступен" || nb(r.Value) != "26 Мбит/с" || !r.Show {
		t.Errorf("origin row %+v", r)
	}
	if s := v.Details.Rows[1].Sub; s != "на наших серверах, храним не дольше суток" {
		t.Errorf("cache row sub %q", s)
	}
	for src, want := range map[string]string{
		"unreachable": "files.example.org — недоступен: сайт не отвечает",
		"refused":     "files.example.org — недоступен",
		"":            "files.example.org",
	} {
		if got := Build(anonFree(linkT("caching", 43, 0, src), stalled)).Details.Rows[0].Sub; got != want {
			t.Errorf("%q: sub %q, want %q", src, got, want)
		}
	}
	noHost := linkT("caching", 43, 0, "ok")
	noHost.Host = ""
	if s := Build(anonFree(noHost, stalled)).Details.Rows[0].Sub; s != "" {
		t.Errorf("no host, yet sub %q", s)
	}
	if n := Build(anonFree(linkT("cached", 100, 0, "unreachable"), zero)).Nodes[1]; n.Icon != "check" || n.Tone != "cached" {
		t.Errorf("a whole file refused: cache %+v, want the check", n)
	}
	// An old link-seeder: the source is not known either. The node is drawn
	// on the page's own route before the first status (View.Resting).
	if n := Build(anonFree(linkT("unknown", 0, 0, ""), zero)).Resting.Nodes[0]; !n.Show || n.Kind != "origin" || n.Value != "?" || n.Short != "?" || !n.Dim {
		t.Errorf("status unknown: origin %+v, want the dimmed ?", n)
	}
}

// The plan box promises what the cache keeps: "whole file, N× faster" only
// with the whole file and the source confirmed; otherwise "up to N×".
func TestBuild_LinkPlanPromisesOnlyWhatTheSourceKeeps(t *testing.T) {
	whole := Build(anonFree(linkT("cached", 100, 0, "ok"), atCap))
	if whole.Key != KeyCachedTier || whole.Plan.Download.Box.CTA.Label != "Скачать в 10 раз быстрее" {
		t.Errorf("whole, confirmed: %s %+v", whole.Key, whole.Plan.Download.Box)
	}
	for _, tr := range []Torrent{linkT("cached", 100, 0, ""), linkT("caching", 61, 26, "ok")} {
		v := Build(anonFree(tr, atCap))
		b := v.Plan.Download.Box
		if v.Key != KeyTier || b.CTA.Label != "Скачать до 10 раз быстрее" || strings.HasPrefix(nb(b.Sub), "Файл уже у нас целиком.") {
			t.Errorf("%s %v%% %q: %s %+v", tr.State, tr.Progress, tr.SourceState, v.Key, b)
		}
	}
	if n := Build(anonFree(linkT("cached", 100, 0, ""), atCap)).Nodes[1]; n.Icon != "check" {
		t.Errorf("whole, unchecked: cache %+v, want the check", n)
	}
}

// A clip without a strong ETag: link-seeder writes none of its chunks (R13),
// so there is no cache to draw -- no node, no link into it, no details row
// ("kept for no more than a day") and no "In cache 0%" badge. The source
// sends straight to the viewer, and only they put it on the chain. A strong
// clip and a file keep theirs.
func TestBuild_ClipThatKeepsNothing(t *testing.T) {
	clip := func(tr Torrent) Torrent { tr.Clip = true; return tr }
	idle := clip(linkT("idle", 0, 0, ""))
	idle.Pending = true
	for _, c := range []struct {
		name       string
		in         Input
		key, chain string
		badge      string
		resting    string
		cache      bool // the cache drawn: node or details row
	}{
		{"read, watched", anonFree(clip(linkT("caching", 0, 26, "ok")), flowing(9)), KeySourceCaching,
			"Источник [flow+ 9 Мбит/с] Вы", "", "Источник [off нет передачи] Вы", false},
		// Another viewer's read: nothing goes to this one, nothing is kept.
		{"read, nobody watching", anonFree(clip(linkT("caching", 0, 26, "ok")), zero), KeyIdleTorrent,
			"", "muted idle Ожидает", "", false},
		{"waiting for the source", anonFree(clip(linkT("caching", 0, 0, "ok")), stalled), KeyStalled,
			"Источник [swarm 0 Мбит/с · ждём данные] Вы", "", "", false},
		{"at the cap", anonFree(clip(linkT("caching", 0, 26, "ok")), atCap), KeyTier,
			"Источник [plan+ 5 Мбит/с · потолок] Вы", "", "", false},
		{"the source refuses, the viewer waits", anonFree(clip(linkT("caching", 0, 0, "unreachable")), stalled), KeySourceUnavailable,
			"Источник недоступен (err) [swarm 0 Мбит/с · ждём данные] Вы", "", "", false},
		{"nothing read, the viewer on", anonFree(clip(linkT("idle", 0, 0, "ok")), flowing(9)), KeyIdleTorrent,
			"Источник [flow+ 9 Мбит/с] Вы", "", "", false},
		{"the page before its stream", anonFree(idle, Viewer{}), KeyChecking,
			"", "cyan dots Проверяем активность…", "Источник [off нет передачи] Вы", false},
		// Controls: a strong clip and a file keep the cache.
		{"a strong clip", anonFree(func() Torrent { tr := clip(linkT("caching", 0, 26, "ok")); tr.Strong = true; return tr }(), flowing(9)), KeySourceCaching,
			"Источник [flow+ 26 Мбит/с] Кэш 0% [flow+ 9 Мбит/с] Вы", "", "", true},
		{"a file without a strong ETag", anonFree(linkT("caching", 0, 26, "ok"), zero), KeySourceCaching,
			"Источник [flow+ 26 Мбит/с] Кэш 0%", "", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := Build(c.in)
			if v.Key != c.key {
				t.Fatalf("key %q, want %q", v.Key, c.key)
			}
			if c.chain != "" && (v.Mode != ModeChain || chain(v) != c.chain) {
				t.Errorf("%s chain\n got %s\nwant %s", v.Mode, chain(v), c.chain)
			}
			if c.badge != "" && (v.Mode != ModeBadge || badge(v) != c.badge) {
				t.Errorf("%s badge\n got %s\nwant %s", v.Mode, badge(v), c.badge)
			}
			if c.resting != "" && chain(v.Resting) != c.resting {
				t.Errorf("resting\n got %s\nwant %s", chain(v.Resting), c.resting)
			}
			for name, w := range map[string]*View{"view": v, "resting": v.Resting, "playing": v.Playing} {
				if w == nil {
					continue
				}
				if w.Key == KeySourceCached {
					t.Errorf("%s: %s", name, w.Key)
				}
				if got := w.Nodes[1].Show || w.Details.Rows[1].Show; got != c.cache {
					t.Errorf("%s: cache drawn %v, want %v (%s)", name, got, c.cache, chain(w))
				}
				if got := w.Details.Rows[1].Show && w.Details.Rows[1].Sub == "на наших серверах, храним не дольше суток"; got != c.cache {
					t.Errorf("%s: kept for a day %v, want %v", name, got, c.cache)
				}
			}
		})
	}
}

// A link's copy in Vault (url-import Э3): Vault's facts come before the
// source's, as a torrent's do -- a copy whose source is gone reads as the
// copy, not as "source unavailable".
func TestBuild_LinkCopy(t *testing.T) {
	copied := func(src, on string) Torrent { tr := linkT("vaulted", 0, 0, src); tr.VaultedOn = on; return tr }
	const kept = "Файл открывается из копии, даже если источник его изменит или удалит."
	// The copy's words are the pill's "i" (Badge.Info), dated or not, and
	// no line under the bar (owner, 2026-12-14).
	for _, c := range []struct {
		name                   string
		tr                     Torrent
		key, badge, hint, info string
	}{
		{"Vault saves it", linkT("vaulting", 40, 0, "ok"), KeyLinkCopying, "vault up+ Сохраняем копию в Vault", "", ""},
		{"queued", linkT("vault_waiting", 0, 0, ""), KeyLinkCopying, "vault up+ Сохраняем копию в Vault", "", ""},
		{"kept, the source gone", copied("gone", "2026-12-20"), KeyLinkCopied, "vault vault Копия в Vault от 2026-12-20", "", kept},
		{"kept, the date not known", copied("ok", ""), KeyLinkCopied, "vault vault Хранится в Vault", "", kept},
		{"failed, the source refuses", linkT("vault_failed", 37, 0, "unreachable"), KeyLinkCopyFailed,
			"warn warn Перенос не удался, повторяем", "Копию сделать не удалось: источник не отдал файл. Vault повторит попытку.", ""},
	} {
		v := Build(anonFree(c.tr, zero))
		if v.Key != c.key || badge(v) != c.badge || nb(v.Hint) != c.hint || nb(v.Badge.Info) != c.info {
			t.Errorf("%s: %s | %s | %q | %q, want %s | %s | %q | %q", c.name, v.Key, badge(v), nb(v.Hint), nb(v.Badge.Info), c.key, c.badge, c.hint, c.info)
		}
	}
	// The viewer reading the copy: Vault's node, no source on the chain --
	// a clip without a strong ETag too (pledged since 2026-12-11), though
	// link-seeder keeps nothing of it. The words stay in the details' row;
	// the badge (out of sight on the chain) keeps its "i" for the switch
	// back, and there is no line under the bar here either.
	clipCopy := copied("gone", "2026-12-20")
	clipCopy.Clip = true
	for name, tr := range map[string]Torrent{"a file": copied("gone", "2026-12-20"), "a clip without a strong ETag": clipCopy} {
		v := Build(anonFree(tr, flowing(9)))
		if v.Mode != ModeChain || v.Nodes[0].Show || !v.Nodes[1].Show || v.Nodes[1].Kind != "vault" || v.Nodes[1].Value != "хранится" ||
			!v.Details.Rows[1].Show || nb(v.Details.Rows[1].Sub) != kept || v.Hint != "" || nb(v.Badge.Info) != kept {
			t.Errorf("reading the copy of %s: %s; details %+v; hint %q; info %q", name, chain(v), v.Details.Rows[1], v.Hint, v.Badge.Info)
		}
	}
	// Unchanged: no copy -- the source's word; a torrent's copy -- its own keys.
	if k := Build(anonFree(linkT("caching", 43, 0, "gone"), zero)).Key; k != KeySourceUnavailable {
		t.Errorf("no copy, the source gone: %s", k)
	}
	if k := Build(anonFree(Torrent{State: "vaulted"}, zero)).Key; k != KeyVaultedIdle {
		t.Errorf("a torrent kept: %s", k)
	}
}

// A link's copy shown as the cache, to a viewer without a pledge of their
// own (Torrent.Kept, owner 2026-12-18): the whole file in the cache, whatever
// the source says or keeps -- the cache drawn for a clip that keeps nothing,
// no refusal over it, the plan box's "whole", the torrent cache's words in
// the details. A whole file without Kept keeps its link rules (controls).
func TestBuild_LinkKept(t *testing.T) {
	kept := func(src string, clip bool) Torrent {
		tr := linkT("cached", 100, 0, src)
		tr.Kept, tr.Clip = true, clip
		return tr
	}
	for _, c := range []struct {
		name  string
		in    Input
		key   string
		chain string
	}{
		{"nobody watching", anonFree(kept("", false), zero), KeyCached, ""},
		{"the viewer reading", anonFree(kept("", false), flowing(9)), KeyCachedFlow, "Кэш (cached) [flow+ 9 Мбит/с] Вы"},
		{"a clip without a strong ETag", anonFree(kept("", true), flowing(9)), KeyCachedFlow, "Кэш (cached) [flow+ 9 Мбит/с] Вы"},
		{"the source gone", anonFree(kept("gone", false), zero), KeyCached, ""},
		{"the source gone, the viewer waiting", anonFree(kept("gone", false), stalled), KeyCachedFlow, "Кэш (cached) [off 0 Мбит/с · ждём данные] Вы"},
		{"at the cap, the source not checked", anonFree(kept("", false), atCap), KeyCachedTier, "Кэш (cached) [plan+ 5 Мбит/с · потолок] Вы"},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := Build(c.in)
			if v.Key != c.key || (c.chain != "" && chain(v) != c.chain) {
				t.Fatalf("%s %s, want %s %s", v.Key, chain(v), c.key, c.chain)
			}
			for name, w := range map[string]*View{"view": v, "resting": v.Resting} {
				r := w.Details.Rows[1]
				if !w.Nodes[1].Show || w.Nodes[1].Kind != "cache" || w.Nodes[1].Icon != "check" || !r.Show || r.Sub != "что уже скачано к нам" {
					t.Errorf("%s: cache %+v, row %+v", name, w.Nodes[1], r)
				}
			}
			if badge(v) != "ok check В кэше" || v.Hint != "" || v.Badge.Info != "" || v.Bar.Mode != "divider" {
				t.Errorf("badge %s, hint %q, info %q, bar %v", badge(v), v.Hint, v.Badge.Info, v.Bar)
			}
			if c.key == KeyCachedTier && !strings.HasPrefix(nb(v.Plan.Download.Box.Sub), "Файл уже у нас целиком.") {
				t.Errorf("plan box %+v", v.Plan.Download.Box)
			}
		})
	}
	// Controls: the same whole files without Kept.
	clip := linkT("cached", 100, 0, "")
	clip.Clip = true
	if v := Build(anonFree(clip, flowing(9))); v.Nodes[1].Show {
		t.Errorf("a clip that keeps nothing: the cache drawn, %s", chain(v))
	}
	if k := Build(anonFree(linkT("cached", 100, 0, "gone"), zero)).Key; k != KeySourceUnavailable {
		t.Errorf("the source gone: %s", k)
	}
	if k := Build(anonFree(linkT("cached", 100, 0, ""), atCap)).Key; k != KeyTier {
		t.Errorf("at the cap, the source not checked: %s", k)
	}
	if s := Build(anonFree(linkT("cached", 100, 0, "ok"), zero)).Details.Rows[1].Sub; s != "на наших серверах, храним не дольше суток" {
		t.Errorf("the link cache's row: %q", s)
	}
}

// A link's piece bar (design §11): the torrent's, in its colours, wherever
// link-seeder's frames carried a complete piece and the file is not whole in
// the cache -- on the chain and on every badge, the source's refusal
// included. The whole file is the divider whatever the key, as a torrent's,
// and so is Vault's copy (owner, 2026-12-13); a chunk evicted brings the bar
// back. No piece known: the divider.
func TestBuild_LinkPieceBar(t *testing.T) {
	pieces, divider := Bar{Mode: "pieces", Tone: "flow"}, Bar{Mode: "divider"}
	for _, c := range []struct {
		name string
		tr   Torrent
		v    Viewer
		key  string
		bar  Bar // with pieces known
	}{
		{"read, watched", linkT("caching", 43, 26, "ok"), flowing(9), KeySourceCaching, pieces},
		{"part cached, still", linkT("caching", 43, 0, "ok"), zero, KeySourceCached, pieces},
		{"waiting for the source", linkT("caching", 43, 0, "ok"), stalled, KeyStalled, pieces},
		{"at the cap", linkT("caching", 61, 26, "ok"), atCap, KeyTier, pieces},
		{"refused", linkT("caching", 43, 0, "unreachable"), zero, KeySourceUnavailable, pieces},
		{"refused, the viewer waits", linkT("caching", 43, 0, "unreachable"), stalled, KeySourceUnavailable, pieces},
		{"whole", linkT("cached", 100, 0, "ok"), zero, KeyCached, divider},
		{"whole, the source not asked yet", linkT("cached", 100, 0, ""), zero, KeyCached, divider},
		{"whole, watched", linkT("cached", 100, 0, "ok"), flowing(9), KeyCachedFlow, divider},
		{"whole, at the cap", linkT("cached", 100, 0, "ok"), atCap, KeyCachedTier, divider},
		{"whole, at the cap, the source not confirmed", linkT("cached", 100, 0, ""), atCap, KeyTier, divider},
		{"whole, refused", linkT("cached", 100, 0, "gone"), zero, KeySourceUnavailable, divider},
		{"whole, refused, the viewer waits", linkT("cached", 100, 0, "gone"), stalled, KeySourceUnavailable, divider},
		// The next status after an eviction: short of the whole, caching.
		{"whole, then a chunk evicted", linkT("caching", 96, 0, "ok"), zero, KeySourceCached, pieces},
		{"whole, then a chunk evicted, watched", linkT("caching", 96, 0, "ok"), flowing(9), KeySourceCaching, pieces},
		// Vault's copy stored: the divider, as a torrent's vaulted, whatever
		// link-seeder's frames still carry -- a stream opened while the copy
		// was made (owner, 2026-12-13).
		{"Vault's copy", linkT("vaulted", 0, 0, "ok"), zero, KeyLinkCopied, divider},
		{"Vault's copy, watched", linkT("vaulted", 0, 0, "ok"), flowing(9), KeyLinkCopied, divider},
		{"Vault's copy, at the cap", linkT("vaulted", 0, 0, "ok"), atCap, KeyLinkCopied, divider},
		// The copy queued, being made or failed: the bar, as before.
		{"the copy being made", linkT("vaulting", 40, 0, "ok"), zero, KeyLinkCopying, pieces},
		{"the copy being made, watched", linkT("vaulting", 40, 0, "ok"), flowing(9), KeyLinkCopying, pieces},
		{"the copy being made, at the cap", linkT("vaulting", 40, 0, "ok"), atCap, KeyLinkCopying, pieces},
		{"the copy queued", linkT("vault_waiting", 0, 0, "ok"), zero, KeyLinkCopying, pieces},
		{"the copy failed", linkT("vault_failed", 37, 0, "ok"), zero, KeyLinkCopyFailed, pieces},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := Build(anonFree(linkBar(c.tr), c.v))
			if v.Key != c.key || v.Bar != c.bar {
				t.Errorf("pieces known: %s %+v, want %s with %+v", v.Key, v.Bar, c.key, c.bar)
			}
			// Every piece complete: the same bar -- the state says whole,
			// not the piece count.
			all := linkBar(c.tr)
			all.PiecesDone = 25
			if v := Build(anonFree(all, c.v)); v.Key != c.key || v.Bar != c.bar {
				t.Errorf("every piece complete: %s %+v, want %s with %+v", v.Key, v.Bar, c.key, c.bar)
			}
			if v := Build(anonFree(c.tr, c.v)); v.Key != c.key || v.Bar != divider {
				t.Errorf("no piece known: %s %+v, want %s with the divider", v.Key, v.Bar, c.key)
			}
		})
	}
}

// The bar and the words never disagree on a link's whole file: the divider
// exactly where the cache's node has its check, whatever the key, the
// source's word or the viewer. (A copy in Vault is Vault's node, not the
// cache's: left out.)
func TestBuild_LinkBarAgreesWithTheCacheCheck(t *testing.T) {
	for _, state := range []string{"idle", "caching", "cached", "unknown"} {
		for _, src := range []string{"", "ok", "unreachable", "gone"} {
			for _, v := range []Viewer{zero, flowing(9), stalled, atCap, capFact} {
				vw := Build(anonFree(linkBar(linkT(state, 43, 0, src)), v))
				if whole := vw.Nodes[1].Icon == "check"; (vw.Bar.Mode == "divider") != whole {
					t.Errorf("%s source %q viewer %+v: key %s, check %v, bar %+v", state, src, v, vw.Key, whole, vw.Bar)
				}
			}
		}
	}
}

// Pieces known, none complete -- a fresh link, or link-seeder with its cache
// off, which lists every chunk complete: false -- keep the divider, as a
// torrent's idle_torrent does; the first complete piece draws the bar.
func TestBuild_LinkPieceBarWaitsForACompletePiece(t *testing.T) {
	for _, c := range []struct {
		name string
		tr   Torrent
		v    Viewer
		key  string
	}{
		{"nothing kept", linkT("idle", 0, 0, "ok"), zero, KeyIdleTorrent},
		{"read, nothing kept", linkT("caching", 0, 26, "ok"), flowing(9), KeySourceCaching},
		{"read, nobody watching", linkT("caching", 0, 26, "ok"), zero, KeySourceCaching},
		{"refused, nothing kept", linkT("idle", 0, 0, "unreachable"), zero, KeySourceUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.tr.Pieces = true
			if v := Build(anonFree(c.tr, c.v)); v.Key != c.key || v.Bar != (Bar{Mode: "divider"}) {
				t.Errorf("none complete: %s %+v, want %s with the divider", v.Key, v.Bar, c.key)
			}
			c.tr.PiecesDone = 1
			if v := Build(anonFree(c.tr, c.v)); v.Key != c.key || v.Bar != (Bar{Mode: "pieces", Tone: "flow"}) {
				t.Errorf("one complete: %s %+v, want %s with the bar", v.Key, v.Bar, c.key)
			}
		})
	}
}

// "Nobody is downloading this right now" (paused) is false once this page
// starts a stream. Until the job answers, style.css hides the line (the
// server has had no request of the viewer's to see); from the answer on the
// page draws View.Resting (lib/transferStatus.js forPhase "preparing"), with
// the viewer on the route -- which must not say it either.
func TestBuild_RestingNeverSaysNobodyDownloads(t *testing.T) {
	for _, tr := range []Torrent{
		{State: "caching", Progress: 43, Seeders: 14, SwarmKnown: true, Paused: true, Pieces: true},
		{State: "caching", Progress: 23, Seeders: 1, SwarmKnown: true, Paused: true},
	} {
		v := Build(anonFree(tr, zero))
		if v.Key != KeyPaused || v.Hint == "" {
			t.Fatalf("the page's own view: key %q hint %q, want paused with its line", v.Key, v.Hint)
		}
		if r := v.Resting; r.Key == KeyPaused || r.Hint == v.Hint {
			t.Errorf("resting: key %q hint %q, want neither paused nor its line", r.Key, r.Hint)
		}
	}
}

// One case on both widths (owner, 2026-12): the phone's caption under a
// node's icon is its name, in the name's case -- but a torrent's "Torrent
// cache", whose caption is the short "Cache". Every language.
func TestBuild_CaptionsAreTheNames(t *testing.T) {
	for _, lang := range []string{"en", "ru", "es", "de", "fr", "pt", "it", "pl", "tr", "nl", "cs", "zh"} {
		for _, in := range []Input{
			{Lang: lang, Loc: loc(lang), Torrent: caching(43, 14, 38), Viewer: flowing(12), ClaimCapMbps: 5},
			{Lang: lang, Loc: loc(lang), Torrent: linkT("caching", 43, 26, "ok"), Viewer: flowing(9), ClaimCapMbps: 5},
		} {
			v := Build(in)
			for _, n := range v.Nodes {
				if !n.Show {
					continue
				}
				want := n.Name
				if n.Kind == "cache" {
					want = i18n.TranslateWithLocalizer(in.Loc, "resource.status.chain.cache")
				}
				if n.Caption != want || n.Caption == "" {
					t.Errorf("%s %s link=%v: caption %q, name %q", lang, n.Kind, in.Torrent.Link, n.Caption, n.Name)
				}
			}
		}
	}
}
