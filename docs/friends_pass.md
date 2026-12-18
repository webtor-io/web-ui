# Friends Pass

A paying member gives a friend a link; the friend opens `/gift/<code>`, signs
in and activates a time-limited membership on the gift's tier. When it ends,
the account is back to what it really pays for. Design: the Friends Pass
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

- `GET /gift/:code` — `/pass/peek`; activates nothing (messenger previews and
  mail scanners open links). Anonymous: the link's gift and a sign-in button
  (`?sign-in=1` → `/login?from=gift`, back to the same link); signed in: the
  confirmation. A code not shaped like one (`[A-Za-z2-7]{26}`) is "not found"
  without asking the webhook.
- `POST /gift/:code` (CSRF) — `/pass/redeem`, then `claims.Refresh` and,
  when Vault is configured, `vault.UpdateUserVP` on the same pod, so the
  success screen and the next request already see the tier and its Vault
  balance. The email in the redeem
  body is the account's email verbatim — the string claims-provider is asked
  with — and `account_first_seen_at` is `auth.AccountFirstSeen`.
- `POST /profile/gift/link` — the giver creates a link; 404 without `Giving`.

Both `/gift` answers are `Cache-Control: private, no-store` and
`X-Robots-Tag: noindex`. Every page `/gift` renders is a 200, refusals and
"unavailable" included; only the step to sign in is a redirect.

A gift's tier and term on `/gift` and on success come from the link
(`/pass/peek`, the `/pass/redeem` answer), never from the catalog: a link
keeps what it was made with. What the tier includes is
`donate.TierBenefits` over the catalog's tier row; without a catalog there is
no list.

## Failure reads as "unavailable"

`/pass/*` has no auth, like `/invoice`: web-ui calls the webhook at its
cluster address, and the only protection is the webhook ingress's path
whitelist (spec §6.2 «Доступ»; `/pass` is never added there). A refusal by the
rules is `200 {"ok":false,"reason":…}` and gets its own text; any non-200 or
network error is "temporarily unavailable", never a 500 and never a refusal.
A SuperTokens error while reading `account_first_seen_at` is the same
"unavailable", and nothing is redeemed after it.

The link code never reaches web-ui's logs or Umami; the email never reaches
the logs.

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

## Where things are

| File | What |
|---|---|
| `handlers/gift/gifts.go` | the flag, the gate, the start log, the catalog read |
| `handlers/gift/claims.go` | `RecipientFor`, `EndNoticeFor`, `Announce`, the template helper |
| `services/payments/pass.go` | `PassClient`: `/pass/giver`, `/pass/link/{id}`, `/pass/peek`, `/pass/redeem` |
| `services/offer/pass_term.go` | `DisplayTierName` ("silver" → "Silver"), `PassTerm` (weeks when the days divide by 7, else days) |
| `services/auth/first_seen.go` | `SharedAccount` (the gate's per-user check: `OVERRIDE_USER_EMAIL`); `AccountFirstSeen` — `account_first_seen_at` for `/pass/redeem`: the earliest of the account row and every SuperTokens third-party and passwordless user with that email; a core error means unavailable, never "no other users" |
| `services/claims/context.go` | the only readers of `Context.pass`: `PaidTierID`, `RealTierName`, `PassExpiresAt`, `PassEndedAt`, `PassUnknown` |
| `services/web/localtime.go`, `lib/localDate.js` | dates: `<time data-localize-date>`, rewritten into the browser's zone (`docs/i18n.md`, «Dates») |
