# Link Patreon

A signed-in user binds the Patreon account they pay from to the account they
use.

## Why

Patreon finds a tier for an account by `patreon_user_id`, then by email
(claims-provider). `patreon_user_id` used to appear only through "Sign in with
Patreon", so a patron who paid with an email other than their account's got no
tier. Support's answer was "sign in with Patreon", which works by creating a
second account: the library, the Stremio addon and Vault stay on the old one.

A paying patron's account found **by email** goes unused about 2.6 times as
often as an account that signed in with Patreon (measured 2026-12-11); on a
trial, about 10 times. The excess is patrons whose perks landed on an account
they never open.

"Trace of use": any row in `library`, `access_token`, `stremio_addon_url`,
`stremio_settings`, `user_settings`, `watch_history`, `movie_watchlist`,
`series_watchlist`, `vault.pledge` (`models.AccountUnused`).

## Flow

Mounted by `handlers/patreonlink.RegisterHandler` only when all three are
configured: the Patreon OAuth client (`auth.PatreonLinkConfigured`:
`PATREON_CLIENT_ID` and `PATREON_CLIENT_SECRET`), a tier provider
(`claims.HasProvider`: `CLAIMS_PROVIDER_SERVICE_HOST`), and Postgres
(`pg.Get() != nil`). By configuration, not reachability: a provider that is
down still mounts the flow and yields `linkedPending`. Without a provider,
claims answer a made-up "free", which the banner would present as "no
membership on this Patreon account" although nobody asked Patreon. All
routes (link, callback, unlink) are behind `auth.HasAuth`. When the gate is
closed, one info line at startup (`patreon link is off`, field `missing`)
names what is missing: `Patreon OAuth client`, `claims provider`,
`Postgres`. Otherwise the profile button, the `/donate` hint and the welcome
hint just are not there.

1. `GET /profile/patreon/link` — where the `/donate` hint, the end of a free
   Vault copy (`docs/rewards.md`), the letters and the return from `/login`
   lead. It starts nothing: a confirmation page
   (`templates/views/patreonlink/confirm.html`, keys
   `profile.patreon.confirm*`) names the signed-in account's email and holds a
   POST form with the CSRF token. Another site can make a browser open this
   URL; if the GET went straight to Patreon, it would bind whatever Patreon
   account that browser is signed in to, to whatever Webtor account it is
   signed in to. The account's email is never empty (`"user".email` is
   `NOT NULL`, and every sign-in path resolves one), so the page has no
   variant without it.
2. `POST /profile/patreon/link` — the profile button and the confirmation
   page's button, both with `_csrf` (a POST without it is the CSRF
   middleware's 400). 32 random bytes in hex go into the session under
   `patreon-link-state`, the user id under `patreon-link-user`; 302 to
   `https://www.patreon.com/oauth2/authorize?response_type=code&client_id=…&redirect_uri=…&scope=identity&state=…`.
