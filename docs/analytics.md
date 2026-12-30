# Umami context

Page views and events go to Umami through `assets/src/js/lib/umami.js`, set up
in `assets/src/js/app/layout.js`. What rides along with them comes from
`assets/src/js/lib/trackContext.js`.

## Session id

On pages rendered through `layout.js` every pageview, event and identify call
carries `id`: the gin session cookie id (`window._sessionID`, rendered in
`<head>`) hashed to a UUID v5 by `lib/umami.js`, the way the upstream tracker
keeps its `identity`. Umami keys the session by that `id` when present, else
by ip + user agent + month, so:

- Since this change (2026-10-16) events and `session_data` (`tier`,
  `ft_source`, …) share one session. Before it only `identify` sent the id and
  landed in a shadow session with zero events (7 of 43,598 event sessions in
  two days had any session data). Events before the deploy sit in ip + UA
  sessions and never join any `session_data`; the identify-only sessions have
  the same key as the post-deploy ones, so they live on and collect the events
  of returning cookies — a session's `created_at` may predate its first event.
- One browser is one visitor for the cookie's life (30 days, reset on every
  session save, `handlers/session/handler.go`; across IP and UA changes), not
  per ip + UA per calendar month. A new session is given 3 days, and its first
  page asks for the 30 (`GET /session/keep`, `layouts/main.html`): a client that
  runs no scripts and saves nothing comes back after 3 days as a new visitor,
  and it is not in Umami anyway. Expect ≈20% fewer visitors on ranges of a
  few days (30.9k cookie sessions against 38.8k ip + UA sessions in the same
  two days); the gap grows with the range length (ip + UA sessions re-key on
  every IP change and on the monthly salt, the cookie does not), and the
  main-site figure is somewhat smaller because embed viewers stay ip + UA
  sessions and sit in the 38.8k. Not measured on prod yet. Per-visit metrics
  (bounce, duration) go by `visit_id`; `session_id` is for funnels and
  `session_data` joins.
- The `session` row (country, region, city, browser, os, device, screen,
  language) is written at the first hit of the cookie and never updated
  (`createSession … ON CONFLICT DO NOTHING`). Umami's Countries/Browsers/OS/
  Devices breakdowns and any SQL joining `session` read first-seen values for
  the cookie's life — a VPN hop, a browser upgrade or a new monitor does not
  move the session. With ip + UA keying the row was at most a month old and
  the UA matched by construction. The retention CronJob
  (`infra/helmfile/charts/umami`) deletes `session` rows older than three
  months; a cookie that outlives its row is re-created on its next tokenless
  hit, so first-seen values refresh about every three months.
- `session_data` is upserted per key (Umami 3.1.0 `saveSessionData`), so the
  post-auth re-identify in `nav.js`, which carries no `ft_*` keys, leaves the
  first touch in place. Re-check on an Umami upgrade.
- The tracker also keeps the `x-umami-cache` token from each reply, as the
  upstream one does. The token is a closure variable and dies with the page,
  so it holds the 30-minute visit only within one page's lifetime (SPA
  navigations, events); a new full page load (SSR entries, the Patreon return)
  has no token and starts from the hour-bucket `visit_id`, exactly like the
  upstream tracker. Before this change the token was the whole JSON reply and
  was ignored, so every hit re-created the session and the visit was the hour
  bucket. What this does to the visit count is unmeasured until checked after
  the deploy.
- No `id`, ip + UA session as before, in three cases: analytics disabled; the
  cookie store (no `REDIS_*`, i.e. self-hosted without redis), where
  `sessions.ID()` is always empty — with the redis store the first request
  already has an id (`services/api/session_id_test.go`); and the embed
  (`app/embed/check.js`, `embed/index.js`) which inits the tracker without
  `id` **on purpose**: a third-party iframe gets a fresh gin session per load
  (Safari ITP), so an id there would be one visitor per load. Hence `/embed`
  pageviews and `play-embed` never join `session_data`, and a browser that
  both watches an embed and visits the site is two visitors.

## Magnet pages

A magnet page is sent as its bare path — `/magnet:` (also `/ru/magnet:`, and
the browser's `magnet:` handler, which encodes the whole magnet into the
path), `/ext/magnet` — as the page and as the next page's referrer: its
address is the magnet, and a private tracker's passkey is part of a tracker
URL. The report confirmation page (`/support/confirm?t=…`) goes the same
way: its token confirms the report (`docs/support.md`). Every other page
keeps its query, less `own=`: the token a link's load signs for the session
(`/<hash>?own=…`, README «Who may open a resource page»), which the async
path pushes into the address before the server's 302 drops it (the page's
script then replaces the entry without it, `dropOwnToken`). Before
2026-11 these rows carried the whole magnet. See
`docs/private_torrent_logs.md`.

The magnet card's own events carry no link either: `magnet-failed-shown`
sends kind and timing, `magnet-private-shown` and `magnet-private-upload` the
name alone (`TestMagnetErrorCardRenders` pins both), and the page they fire on
is cut as above.

## Private torrent refusals

rest-api's refusal of a private torrent is shown by one partial
(`partials/private/refusal`): on the resource page (`views/resource/private`,
a 403 from rest-api) and in the load job's card. Its events carry no user
data and no tracker:

- `private-refused-shown` `{code, reason}`: any refusal shown, with
  rest-api's code and reason as they came (`private_torrent` / `sign_in`,
  `private_tracker_refused` / `key`, …). One event for every case: there is
  no separate event per way out (sign in, upload). Declared on the card
  (`data-umami-impression`) and sent by `app/private_refusal.js` through
  `av`, which runs after `layout.js` has set `window.umami`: on a full page
  load (a shared link, a reload) as well as after an async swap. An inline
  script would run while the page is parsed, before umami exists, and lose
  it. Like every impression (`lib/impression.js`) it is sent once per page
  load per `{code, reason}`: a re-render is not a second refusal, another
  refusal is. `{code: upload, reason: sign_in}` is not rest-api's: it is the
  sign-in prompt `lib/drop.js` shows a guest who dropped their own files (or
  pressed "Upload a folder") on the home page or a tool page, where uploads
  need an account: one line and a "Sign in" button where a signed-in user's
  upload shows its progress, not the refusal card. The prompt waits in a
  `<template>` and `lib/drop.js` counts it when it is shown, once per page
  load; it carries no script.
- `private-reupload-upload`: a `.torrent` file picked in the refusal's upload
  (a signed-in user without a record, or a tracker that refused or names
  nothing usable). A click that ends in "cancel" is not counted.

`TestPrivateRefusalPartialRenders` pins both; `lib/privateRefusal.test.js`
pins the full-load order.

The Save to Vault modal counts its own refusals of a private pledge, the same
way (`data-umami-impression`, `app/private_refusal.js`):

- `vault-private-refused-shown` `{code, reason}`: `{code: private_torrent,
  reason: no_record}` when a pledge came back refused because the user never
  added the torrent with their own tracker. The warning shown above the Store
  button of a private torrent is not counted. `TestPledgeModalPrivate` pins
  both.

## Uploads

The uploader (`lib/upload.js`) sends two events through `window.umami.track`;
no template declares them:

- `upload-start` `{files, sizeBucket, add}`: the first part of a run was
  accepted (PUT 204 or 201). `files` is the number of files dropped,
  `sizeBucket` their total size (`<100M`, `<1G`, `<10G`, `10G+`), `add` is 1
  for "Add files" on an upload's page (a resumed upload included), else 0.
