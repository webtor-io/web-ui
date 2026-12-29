# Friends Pass

A paying member (or a holder of Silver or higher through `manual.member`)
gives a friend a link; the friend opens `/gift/<code>`, signs in and
activates a time-limited membership on the gift's tier. When it ends, the
account is back to what it really pays for. Design: the Friends Pass
spec, §6.4 «web-ui». The webhook owns the passes (README «Friends Pass API»),
claims-provider puts the winning pass into the claims answer (`Context.pass`),
web-ui only calls the one and reads the other.

## The gate

Settled once at start, from the configuration (`handlers/gift.New`): the
template manager needs its helper and is built before auth and claims, so the
gate reads `cli.Context`, never a live dependency.

| Dependency | Configured by | Missing: `missing` names |
|---|---|---|
| The launch flag | `FRIENDS_PASS` (`--friends-pass`, bool, default off) | `FRIENDS_PASS` |
| The webhook | `WEBHOOK_SERVICE_HOST` (`payments.NewPass`; `USE_PAYMENTS` is not needed) | `webhook host (WEBHOOK_SERVICE_HOST)` |
| A tier provider | `CLAIMS_PROVIDER_SERVICE_HOST` (`claims.NewClient`) | `claims provider` |
| An account per user | `OVERRIDE_USER_EMAIL` empty (`auth.SharedAccount`) | `per-user accounts (OVERRIDE_USER_EMAIL is set)` |

All four → `Gifts.On()`: `/gift` activates links. On top of that the giver
block and the announce need the catalog client (`USE_PAYMENTS`, the same
switch as every offer) → `Gifts.Giving()`. Both are nil-safe.

What the log says at start:

| Line | Level | When |
|---|---|---|
| `friends pass is off: /gift answers unavailable, no giver block or announce`, field `missing` (comma-separated, order of the table) | Info | any dependency above is missing |
| `friends pass: no catalog client (USE_PAYMENTS), giver block and announce hidden` | Info | the gate is open, `USE_PAYMENTS` is off |
| `friends pass: the catalog has no friends_pass, giver block and announce hidden` | Warn, once per process | the gate is open and the first loaded catalog read has no `friends_pass` |

### The catalog: not loaded is not "no key"

The current gift (tier and term) comes only from the catalog in memory,
`offers.Catalog().FriendsPass` (`docs/offers.md`, «The catalog»), read through
`Gifts.catalog()`; the request path never calls the payments client.

- **Loaded, with `friends_pass`** — the giver block and the announce show the
  current gift.
- **Loaded, without the key** (an older webhook, or gifts off there) — no
  giver block, no announce, one Warn.
- **Not loaded yet** (the webhook has been down since the pod started) — the
  giver block says "temporarily unavailable" without calling the webhook; no
  announce.

`/gift` works in all three: it quotes the link, not the catalog.

## Routes

`/gift` is mounted always, gate or not: a closed gate answers "unavailable",
never 404.