3. `GET /profile/patreon/callback` — the state and the user id are read **and
   deleted** from the session before any check, so a callback URL works once.
   - `error=access_denied` (the user said no on Patreon's screen) → back to
     `/profile`, no banner. Any other `error` → failed, logged.
   - No state in the session (link opened in another browser, an old URL from
     the history), a different one, or a state saved for another account than
     the one signed in now → failed, warning in the log (`same_user` tells the
     last case apart). Patreon is not called and nothing is linked.
4. `linker.complete` (L2, `link.go`):
   - POST the code to `https://www.patreon.com/api/oauth2/token`
     (`grant_type=authorization_code`, `code`, `client_id`, `client_secret`,
     `redirect_uri`), then `auth.FetchPatreonIdentity` — the same identity call
     the sign-in uses. Only the Patreon user id is needed; an identity without
     email (Apple ID) links fine. Both calls share a 20 s timeout.
   - `models.LinkPatreon` in one transaction: clears this `patreon_user_id`
     from any other account, sets it and `patreon_linked_at = now()` here.
   - The sign-in cache is dropped for the new Patreon id and for the id the
     account held before, if another (see "The sign-in cache" below).
   - `linker.resync`: `claims.Refresh` with the account's email and the new
     Patreon id, then the real tier — without a Friends Pass gift,
     `claims.RealTierName` — is written (`UpdateUserTier`) and Vault points
     recalculated (`UpdateUserVPIfExists`, when Vault is on) — as the Patreon
     event handler does. Writing the tier here means the next Patreon event
     does not see a free → paid step and does not send the tier welcome a
     second time. No mail is sent on linking.
5. 302 to `/profile?err=<key>` (with the language prefix):

| Outcome | Key | Link saved |
|---|---|---|
| Paid tier | `profile.patreon.linkedPaid` | yes |
| Tier is `free` (no active membership on this Patreon account; a Friends Pass gift counts as free) | `profile.patreon.linkedFree` (also says Patreon sign-in now opens this account, and that a membership started a minute ago may take a few minutes to show: the webhook DB's member view lags each Patreon event by one full refresh, and most links come right after paying). Not shown beside the payment declined notice (`Data.Declined`): "refresh in a few minutes, relink" is wrong for a declined card | yes |
| claims-provider did not answer | `profile.patreon.linkedPending` | yes; the next page asks again (claims cache is 1 min, and the key with the new id is fresh). The error is logged as a warning (`patreon link: linked, tier not read`) |
| Token exchange or identity call failed, state mismatch (including a state saved for another account), no code | `profile.patreon.failed` | no |
| Denied on Patreon's screen | none | no |
| The browser opens the callback again with the state its first request took (browsers often send it twice within a second) | none: the first request reports the result | — |

After the link is saved, a failed tier or Vault write is logged but the key
still reflects the tier: the claims middleware resyncs the tier on the next
request, and the Vault page recalculates points on render. Tokens and codes
are never logged; a refused exchange logs Patreon's status and up to 256 bytes
of its error body.

## Analytics (Umami)

Clicks (`data-umami-event`, wired by Umami itself):

- `profile-patreon-link` — the button on a free tier card in the profile (the
  POST that starts the flow).
- `donate-patreon-link` — the text link under the Patreon card on `/donate`
  (it leads to the confirmation page).
- `patreon-link-confirm` — the button on the confirmation page.
- `profile-patreon-unlink` — Unlink on a linked account's tier card (leads to
  the unlink confirmation page).
- `patreon-unlink-confirm` — the button on the unlink confirmation page.

Impressions (`data-umami-impression` on the result banner in
`templates/partials/profile/tier.html`), one per result shown:

- `patreon-link-paid` — `profile.patreon.linkedPaid`.
- `patreon-link-free` — `profile.patreon.linkedFree`; not sent beside the
  payment declined notice, which hides that flash (`docs/analytics.md`).
- `patreon-link-failed` — `profile.patreon.failed`.

`linkedPending` and `unlinked` have none. Nothing sends an impression on its
own: each banner includes `app/private_refusal.js`, the generic av binding
that runs `trackImpressions` (`lib/impression.js`) on the element its script
sits in (`handlers/profile/tier_section_test.go` pins it).

## `patreon_linked_at`

Set only by `LinkPatreon`. It separates an account the patron chose from one
`GetOrCreateUser` made out of a Patreon sign-in (both carry
`patreon_user_id`):

- **The email is never rewritten.** Sign-in with Patreon used to overwrite the
  email of the account found by `patreon_user_id` with Patreon's. For a linked
  account it does not, so the user still signs in the way they always did
  (email, Google).
- **Sign-in with Patreon leads to the linked account**: `GetOrCreateUser`
  looks up `patreon_user_id` before email. No membership is required: an
  owner decision (2026-12-11) — a user may link first and subscribe later;
  the profile then says there is no membership yet.
- **The link is never replaced by a sign-in.** A Patreon sign-in with another
  Patreon account whose email matches the linked account finds it by email
  (step 2 of `GetOrCreateUser`) and gets it unchanged: the id the user linked
  stays. Only Unlink or a new link changes it. The profile and the `/donate`
  hint offer "Link Patreon" only to an account without a link; an old letter's
  URL still reaches the confirmation page, and that link replaces the old one.
- **The second account stays paid** while it has the Patreon email:
  claims-provider looks up both id and email and takes the higher tier. One
  payment, two paid accounts — accepted by the owner (2026-12-11).
- `patreon_user_id` is unique among non-null values (migration 79), which is
  why `LinkPatreon` moves the id rather than copying it.
- Exported in the GDPR data export.

## Patreon events after a link

`handlers/event/user.go` (`user.updated`) syncs the tier, sends the tier
welcome and the winback letter, and recalculates Vault points. Which account
it does that to (`pickAccount`):

1. Claims by the event's email, as before (`claims.Get`, cached a minute). The
   answer carries the patron's Patreon id (`Context.PatreonUserId`) — **only
   while the membership is active**: claims-provider has the id from active
   members alone.
2. An account linked to that id (`models.GetUserByLinkedPatreonID`: the id
   **and** `patreon_linked_at`) gets the event. Its tier is read again with
   its own email and Patreon id through `claims.Refresh`, not `Get`. That
   drops only web-ui's own one-minute entry, which the user's page views keep
   warm. claims-provider keeps its own per-key cache (about 60 s), so the
   event can still read a tier up to a minute old. No account is looked up or
   created by the event's email, so the account with Patreon's email (if any)
   is not touched by the event — it stays paid through claims-provider's email
   match, as accepted.
3. Otherwise the account is found or created by the event's email
   (`GetOrCreateUser`, `isNew` when created). An account that only signed in
   with Patreon is not "linked" and goes this way.

**Not every event of a linked patron reaches the linked account.** An event
that ends a membership (declined, former patron, `members:delete`) has no
Patreon id in its claims, so it takes step 3: it lands on the account with
the Patreon email, or creates one. The linked account's tier is corrected by
the claims middleware on its next page view, and its Vault points by the next
`vault reap` resync (hourly in production). A renewal welcome can be missed:
if the patron does not visit between the cancel and the renewal, the linked
account still holds the paid tier when the renewal event arrives, and
`welcomeNeeded` sees no step from free. The root fix is for the webhook to
carry the Patreon user id in `user.updated` and for `pickAccount` to prefer
it; that is a follow-up outside this branch.

A claims failure returns the error and the event is delivered again, as
before. Events without email (Apple ID patrons) are still dropped: the linked
account's tier follows on its next page through claims by id.

### The link hint in the tier welcome

The welcome gets a block "Already use Webtor with another email?" — the
membership's email (`PatreonEmail`) and a link to `/profile/patreon/link`
(anonymous visitors pass `/login` and come back) — when all hold
(`unlinkedHint` + the gate in `userUpdated`):

- the link flow is mounted here (`patreonlink.Enabled`, so the link never
  points at a missing route);
- `source` is `patreon` (crypto payments carry no Patreon email);
- the account is not linked (step 2 above);
- the event created the account, or it has no trace of use
  (`models.AccountUnused`, the measurement's criterion). The check is a query
  and runs only for a welcome where the first three hold and the account
  existed before the event; if it fails, it is logged as a warning and the
  letter goes without the block.

No separate letter or dedupe key: the block rides in the welcome, which goes
once per tier. Keys `email.patreonLink.*`; preview
`/notifications/preview/tier-welcome?unlinked=1`.

**Hint letters go out in English by construction.** The letter's language is
`user_settings.lang` (`AccountLang`), and an account that gets a hint has no
`user_settings` row: any row counts as use (`models.AccountUnused`), and the
settings middleware writes one on the first signed-in page view. So the
welcome with the hint, and the one-off letter below, render in `en`; the other
locales' `email.patreonLink.*` reach a mailbox only through the preview.

## One-off letter to patrons already affected

`./server notification patreon-link-hint [--send]` mails the patrons whose
Patreon email landed on an account nobody uses, telling them to link Patreon
to the one they do use (keys `email.patreonLink.*`, template
`patreon-link-hint.html`, journal key `patreon-link-hint`).

The input is a list of user ids, one per line, on stdin. The list comes from a
read-only query the owner runs against the database; the command does not
build it. The query lists only accounts created **before the deploy**: a
ghost account made after it already got the hint in its tier welcome, and the
command does not look at the welcome's journal entry. Blank lines and
surrounding spaces are ignored; an unparsable line is skipped as `bad id`.

Run it without `--send` first. That is a dry run: one line per id,
`<id> send a***@example.com` or `<id> skip <reason>`, then a totals line, and
nothing is mailed. Emails are masked on stdout, so that output can be pasted
into a chat. Then run the same list with `--send`. With `--send` the mailer
also logs every full recipient address to stderr (`email sent successfully`
at info), and a `send error` line can carry the SMTP server's reply, which
often names the recipient. To paste the output, run with `2>/dev/null` and
paste stdout only; check a `send error` line before pasting it.

It re-checks every user itself, so a stale list is safe: skipped are missing
users, `PatreonLinkedAt` set, a patron who has since linked their Patreon id
to another account with the button (`patreon linked elsewhere`: the id comes
from the same claims answer, `Context.PatreonUserId`, and
`models.GetUserByLinkedPatreonID` names an account other than the listed one),
an account that has since been used
(`models.AccountUnused`), a free tier by the claims provider (asked with the
user's email and Patreon id), an undeliverable email, and, with `--send`, an
account that already has a mailed `patreon-link-hint` entry (`already-sent`:
the letter goes at most once per account, ever). A claims error for a user is
a skip `claims error: ...`, never read as free; the command then exits
non-zero with the count. `--send` without SMTP configured fails before stdin
is read. Letters go out sequentially. A letter whose SMTP send failed leaves an unmailed journal entry; a re-run mails that same entry (no second row), so re-running the list retries what did not leave.

## Redirect URI

`<DOMAIN>/profile/patreon/callback` (`DOMAIN` with its scheme, as in mail
links). It must be added to the OAuth client's redirect URIs on Patreon, next
to the sign-in's `/auth/callback/patreon`. Until then the authorize step
fails on Patreon's own error page: an unregistered `redirect_uri` is never
redirected to, so the user does not come back, sees no
`profile.patreon.failed`, and web-ui logs nothing. Only a failure at the
exchange step reaches the callback, shows `profile.patreon.failed` and logs
Patreon's error body. So no `patreon link: failed` lines does not mean the
URI is registered: after adding it, link once yourself.

## Status, unlink and sign-in routing

The profile's tier card shows where "Sign in with Patreon" lands, at any tier,
whenever the flow is mounted (`templates/partials/profile/tier.html`, from
`auth.User.PatreonUserID` and `PatreonLinkedAt`):

| Account | Shown |
|---|---|
| Linked with the button (`patreon_linked_at` set) | "Patreon linked on <date>" (UTC, ISO) and "Signing in with Patreon opens this account"; on the free tier also "no active membership yet, your plan appears once you subscribe", except beside the payment declined notice (`Data.Declined`), where it is not true. An Unlink button. No "Link Patreon", here or in the `/donate` hint: unlink first to link another |
| Patreon id from a Patreon sign-in (`patreon_linked_at` null) | "Signing in with Patreon opens this account". No Unlink: the next Patreon sign-in would attach the id again by email. "Link Patreon" stays on the free tier |
| No Patreon id | "Link Patreon" on the free tier, as before |

The card never says the tier comes from Patreon: it may come from the email
(a manual tier).

Beside the payment declined notice (a patron whose card Patreon declined,
`Data.Declined`, `docs/analytics.md`) "Link Patreon" is not offered either:
the notice's button to Patreon is the right step, and the plan comes back
by itself once a payment goes through.

Unlink follows the link's pattern:

1. `GET /profile/patreon/unlink` — a confirmation page
   (`templates/views/patreonlink/unlink.html`, keys
   `profile.patreon.unlink*`) naming the account. No side effects.
2. `POST /profile/patreon/unlink` with `_csrf` — `models.UnlinkPatreon`
   clears `patreon_user_id` and `patreon_linked_at` on the signed-in account,
   only where `patreon_linked_at` is set, and returns the id it cleared. Then
   `linker.resync` reads the tier by email alone, writes it and recalculates
   Vault points, and the sign-in cache is dropped for that id (after the
   tier: the SuperTokens client has no timeout). 302 to
   `/profile?err=profile.patreon.unlinked`. Nothing linked (a second press, an
   account from a Patreon sign-in): 302 to `/profile`, no banner. A database
   failure is the error page. A failed tier or Vault write after the unlink is
   a warning (`patreon unlink: unlinked, tier not synced`); the claims
   middleware resyncs on the next page.

After an unlink a Patreon sign-in (email E, id P) goes back to the state
before the link: `GetOrCreateUser` finds no account by P, finds the account
with email E and attaches P there, or creates one
(`TestUnlinkGivesPatreonSignInBackToTheEmailAccount`). When E is the
account's own email, that is the same account again, with P attached as by a
sign-in (no Unlink then). The confirmation page says it this way, true in
either case. A browser that signed in **with Patreon** and unlinks moves to
the account with email E on its next page (the confirmation page says so
too): its session is the Patreon sign-in.

**The sign-in cache.** `services/auth` remembers which web-ui user a
SuperTokens user resolved to for 10 minutes (`userIDs`), in each web-ui
process. Two drops keep a moved Patreon id from landing on the old account:

- After a link or unlink, `auth.ForgetPatreonSignIn` asks SuperTokens for the
  user that signs in with that Patreon account
  (`thirdparty.GetUserByThirdPartyInfo`, tenant `public`, third party
  `patreon`, the Patreon user id) and drops its entry **on the replica that
  served the request**. Without SuperTokens it does nothing. If the call fails,
  the flow goes on with a warning (`sign-in cache not dropped`), and a session
  already open there keeps the old account for up to 10 minutes. The error
  text leaves out the core URL, which carries the Patreon id.
- Every third-party sign-in drops its own entry on the replica it lands on
  (`forgetOnSignIn`), which serves the session's next requests (ingress cookie
  affinity). So a new "Sign in with Patreon" after a link or unlink opens the
  new account wherever it lands.

What stays: a session that was already open on another replica (another
browser or device) keeps the old account for up to 10 minutes
(`userIDsExpire`). The `ponytail:` note on `ForgetPatreonSignIn` names the
upgrade (broadcast the drop, or a shorter expiry).

## Code

- `handlers/patreonlink/handler.go` — L1: routes, the confirmation page, state bound to the user, redirects, logging.
- `handlers/patreonlink/link.go` — L2: authorize URL, code exchange, linking,
  unlinking, tier and Vault sync (`resync`).
- `models.LinkPatreon`, `models.UnlinkPatreon`, `models.GetUserByLinkedPatreonID`,
  `models.AccountUnused` — `models/user.go`.
- `handlers/event/user.go` — `pickAccount`, `unlinkedHint`; the hint's copy in
  `templates/notification/tier-welcome.html` (`TierWelcome.Unlinked`).
- `auth.FetchPatreonIdentity`, `auth.PatreonLinkConfigured` —
  `services/auth/patreon.go`; `auth.ForgetPatreonSignIn` — `services/auth/auth.go`.