- `upload-end` `{result, sizeBucket, minutes, add}`: once per run, on every
  way out. `result`: `done` (every file stored), `quota` (no token: the
  space is full), `size` (the space ran out mid-upload), `gone` (the upload
  can no longer be written: deleted, evicted, saved to Vault), `auth` (the
  session ended), `errors` (anything else, failed files included).

A run stopped before its first byte (`quota`) has an end and no start; a
closed tab has a start and no end: abandoned runs = starts − ends, by
session. A browser that blocks Umami sends neither.

The properties are numbers and buckets only: no id, no file or folder name.
The event's URL is the page's, as with a page view: on an upload's page it
carries the upload's id and `?pwd=/<name>/<folder>`.

`upload_reserve` (web-ui database) is the exact count of uploads started
and of their reserved size: the first token writes the row and deleting the
upload does not remove it. The events add what the server cannot see:
whether a run finished, how long it took, why it stopped.

There is no event for "saved to Vault". Uploads saved right now (a deleted
upload leaves this count: its pledge goes with it; a pledge that lost its
funding is not counted: the page says "Not saved" then):

```sql
SELECT count(*) FROM vault.pledge p JOIN upload_reserve r USING (resource_id, user_id)
WHERE p.funded;
```

The way to it, by the existing Vault events on an upload's page.
`vault-clicked` counts presses, not opened forms: it is also sent when the
press was held back because an upload was running in the tab (a toast is
shown instead of the form). The step that means "the form was open" is
`vault-store-confirmed`:

```sql
SELECT event_name, count(*) AS events, count(DISTINCT session_id) AS sessions
FROM website_event
WHERE website_id = '<website>' AND event_type = 2
  AND event_name IN ('vault-clicked', 'vault-store-confirmed', 'vault-pledge-confirmed')
  AND url_path LIKE '%/9c5db5752b7c0%'
  AND created_at > now() - interval '7 days'
GROUP BY 1;
```

The owner's "this upload is gone" page — the home page under a 404, with
`upload.gone` above the form — is counted:

- `upload-gone-shown`, no properties of its own (the common ones go with
  it, as with every event: see "On every event and identify call"):
  declared on the error block (`data-umami-impression` on `#index-error`,
  for that key only) and sent by `app/private_refusal.js`, like the
  refusals above; once per page load.
  Only the owner is shown that text; anyone else gets the plain 404. A
  hand-typed `/?status=error&err=upload.gone` shows it to anyone and is
  counted too. The event's URL is the page's: the id of the upload that is
  gone. `TestUploadGoneImpression` pins the markup.

The share of regret: sessions that found an upload gone against sessions
that finished one, over the same period. The event is the text shown to
the owner, not an eviction: it also counts an upload whose run broke off
before its first part reached the seeder (a closed tab, a lost
connection). The first token has already made its row in the owner's
list, there is no folder behind it, and its page says the same words. The
event has no properties of its own, so the two cannot be told apart, and
how many such runs there are has not been measured: read the share as an
upper bound of regret. It is a ratio of two flows, not a cohort. Filter
`event_data` by the same window, or the query times out:

```sql
WITH ev AS MATERIALIZED (
  SELECT event_id, event_name, session_id FROM website_event
  WHERE website_id = '<website>' AND event_type = 2
    AND created_at >= '<from>' AND created_at < '<to>'
    AND event_name IN ('upload-gone-shown', 'upload-end')),
done AS (
  SELECT DISTINCT ev.session_id FROM ev
  JOIN event_data d ON d.website_event_id = ev.event_id
    AND d.data_key = 'result' AND d.string_value = 'done'
    AND d.created_at >= '<from>' AND d.created_at < '<to>'
  WHERE ev.event_name = 'upload-end')
SELECT
  (SELECT count(DISTINCT session_id) FROM ev WHERE event_name = 'upload-gone-shown') AS gone_sessions,
  (SELECT count(*) FROM done) AS done_sessions;
```

## View scripts that outlive their element

`view-script-detached` (`lib/asyncView.js`, props `name` — the script's path
without `.js` — and `started`): a view's script ran after its `<script>`
element had left the document, its view rendered again while the script was
still loading. Before 2026-12-10 `av()` threw on the missing parent and, as
`executeScriptElements` runs a script once per page, that view never started
on the page again: the demo's player stayed hidden behind "Starting the
player" (owner, Chrome 158, `action/stream`). Now the view is started where
it is in the document (`started: true`) or by the next render's
`async:<name>` event. What renders the view again that early is not known:
the count says how often, and on which script.

## The demo and the translation upsell

Three events added 2026-12-15 (owner): the steps before the clicks that were
already counted, so each click has a denominator. `demo-menu-opened` has
no properties of its own, `demo-end-shown` has `kind` (events from before it
was added have none),
`subtitle-offer-closed` has `lang`, `kind`, `how` (below); the common ones go
with all three ("On every event and identify call"); no id, no item, no URL
beyond the page's own. None existed before the deploy:
start a window after it. A prop of an older event came on 2026-12-16:
`try-demo`'s `via` (below).

- `demo-menu-opened`, no properties: the home page's (and a tool page's) demo
  menu opened — the `<details>` of `DEMO_EXAMPLES` with more than one item
  (`views/index.html`), since 2026-12-16 the arrow of the split button.
  Declared on the menu (`data-umami-open`) and sent by `lib/demoMenu.js` at
  its `toggle`, each time it opens; closing (the arrow, a click outside, Esc)
  sends nothing. The single demo button and the split button's main part
  open no menu: their press is `try-demo` straight away. The library's menus
  carry `data-demo-menu` too and send nothing. *Answers:* of those who open the
  menu, how many choose an item — `try-demo` `via=menu` sessions against
  `demo-menu-opened` sessions; after the menu replaced the button, choices fell
  from ~73 to ~20 a day, and this tells "fewer open it" from "they open it and
  choose nothing". 2026-12-15 13:12Z – 12-16 09Z: 60 sessions opened it (~3%
  of the home page's visitors, the share that had pressed the single button),
  19 of them (32%) chose an item.
- `try-demo` `{kind, platform, via}` (`kind` and, for a post, `platform`
  since the menu came, `docs/links.md` "Demo menu"): a demo started. `via`
  since 2026-12-16 (owner: the demo is a split button again): `button` — the
  split button's main part, which plays the torrent example at once;
  `menu` — an item of the arrow's menu (that example among them). The
  single button (one example) sends no `via`, and neither did anything
  before the deploy: there `via` is empty, not `button`. *Answers:* how many
  demos the main part starts against the menu — `via=button` sessions against
  `via=menu` and `demo-menu-opened` sessions — and whether the button
  wins back the ~3% that pressed the single button.
- `demo-end-shown` `{kind, step, place}`: a file ended and its card
  (`partials/file.html` `<template data-demo-end>`) came up over the picture
  (`lib/player/Player.jsx`, `pageCard`). `kind` is the file card's
  `data-end-kind`: `demo`, `film`, `episode` or `last-episode`; an event
  without it is older than the property, and a demo's. The other kinds, whose
  card comes up before the end too, and `step` and `place`, which a demo's card
  does not have, are under "Next steps" below. Once
  each time it comes up — a render
  while it is up is not another, Watch again or a seek takes it down and the
  next end is one more; not while the next file loads (the card is not drawn
  then). *Answers:* what share of the shown cards is pressed and how —
  `demo-end` `{kind, action}` against it, per `kind` (`action`: `own-link`,
  `replay`, `sign-in` for a demo) — and, `kind=demo` against
  `try-demo`, how many demo clips are watched to the end.
