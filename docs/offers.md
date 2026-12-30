# Offers: what the app sells, and where the numbers come from

Every upsell in web-ui sells the same thing — the **promo plan** — and every number it
quotes is data. Nothing about a tier (speed, Vault Points, trial length, which plan we
push) lives in a template, a locale file or a Go constant.

## The catalog

`webhook GET /prices` is the storefront catalog. It has three lists and one object:

- **`prices`** — the plans on sale, one per (tier, period): `amount_usd`, `available`,
  and the offer terms `trial_days` (> 0 = the plan starts with a free trial that long)
  and `is_promo` (the one plan in-app offers sell; a partial unique index in the webhook
  DB allows at most one).
- **`tiers`** — what each tier grants, including tiers with no price (free):
  `download_rate` (Mbit/s), `vault_points`, `site_noads`, `embed_noads`. These are the
  very columns claims-provider reads when it grants a user their claims, so an offer
  promises exactly what the plan delivers. `null` = unlimited.

- **`discounts`** — the discount codes the membership provider honours right now:
  `code`, `percent_off`, `period_days` (the plan length whose first billing period
  is discounted, in `price.period_days` units: 30 = first month, 365 = first year
  of a new membership, any tier) and `expires_at`. The code is typed in at the
  provider's checkout — Patreon gives no link that carries it. Only live codes are
  listed; an expired row stays in the webhook table as history. A missing key
  (older webhook) means no code.
  A row with an empty `code` is a **sale**: the provider applies it at checkout by
  itself, so the site shows the price (the strip, `/donate`) and never a code, and
  letters ignore it (`offer.Discount` skips it). `payments.Catalog.Sale(now, period)`
  finds it — live while `now < expires_at`, exactly, without `DiscountLead`;
  `offer.Service.Sale(now)` and the template helper `saleOffer` give the annual one,
  nil without the provider's checkout (`USE_PATREON` off): only that checkout applies
  the sale, and crypto charges the full price.
  `code` is the table's primary key, so there is one such row — the next sale is an
  `UPDATE … WHERE code = ''`.
- **`friends_pass`** — the Friends Pass gift a member gives right now: `tier_id`,
  `tier_name` (same as `tiers[].name`) and `days`. A missing key (older webhook, or
  gifts off) means no gift on offer — not the same as no catalog at all. A link keeps
  the tier and term it was made with; those come from `/pass/*`, not from here.

Where a fact lives follows one line: **`tier` is what you get, `price` is how you buy
it.** A trial is a property of a plan, not of a tier — Patreon fronts Silver *monthly*
with a trial while the annual plan of the same tier has none.

`trial_days` is what the storefront may *promise*; the trial itself is configured at the
membership provider. Change both together.

## Services

- `services/payments` — the HTTP client: `Catalog(ctx)` decodes `/prices` (short shared
  cache). A missing `tiers` key (older webhook) decodes as nil = "unknown", not empty;
  a missing `friends_pass` as `Catalog.FriendsPass == nil`. `PassClient` (`pass.go`)
  calls the webhook's `/pass/giver`, `/pass/link/{id}`, `/pass/peek`, `/pass/redeem`:
  it needs only `WEBHOOK_SERVICE_HOST`, not `USE_PAYMENTS`; a refusal by the rules is
  a result (`OK == false`, `Reason`), an error only transport or a non-200; the link
  code travels in request bodies only.