- `GET /gift/:code` — `/pass/peek` (3 s); activates nothing (messenger
  previews and mail scanners open links). Anonymous: the link's gift and a
  sign-in button, a GET (`?sign-in=1` → `/login?from=gift`, back to the same
  link: a messenger's browser may have no session for a CSRF token); signed
  in: the confirmation. A code not shaped like one (`[A-Za-z2-7]{26}`) is
  "not found" without asking the webhook. Peek's states: `redeemed` by the
  asking user is the success screen again ("already yours"), by someone else
  `used`; `expired` is `expired`; `revoked` is `not_found`. A signed-in
  visitor's peek carries what redeem checks — `user_id`, the email verbatim,
  `patreon_user_id`, `account_first_seen_at` (empty ones left out but
  `user_id`, so an anonymous peek is the code and an empty `user_id`) — and
  for an `active` link the webhook
  answers `refusal`, what redeem would refuse this visitor (`self`, `not_new`,
  `already_received`, `patreon_history`, `has_tier`; never
  `giver_not_paying`, which peek does not reveal). A `refusal` is that
  refusal's page at once, instead of a confirmation whose button could only
  be refused (`gift-page-shown` state `active`). It is advisory: redeem checks
  again. The first sighting unreadable (SuperTokens) is a Warn and a peek
  without it, so the webhook answers no `refusal` and the page is the
  confirmation. A core that hangs holds this page as it holds redeem's same
  lookup: the SDK's client has no timeout, and a bound on every core call is
  a site-wide change left out of the pass.
- `POST /gift/:code` (CSRF) — `/pass/redeem` (10 s), then `claims.Refresh`
  and, when Vault is configured, `vault.UpdateUserVP` on the same pod, so the
  success screen and the next request already see the tier and its Vault
  balance. The success screen is rendered from the refreshed claims, put on
  the request in place of the middleware's (an administrator keeps the
  middleware's), so its navbar, `window._tier` and the page's own
  `gift-page-shown` carry the new tier and, when the claims carry the pass,
  `tier_source=pass`; a failed refresh leaves the old claims on that page.
  The email in the redeem body is the account's email verbatim — the string
  claims-provider is asked with — and `account_first_seen_at` is
  `auth.AccountFirstSeen`. Anonymous: the same way to sign in as the button.
- `POST /profile/gift/link` (signed in, CSRF) — the giver block's form
  creates a link; 404 without `Giving` (below, «The giver block»).

Both `/gift` answers are `Cache-Control: private, no-store` and
`X-Robots-Tag: noindex`. Every page `/gift` renders is a 200, refusals and
"unavailable" included; only the step to sign in is a redirect.

A gift's tier and term on `/gift` and on success come from the link
(`/pass/peek`, the `/pass/redeem` answer), never from the catalog: a link
keeps what it was made with. What the tier includes is
`donate.TierBenefits` over the catalog's tier row; without a catalog there is
no list. A shared link's preview carries the same: `og:title` is the page's
heading ("You've been given 1 week of Gold"), `og:description` (and the
meta description) is the lead — "no card, no subscription, back to free by
itself", first because a messenger's preview shows two lines — then what the
tier includes, joined by " · "; a refusal's is its text alone. The image is
one static card (`docs/share_previews.md`).

Refusals by the rules get a text per group (`refusedText`): `used` and
`giver_not_paying` read the same, "this link no longer works"; `not_found`
has its own, "not found or no longer valid, check you copied all of it" —
it is an unknown code, a mistyped one and a revoked link alike, so it never
says "used"; `has_tier` and `patreon_history` share one; the others have
their own. A code web-ui has no text for is logged (Warn) and reads as
"unavailable".

A refusal is the mockup's tile («Refusals»): an icon per group and a tone
that says whose the problem is — pink, the link does not work (`gone`,
`notFound`: a cross; `expired`: a clock); cyan, it works but not for this
account (`notNew` a person, `alreadyReceived` a gift, `history` a heart,
`self` a link); amber, gifts are down for a while (`unavailable`, no date:
peek failed or was never asked). One button: "Plans" (`/donate`) for
`alreadyReceived` and `history`; for `self`, "Copy link" — the giver
block's copy button (`lib/giftCopied.js` `wireCopies`, from
`app/gift/page.js`) with the address the giver block copies
(`page.LinkURL`, set only for `self`), the address as text without JS; for
`notNew`, the promo plan's trial (`donate.patreon.trial`, the plan's own
tier and days) to `/trial?from=friends-pass-refused` as the screen's main
button, after a sentence naming the plan (`gift.refused.notNew.textTrial`:
the refusal's text and that sentence as one string, so each language joins
them its own way, zh with no space after 。) — only where the site would offer
this visitor the trial at all (the promo banner's rule: not paying,
`isPaid`) and the checkout can start one (`trialURL`); otherwise, and for
the rest, "Home". Umami
gets `gift-page-shown {auth, state}` on every page (`state`: peek's state, or
the one a redeem answer implies, or `not_found`/`unavailable`) and
`gift-refused-shown {reason}` with the refusal code.