- `subtitle-offer-closed` `{lang, kind, how}`: the upsell's card
  (`CardDialog`, `docs/subtitle_translate.md`, "The on-screen offer") was
  closed without an answer. `how`: `x` (its ×), `esc` (Esc, or the system's
  back gesture: the browser's close request), `backdrop` (a click beside it);
  `kind` is always `upsell`, `lang` the offered language, as on the offer's
  other events. Once per close. Not for Not now / Don't offer again
  (`subtitle-offer-dismiss` `how=later|never`), not for the CTA
  (`donate-subtitle-translate`). *Answers:* what the viewers who open the card
  (`subtitle-offer-click kind=upsell`) do with it — pay, answer, or leave it —
  and which way out they take.

Ways out of the card per opening, `event_data` filtered by the same window,
as above:

```sql
WITH ev AS MATERIALIZED (
  SELECT event_id, event_name, session_id FROM website_event
  WHERE website_id = '<website>' AND event_type = 2
    AND created_at >= '<from>' AND created_at < '<to>'
    AND event_name IN ('subtitle-offer-click', 'subtitle-offer-closed',
                       'subtitle-offer-dismiss', 'donate-subtitle-translate')),
d AS MATERIALIZED (
  SELECT website_event_id, data_key, string_value FROM event_data
  WHERE created_at >= '<from>' AND created_at < '<to>'
    AND data_key IN ('kind', 'how', 'source') AND website_event_id IN (SELECT event_id FROM ev))
SELECT ev.event_name, h.string_value AS how, count(*) AS events,
       count(DISTINCT ev.session_id) AS sessions
FROM ev
LEFT JOIN d k ON k.website_event_id = ev.event_id AND k.data_key = 'kind'
LEFT JOIN d h ON h.website_event_id = ev.event_id AND h.data_key = 'how'
LEFT JOIN d s ON s.website_event_id = ev.event_id AND s.data_key = 'source'
WHERE (ev.event_name = 'donate-subtitle-translate' AND s.string_value = 'player')
   OR (ev.event_name <> 'donate-subtitle-translate' AND k.string_value = 'upsell')
GROUP BY 1, 2 ORDER BY 1, 2;
```

`subtitle-offer-dismiss how=close` is the pill's ×, outside the card: it
counts here only as a way the offer ended, not a way out of an open card.

## Save to Vault on a stored resource

`vault-clicked` and `vault-clicked-anonymous` (the header's Save to Vault
button and, `location=status`, the status hint's link; the no-seeders card's
button is below) and
`vault-store-confirmed` (the modal's Store button) carry `stored` since the
deploy of web-ui PR #177 (start a window after it: earlier events have no
`stored` and would read as failed reads): whether the page found the resource already in Vault when it was
rendered (`GetData.VaultStored`, `handlers/resource`).

- `stored=1`: the Vault row is vaulted or funded. A vaulted row whose
  pledges are gone (expiring) is `1` too.
- `stored=0`: no row, or neither.
- no `stored`: nothing was read — no Vault on the instance, or the read
  failed. Not a `0`. The no-seeders card's button (next) has none either.

`vault-clicked` with `location=no-peers` is the button of the no-seeders card
for a viewer on a plan (`docs/warmup.md`, "Four no-peers reasons"). It carries
no `stored`, being drawn by the start's job and not by the page: leave it out
of a count by `stored`, as the query below does. The next step,
`vault-store-confirmed`, has the page's.
A free viewer's is `reward-offer-click` ("Rewards" below), and the plan button
under it `donate-no-peers`, on a slow swarm `donate-vault` (docs/offers.md, "Surfaces").

`stored` is the resource's fact at render, whoever the viewer: the row as
the page's status read it (`prepareInitialStatus`, anonymous viewers
included), not what the viewer was shown. Until 2026-12-18 the two were the
same: the badge next to the button said "Stored in Vault" or "Vaulting N%"
(ru «Хранится в Vault», «Сохраняется N%») to every viewer, and the modal
said "Already stored in Vault…" (`vault.storedByOthers`) to a signed-in one
without a pledge on a vaulted, funded row. Since the deploy of the owner's
2026-12-18 decision (`docs/vault.md` "Vault's word only to the resource's
pledgers") a viewer without a pledge of their own is shown a stored resource
as "Cached" / «В кэше», one being saved as the seeder's own status, and no
line in the modal. That is nearly everyone who sends these three events;
the exception is a viewer whose own pledge lost its funding, who sees
Vault's states as before. So from that deploy `stored=1` no longer means
"the badge said Stored in Vault": read the UX audit M2 numbers (C+D,
2026-12-13) in two windows, before and after it, never across it.

"At render": a page left open while someone else pledges keeps its value.
The status hint's link shows only on states with pieces nobody has. Until
2026-12-18 a funded resource never reached them, so its `stored` was `0` but
for a page rendered stored that lost its funding before the click. Since
then a viewer without a pledge of their own is shown a resource being saved
as the seeder's status, pieces nobody has included, so the link's `stored`
can be `1` there too: someone else's pledge is saving it.
`vault-supporting-clicked` (the viewer's own pledge holds it) has none.
`event_data` filtered by the same window, as above:

```sql
WITH ev AS MATERIALIZED (
  SELECT event_id, event_name, session_id FROM website_event
  WHERE website_id = '<website>' AND event_type = 2
    AND created_at >= '<from>' AND created_at < '<to>'
    AND event_name IN ('vault-clicked', 'vault-clicked-anonymous', 'vault-store-confirmed')),
d AS MATERIALIZED (
  SELECT website_event_id, data_key, string_value FROM event_data
  WHERE created_at >= '<from>' AND created_at < '<to>'
    AND data_key IN ('stored', 'location') AND website_event_id IN (SELECT event_id FROM ev))
SELECT ev.event_name, s.string_value AS stored, count(*) AS events,
       count(DISTINCT ev.session_id) AS sessions
FROM ev
LEFT JOIN d s ON s.website_event_id = ev.event_id AND s.data_key = 'stored'
LEFT JOIN d l ON l.website_event_id = ev.event_id AND l.data_key = 'location'
WHERE l.string_value IS DISTINCT FROM 'no-peers'
GROUP BY 1, 2 ORDER BY 1, 2;
```

## Friends Pass

A gift link's code is the gift: whoever reads it can redeem it. The gift
page (`/gift/<code>`, `/ru/gift/<code>?sign-in=1`, …) reaches Umami as its
bare path, query dropped, `/gift` or `/ru/gift`: as the page (`url`), as the
next page's `referrer` (`lib/umami.js`, the same rule as the magnet pages)
and as the first touch's `ft_path` (`lib/trackContext.js`). `/profile/gift/…`
is not a gift page and is kept. The sign-in the page asks for
(`/login?from=gift&return-url=…`) loses its `return-url` like any login page.
The access log, the error handler and the panic log mask the code too
(`helpers.RedactURL`: `/gift/<redacted>`, also inside an encoded
`return-url`). Nothing below carries a code.

| event | where | data |
|---|---|---|
| `gift-block-shown` | the giver block in the profile, every state | `state`: `active`, `paused`, `below`, `trial`, `unavailable` |
| `gift-link-create` | its "create a link" button | — |
| `gift-link-copy` | a copy of a link that went through in the giver block (`app/profile/gift.js`); the copy on a giver's own `/gift` page sends none | — |
| `gift-page-shown` | every `/gift` page | `auth`: `user`/`anon`; `state`: peek's link state (`active`, `redeemed`, `expired`, `revoked`; an `active` link with a visitor `refusal` stays `active`), a peek refusal's code, the state a redeem answer implies (success or `used` → `redeemed`, `not_found`/`expired` as such, any other refusal → `active`), or `not_found` (a malformed code), `unavailable` |
| `gift-activate` | the page's confirm button | — |
| `gift-refused-shown` | the page's refusal | `reason`: the refusal code, or `unavailable` |
| `gift-ending-shown` / `gift-ending-click` | the strip shown before the gift ends, its button | click: `target` (`trial`, `checkout`, `donate`) |
| `gift-ended-shown` / `gift-ended-click` | the strip after it ended, its button | click: `target` |
| `gift-announce-shown` / `gift-announce-click` | the announce to paying givers on the home page and the profile ("You can now give friends…"), once it is not dismissed; its button to the profile's giver block | — |

The `-shown` events are impressions (`data-umami-impression`, once per page
load per data); the announce strip sends none. Where each is drawn and when:
`docs/friends_pass.md`.

`tier_source` (below) is `pass` while a friend's gift gives the tier: then
`tier` is the gift's tier, whether or not the account pays for a lower one
under it.

## Payment declined notice (profile)

A patron whose card Patreon declined is on the free card, and the profile's
tier card shows the yellow notice with a button to Patreon's payment page
(`Data.Declined`, `handlers/profile/tier_card.go`; the rule is
claims-provider's `payment_declined`). The period line under a tier's name
sends nothing.

- `profile-payment-declined-shown` `{kind: renewal|first}`: an impression
  (`data-umami-impression` on the notice), sent by `app/profile/tier.js`
  through `av` on the notice alone: the card's link flashes are counted by
  `app/private_refusal.js`, and the card root would count them twice.
  `renewal`: the patron paid before; `first`: nothing paid yet, mostly the
  first charge after a trial.
- `profile-payment-declined-fix` `{kind}`: a click on its button.

Count the reach as `count(DISTINCT session_id)`, not as events: an
impression is deduped per page load, not per person. Umami follows a person
by the session cookie, so "saw it → recovered" cannot be joined there: use
the web-ui Info log `profile: payment declined notice shown` (`user_id`,
`patreon_user_id`, `charge`; no email), written when the notice renders.

Beside the notice the `linkedFree` flash is not shown, so
`patreon-link-free` no longer counts people with the notice.
`TestTierDeclinedBanner` pins the markup.

## Retention: impressions, sign-in sources, denominators

### Sign-in sources

Every sign-in link names where it was clicked: `/login?from=<source>`. Umami
keeps `from` in the `url_query` of the `/login` pageview and drops
`return-url` (`lib/umami.js`). A signup's source is the `from` of the last
`/login` pageview before `signup` in the same session whose `from` is not
`retry`: `retry` continues the same attempt, so it never takes the credit.

New links are built with `signInURL` (`web.SignInURL`): `return-url` in the
page's language, up to 1024 bytes, and no way back to a sign-in page.
`TestSignInLinksNameTheirSource` fails on any `<a>` to `/login`, the
sign-in pages' own included, that carries no `?from=`. A link back to `/login`
from a failed sign-in is `retry`: it adds `from` only and sends no
`return-url`.

| `from` | Where |
|---|---|
| `nav` | the navbar sign-in link (`partials/nav.html`) |
| `upload` | the guest's invitation to sign in for their own files (`views/index.html`) |
| `release-sub` | the release-subscribe banner (`partials/resource/release_subscribe_banner.html`) |
| `demo-end` | the end-of-demo card (`partials/file.html`); a film's card there is `library` |
| `private` | the private torrent refusal (`partials/private/refusal.html`) |
| `film` | the popup at the end of the free window, for a guest who may try the file (`partials/action/grace_popup.html`) |
| `subtitles` | "my subtitles" for a guest (`partials/action/user_subtitles.html`) |
| `library` | add to library (`partials/library/button.html`), `/lib` without an account (`handlers/library`), the card after a download (`partials/next_step/download.html`), a film's end card (`partials/file.html`) |
| `vault` | save to Vault (`partials/vault/button.html`, `partials/resource/status.html`, `handlers/vault`), the trial copy on the no-seeders card (`partials/no_peers/card.html`) |
| `discover` | the discover page (`handlers/discover`) |
| `donate` | the donate page (`handlers/donate`) |
| `resource` | a resource page for a guest when resource links need sign-in (`handlers/resource/get.go`) |
| `magnet` | magnet links for a guest (`handlers/resource/handler.go`, `handlers/ext`) |
| `gift` | a gift link (`handlers/gift`) |
| `stremio-configure` | `/stremio/configure` without an account (`handlers/stremio`): from the addon's own "Configure", from the addon's page (`stremio-cta-click`), from "On a TV" of the card after a download (`next-step-click`, `step=tv`, `action=open`). Only the click tells them apart |
| `session-ended` | the refresh interstitial found the session gone (`views/auth/login.html`) |
| `protected` | a browser navigation to a page behind sign-in (`auth.HasAuth`) |
| `device` | the device confirmation page for a guest (`handlers/device`) |
| `profile` | the profile page for a guest (`handlers/profile`) |
| `payments` | the payments page for a guest (`handlers/donate`) |
| `upload-expired` | the upload token expired mid-upload (`lib/upload.js`) |
| `retry` | "log in again" after a failed sign-in (`partials/auth/form.html`) |
| `logout` | "log in again" after signing out (`views/auth/logout.html`) |

No sign-in entry is left without `from`; compare windows only from the deploy day.

### Impressions

A block that declares `data-umami-impression="<event>"` sends the event when
`trackImpressions` sees it (`lib/impression.js`). Old blocks count once per
page load. Retention blocks also declare `data-impression-scope="visit"`,
which is not an event property:

1. The block, or an ancestor, with the attribute `hidden` is not counted and
   not remembered; the same call after it is shown counts it.
2. If `sessionStorage` has `imp:<event>|<sorted props>`, there is no event.
3. Otherwise the event is sent and the key is written with the value `1`.
4. Any exception on `sessionStorage` means "no storage": once per page load.

"Hidden" is the attribute only. The Tailwind class `hidden` and CSS
`display: none` are not recognised, so a candidate waiting to be shown keeps
the attribute or sits in a `<template>`. "Visit" is the tab's
`sessionStorage`: a new tab counts afresh; it is not Umami's `visit_id`.

The retention blocks declare the scope; blocks that predate it count once per
page load. Who calls `trackImpressions` for the hint candidates is
set by the page that renders them. Reach is `count(DISTINCT session_id)`, not the number of
events.

### Add to library

| event | props | when |
|---|---|---|
| `add-to-library` | | click on the library button's "Add to library", signed in |
| `add-to-library-anonymous` | | the same click without an account: it leads to the sign-in |
| `add-to-library-at-sign-in` | | the torrent such a click was for is being saved, the person back on its page and signed in (`lib/saveAtSignIn.js`; not in the next-steps control group). The script presses the page's button, so an `add-to-library` comes right after it: do not add the two up. The no-seeders card's way through the sign-in to the trial copy leaves the same note and sends nothing of its own ("Rewards") |

"Add to library" in a card has events of its own ("Next steps"), and its link to
the sign-in ends in `add-to-library-at-sign-in` just the same.

For a while visitors without an account could save in their browser. Of that time
are `guest-library-shown`, `guest-library-sign-in` and `guest-library-merged`,
no longer sent, and, outside the control group, an `add-to-library-anonymous`
that was the save itself.

### Onboarding checklist

| event | props | when |
|---|---|---|
| `onboarding-shown` | `done`, `total`, `locked`, `arm` | the card is drawn on the home page, once per page load; not while the arbiter of hints hides it (treatment, `ONE_HINT`) |
| `onboarding-nav` | `surface` = `burger` on the mobile menu row (treatment only); the desktop counter sends none | a click that opens the checklist's modal |
| `onboarding-hide` | `arm`, `surface` (`card`, `modal`, `profile`) | "Hide", or the profile toggle switched off |
| `onboarding-show` | `arm`, `surface` (`profile`) | the profile toggle switched on |

The main metric goes by the bucket, not by `onboarding-shown.arm` ("Next-steps
control group"). Impressions of the two groups cannot be compared by it: in
treatment accounts of any age see the checklist, in control only new ones.
The steps' own events are listed in `docs/onboarding.md`.

### Next steps

The card after a download (`docs/next_steps.md`, "After a download"). The card
at the end of a video sends `next-step-done` of these, and events of its own
(below).

| event | props | when |
|---|---|---|
| `next-step-shown` | `step`, `surface`, `arm` | a step comes into sight, each step once per visit. In control: a download was started where the card would stand |
| `next-step-click` | `step`, `surface`, `arm`, `action` (`watch`, `save`, `not-now`, `open`; an answer on `where`; `trial` on `watch` and `tv`) | a click in the card (treatment only) |
| `next-step-done` | `step` = `save`, `surface` (`download`, `video-end`), `arm` | the page's torrent got into the library while a card stood on its save step, once per card; a save that failed sends nothing (treatment only) |

`surface` of `-shown` and `-click` is `download`. `step` is `watch`, `save` or
`stremio`, and in treatment also `where` and `tv`, which follow a "later" to
`watch` (its `not-now`): the answers to `where` are clicks with `action` = `tv`,
`device`, `here` or `own`, and `not-now` for "Close". `tv` is the step after the
answer of that name (`docs/next_steps.md`, "Later"): `open` leaves for connecting
the Stremio addon, a guest by way of the sign-in with `from=stremio-configure`.
For a few days of 2026-12 the answer itself led there and the step was not shown.
Control sends neither: nobody was asked there.
Until the end of 2026-12 an archive with the page's video in it was counted, in
both groups, as the main step and not as `watch`.
A click with `action` = `watch` presses the page's own
Watch, which sends its `stream` as for any press; whether the video played is
`stream-start` after it, in both groups. `action` = `trial` is the plan button of
`watch` and `tv` (docs/offers.md, "Surfaces"), whatever it leads to: that is its
`target` (`trial`, `checkout`, `donate`). It opens a new tab and the card stays,
so a visit may have a `watch` or a `not-now` after it. The quiet
links under the main step have no impression: they send a click, with a `step`
of their own.

`next-step-done` is about the library and not about the card's button: a save
with the page's own "Add to library" while the card is up counts too. A save
with the card's button sends `next-step-click` with `action` = `save` and
neither `add-to-library` nor `add-to-library-anonymous`, so those two alone
undercount the saves of the treatment arm. After either one the library button
of a member with collections may open its menu by itself: that is not a click.
Without an account the card's save is a link to the sign-in: the same
`next-step-click`, no `next-step-done`, and `add-to-library-at-sign-in` once they
are back.

With both cards up, the one above the player and the one inside it, one save
gives two `next-step-done`, with different `surface`. `next-step-shown` is once
per visit, while `-click` comes with every click and `-done` with every card a
save went through on: to compare them, count sessions.

The main metric goes by the bucket, not by `arm` ("Next-steps control group"),
and `next-step-shown` does not compare the arms: control sends it for the step
whose turn it is at any download, treatment only where the card did come up (not once it was
closed for good, nor when the step no longer held: the torrent was saved after
the page was drawn).

The card at the end of a video (`docs/next_steps.md`, "At the end of a video")
sends the events of a demo clip's:

| event | props | when |
|---|---|---|
| `demo-end-shown` | `kind` (`film`, `episode`, `last-episode`), `step` = `save`, `place` (`credits`, `end`, `next`) | the card came up, each time it does; `place` is where it did first: in the corner at the credits, in the middle at the end, or as a chip in the next file's card. The corner's going on to the middle is not another |
| `demo-end` | `kind`, `action` (`save`, `replay`, `later`) | a click in the card: `later` is the corner's "Not now", `replay` the middle's "Watch again"; the chip has the save alone |

`kind` is what the page's file card says. An `episode` with `place` = `next` is
one with a next file. With another `place` it is a last episode that was reached
by a move in fullscreen, where the page's card is still the previous episode's,
or one whose next file the stream's start failed to look up: `video-end` calls
both `last-episode`, so take the two kinds together when counting such cards
against ends. Nor does every card have an end: whoever leaves at the credits
sends no `video-end`.

They have no `arm`, and control sends neither: it has no such card. As with the
card after a download, a save from this one is `demo-end` with `action` = `save`
and neither `add-to-library` nor `add-to-library-anonymous`; that it went
through is `next-step-done` with `surface` = `video-end`, by whichever button.
Without an account it goes as after a download, by the sign-in.

A click has no `place`: divide `save` by all the `demo-end-shown` of the same
`kind`, `later` by those with `place` = `credits`. `replay` has no exact
denominator: a card in the middle that came from the corner was counted there.

The start of the credits is looked up for this card too, so in treatment
`next-item-credits` (`docs/player.md`) also comes from visitors without an
account for a video without a next file, where the card offers to save its
torrent. With a next file it comes from everyone, in both groups.

A file played to its end (`lib/player/video-end.js`, the effect in
`Player.jsx`), in both groups and whatever is switched on:

| event | props | when |
|---|---|---|
| `video-end` | `kind` (`demo`, `film`, `episode`, `last-episode`), `watched` (0-100, in tens) | the player reached the end of the file (`ended`, at 90% of the duration or later), once per file on the page |

It has no `arm`: split it by the session's `nx_bucket`. "Watched to the end" is
its sessions over those with `stream-start` ("Denominators" below).

`kind` is the file card's `data-end-kind`, except that between episodes the
player's own next file decides: with one it is `episode`, without one an
`episode` is `last-episode`. In fullscreen the card on the page stays the
previous file's after a move to the next one, and the last episode would read as
`episode`. The price: an episode whose next file the stream's start failed to
look up reads as `last-episode` too.

`watched` is how much of the file was played, rounded to tens: seconds of the
film, at any speed, without pauses and without what a seek jumps over. A part
played twice counts twice, up to 100. A step of more than 2 s between two
reports of the browser's clock is taken for a seek, so a hidden tab at double
speed, where the reports are rare, can read low. A restart of the stream within
the page (a recovery, a fallback, "Compatibility mode") goes on with the same
count; a full page load starts anew, and so does coming back to a file after
another one was played.

`watched` is as of the first time the end is reached, and nothing is sent after
that: someone who drags to the end and then watches the whole film stays at the
low number, and "Watch again" adds nothing. Leaving for another page of the site
and coming back to the same file, with nothing played in between, is still the
same count, so a second viewing sends no `video-end` either.

What it does not count:

- An `ended` well short of the duration. A source that dies under a transcoder
  run started by a seek or a resume ends the run's playlist cleanly, and the
  player's element with it, in the middle of the film: a broken stream, not an
  end. The real end after a restart is counted, with both parts. A file whose
  stated duration is over a tenth longer than what it holds loses its real end
  the same way. And without the server's duration a run that broke off cannot be
  told from the end: the element's own is where the run stopped, so it counts.
- An episode left before its end. With autoplay on and the credits found, the
  player moves on when the countdown runs out, before `ended`. So `episode` is
  undercounted and is no completion rate. `film` and `last-episode` have no next
  file to move to, but whoever closes one during its credits, before the end,
  sends nothing either.
- Pages without the file card (the embed), and audio files other than a demo's.
  Leave both out of the `stream-start` side of "watched to the end".

### Rewards

What is offered to try (`docs/rewards.md`): a copy in Vault, the file being watched
at full speed to its end (`film`), and a title in Stremio, which is chosen in the player
and so has no `reward-offered` and no `reward-offer-click`: only the plan button beside
it does. The letter before a copy is
deleted has no event: a click there is a `trial shortlink` log line with
`from=email-reward-end` (`docs/offers.md`), or `/donate` or `/vault` with
`utm_campaign=reward-ending`.

| event | props | when |
|---|---|---|
| `reward-offered` | `kind` (`vault`), `surface` (`modal`, `no-peers`, `slow-peers`) | `modal`: the Save to Vault modal opens with the offer, once per visit; it does for a guest back from the sign-in too, though the copy then starts by itself, with no click. `no-peers`: the no-seeders card is drawn with it (`docs/warmup.md`), beside its `no-peers-shown`: only where the copy can be started, not where its button is disabled. `slow-peers`: the same card on a slow swarm |
| `reward-offer-click` | the same (a film's are below) | `modal`: its button, which starts the copy. `no-peers`, `slow-peers`: the card's button, which starts it too. A guest's leads to the sign-in, and the copy is started once they are back, with no second event; for a private torrent the button opens that modal, whose own click is a second event, with `surface=modal` |
| `reward-offered` | `kind` (`film`), `surface` (`grace`) | the popup at the end of the free window comes up with a try of the file, a guest's included; once a player, beside its `grace-soft-cta-shown`. Not where it says that a subscription is needed |
| `reward-offer-click` | `kind` (`film`), `surface` (`grace`) | the button of the popup at the end of the free window that gives the rest of the file its speed; a guest's leads to the sign-in (`from=film`). The plan button beside it is `donate-grace` (`docs/grace_token.md`, "Metrics") |
| `donate-vault` | `surface` (`vault-window`, `vault-page`, `slow-peers`), `target` (`trial`, `donate`) | the plan button of the Save to Vault window, of an empty My Vault and of the no-seeders card on a slow swarm (`docs/offers.md`, "Surfaces"). Without `surface`, with `tier=free`: the upsell card of an empty My Vault as it was, of the control group and of a deployment without trials |
| `donate-stremio-shown` | `state` (`available`, `active`, `used`), `target` (`trial`, `donate`) | the plan button in the profile's Stremio block is on the page: a title may be tried, one is running, or the try is over (`docs/stremio.md`, "The panel in the profile"). Once per visit for each `state` and `target`. Outside the next-steps control group |
| `donate-stremio` | the same | a click on it. With `target=trial` it is also a `trial shortlink` with `from=stremio-profile`; the clip in the player has no `from` |

The window's other buttons keep the events they had: `vault-store-confirmed`,
`vault-cancelled`, `vault-pledge-*`; `vault-upgrade-clicked` is now a member's only
outside the control group, on "Compare plans".

Started, ended and converted rewards are not events: they are rows of the
`reward` table (`docs/rewards.md`, "Measuring").

### Denominators

Left out of the denominators of retention metrics:

- WebView sessions: `session.browser IN ('chromium-webview', 'ios-webview')`.
  Umami has no raw UA; its parser yields these two names (Android `; wv)` and
  iOS), and both occur in our data. The rule also catches in-app browsers;
  that cost is accepted.
- Only in descriptive cuts without groups: sessions with a `/login` pageview
  whose `url_query` has `from=magnet` (mostly a third-party WebView app that
  opens magnet pages). Group comparisons are not cleaned by it: `from=magnet`
  depends on the sign-in buttons, which a treatment changes.

Playback shares, such as "watched to the end", are counted over sessions with
`stream-start` (5 s of playback, `docs/player.md`), not over `stream` clicks:
a WebView app plays in its own player and sends no `stream-start`. This is a
query rule; no event code applies it.

```sql
-- sessions left out of every retention denominator (group comparisons too)
SELECT s.session_id FROM session s
WHERE s.website_id = '<website>' AND s.browser IN ('chromium-webview', 'ios-webview');
-- descriptive cuts without groups only: also the magnet-page app
SELECT DISTINCT e.session_id FROM website_event e
WHERE e.website_id = '<website>' AND e.created_at >= '<start>' AND e.event_type = 1
  AND e.url_path ~ '^(/[a-z]{2})?/login$' AND e.url_query ~ '(^|&)from=magnet(&|$)';
```

## On every event and identify call

`eventDefaults()` is merged into the data of every `umami.track` and
`umami.identify`: `tier`, `is_authed`, `user_id`, `lang`, `viewer` (below) and
`is_referral` (the visit came from a shared resource link,
`utm_campaign=resource_share`; kept in localStorage so the flag survives until
the conversion). `tier_source` rides along only when the page sets
`window._tierSource` (`partials/nav.html`, `web.Helper.TierSource`): `pass`
when the claims carry a pass end (`claims.PassExpiresAt`). Otherwise the key
is absent, not empty.

`viewer` says in one word who is looking (`window._viewer`,
`partials/nav.html`, `web.Helper.Viewer`), so that a breakdown by one property
is enough:

| `viewer` | who |
|---|---|
| `guest` | no account signed in |
| `free` | an account on the free tier |
| `former` | on the free tier, and the account had the membership's free trial before (`claims.HadTrial`); one that paid without a trial and left is `free` |
| `trial` | the plan's free trial is running (claims' `TierPeriod.State` is `trial`), cancelled or not |
| `paid` | any other tier above free: billed, cancelled and running to its end, or granted by hand |
| `gift` | a friend's gift gives the tier, whatever the account has under it (`tier_source` is `pass`) |

- It stands beside `window._tier` and changes when that does: with the navbar
  of any page swapped in, the one after a sign-in without a reload included.
- The session data of a browser that signs in in the page follows once the new
  navbar is in (`app/nav.js`). Before `viewer` was added that identify went out
  too early: the guest's `tier`, `is_authed` and `user_id` stayed in the
  session data until the next full page load. The events were right.
- A trial cancelled while it runs is `trial`, not a cancelled plan. Patreon
  says so only when the trial runs out ("Trial cancelled" in
  `docs/offers.md`), so its last message is still marked as a trial, and
  claims-provider reads that mark before the amount and the event
  (`services/period.go`, `patreonPeriod`). `viewer` therefore does not tell a
  cancelled trial from one that will be charged. A last message that had lost
  the mark would read as a cancelled plan, `paid`.
- claims-provider dates a trial by its start and the plan's `trial_days`. A
  trial it cannot date (past its days with the first charge not in yet, no
  start, a read that failed) has no `trial` state and counts as `paid`.
  A past trial it could not read counts as `free`.
- A declined card takes the tier away while Patreon retries it
  (`docs/offers.md`): until the payment goes through the account is `free`, or
  `former` after a trial, though its membership has not ended.
- Without a claims provider nobody pays: the made-up claims are named "free",
  and a signed-in viewer is `free`. So is the administrator of an instance
  without accounts; until the administrator's password is entered there, the
  viewer is a `guest`.
- No claims to read at all (the error page while claims-provider is down) is
  `free` for an account, as `tier` is.

One event by who sent it, `event_data` filtered by the same window:

```sql
WITH ev AS MATERIALIZED (
  SELECT event_id, session_id FROM website_event
  WHERE website_id = '<website>' AND event_type = 2
    AND created_at >= '<from>' AND created_at < '<to>'
    AND event_name = '<event>'),
d AS MATERIALIZED (
  SELECT website_event_id, string_value FROM event_data
  WHERE created_at >= '<from>' AND created_at < '<to>'
    AND data_key = 'viewer' AND website_event_id IN (SELECT event_id FROM ev))
SELECT d.string_value AS viewer, count(*) AS events,
       count(DISTINCT ev.session_id) AS sessions
FROM ev LEFT JOIN d ON d.website_event_id = ev.event_id
GROUP BY 1 ORDER BY 2 DESC;
```

A row without a `viewer` is an event sent before the key shipped, or one from
an embed, whose tracker carries none of these keys. `sessions` do not add up to
the event's own: a browser that signs in, or whose trial ends, is in two rows.

## First touch (session data)

`firstTouch()` records where this browser first came to Webtor from and keeps
it in localStorage (`webtor.first_touch`), never overwritten. `layout.js`
passes it to `umami.identify`, so it is stored as **session data** — once per
session, not on every event:

| key | value |
|---|---|
| `ft_source` | `utm_source`; else the referring host without `www.` (`google.com`, `chatgpt.com`); `self` when the referrer is webtor.io itself; `direct` when there is none |
| `ft_medium` | `utm_medium`, or empty |
| `ft_path` | the landing path, an info hash written as `:hash` (`/ru/:hash`), a gift link as `/gift` (`/ru/gift`) |
| `ft_day` | the day it was recorded, `YYYY-MM-DD` |
| `nx_bucket` | the next-steps split bucket, an integer from 0 (`window._nxBucket`, rendered by `layouts/main.html`); absent when the page has none (`-1`: no session id). Sent with the layout's identify on every full page load (`sessionData`); the post-auth identify omits it and the upsert keeps it |

Why: a visitor who finds Webtor in search, leaves and comes back directly to
pay shows up as "direct" in the paying session. The first touch keeps the
channel that brought them. `self` is the Cloudflare case: a challenge reloads
the page it stood in front of, so the page becomes its own referrer and the
real one is lost.

Limits:
- Browsers that visited before 2026-09-24 record their next visit, not their
  real first one, and nothing marks them: every `ft_day` is 2026-09-24 or
  later. Early on this understates how often the first touch differs from the
  paying visit; the share of such browsers falls as new visitors come in.
- Whether the first touch earns its keep: if it differs from the paying
  visit's source in fewer than 10% of paying sessions, it adds nothing and
  goes. The check of 2026-10-16 (`job-ft-check-1016`, "0 of 147 paying
  sessions have `ft_source`") is **invalid**: it ran on pre-deploy data, where
  `identify` landed in a zero-event session, so no paying session could carry
  any session data. Read it as "tracker bug", not "first touch useless".
  A re-check takes its payers from "First touch of paying accounts" below,
  not from `subscription-started` sessions as the old plan did: since
  2026-12-12 that event finds almost no one. That query gives no paying
  visit, and most payers have none: the membership event made their
  account, so no browser was logged into it before the payment. Compare
  against the session the account was last seen in before its welcome,
  for the accounts that have one.
- Per browser, not per person: another device or a cleared storage is a new
  first touch.
- Nothing is recorded when the analytics chunk does not load (blocked,
  `umami.disabled`).

## Next-steps control group

A share of browsers gets today's "what next" surfaces instead of the new ones,
so the new ones can be measured against something. Everything below is about
how a browser lands in a group and how the group travels into the data.

**The unit is the browser.** The bucket is computed from the gin session id
(`sid`), which survives sign-in: a visitor who signs in does not jump from one
group to the other. A person on two devices can be in different groups. What
is offered follows the browser; what a reward state is follows the account. One
link carries its offer along: the trial copy's `surface=no-peers` or `slow-peers` (`docs/vault.md`,
"The framed window").
A browser keeps its id, and so its bucket, for 30 days from the last save of its
session, so compare who comes back within that window.

**The bucket** is `nextstep.Bucket(sid)`: the first 7 hex digits of
`md5("nextstep-v1:" + sid)` as a number, modulo 100; `-1` without a session id.
It cannot be recomputed from Umami, which keeps a UUID v5 of the session, so it
is sent as data (below). The salt is this experiment's own: winback splits by
`user_id`, unsalted, so the two stay independent.

**The share and the gate.** A browser is in control when its bucket is below
the share in force. Flags (`serve`): `NEXT_STEP_CONTROL_PCT` (0-100, default 0,
0 is off), `NEXT_STEP_CONTROL_PCT_AFTER` and `NEXT_STEP_CONTROL_SWITCH_AT`
(RFC 3339): from that moment the share is the `_AFTER` one. The share only goes
down: an `_AFTER` above `NEXT_STEP_CONTROL_PCT`, or a date that is not RFC 3339,
refuses the start. The switch is by the clock and needs no deploy. The
control exists only where it can be measured: Umami fully configured
(`USE_UMAMI`, `UMAMI_WEBSITE_ID`, `UMAMI_HOST_URL`) and sessions in Redis.
Otherwise nobody is in control, and one Info line at start says why:
`next steps control is off` with `missing`. With it on, the line is
`next steps control` with `pct` (and `pct_after`, `switch_at`). The bucket
itself is counted whenever there is a `sid`, whatever the gate and the share.

**Where the bucket and the arm go.**

| where | what |
|---|---|
| Umami session data `nx_bucket` | the number, only when it is 0 or more; a row of the "First touch" table above. Sent with the layout's identify on every full page load, kept by the upsert |
| log line `trial shortlink` | `nx_bucket` |
| `webui_trial_shortlink_total` | the `arm` label (docs/metrics.md) |
| the column `reward.nx_bucket` | the bucket of the browser that started the reward, `NULL` without one, as always for a title chosen in Stremio (docs/rewards.md) |
| events of a "what next" surface | the property `arm`: `onboarding-shown`, `-hide` and `-show` ("Onboarding checklist"), `next-step-shown`, `-click` and `-done` ("Next steps"). In the browser it is `window._nxArm` |

**How to branch.** The arm of a request is in its context, never recomputed.

| in | write |
|---|---|
| Go | `nextstep.FromContext(c.Request.Context()).Arm == nextstep.ArmControl` (a `*gin.Context` is read through its request too) |
| a template | `eq .Arm "control"`, or `eq $.Ctx.Arm "control"` inside a partial |
| JS | `window._nxArm === "control"` |

Every new "what next" surface keeps its control branch in the code, in a test
with `Arm = "control"` (`nextstep.WithAssignment` builds such a request) and in
the strings of all 12 locales; the old keys stay as they are, and nobody edits
them.

The branching so far:

| surface | treatment | control |
|---|---|---|
| Onboarding checklist | no activation window; "Hide"; the "What's next" title and mobile menu row; the Stremio and Vault rows open to a free account with a try left there; a link instead of a button on a locked row, to `/donate` for whoever has had the trial | today's checklist: the activation window, no "Hide", a button on a locked row |
| Profile toggle and `POST /onboarding/visibility` | both work (no toggle once every step is done) | the toggle is not rendered, the route answers 404 |
| "Add to library" without an account, a link to the sign-in in both (`docs/next_steps.md`, "Without an account") | back and signed in, the torrent is saved by itself (`data-save-at-sign-in`) | back and signed in, they press again |
| The profile's Stremio block, the pages about the addon and the sign-in on the way to it (`docs/stremio.md`, "The panel in the profile") | that a title can be tried, and in the profile until when it is open or that the try is over, with the plan button | the earlier pages, nothing is read for them |
| `/login` texts for `from=library` and `from=vault` (`handlers/auth`) | the new library note and the new third Vault feature | the earlier texts |
| The no-seeders card (`docs/warmup.md`, "Two cards") | a card of its own: a trial copy started in one press, or what stands in the way, and the plan button | the earlier card |
| The popup at the end of the free window (`docs/grace_token.md`, "The popup") | the rest of the file to try, or a subscription is needed, the plan button beside either; no close button | the earlier popup |
| Sign-in links of Vault: "Save to Vault" and the status hint (where Vault is configured) | back to the page with `?pledge-form=true`, so the pledge form is open | back to the page alone |
| One hint per page (`ONE_HINT`, `docs/next_steps.md`, "One hint per page") | the season banner, the Friends Pass strips and the checklist may be hidden behind a stronger hint, so `release-sub-seen`, the strips' `gift-*-shown` and `onboarding-shown` fall there | each shows by its own conditions |
| The card after a download (`NEXT_STEP_DOWNLOAD`, `docs/next_steps.md`) | the card, with the "On a TV" step | no card: empty markers that send `next-step-shown` |
| The card at the end of a video (`NEXT_STEP_VIDEO_END`, `docs/next_steps.md`) | the card | no card and no marker: `video-end` counts the ends in both |

**Analysis.** The main metric is by the bucket from session data (intention to
treat), not by the `arm` of the events: a browser's group is `nx_bucket` below
the share in force on its `ft_day`. The denominator follows the WebView rule
("Retention: impressions, sign-in sources, denominators").

**Checking the split.** The first week is A/A: the groups are compared by the
number of new browsers (chi-squared against the configured share, an alarm at
p < 0.001) and by the share that came back. A mismatch of the new-browser
shares (SRM) in any week is a defect: some surface in one group breaks
`identify` or the cookie. Read nothing from the group comparison until the
cause is found. The count of active browsers is a fair SRM check in the A/A
week only: coming back is what the treatment changes.

A browser without cookies gets a new bucket on every page, evenly into both
groups, so it blurs the difference and does not tilt it. The weekly watch
queries live with the experiment's records, not in this repository.

## Querying

The home page `/` is stored with an **empty `url_path`** (about a fifth of all
page views). Match home as `coalesce(url_path, '') ~ '^(/[a-z]{2})?/?$'`, or
the English home lands among "other pages".

### First touch of paying accounts

Two databases, two steps: who started a paid tier comes from web-ui's own
database, where they first came from comes from Umami, joined by the account
id.

Step 1, web-ui database: accounts that got a tier welcome in `[start, end)`.
`ids` is a ready text-array literal for step 2, so no temporary table is
needed.

```sql
SELECT count(*) AS started,
       '{' || string_agg(user_id::text, ',') || '}' AS ids
FROM (SELECT DISTINCT user_id FROM notification
      WHERE key LIKE 'tier-welcome-%'
        AND created_at >= '<start>' AND created_at < '<end>') s;
```

Step 2, Umami database, with `psql -f`:

```sql
\set ids '<ids from step 1>'
SET statement_timeout = 120000;
WITH s AS MATERIALIZED (
  -- every browser the account used while logged in: user_id rides on each
  -- event ("On every event and identify call")
  SELECT d.string_value AS user_id, e.session_id, min(e.created_at) AS seen
  FROM event_data d
  JOIN website_event e
    ON e.event_id = d.website_event_id AND e.created_at = d.created_at
  WHERE d.website_id = '<website>' AND d.data_key = 'user_id'
    AND d.string_value = ANY (:'ids'::text[])
    -- both are hypertables: bound both by created_at, or every chunk is probed
    AND d.created_at >= timestamptz '<start>' - interval '30 days'
    AND d.created_at < '<end>'
    AND e.created_at >= timestamptz '<start>' - interval '30 days'
    AND e.created_at < '<end>'
  GROUP BY 1, 2
), ft AS (
  -- one first touch per account: the browser that came first, ties to the
  -- one seen first
  SELECT DISTINCT ON (s.user_id) s.user_id, src.string_value AS ft_source
  FROM s
  JOIN session_data src
    ON src.session_id = s.session_id AND src.data_key = 'ft_source'
  LEFT JOIN session_data day
    ON day.session_id = s.session_id AND day.data_key = 'ft_day'
  ORDER BY s.user_id, day.string_value, s.seen
)
SELECT CASE WHEN grouping(ft_source) = 1 THEN 'total' ELSE ft_source END
         AS ft_source,
       count(*) AS users,
       round(100.0 * count(*) / nullif(cardinality(:'ids'::text[]), 0), 1)
         AS pct_of_started
FROM ft
GROUP BY ROLLUP (ft_source)
ORDER BY users DESC;
```

The `total` row's `pct_of_started` is the coverage. A source's
`pct_of_started` is its share of all starts; its share of the attributed
accounts is its `users` over the `total` row's `users`.

Why the tier welcome and not `subscription-started`: the event fires only
when a page request itself rewrites `"user".tier` to a paid one
(`TierUpdated`, `services/claims`; an upgrade fires it too), that is when
the browser wins the race against the membership event handler
(`handlers/event/user.go`). Since 2026-12-12 the
handler writes the tier first, and the event catches about 1.4% of starts
(10.5% before). It never counted payments either: a trial starts a tier too,
and 84% of starts are trials.

The welcome (`services/notification/tier_welcome.go`, key
`tier-welcome-<tier>`) is written by that handler on the step from free to a
paid tier (`welcomeNeeded`); its `created_at` is the start. From 2026-12-12 it
follows the provider's membership starts; before, a stale claims cache lost
about one start in six, so do not compare across that date. It counts
trials and charges alike (telling them apart needs the payment provider's
data). It also counts accounts the event itself made for a payer who had
none, about 70% of starts in the week measured: such an account gets a
first touch only once the payer logs in from a browser. Not every welcome
is a start: a declined charge drops the tier to free, and the charge that
finally goes through steps it back up and writes a welcome again. In the
week measured 9% of the welcomed accounts had no new membership behind
them, mostly such recoveries; telling them apart needs the provider's
events, as with trials. It misses:
- Friends Pass gifts (`gift-welcome`; a gift is never `"user".tier`) and
  paid-to-paid changes, neither of which is a start;
- a start a page request saw first, the very case `subscription-started`
  catches: the handler then finds the tier already paid and writes no
  welcome (at most 1% of starts in the week measured);
- a second start of the same tier within 24 hours (the notification dedupe
  window);
- a start on an account whose `"user".tier` still says paid from a membership
  whose end never reached it (an end goes to the account with the provider's
  email, not the linked one; `pickAccount`);
- accounts deleted since: their notifications go with them (`ON DELETE
  CASCADE`), so a past range's count shrinks.

Sessions are found through `event_data`, not `session_data`'s `user_id`: for
2026-12-13..20 the same query through `session_data` attributed 47% of starts
(58% with no time bound) against 70% here. On 28% of the sessions this query
finds for that week, `session_data`'s `user_id` is empty rather than absent;
why was not looked into.

The 30-day look-back finds browsers an account used before it paid but not
in `[start, end)`: +4 points of coverage, spread over the whole 30 days.
Days 31–60 add about 1 point more for nearly twice the scan, close to the
two-minute timeout; events after `end` add 0.3 points. The query reads every
logged-in event of `[start − 30 days, end)`, about a minute for a week; run
longer ranges week by week.

Of what stays unattributed (30% in the week measured), 78% is accounts the
event made that no browser has logged into since. The rest were not broken
down; members who use only Stremio, WebDAV or the API, block the analytics
or have it off (`umami.disabled`) look the same.

`subscription-started`'s own `tier` is `"user".tier`, the tier the account
pays for (`window._subscriptionStarted`, `partials/nav.html`), never a
friend's gift, even when the event's `tier_source` is `pass`; before the
Friends Pass release it was the claims' tier. The event is not for counting
or attribution (above).