- `services/offer` — turns the catalog into offers:
  - `Promo()` — the promo plan as an `Offer` (`RateMbps`, `VaultPoints`/`HasVault`,
    `TrialDays`, `URL`, and `MonthlyUSD`, the price of a monthly plan as `FormatUSD`
    writes it), or nil.
  - `HasPlans()` — there is something to sell at all.
  - `TrialDays(tier)` — the trial on that tier's plan, for post-purchase copy.
  - `VaultAbove(vp)` — the Vault, in GB, of the smallest plan on sale that holds `vp`
    points; 0 when none does. For the member's Save to Vault window, where there is no
    room: a larger plan is named by its size, and only when it would help.
  - `FreeRateMbps()` — the free tier's speed cap, 0 when there is none to state (no
    catalog, no free tier, or an uncapped one). For copy that quotes the cap — the
    `/watch-torrents-ios` comparison (`docs/tool_pages.md`) — instead of a number typed
    into eleven locales.
  - `VaultCTAOf(promo, former, from, vp)` — the button that sells the promo plan's Vault,
    nil when the plan has none. Its words name what the plan gives, never the plan:
    `vault.plan.trial` ("{N} GB in Vault — {D} days free", to `/trial?from=`) while the
    trial can start and the account has not had one, else `vault.plan.price` (the same with
    the monthly price, to `/donate`). A Vault that would not hold a torrent of `vp` points,
    one without a limit or a plan without a monthly price: `GB` is 0, and the button is the
    plain "Get a plan" (`vault.dashboard.upsellCTA`), to `/donate`.
  - `SpeedCTAOf(promo, lang, former, from, line)` — the button that sells the promo plan's
    speed, nil when nothing is on sale. `grace.plan.trial` ("All videos at up to {N} Mbps —
    {D} days free", to `/trial?from=`) while the trial can start and the account has not had
    one; else `grace.plan.price` (the same with the monthly price), to the checkout, or to
    `/donate` for whoever has had the trial. No speed limit to name, or no
    monthly price where it would be said: `Mbps` is 0 and the button is the plain "Get a plan". Drawn by
    `partials/offer/speed-cta.html`.
  - `StremioCTAOf(promo, former, from, over)` — the button that sells the promo plan beside a title to
    try in Stremio, nil when nothing is on sale: the trial's days, to `/trial?from=`, while
    the trial can start and the account has not had one, else the monthly price, to
    `/donate`; a plan without one gets the plain `onboarding.proCta`. In the
    profile and in the card after a download; its words are `partials/offer/stremio-label.html`: "Any movie or episode — …" (`stremio.try.any`,
    `.anyPrice`) while there is a title to choose or to watch, "Continue — …"
    (`stremio.try.continue`, `.price`) once there is none (`over`, in the profile alone).
  - `Helper` — `promoOffer`, `hasPlans`, `freeRateMbps`, `downloadPitch`, `speedUp`,
    `vaultCTA`, `speedCTA`, `stremioCTA` for templates.
  - The catalog is refreshed in the background (`Start()`), and a failed refresh keeps
    the last good one. Nothing on the stream or download path ever waits on the webhook.
- `handlers/donate` — `Checkout(c)` builds the provider checkout for a plan (trial
  variant included); `TierBenefits(tier, facts)` is the card's benefit lines.

Two rules fall out of this:

- **`TrialDays` > 0 only when the checkout can start the trial.** A trial nobody can
  begin is not offered — with Patreon off, the same plan is still sold, without it.
- **No catalog, no offer.** A deployment without the webhook (self-hosted) renders no
  upsell at all rather than a button pointing at someone else's storefront. This is the
  capability gate: not "is this self-hosted", but "is there a plan to sell".

## Surfaces

| Surface | Shown to | Says | Umami | `/trial?from=` |
|---|---|---|---|---|
| Promo banner (`partials/extend.html`, deployment-provided) | not paying; on the home page not under the Friends Pass end strip (`docs/friends_pass.md`, «The strips»), which offers the same trial | the plan's speed and trial | `promo`; `promo-shown` (rendered and not dismissed, once per page load: `data-umami-impression` on `#promo-banner`, `lib/promoBanner.js`), `promo-dismiss` (its ×) | `promo-banner` |
| Download ready (`action/download_file.html`) | free | the limit, this file's wait, "up to 10× faster" | `donate-download`, `donate-download-shown` (props `tier`, `target`, `eta`, and `kind` file\|dir, `cached` as on `download-start`) | `download-nudge` |
| Cap modal (`action/errors/slow_download.html`) | free capped / paid capped | "watch without the speed cap" / compare plans | `donate-slow-download` | `limit-modal` (free only; the paid "compare plans" goes to `/donate`) |
| Transfer status plan box (`partials/resource/status.html` `.tx-pbox`, built by `services/statusview`, drawn by `lib/transferStatus.js`; docs/transfer_status.html, docs/transfer_status.md "Your speed and the plan limit") | free / paid, only after thp reported the session at its cap, the limiter waiting, for 8 s (the pink "cap" link comes first, after 3 s) (`tier`, `cached_tier`, `vaulted_tier`); **once up it stays on the page** (owner, 2026-09-27: its coming and going moved the page) — through the cap's end, a pause, the viewer leaving, the download ending and every rule below, with its last words — until the viewer's × (then none for 24 h in this browser, on any torrent; `localStorage`) or no seeders / a Vault failure; a reload or another file starts over; only toward a faster plan; download: once a download was pressed on this page (the cap is the account's — another device or tab, or Stremio, holding a page that transfers nothing at it gets the pink link alone), stream: while the page's player buffers for real (a stall of at least 1.5 s after it played, not the start of a source or a session seek), or — once the box is due — while it plays a file the stream job knows needs more than the cap (`data-status-over-cap`, state `stream_over`) — except once the viewer has answered an offer about the cap (the grace popup's "continue at N Mbps" or its close, `data-grace-cta-answered`; the slow-download modal's "watch as is", `data-offer-answered`): then no box and no line until the player's first real stall, the box from it on; a file under the cap with room to spare (`statusview.FitsMargin`) gets no line while it plays, and its real stall the box like any other; never while the player is inside its free grace window by movie time; a file of unknown bitrate (or within the margin) playing gets the fact line, no button; none comes up on pause, no/few seeders (also with the viewer at the cap, and a few standing still), pieces nobody has (also at the cap), stall, Vault failure; the impression only for a button not under the navbar; none comes up while the grace popup, the cap modal or the download nudge is on screen (`data-upsell-surface`) and no line in its place, and an up one keeps its place with its button and trial note down (hidden by visibility, no href) | download: "download speed is limited: 5 Mbps" + the file's ETA — the plan's time as its best case while caching ("with a subscription — as little as 3 min", `action.download.etaUpTo`: the swarm may be slower than the plan), "about" once the file is whole in the cache or in Vault —, "download up to N× faster" (while caching) / "N× faster" (cached, Vault); stream: "the video loads slower than it plays" + "without a subscription — up to 5 Mbps, and this file needs 8 Mbps", "watch without the speed cap" | `donate-status-bar`, `donate-status-bar-shown` (≥50% visible for 1 s; a box kept past the cap is the same offer, and so is one whose state moves on — its props stay those it came up with, on the click too; one with its button down or closed counts none), `donate-status-bar-dismiss` (its ×), props `ctx` download/stream, `location` card/sticky, `auth`, `state`, `tier`, `target` | `status-bar` (free only; link built in Go, carried over the status SSE) |
| Player's buffering label (`lib/player/BufferingLabel.jsx`: the lock "Buffering \| [lock] 5 Mbps ›" on the player's "Buffering" pill, and the card it opens in a native `<dialog class="modal">` via `showModal()` — top layer, centred, over fullscreen; docs/player.md "Buffering label") | whenever the server says the viewer is held at the cap with the stream box due (the pink fact, something faster on sale — `lib/transferStatus.js` `playerLabel`, not `present()`'s stall rules), on every wait the player shows its pill for (a stall, a session or in-run seek, the next file starting, the hold after a seek), not inside the grace window (by the player's own clock too), not while the grace popup is up or on its way; **from the viewer's answer to the grace popup on, at every wait at once** (the player's own word, before the server's: the card then comes from the stream job's render, `data-cap-card-*` on the `<video>`, the same words and link, and the status's label replaces it once there — only until the status's own word: not where the status names another cause for the wait (the swarm, no seeders, pieces nobody has, nothing flowing), not after the status's label has come and gone on this stretch past the window; not for a file the job says fits the cap, not back inside the window, not while the next file loads); never in an embed (no status there, and the job renders no card there); only the viewer closes the card (its ×, Esc, a click beside it, its button) — it stays open when the film plays again, the status takes its word back or the next file's player replaces this one (the card is the page's, not the player's) | the lock: the viewer's own cap; the card: the stream box's own words ("the video loads slower than it plays", the stream job's "… and this file needs 8.7 Mbps", "watch without the speed cap", the trial note) — no copy of its own | `player-label-lock-shown` (the lock drawn, once per player), `donate-player-label-shown` (the card opened), `donate-player-label` (its button), props as the status box's with `location` player and `source` `status` \| `grace-answer` (who raised the lock) | `player-label` (free only; built in Go next to the status box's link, `Plan.Player.URL`, carried over the status SSE — and, for the lock after the grace answer, by `trialURL` in `action/stream_video.html`) |
| Grace popup (`partials/action/grace_popup.html`; docs/grace_token.md, "The popup"), not the control group's | free, after the grace window | the plan button (`SpeedCTAOf` above), first in the lower row: outlined beside "watch the rest at full speed", filled beside a button that is off | `donate-grace`, props `tier`, `target` | `grace` |
| The control group's grace popup (`action/stream_video.html`) | free, after the grace window | "keep watching at full speed" | `donate-grace` | `grace` |
| "Watch while it downloads", a step of the card after a download (`partials/next_step/download.html`; docs/next_steps.md, "After a download"), not the control group's | without a plan | the same button, outlined beside "Watch" | `next-step-click` with `step` `watch`, `surface` `download`, `action` `trial`, and `target` | `download-watch` |
| "On a TV", a step of the same card (docs/next_steps.md, "Later"), not the control group's | without a plan | the plan button (`StremioCTAOf` above): outlined beside "Set up Stremio", filled where that one is disabled | `next-step-click` with `step` `tv`, `surface` `download`, `action` `trial`, and `target` | `download-tv` |
| No peers, dead swarm (`action/errors/no_peers.html`; the treatment's `partials/no_peers/card.html`) | free, when the plan has Vault; not when a private tracker refused (`reason=refused`), Vault could not fetch it either | "save to Vault" — never Mbps. In the next-steps treatment the plan button (`VaultCTAOf` above): outlined beside a trial copy that can be started or already runs, filled where a subscription is the only way (docs/warmup.md) | `donate-no-peers` | `no-peers` |
| No peers, slow swarm (`partials/no_peers/card.html`, reasons `slow` and `timeout`; docs/warmup.md, "Four no-peers reasons"), not the control group's | free, when the plan has Vault and the viewer's copy was read | the plan button (`VaultCTAOf` above), as on the dead swarm's card | `donate-vault`, props `surface` `slow-peers`, `target` | `slow-peers` |
| Save to Vault window (`partials/vault/pledge-modal/card.html`; docs/vault.md, "The framed window"), not the control group's | without a plan | the plan button (`VaultCTAOf` above), first in the lower row: outlined beside a trial copy that can be started or already runs, filled beside a button that is off. A member without room gets "Compare plans" to `/donate` instead, no trial, only when a larger plan would hold the torrent (`vault-upgrade-clicked`) | `donate-vault`, props `surface` `vault-window`, `target` | `vault-window` |
| Empty My Vault (`views/vault/index.html`; docs/vault.md, "GET /vault"), not the control group's | without a plan, while a trial copy can be had or once it is spent | the same button: outlined beside "Open a torrent", then filled | `donate-vault`, props `surface` `vault-page`, `target`; the upsell card everybody else has there sends it with `tier` alone | `vault-page` |
| Stremio block of the profile (`partials/profile/stremio_trial.html`; docs/stremio.md, "The panel in the profile"), not the control group's | without a plan, where a title in Stremio is offered to try or was tried | the plan button (`StremioCTAOf` above): outlined while there is a title to choose or to watch, filled once the try is over | `donate-stremio`, props `state`, `target`; `donate-stremio-shown` | `stremio-profile` |
| Stremio paywall clip (`handlers/stremio/paywall.go`, `pub/stremio/paywall-<lang>.mp4`, `-plan.mp4` for whoever has had the trial) | free, on a stream only Webtor's servers could play; only when the plan has a trial the checkout can start | "start a free trial" at `webtor.io/trial` (→ the plan's checkout), or "choose a plan" at `webtor.io/donate` — no numbers, the clip is a static video | none: `stremio paywall video` / `trial shortlink` log lines and `webui_*` counters (docs/stremio.md) | none — the QR code carries `utm_campaign=paywall` (counted as `campaign="paywall"`, `from="none"`); the clips are not re-rendered for this |
| Onboarding locked steps (`partials/onboarding_checklist.html`, `services/onboarding`) | free, no try of the step left | trial length; "Unlock with a plan" to `/donate` for whoever has had the trial (not in control) | `onboarding-pro-*` | `onboarding` |
| `/donate` cards | everyone | speed, Vault, trial plaque, RECOMMENDED; while the annual sale is live (`np.Catalog.Sale(now, 365)` in `buildCards`), each annual card whose Join is the provider's annual checkout (`PatreonYearURL`) strikes out its regular price per month and shows the first year's, one line per price: "$27 for the first year on sale" in pink (`donate.sale.firstYear`; cents: `round(annual × (100 − pct) / 100)`, a month `round(that / 12)`), then "then $45/year" (`donate.sale.then`). The sale stacks on the annual saving, so the toggle keeps the saving's cyan chip and adds a pink one after it, "extra −40% until <its end>" (`donate.sale.badge`, the end a `<time>` localized by `donate.js`; owner, 2026-12-19: the word "extra" says it comes on top, no "+", no terms line) — never in place of the saving's, which read as the whole discount. The chip names the end as a date only (the owner's wording), the day of `ExpiresAt` in the viewer's zone: east of about UTC+6 that is the next day (18:00Z is 02:00 on 10 January in UTC+8), accepted — the strip, on the same page for anyone who has not dismissed it, says the same day with the time. Only the switch and its words are the toggle's `<label>`: a tap on a chip changes nothing; the switch is named by its words (`aria-labelledby`), since the nudges below are labels of it too. In monthly mode the room under each monthly price holds a pink "$2.25/mo on sale for the first year, billed yearly →" (`donate.sale.yearlyNudge`), a `<label for="donate-annual">` that turns annual on (Umami `donate-annual-nudge`, and the toggle's event through the checkbox it clicks). Same checkout links, the provider applies it. Its "or pay with crypto" adds the full annual price (`donate.crypto.billedYearly`): crypto does not get the sale. The price box keeps a fixed height either way, so the toggle never moves the Join buttons | `donate-trial-plaque`, `donate-patreon-join`, `donate-annual-nudge` | `donate` — the promo card's trial plaque and its **monthly** Join only |
| Sale strip (`partials/sale_banner.html`, in `layouts/main.html` under the language strip: every page of the main layout, not the embed) | not paying (`not isPaid`: anonymous and free; a trialist, a gift's recipient and a paying member cannot take the sale), while the annual sale is live (`saleOffer`); not on the expired-session interstitial (`SessionRefresh`), which renders a member as anonymous | "40% off your first year when you pay annually — until <its end>" (`sale.banner.text`, the end a `<time>` in the viewer's zone, `localTimeHTML` + `localizeDates`), linking to `/donate`; no code, the provider applies the sale itself. Its × hides it under `sale-dismissed-<expires_at unix>` (`app/sale/banner.js`, `localStorage`) until this sale ends — the next sale shows again; an inline script hides a dismissed one before the first paint. Outside `#main`, in its slot `#sale-strip`, so `#main` asks for it on every async navigation (`data-async-update-salebanner`, `layout.js`): the answer's claims, language and time decide it again. That is how a member who signs in in the page (`/auth/verify`, `/auth/callback/*` render before the session exists) loses it, and the `auth` event hides it at once (`app/sale/banner.js`) | `sale-shown` (impression, not when dismissed), `sale-click`, `sale-dismiss` | — (links `/donate`, starts no trial) |
| Friends Pass strips (`partials/gift/strips.html`) | the gift's recipient: ≤3 days before its end, except those who pay for a lower tier; ≤14 days after | the tier and the date / "your friend's gift has ended" + the promo plan's trial | `gift-ending-shown`, `gift-ending-click`, `gift-ended-shown`, `gift-ended-click` | `friends-pass-end` |
| Friends Pass "not new" refusal (`views/gift/get.html`) | a signed-in visitor whose account is older than the gift link, not paying, when the promo plan has a trial the checkout can start | "you can try <the promo plan> another way:" + its trial | — (`gift-refused-shown {reason: not_new}` is the page's) | `friends-pass-refused` |
| Friends Pass ending letter (`templates/notification/pass-ending.html`, cron `notification send`; `docs/friends_pass.md`, «The ending letter») | the gift's recipient, once per account, in the daily run within 3 days before the gift ends; not those who pay for a tier under it | the free cap the account goes back to and what stops working, then the promo plan's trial, or "Choose a plan" (`/donate`) without one; no catalog — no speed, no trial | none: a letter. Every link carries `utm_campaign=pass-ending`; on `/trial` it reaches the `trial shortlink` log line and counts as `campaign="other"`, the checkout never sees it | `pass-ending-email` (link built in Go: the domain and `offer.TrialPath`) |
| Trial copy ending letter (`templates/notification/reward-ending.html`, cron `notification send`; `docs/rewards.md`, "Letters") | free, 24 to 48 hours before their trial Vault copy is deleted | the plan button's words (`VaultCTAOf` above) | none: a letter, `utm_campaign=reward-ending` on its links | `email-reward-end` (link built in Go: the domain and `VaultCTA.URL`) |
| `/donate` Patreon link (under the `#patreon` card) | signed in, free | none — a question and a link to link the Patreon account paid from; not an upsell, carries no catalog figures. Gate: `patreonlink.Enabled` (the same predicate that mounts the routes) | `donate-patreon-link` | — |
| `/speedtest` plans | everyone | tiers and caps from the catalog | `donate-speedtest` | — (links `/donate`, starts no trial) |
| `/watch-torrents-ios` comparison (`about/sections.html`, `Cap`) | everyone | the free cap and that a plan raises it; only with `hasPlans` and a capped free tier | — | — |

Each CTA carries `data-umami-event-target` = `trial` | `checkout` | `donate`, so the
funnel is readable per step. Where it leads follows the same three cases: a CTA that
starts the promo plan's trial links to **`/trial?from=<surface>`** (next section);
without a trial the checkout can start, to the plan's own checkout; without a
checkout, to `/donate`. `/donate` is the fallback, not the default.

Two letters start a trial: the one before a trial Vault copy is deleted, through
`/trial?from=email-reward-end`, and the Friends Pass ending letter, through
`/trial?from=pass-ending-email` (the site's domain prefixed in Go, no language prefix;
`/trial` redirects on the server, so the letter's utm never reaches Umami: the
`from` is what tells a letter in the counter). The winback letter sells a discount on a particular
plan (a direct checkout, below), the welcome letter manages a membership already
bought.

## The trial link: `/trial?from=`

Every button that starts the **promo plan's** free trial links to `/trial` on our own
site (`handlers/trial`, docs/stremio.md "`/trial`"), which redirects to the very
checkout the button used to link to. The hop is a measurement on our side of the
provider, which drops utm parameters: the server records the visit whatever blocks
analytics in the browser, and a signed-in one carries `user_hash`, so it joins the
account that later shows up with a plan. Each visit logs `trial shortlink` with `from`
and counts `webui_trial_shortlink_total{target,campaign,from,arm}`; the Umami click
events stay as they were.

Only the promo plan's trial goes through `/trial`, because `/trial` always sends to the
promo plan (`offer.Promo()`, read at click time). Links that name a particular plan, or
no plan, stay as they are: the other `/donate` cards (a trial on a non-promo card
included), every annual Join, the Patreon block's link to the Patreon page
(`/donate/patreon`), the winback letter's discount checkout, "Manage in Patreon" in the
welcome letter, and every "compare plans" / "upgrade" link to `/donate` (the paid cap
modal, `/speedtest`, Vault, profile sections, the AI-subtitles and Discover AI locks).

**The surfaces are a closed list**, `offer.TrialFroms` (`services/offer/trial_link.go`):
`promo-banner`, `download-nudge`, `limit-modal`, `status-bar`, `player-label`, `grace`,
`no-peers`, `slow-peers`, `onboarding`, `donate`, `friends-pass-end`, `friends-pass-refused`, `pass-ending-email`, `email-reward-end`,
`vault-window`, `vault-page`, `download-watch`, `download-tv`, `stremio-profile`. The query string is client-supplied, so anything else is counted as `other`
(its raw value, cut to 64 bytes, goes to the log line as `from_raw` — that is how a link
placed by hand in a post or a listing shows up), and a visit without `from` — the
Stremio clip, a typed `webtor.io/trial` — as `none`.

**Only when `/trial` will start a trial.** A surface links to `/trial` only while the
promo plan has a trial the checkout can start (`offer.StartsTrial`: `TrialDays > 0`,
which `offerFor` sets only together with the trial checkout). Otherwise `/trial` would
lead to the plain checkout — the surface links there itself — or, without a catalog
(self-hosted), be a 404. So a deployment without a storefront renders exactly what it
rendered before.

In a template the link is one call, and it reads the same offer as the rest of the
button, so the link, the umami target and the "7 days free" line never disagree:

```
href="{{ or (trialURL $.Lang "grace" $offer) $offer.URL (langPath $.Lang "/donate") }}"
```

`trialURL lang from offer` returns `<lang prefix>/trial?from=<from>`, or `""` without a
startable trial; an unknown `from` is a render **error**, not `other`, so a typo fails
the surface's render test. Go code that hands a template a language-agnostic path uses
`offer.TrialPath(offer.FromOnboarding)` (the onboarding steps: the link is a full page
load there, since async navigation cannot follow the redirect to the provider). A letter,
when one starts a trial, uses the absolute form `domain + i18n.LangPath(lang,
offer.TrialPath(from))` with a new `email-<kind>` surface.

On `/donate` the card's trial is the promo plan's only when `is_promo` is on its monthly
price (`tierCard.PromoTrial`), and the page also asks `trialURL` with `promoOffer`: the
cards come from the payments client and the offers from their own background refresh, so
while the two disagree the card keeps its direct trial checkout.

**An account that already had a trial.** Patreon gives nobody a second free trial (see
"Discount codes and the winback letter"), so a surface that must not promise one reads
`claims.HadTrial(d)` (`services/claims/context.go`): claims-provider's
`Context.had_trial`, true when a Patreon message with `is_free_trial` was ever seen for
the account's address or linked Patreon id. It means something only on a free answer
(`!claims.Paid(d)`). It is false on a paid answer, when claims-provider could not read
it, without a claims provider, and from a claims-provider older than the field: the
surface then speaks as if there had been no trial.

Measuring (Prometheus, the counter never carries user data):

```promql
# trial-link visits per surface, 7 days
sum by (from) (increase(webui_trial_shortlink_total[7d]))
# ... and where they went (checkout / donate / none)
sum by (from, target) (increase(webui_trial_shortlink_total{from!="none"}[7d]))
# the Stremio clip, as before
sum(increase(webui_trial_shortlink_total{campaign="paywall"}[7d]))
```

From the log line (a signed-in visit also carries `user_hash`, joinable to the account
as in docs/stremio.md):

```logql
sum by (from, target) (count_over_time({namespace="webtor",app="web-ui"} |= "trial shortlink" | logfmt [7d]))
```

A click on the button and a visit to `/trial` are not the same count: Umami counts the
click (`data-umami-event`) in the browser and misses visitors who block it; the counter
counts the arrival on the server. Compare each over time, not one against the other.

The guard: every surface is rendered with a trial, with a checkout that cannot start
one, without the membership provider and without a catalog, in every language, and each
element whose umami target is `trial` must link to `/trial` naming its surface
(`jobs/scripts/trial_links_render_test.go`, `services/template/trial_links_render_test.go`
— the promo banner when the deployment's `extend.html` is present —,
`handlers/donate/render_test.go`, `services/onboarding/render_test.go`; the link parser is
`services/offer/offertest`). `TestTrialTargetsTakeTheirLinkFromTrialURL` also reads every
template's source: a link whose target can be `trial` must take its href from
`trialURL`, and every `trialURL` must name a listed surface. The profile's Stremio panel
takes its whole address from Go and is held by `TestStremioTrialPanel`
(`handlers/profile/stremio_section_test.go`).

`downloadPitch` prices a download in time: best case at the viewer's cap next to best
case on the plan ("4.3 GB takes about 2 h 3 min. With a subscription — about 12 min").
It is shown for every file whose size is known, small ones too — the difference in time
should be felt on every download ("123 MB takes about 3 min. With a subscription — about
20 s"). It returns nothing only when the size (a partial archive) or a rate is unknown,
or the plan is not faster. Under a minute it counts seconds, never "1 min" — rounding up
made a 10× plan read as 3×. Both are best cases: the plan's time is one only the swarm can
deliver, so where the swarm still sends the file the status's plan box and the download
nudge say it as a floor (`Pitch.ETAUpTo`, "With a subscription — as little as 3 min"; the
button's "up to" for the same reason), and "about" only for a file whole in the cache or
in Vault (the nudge: `FileDownload.Cached`).

`speedUp` is how many times faster the plan is than the viewer's cap (rounded down,
0 below 2×) — the number on the download button.

## The button

**The button says what the viewer gets; the line under it says it is free to try.**
"Try free for 7 days" named the mechanism and nothing tied it to the limit printed next
to it. Every upsell CTA is now outcome + risk remover:

| Surface | Button | Under it |
|---|---|---|
| Download | `offer.downloadUpTo` "Download up to 10× faster" | `offer.trialNote` "7 days free · cancel anytime" |
| Cap modal (stream) | `offer.watchUncapped` "Watch without the speed cap" | same |
| Grace popup | `offer.keepFullSpeed` "Keep watching at full speed" | same |
| No peers | `offer.saveToVault` "Save to Vault" | same |

The note appears only when the plan has a trial the checkout can start. The two
objections it answers are the two we see in support: paying for nothing, and not being
able to leave.

**Promise only what the plan guarantees.** A plan lifts the cap; it cannot make a slow
swarm fast. So the download button says "up to 10×", and the unqualified "10× faster"
(`offer.downloadFaster`) is reserved for a file already whole on our side
(`FileDownload.Cached`), where the cap is the only brake. The download title names the
limit — "Download speed is capped at 5 Mbps" — so the reader sees the problem before
the button offers the fix.

## Copy rules

- Quote what the plan grants and nothing else. The "no ads" line was removed from the
  cards and the download nudge in 2026-09: free accounts have seen no ads since the
  2026-06 experiment, so it sold something everyone already had.
- Day counts use CLDR plural keys (`offer.trialNote`, `offer.trialCta`,
  `donate.patreon.trialBanner`, `promo.speedTrial`) — 1 and 7 decline differently in
  half our locales; so does the ratio in Russian (`offer.downloadUpTo`: «в 2 раза»,
  «в 10 раз»).
- A number and its unit are one token with U+00A0 between them (`docs/i18n.md`).
- The trial plaque on `/donate` states what happens after the trial and where it is
  cancelled (`donate.patreon.trialAfter`): "how do I cancel" is the most common support
  request we get.

## Discount codes and the winback letter

A discount code is created at the provider (Patreon: 5–90% off the first month or
year of a NEW membership, typed in at checkout, overrides the free trial, lives up
to 180 days) and recorded in the webhook's `discount` table — the webhook README
has the `INSERT`. Nothing about a discount lives in web-ui: no row, no offer.

`offer.Service.Discount(now)` is the live code with the most time left, and only
one still honoured `DiscountLead` (72 h) later — a letter read two days late must
not lead to a dead code.

The one surface today is the **winback letter** (`notification.SendWinBack`,
`templates/notification/winback.html`, keys `email.winback.*`): why the plan is
gone, the promo code on a line of its own ("enter it at checkout", valid through
the last day), and a button to the full-price checkout of the promo plan for the
code's plan length (`offer.DiscountCheckout`: Silver monthly today, no trial — the
reader cannot start another; `/donate` when no checkout can be built).

It goes out when a membership **ends without a single payment**
(`handlers/event/user.go` `winbackReason`, on `user.updated`, lifetime support a
known 0):

- **Trial cancelled** — the trial's `members:delete`, which lands exactly when the
  trial runs out (677 of 681 cancelled trials in 2026-07-20..08-31; the ~1.4% of
  trials Patreon removes early get the same letter). Off unless
  `WINBACK_TRIAL_ENDED_FROM` (RFC 3339) is set and passed; production turns it on
  2026-10-08 00:00 UTC so these letters do not leak into the offer checks of
  2026-10-01 and 10-08. The declined-card letters below start as soon as a code is
  live — their end event comes once, so holding them back would lose them — and
  the 10-08 check counts payments made after a membership had ended separately.
- **Card declined until Patreon gave up** — `former_patron` with the last charge
  `Declined`. About a quarter of such ends carry no charge status and are missed
  rather than confused with a cancelled trial.

Not while a Friends Pass gift wins in the refreshed claims (`claims.PassExpiresAt`
set): the letter says the speed is capped again, while the account has the gift's
tier.

Only the end counts: the codes are for people without a paid membership, and a
declined card keeps the membership in Patreon's retry state for a median 31 days.
It also keeps the discount away from the ~21% of declined members who had never
paid (first decline 2026-07-20..08-31) and paid full price later on their own.

Why: of the trials started 2026-07-15..09-07, 46% were cancelled during the trial
and 60% of the rest ended on a declined card. Both groups used the site like the
people who paid (a site account for ~93%, activity during the trial for 57–64%),
and the provider gives nobody a second trial.

**Once per account, ever**, whichever the reason. The letter does not go through
`Send`, whose 24h feed guard would reuse a row another pod just wrote and mail it
too. The row is the claim: the insert either succeeds — that call mails — or
hits the unique index of migration 74 (`notification (user_id) WHERE key =
'winback'`) because another pod got there first. Any earlier entry ends it for
events. A row whose letter never left although it had an address (a failed send,
a pod stopped mid-send) is mailed by the daily `notification send` cron
(`SendOwedWinBacks`): rows 10 minutes to 48 hours old — the code in their body had
72 h left when written, so it still holds — mailed as written by the one caller
that wins `ClaimOwed` (an `updated_at` compare-and-set). The feed prune never
deletes the row.

**Control group.** `WINBACK_HOLDOUT` percent of eligible accounts get nothing
(default 0 — everyone: at worst the letter gives half a first month to someone
who would have come back anyway). The bucket is stable and SQL can recompute it:
`('x' || substr(md5(user_id::text), 1, 7))::bit(28)::int % 100 < <holdout>` is
held out, and held-out accounts are logged ("winback letter held out"). Without a
holdout the effect is read before/after: money (`campaign_lifetime_support_cents
> 0`) after the end of the membership, per reason.

Preview (dev only): `/notifications/preview/winback?lang=ru` (`reason=trial`,
`tier=`, `percent=`, `days=365`).

## Adding a surface

1. `{{ with promoOffer }}` — no offer, no markup.
2. Name the surface in `offer.TrialFroms` (a `From*` constant) and in the table above,
   and link `{{ or (trialURL $.Lang "<surface>" $offer) $offer.URL (langPath $.Lang
   "/donate") }}`; the button names the outcome for this surface, `offer.trialNote` goes
   under it when `.TrialDays` (see "The button"), 11 px in `text-w-sub` — `w-muted` is
   under AA there (3.3–3.7:1; `TestTrialNotesAreLegible`).
3. Add `data-umami-event` + `tier` + `target`, and an impression event if the click rate
   is going to be read.
4. Cover it in a render test with a catalog, without one, with a trial the checkout
   cannot start and without a checkout (`jobs/scripts/trial_links_render_test.go`,
   `jobs/scripts/offer_render_test.go`).