The page follows the owner's mockup (19.12, «GiftAnon», «GiftConfirm»,
«GiftSuccess»). Each screen has one main button, `btn btn-pink btn-lg
w-full text-base` (a 1rem label, as the mockup's `.btn-lg`; daisyUI's is
1.125rem) — sign in (anon), activate (confirm), "Watch torrents" to the home
page (success, then "Open profile" `btn-soft`) — and the profile stays
without pink. The anon heading starts the page, no badge above it
(`docs/uikit.html`), with the tier in the brand gradient: the H1 alone, the
`<title>`/`og:title` copy is text. The confirmation names the tier and its
end date as if redeemed now (today + the link's days, a date in the
browser's zone, `EndsHTML`) and the address, kept whole while it fits and
broken anywhere only when wider than the card. Every /gift view sits 144 px
from the top on desktop, as the mockup's.

## The giver block

`Gifts.Giver` (`handlers/gift/giver.go`), in the profile after `#vault` and
the upload quota line (with its `uploadsOver` line): the quota belongs under
Vault, where it has been since 2026-11-20, and between Vault and the gift it
read as part of the gift block (`TestProfileGiftComesAfterTheUploadQuota`).
`partials/profile/gift.html`, an async island `#gift`. The gift on offer is
the catalog's (above); the rest is `/pass/giver` (3 s) for the account.

| State | When | The block |
|---|---|---|
| no block | no `Giving`; the catalog without `friends_pass`; `none` and not paying, with no tier or a tier from a gift | — |
| `unavailable` | the catalog not loaded (the webhook is not asked); `/pass/giver` failed or answered a state web-ui cannot read | "temporarily unavailable" |
| `active` | `active`: a payer of Silver or Gold, or a holder of it through `manual.member` (the webhook decides, `pass.giver_tier`, migration 10; its monthly limit, sparkling counts as Gold; test accounts, `.invalid`, get their tier's limit too since 2026-12-19 — nothing is unlimited, and `/pass/giver` has no `unlimited`) | the counter (below), the create form while any link is left, else the button disabled; the links |
| `paused` | `paused`: no Silver or Gold now, links exist | why, and the provider's manage button (`Billing.ManageURL`, none without a provider); under it the links, as in `active` but without an address to copy |
| `below` | `none`, a tier below the gift's (Bronze), paid or manual | one row: "**Friends Pass** — gifts for friends — is available on <tier> and higher.", the manage button |
| `trial` | `none`, not paying, but the claims carry a tier that is not a gift (`claims.PassExpiresAt` nil): a Patreon trial | one row: "**Friends Pass** unlocks after your first payment: you'll be able to give friends <term> of <tier>." (`profile.gift.trial.weeks/days`), no button |

The `below` and `paused` copy points at Patreon ("Change tier on Patreon",
"Membership on Patreon"); for a manual holder that is still the way to a
paid tier. Accepted (owner decision 18.12 to let manual givers give); copy
unchanged.

The layout follows the mockup the owner approved on 2026-12-19 (Friends Pass
design, «Main» and «GiverStates»), with these agreed differences: no pink
buttons in the profile (`btn-soft`; `btn-pink` is for the homepage and the
tools); no address on a dead link; no "How does it work?" link (no page to
lead to); the quota line moved above the block; "this month · new ones from
<date>" instead of a month name (none of the 12 locales gets its case right
from a date); `below` keeps its sentence without per-tier limits (`none`
carries only the tier).

Calls made on top of the mockup: the next month's date keeps its time
("from 1 January at 3:00" in Moscow) — the month turns at 00:00 UTC, and a
date alone is a day off west of UTC; on a touch screen the address is 16 px,
not 13 — the site-wide no-zoom rule for inputs (`style.css`, `pointer:
coarse`) covers it, as it does the profile's other readonly fields; the row
of a link just created is not tinted cyan — `Giver` does not say which link
is new.

`active`, top to bottom:

- The panel's border is pink while a link can be made (`Left > 0`), the
  default one otherwise. `w-panel` is unlayered CSS and beats
  a plain utility, so it is `!border-w-pink/30`.
- The header: the gift icon, "Friends Pass", the cyan "New" badge; the
  block's own error under it; the intro (`profile.gift.intro.*`).
- The counter box. On the left the month in squares, `Limit` of them
  (`aria-hidden`): the sent ones (`Limit − Left`) filled with a check, the
  rest dashed. Templates cannot subtract, so the dashed ones lead the markup
  and the row is drawn reversed (`flex-row-reverse`). No squares past 10.
  Then "{Left} of {Limit} left" and under it
  "this month · new ones from <the 1st of the next UTC month>"; all sent —
  "All {Limit} gifts for this month are sent" (plural by `Limit`) and "New
  links from <date>". On the
  right the create form (`btn-soft`, `shrink-0` so the label stays on one
  line beside a wide counter), or the same button `disabled` when all are
  sent (`btn-soft:disabled`: the mockup's grey with a readable label). On a
  phone the box stacks and the button takes the full width.
- "Your links": flat rows. An active one: its address (`DOMAIN` +
  `/gift/<code>`) in a borderless readonly field, monospace, one line with an
  ellipsis; the cyan "Waiting for a friend · until <date>" pill; a copy
  button, which after a copy turns cyan with a check and "Copied"
  (`lib/giftCopied.js`). The pill and the button wrap as a pair, so the
  button never sits alone on a line; on a phone the address takes its own
  line. A pill grows with its text (`badge-sm` alone is a fixed 20 px), so a
  long translation wraps inside its border on a narrow phone. Redeemed (a green pill
  with a check and when), expired (a grey one with when), revoked (grey, "No
  longer valid"): a pill only — the webhook gives the code only for an active
  link, and a dead one is no use to the giver.
- "Send it to a friend…" only when a link with an address is on screen: "it"
  has to point at something.
- The rule, always: "A link works for 30 days. The gift counts as sent once
  the link is created, even if your friend never uses it." (`expiryHint`).

`paused`: the header with a grey "Paused" badge, the amber box with why and an
amber "Membership on Patreon" button (not `btn-soft`: it sits in the warning),
then the links. The webhook sends them in `paused` too (one define,
`profile/gift-links`), but a waiting link there has its pill only: no
address, no copy button — it cannot be activated until the membership
resumes, as the paused text says (`Giver` leaves `URL` empty).

Dates are `web.LocalTimeHTML`; `app/profile/gift.js` puts them into the
browser's zone and copies. Without `navigator.clipboard` the address stays in
its field.

The create form carries `link_id`, a UUID minted at every render; `PUT
/pass/link/<link_id>` (10 s) is idempotent on it, so a double click spends one
slot. Per account, limiter `rl:gift-link` on Redis: 5 in a row, then one per
10 s → `profile.gift.tooOften`. Refusals `limit` → `profile.gift.refused.limit`,
`not_paying` → `profile.gift.refused.notPaying`; any other refusal and any
failure → `profile.gift.unavailable`. The answer redirects back
(`X-Return-Url`) and the block renders again, with the error when its key is
a `profile.gift.*` one. The email in `/pass/giver` and `/pass/link` is the
account's verbatim, as for `/pass/redeem`.

Umami: `gift-block-shown {state}` (every state), `gift-link-create` (the
button), `gift-link-copy` (a copy that went through).

## Failure reads as "unavailable"

`/pass/*` has no auth, like `/invoice`: web-ui calls the webhook at its
cluster address, and the only protection is the webhook ingress's path
whitelist (spec §6.2 «Доступ»; `/pass` is never added there). A refusal by the
rules is `200 {"ok":false,"reason":…}` and gets its own text; any non-200 or
network error is "temporarily unavailable", never a 500 and never a refusal.
A SuperTokens error while reading `account_first_seen_at` is the same
"unavailable", and nothing is redeemed after it.

The link code never reaches web-ui's logs or Umami (`helpers.RedactURL`;
`lib/umami.js`, `lib/trackContext.js` — `docs/analytics.md` «Friends Pass»);
the email never reaches the logs. The log lines carry `user_id` and the
error: `gift: failed to peek the link`, `gift: failed to read when the account
was first seen`, `gift: failed to redeem` (Error); `gift: failed to read when
the account was first seen, peeking without it` (Warn, the page's peek); `gift: redeemed, tier not
refreshed`, `gift: redeemed, vault balance not updated` (Warn; the gift is in,
the next page catches up); `gift: redeemed` (Info). Peek answers web-ui
cannot show read as "unavailable": `gift: the link is mine without a pass end`
(Error), `gift: unknown link state` (Warn, with `state` instead of `user_id`);
a refusal code without a text is `gift: a refusal code without a text, shown
as unavailable` (Warn, with `reason`). The giver block: `gift:
failed to read the giver`, `gift: unknown giver state`, `gift: a link refusal
without a text, shown as unavailable` (Warn), `gift: failed to create a link`
(Error).

## What the flag does not gate

The recipient's branch of the tier card, the end strips and Umami's
`tier_source` show what the claims carry, so `FRIENDS_PASS` does not gate
them: a gift redeemed on an instance where the flag is on (stage) shows
wherever the same claims are read. All of it is a pure function of the claims
(`handlers/gift/claims.go`):

- `RecipientFor` — a pass gave this answer's tier (`claims.PassExpiresAt`):
  the gift's tier, its end (date and time), whether the account pays for a
  lower tier under it (`claims.PaidTierID > 0`: the billing block stays) and
  whether it is free without the gift (`claims.RealTierName`).
- `EndNoticeFor` — at most one strip: within 72 h before the gift ends, unless
  the account pays for a tier; within 14 days after it ended
  (`claims.PassEndedAt`), without naming the tier.
- `Announce` (needs `Giving` and the catalog's gift) — "you can now give your
  friends …": for an account that really pays (`claims.PaidTierID`) for a tier
  the catalog calls `silver` or `gold`, not below the gift's tier.

Templates read them through `gift.Helper`: `giftAnnounce $.Claims`,
`giftStrip $.Claims`.

A claims answer from a provider older than Friends Pass has no `pass`: every
accessor reads "no passes" and the tier card is as before.

### The recipient's tier card

`Data.Gift` (`RecipientFor`) in `partials/profile/tier.html`:

- the heading gets the "Gift" badge; under the tier's badges, behind a rule
  (the «RecipientProfile» mockup), "A gift from a friend — until <date and
  time>", the clock on its first line when a long language wraps it;
- not paying for a tier (`Paying` false): what happens at the end
  (`profile.gift.recipientText`) and "Plans and prices" (`/donate`), a quiet
  link like "What is Vault?" — nothing in the profile is pink; the
  "billed through Patreon, manage or cancel" block is hidden — there is
  nothing to manage;
- not paying, with something saved in Vault: the Vault line under the end
  («Vault at the gift's end» below);
- paying for a lower tier under the gift (Bronze under a Silver gift): no
  text, no Vault line and no button; the billing block stays under the
  branch, so the way to cancel is not lost;
- the "Link Patreon" block counts the gift as free when the account is free
  without it (`RealFree`);
- `app/profile/tier.js` is included once, as the card root's first child (av
  binds the script's parent), when the card has the gift's end, the period
  line or the payment declined notice (`Data.Gift`, `Data.TierPeriod`,
  `Data.Declined`), and puts the dates into the browser's zone.

After the gift, `Data.GiftUploadsOver` — the end strip's `Ended` and
uploads over the quota (`giftUploadsOver`, `handlers/profile`) — adds
`profile.gift.uploadsOver` under the upload quota: the files stay, new
uploads open once there is room.

### The strips

`partials/gift/strips.html` (`gift/strips` on the home page, in the hero
column above the promo banner; `gift/strips-profile` in the profile, above
the tier card; the Vault line differs, see «Vault at the gift's end») —
not on every page: the navbar is fixed and each page has its own top padding,
and a layer above `<main>` is not redrawn by async navigation. The home page
is the plain one only: `views/index.html` also renders the tool pages
(`.Tool`) and the load progress of `POST /` (`has . "Job"`), and neither gets
a strip. At most one strip, the gift's end first, else the announce:

- **Ending** (`giftStrip`, not `Ended`): "Your Silver gift ends <date and
  time>" (`gift.ending.title`, the date through `LocalTimeHTML`);
- **Ended**: "Your friend's gift has ended" (`gift.ended.title`), no tier;
- both carry the promo plan's offer (`promoOffer`), not the gift's tier — only
  the promo plan has a trial. With a trial: its line under the title
  (`donate.patreon.trial`) and a button to `/trial?from=friends-pass-end`
  ("Keep Silver" / "Try it free"); without one, "Plans" to the plan's checkout
  or `/donate`; nothing on sale, no button. Umami `gift-ending-shown` /
  `gift-ended-shown` (the strip, once it is not dismissed) and
  `gift-ending-click` / `gift-ended-click` (its button, with `target` as every
  offer CTA, `docs/offers.md`);
- **Announce** (`giftAnnounce`): "You can now give friends 2 weeks of Silver"
  (`gift.announce.<unit>`, the term and tier from the catalog) and "Give a
  gift" to `/profile#gift`. Umami `gift-announce-shown` (the strip, once it
  is not dismissed) and `gift-announce-click` (its button): without them the
  announce's reach could not be told from the giver block's.

The strips' buttons are `btn btn-soft btn-sm` on the home page too, although
the web-ui CLAUDE.md gives `btn-pink` to homepage CTAs: the owner's decision of
2026-12-18.

The × hides a strip for good under its own key — `gift-announce-dismissed`,
`gift-ending-dismissed`, `gift-ended-dismissed` in `localStorage` — never
under the promo banner's `promo-dismissed`, which comes back after 14 days
(`lib/promoBanner.js` `initPromoBanner(banner, key, reshowDays)`;
`app/gift/strip.js` passes `data-dismiss-key` and `Infinity`, then puts the
date into the browser's zone). The price is not in the strip: `offer.Offer`
has none.

Under the gift's end strip the home page renders no promo banner
(`views/index.html`, where the strip renders and `giftStrip` is due): both
would offer the same plan's trial. The announce goes to paying givers, who
never see the banner: it keys on `paid_tier_id` (payers only), so manual
holders, who give since webhook migration 10, do not get it and find gifting
in the profile block (accepted 18.12). The cost: the strip's × is the
browser's and the banner's absence the server's, so once the strip is
dismissed the recipient sees neither until the strip's window passes (14 days
after the gift's end).

### Vault at the gift's end

"Saved in your Vault: 2 (12 GB). 7 days after the gift ends, this will be
deleted unless you subscribe. Files you uploaded to Vault yourself are stored
only there." — `gift.vault.saved`, `gift.vault.deleteAfter` (plural by days),
`gift.vault.ownFiles`, one partial for every place that says it
(`partials/gift/vault_saved.html`, `gift/vault_saved`: the sentence alone,
input `withContext $ *vault.VaultSaved`, nil renders nothing; the caller wraps
it in its own element under `{{ with }}`).

`vault.VaultSaved` (`services/vault/saved.go`): `Count` — the pledges whose
resource goes without them (other members' points short of `required_vp`,
counted with this pledge's points taken off while it is funded, so the same
rule holds before the end and after the defund; a resource others keep is
not in the line: nothing of it goes), `Bytes` — their points, a point a GiB (as `required_vp` is
counted), `DeleteAfter` — `VAULT_RESOURCE_EXPIRE_PERIOD`
(`(*vault.Vault).GetExpirePeriod()`), never a literal; `Size()` through
`helpers.Bytes` ("12 GB", U+00A0), `Days()` rounded up. `SavedOf` is nil when
no such pledge is left: no line. Without Vault (`vault.New` nil) there is
no line anywhere.

- **Tier card** (`Data.Gift.VaultSaved`): the profile already calls
  `GetUserStats` and takes its pledges (`SavedOf`), no second query. The
  line sits under the gift's end and only when the recipient does not pay
  (`Paying` false): "deleted unless you subscribe" is not true of a
  subscriber, and the end strip and the letter skip payers too.
- **End strip** (Ended everywhere, Ending on the home page only, not the
  announce): `giftVaultSaved $.Ctx.User`
  (`(*gift.Helper).GiftVaultSaved`), the last line of the strip's text, a
  `<span class="block">` inside the title's `<p>`: the strip is
  `flex-wrap`, and a block of its own would stand between the text and the
  button. `giftStrip` has no user, database or Vault, so the line is its own
  template function: `vault.LoadSaved` (read only, never `GetUserStats`,
  which writes the balance first) under `renderTimeout`, called only where an
  end strip is due — the recipient within 3 days before the end or 14 after.
  nil for an anonymous visitor (`&auth.User{}`, no ID), without Vault, or when
  the read fails (Warn with `user_id`; the strip goes without the line).
  Vault comes late: the template manager is built before `vault.New`, so
  `serve.go` calls `(*gift.Gifts).SetVault(v)` right after it — on `Gifts`,
  not the helper: `WithHelper` registers every method of the helper as a
  template function, and one without a result would panic `Funcs` at start.
  After the reap (`VAULT_RESOURCE_EXPIRE_PERIOD` past the end) the pledges
  are gone and so is the line.
  In the profile the ending strip goes without the line and does not read
  it (owner, 21.12): the tier card right below says it for the same
  non-paying recipient for as long as the gift lasts, and the strip can be
  dismissed while the card cannot. Once the gift has ended the card has no
  gift block, so the ended strip keeps the line there too. The page is the
  entry: `gift/strips` (home) and `gift/strips-profile` (profile) both render
  `gift/strips-on` with `withContext $ "home"|"profile"` (pinned by
  `TestStripEntryPerPage`).

The Vault page's legend for "Expiring" (`vault.pledges.expiringDesc`) says
the plan ended or went down, not that a subscription expired: a recipient
never had one (`services/i18n` `TestExpiringDescSaysPlanNotSubscription`).

### The ending letter

One letter a few days before the gift ends, the email side of the end strip
(`templates/notification/pass-ending.html`, `notification.Service.SendPassEnding`,
key `pass-ending`). Subject "Your Silver gift from a friend ends soon"
(`email.passEnding.subject`): "soon", not "in 3 days", since a run can be late.
The body: the tier and the gift's end (`giftUntil`, as the welcome letter: ISO
UTC, the reader's zone is unknown in mail); what happens after it — "your speed
goes back to 5 Mbps" from the catalog's free tier (`offer.FreeRateMbps`; no
catalog, no number) and API, WebDAV, S3 and devices stop working; how to keep
the tier — the promo plan's trial through `/trial?from=pass-ending-email` with
"Try 7 days free" (`email.passEnding.trial`/`trialCta`, plural by the trial's
days), only when `offer.StartsTrial`; without a trial or a catalog, "Choose a
plan" to `/donate`; files — uploads outside Vault stay, but over the free
limit no new ones (`email.passEnding.files`) — and the Vault line, the same
three keys as the strip (`gift.vault.*`, nil `VaultSaved` — no line). Every link carries
`utm_campaign=pass-ending`.

Who gets it: the daily cron `notification send` asks the webhook for the
passes that end in `[now, now+72h)` (`POST /pass/ending`,
`payments.PassClient.Ending`) and, for each, reads the account
(`models.GetUserByID`; gone — skipped) and its claims past both caches
(`claims.Fetch`). It mails only when the claims still show the gift
(`PassExpiresAt`) and the account pays for no tier under it (`PaidTierID == 0`)
— the rule of `EndNoticeFor`, so a recipient who started paying during the gift
gets neither the strip nor the letter. The address is `RecipientEmail`
(the notification address when confirmed). A failure for one recipient (bad
id, account read, claims, Vault, the send) is a Warn and a skip; only the
list failing is an Error for the step. The loop is `runPassEndings` in the
root `notification.go`, `sendPassEndings` its wiring.

Once per account, not once per pass: a pass is in the 72 h window on three
daily runs, and the first run to write its row wins. The notification row is the claim
and migration 82's partial unique index
(`notification_pass_ending_once_idx`, `user_id` where `key = 'pass-ending'`)
stops a second row from a run racing it; an earlier row of the key, mailed or
not, ends it (`sendOnce`, shared with winback). A send that fails after the row
is written is not retried — the entry is in the feed. A second gift to the same
account later gets no second letter.

Needs: the webhook pass client (`WEBHOOK_SERVICE_HOST`) and a claims provider;
without either the step logs it at Info and writes nothing. The catalog
(`USE_PAYMENTS`) and Vault are optional: the letter goes without the speed and
the trial, or without the Vault line. `FRIENDS_PASS` does not gate it, as it
gates no recipient's view (§ «What the flag does not gate»): gifts already
given still end where giving is off. A webhook without the pass config
answers 503: the step logs an Error that day.

Dev preview: `GET /notifications/preview/pass-ending?lang=ru` (`tier=`,
`catalog=0`, `vault=0`), not registered under `GIN_MODE=release`.

## Where things are

| File | What |
|---|---|
| `handlers/gift/gifts.go` | the flag, the gate, the start log, the catalog read, `SetVault` |
| `handlers/gift/claims.go` | `RecipientFor`, `EndNoticeFor`, `Announce`, the template helper (`giftAnnounce`, `giftStrip`, `giftVaultSaved`) |
| `handlers/gift/handler.go` | `/gift/<code>`: GET peek, POST redeem, refusal groups |
| `templates/views/gift/get.html`, `app/gift/page.js` | the gift page and its preview tags; local dates and impressions |
| `handlers/gift/giver.go` | `Giver` (the giver block's state), `POST /profile/gift/link`, its limiter |
| `templates/partials/profile/gift.html`, `app/profile/gift.js` | the giver block; local dates, impressions, copy |
| `templates/partials/profile/tier.html`, `app/profile/tier.js` | the recipient's branch of the tier card; local dates |
| `services/vault/saved.go`, `templates/partials/gift/vault_saved.html` | `VaultSaved`, `SavedOf`, `LoadSaved` (read only); the Vault line of the gift's end |
| `templates/partials/gift/strips.html`, `app/gift/strip.js` | the end strips and the announce (home, profile); dismissed for good, local dates |
| `services/payments/pass.go` | `PassClient`: `/pass/giver`, `/pass/link/{id}`, `/pass/peek`, `/pass/redeem`, `/pass/ending` (`Ending`) |
| `services/notification/pass_ending.go`, `templates/notification/pass-ending.html` | the ending letter: `SendPassEnding`, `PreviewPassEnding` |
| `notification.go` (root) `runPassEndings`, `sendPassEndings` | the letter's step in the daily `notification send` |
| `migrations/82_notification_pass_ending_once.up.sql` | one `pass-ending` row per account |
| `services/offer/pass_term.go` | `DisplayTierName` ("silver" → "Silver"), `PassTerm` (weeks when the days divide by 7, else days) |
| `services/auth/first_seen.go` | `SharedAccount` (the gate's per-user check: `OVERRIDE_USER_EMAIL`); `AccountFirstSeen` — `account_first_seen_at` for `/pass/redeem`: the earliest of the account row and every SuperTokens third-party and passwordless user with that email; a core error means unavailable, never "no other users" |
| `services/claims/context.go` | the only readers of `Context.pass`: `PaidTierID`, `RealTierName`, `PassExpiresAt`, `PassEndedAt`, `PassUnknown` |
| `handlers/event/user.go` | `user.updated` by `user_id`: refresh by email and Patreon id, the real tier to `"user".tier`, Vault (`pass.redeemed` creates the balance row, others only update one); `pass.redeemed` sends `gift-welcome` (`docs/onboarding.md`); an unknown id is acked; `pass.ended`/`billing.expired` never create an account; winback held while a gift wins |
| `services/vault/vault.go` `UpdateUserVP`, `vault.go` `resyncUserVP` | `PassUnknown` (the pass could not be read) never lowers a Vault balance; the reaper's resync (`vault reap`) skips such users and counts them in `skipped` (`docs/vault.md`, «Balance resync») |
| `services/web/localtime.go`, `lib/localDate.js` | dates: `<time data-localize-date>`, rewritten into the browser's zone (`docs/i18n.md`, «Dates») |
