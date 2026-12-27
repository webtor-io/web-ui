# Stremio addon

Webtor exposes a personal Stremio addon so a user's library (and any external
Stremio addons they wire in) is streamable inside Stremio. Routes live in
`handlers/stremio/`, business logic in `services/stremio/`.

## Endpoints

All under `/stremio` (`handlers/stremio/handler.go`):

| Route | Purpose |
|-------|---------|
| `GET /manifest.json` | Addon manifest (`resources: stream, catalog, meta`; `types: movie, series`) — see [Manifest text](#manifest-text) |
| `GET /catalog/:type/*id` | The user's library as a Stremio catalog |
| `GET /meta/:type/*id` | Series/movie meta. For series, `videos[]` is built from the library torrent's episodes (`Library.makeVideos`). The manifest declares no `idPrefixes`, so Stremio asks us about other addons' IDs too (`tmdb:series:12345`, `mx:…`): an ID we do not hold answers `null`, never an error — `parseLibraryID` takes season/episode only from a numeric tail, the rest is the series ID |
| `GET\|HEAD /resolve/*data` | Playback redirect. The JWT in the path carries `{hash, idx, cid, exp}`, without `idx` when the source named no file (then `s` and `e`, the episode, for a series); `cid` is the title it was listed for (72h TTL — Stremio persists stream URLs across sessions and probes them on next-day resume/binge; 12h made those probes 401); resolves to a backend URL via `LinkResolver` and `302`s to it. A free account on a stream only Webtor could serve gets the [paywall clip](#the-paywall-clip) instead, unless it is of a title the account [tries](#the-trial-title). A private torrent Webtor has not stored is a `404` with the warning `private torrent without a tracker, nothing to resolve`: the stream's magnet is the bare infohash, and rest-api refuses a private torrent's magnet without a tracker (`api.ErrPrivateMagnet`, its 422) |
| `GET /stream/:type/*id` | Streams for a movie/episode (the pipeline below). `429` with `Retry-After` past the account's limit ("The limit on stream lists") |

`GET /configure` (Stremio's standard config entry): anonymous → login with
`return-url=/stremio/configure`; authenticated → `302 /profile#stremio`. The
anchor rides in the Location header — the only way it survives a login
round-trip — so links that a visitor without an account may follow (the tool-page
CTA, the "On a TV" step of the card after a download, `docs/next_steps.md`) point here
instead of at `/profile#stremio`.

A full navigation lands on the block. After a sign-in the way back is an async
one: the profile is swapped into the page, which keeps the address
`/stremio/configure`, loses the anchor and goes to its top. So the block scrolls
itself into view at that address (`app/profile/stremio.js`), except in the
next-steps control group, whose profile still opens at its top.

## Manifest text

The description is what Stremio shows on the addon card and what addon
catalogues list (`services/stremio/manifest.go`). It says what the addon is:
the user's Webtor library plus the Stremio addons they added to their profile,
played through Webtor, with the torrent downloaded on Webtor's servers so the
user's IP does not join the swarm. It promises no speed of its own: "watch
them instantly" was dropped in 2026-09, because a stream starts once the swarm
has delivered enough of the file.

It quotes no plan numbers, and in particular not the site's free-plan cap: that
cap does not apply to the addon. `LinkResolver.ResolveLink` first tries the
streaming backends the user connected (TorBox, Real-Debrid — any signed-in
user, for files cached there), then falls back to Webtor's servers, which need
a paid plan (`requiresPayment`). So the description ends with "Playing through
Webtor's servers needs a paid Webtor plan." — true whichever backend the user
has. "Paid" is spelled out because Free is a plan too in Webtor's own words
(/donate, llms.txt). The landing page (`tool.webtorStremioAddon.description`
and the third benefit) and llms.txt say the same; none of them names a
streaming backend.

**With a title to try** ([below](#the-trial-title)) one more sentence follows
that one: "Try one movie or episode without a subscription.", the English
`stremio.try.offer` with the count as a word and the full stop added here. It
goes by what the tier's terms give (`Resources`), not by what this account has
left: the card describes the addon, and its version does not go back once the
try is spent. An account on a plan, an instance that offers nothing and a read
that failed get the text without it. A manifest asked for without a token is
answered as to a guest, so addon catalogues list the sentence too.

`manifestVersion` goes up whenever the text changes (0.0.2 → 0.1.0 with this
one; `manifestTryVersion`, 0.2.0, is of the text with the offer, and the two go
up together): Stremio keeps the manifest it installed, and the version is what
makes clients and catalogues refetch it. The `stremioAddonsConfig` signature is
issued for the addon by its catalogue and was left as it is.

## Install flow (profile block)

`templates/partials/profile/stremio.html` + `assets/src/js/app/profile/stremio.js`.
Fresh account: one primary action, **Install in Stremio** — the generate form
mints the token and, with JS, the module opens the `stremio://` deep link as
soon as the async island re-renders into the token state. The intent has to
survive the round-trip (the fragment swap is a new subtree), so it rides in
`sessionStorage` (`stremio-install-pending`), set on submit by
`e.submitter`, consumed once on the next render. "Just give me the link" is
the same form without the intent (other device, Stremio Web). Without JS the
form posts, the page reloads into the token state and Install is the first
button there. Umami: `stremio-install-addon` with `stage=fresh|token|auto`,
`stremio-generate-addon-url` for link-only, `stremio-download-app`.
`/instructions/stremio` leads with this path and keeps the manual one below.
Review the fresh state on your own account: `/profile?preview=stremio-fresh`.

### The panel in the profile

Between the block's text and its button, whether the addon URL is there or not, a panel
says what there is of a title to try ([below](#the-trial-title)):
`partials/profile/stremio_trial.html`, in the frame of an offer card
(`docs/uikit.html` §29).

| `stremioTitle` (`reward.Helper`) | The panel |
|---|---|
| a try is left (`Left`) | how many movies or episodes, in words, and that the choice is made by pressing play in Stremio and may be changed for `ChangeMinutes` |
| `active`: none is left, the latest one runs | until when the chosen one is open; another release if it does not play |
| `used` | that the try is over and a subscription is needed |
| `nil`, a viewer without a plan: nothing is offered, or the read failed | no panel, one line: to watch in Stremio through Webtor, a plan is needed (`stremio.needsPlan`; the sign-in page says it too) |
| `nil`: on a plan, the next-steps control group | no panel, not a byte |

It never names the title: the row has only its id. Its one button sells the plan
(`offer.StremioCTA`, `docs/offers.md`); there is none to take the try, which is done in
the player. **Install in Stremio** stays as it is in every state: the addon works without
a plan too, with the user's own backends. The script puts the date into the viewer's zone
and sends the button's impression.

While a try is left the same `stremio.try.offer` stands, without a button, in
`partials/stremio_cta.html` (the end of the addon's tool pages), in place of
`instructions.paidOnly` in both Stremio instructions, and on
`/login?from=stremio-configure`: a guest is told as well. The tool pages' own texts and
`llms.txt` still say that the addon needs a paid plan: search engines and both groups
read them, and they do not go away with the terms.

### The token

Token management (both `POST`, auth-gated, rendered by `templates/partials/profile/stremio.html`):

| Route | Purpose |
|-------|---------|
| `POST /url/generate` | Issues the addon token. **Idempotent** — `models.MakeAccessToken` keeps the existing token on conflict, so pressing it twice never breaks an installed addon |
| `POST /url/regenerate` | Rotates the token (`models.RegenerateAccessToken`). **Destructive**: the previous URL stops resolving immediately and the addon must be reinstalled on every device. Gated behind an expanded collapse in the UI |

Generation stays an explicit user action rather than something issued on first
profile view — partly as a signal of intent, and partly because
`access_token` with scope `stremio:read` is the metric for "user connected
Stremio" (see `docs/onboarding_empty_states.md`); auto-issuing would turn it
into "user opened the profile" and destroy the measurement.

The personalised addon URL is a short alias (`/s/<code>`, `services/url_alias`)
that points at `/token/<token>/stremio/`. The alias **must be created with
`proxy=true`** (`handlers/profile/handler.go` `getStremioAddonURL`) so addon
resources are served in place — a `proxy=false` alias `301`-redirects every
resource request, which some clients handle poorly.

> This was `false` in the code until the 2026-08 security pass, and the cost
> was not only client compatibility: the `301` carried the raw access token in
> its `Location`, so the Stremio client stored an account credential and
> replayed it on every request. Because `CreateOrGetURLAlias` matches on the
> URL, aliases minted before the fix keep `proxy=false` until the user
> regenerates the token — flipping the existing rows is a separate data fix.

## Stream pipeline

`Builder.BuildStreamsService` composes layers (inner → outer):

```
Library + AddonComposite + TorznabComposite   // library, addons, indexers
  → CompositeStream             // parallel fan-out, order preserved
  → DedupStream                 // dedupe by infohash (first wins)
  → PreferredStream             // keep only enabled resolutions …
  → LangFilterStream            // … and the preferred audio language
  → EnrichStream                // attach the /resolve URL + the label
```

**The label** is the first line of a stream's name, and all a TV shows of who plays
it, in a narrow column: short, and in English in every language
(`EnrichStream.updateStreamName`).

| Label | A press of play |
|---|---|
| `[RD]`, `[TB]` | plays from the account's own backend, which has the file |
| `[WT]` | plays through Webtor, on a plan |
| `[WT trial]` | plays through Webtor without a plan: the title is the one the account [tries](#the-trial-title), or a press makes it so |
| `[P2P]` | nothing the account has serves it: [the clip](#the-paywall-clip) |

`⚡` before the letters (`[⚡RD]`, `[⚡WT trial]`) is a file in the cache; such streams go
first within their resolution, for a title on a trial as for a plan. The label asks what
the press will ask: the handler reads `Title` for the id of the list, and
`requiresPayment` of the availability check is whether that title does not play. A title
that could not be read, or whose id is too long for the token, is labelled as without
trials. `TestStreamListSaysWhatAPressGets` holds the two together.

**Torznab indexers are a source, not a feature of their own.** They enter the
pipeline as one more `StreamsService` and every layer below treats them like
addon streams — see [torznab.md](./torznab.md). Two consequences worth
knowing here: the Torznab composite is appended *after* the addon composite
so `DedupStream` prefers the addon copy of a shared infohash (it carries a
file index the indexer cannot know), and indexers are gated by the same
`discover_only` setting as addons.

**Streams we do not serve pass through as the addon sent them.** Only a
torrent (an `infoHash` without a `url`) becomes our own stream: `EnrichStream`
gives it the `/stremio/resolve` URL, and it carries the typed fields of
`StreamItem` plus, from an addon, the hints that describe the file rather than
how to fetch it: `subtitles`, `behaviorHints.videoSize`,
`behaviorHints.videoHash` (`behaviorHints.filename` is typed). Nothing else an
addon put on a torrent is kept — not `notWebReady`, `countryWhitelist`,
`proxyHeaders` or any other field: our URL replaces the source they were
about. A torrent without those three, and every library and indexer stream,
leaves byte for byte as before (`TestOwnStreamsAreByteIdentical` pins the JSON
of origin/main 45211ce; `TestAddonTorrentKeepsFileHints` the three). Every
other kind — `url`, `ytId`, `externalUrl`, `nzbUrl`, the archives (`rarUrls`,
`zipUrls`, `7zipUrls`, `tgzUrls`, `tarUrls`) — plays from its source and keeps
every field and hint it came with: `subtitles`, `notWebReady`,
`countryWhitelist`, `videoHash`, `videoSize`, `servers`, `fileMustInclude`,
and fields no SDK version names yet (`StreamItem.UnmarshalJSON` keeps the raw
object, `withRaw` writes the keys our types leave out back as they came).
Before 2026-12-08 the decoder kept only `bingeGroup` and `filename` of the
hints, and every stream without `url` and `infoHash` was dropped as "stream
has no InfoHash". **`proxyHeaders` is never passed on** (owner's decision
2026-12-08: our paid addon does not hand a player the headers, a `Referer`
included, to send a source with). It is cut in exactly two places, the two
where Stremio reads it: the stream's top level (`proxyHeaders`) and
`behaviorHints.proxyHeaders`, each in any letter case. A stream that names no
source at all is still dropped; `nzbUrl` names one only as a non-empty
string, an archive key only as a non-empty array (`null`, `""` and `[]` name
none). `DedupStream` keeps every stream that plays from something other than
a torrent: it has nothing to be a duplicate of.

What the addon answers with is counted in `webui_stremio_streams_total`
(docs/metrics.md) and, for an answer with `url` streams, one Info line
`stremio url streams` with `url_streams`, `hls` (path ends in `.m3u8` or
`.mpd`), `headers` (came with `proxyHeaders`) and `hosts` — up to ten, sorted,
host names only: a debrid link keeps the user's key in its path, a signed link
its signature in the query. Both are written in `EnrichStream` from the
streams as their sources sent them, since a torrent has its `url` from us.

Per-service timeouts are no longer fixed at 5s: a source may implement
`TimeoutedService` to ask for its own budget (Torznab uses 12s, since a
Jackett query fans out to every configured tracker). `CompositeStream`
reports the max of its children, so nesting one composite inside another
does not clamp the inner budget back to the default.

A failed source is logged at Warn with its `service_name`. An addon is named
by scheme and host only (`AddonStream (https://host)`), and its errors quote
no more of the URL: a third-party addon keeps its configuration, debrid keys
included, in the path or query, which `helpers.RedactURL` cannot tell from an
ordinary path. The manifest fetch (`AddonValidator`, behind add, batch-add and
refresh-snapshot) cuts its errors the same way. So does a redirect whose
`Location` does not parse: net/http quotes that Location in its error before
`CheckRedirect` can refuse it, and the text is replaced (`hostOnly`).

**An addon that moved is followed** (`followRedirect` in
`services/stremio/client.go`), as Stremio follows it: up to 3 hops, http(s)
only, never from https to http, and without the `Referer`, which would tell the
new host the old URL with the user's configuration. The dialer's check for
private addresses (`services/egress`) runs on every hop. A hop not taken is an
ordinary failure, `addon returned status 301`.

From 2026-08-29 to 2026-12 no redirect was followed. On 2026-12-27
`torrentio.stremio.ru`, enabled for 1,708 users, answered with a `301` to its new
host, and 752 accounts had only addons that answer with a redirect. Discover asks the addons
from the browser and is not helped by this: that `301` has no
`Access-Control-Allow-Origin`.

The release-subscription poller still refuses redirects (`RefuseRedirects`,
docs/release_subscriptions.md).

**Language detection falls back to the script.** `ExtractLanguages` matches
explicit tags first (`rus`, `рус`, `ukr`, …); when a title carries none, a
Cyrillic title counts as Russian, or Ukrainian if it has letters Russian does
not (`і ї є ґ`), and the Russian-scene voice-over markers `AVO`/`MVO`/`DVO`
count as Russian on their own. Found in production: a user with Russian as
their preferred language had a Russian tracker's release dropped from their Stremio
list because the title was transliterated English tagged only "AVO". Keep
`assets/src/js/lib/discover/lang.js` in sync — Discover shows the same chips.

**For English, an untagged release matches.** The scene tags a release with
its language only when it is not English, and Torrentio prints a flag line only
for those: measured 2026-12-05 on six Torrentio lists, 60–75% of an
English-language title's releases carried no tag, and an English filter that
demanded one hid most of them (for one episode 26 of 121 releases passed, 2 of
the 10 best-seeded; after the change 100 and 6). `streamMatchesLanguage`
therefore accepts, for `en` only, a stream whose title, description and name
yield no language and carry no foreign mark: a flag emoji (including flags the
server table cannot name, 🇵🇹, 🇲🇽), a letter outside the Latin script, or the
client table's Latino tags (`latinoTags`). Each field is read on its own, since
the Cyrillic fallback runs per text. Known ceiling: a dub named only in words
neither table has ("Malayalam") passes as English.

The same predicate drives the release-subscription poller, which records only
what a subscription's preferences accept — so a wider rule would make the next
ordinary poll mail the whole back catalogue the old rule hid. `lang_rule`
(migration 78) stores the rule version a subscription's hits were recorded
under; the poller (`langRule`) gives a subscription with a language one silent
baseline poll when it is behind, then marks it. A column the new poller reads,
not a one-off UPDATE: web-ui-alt runs migrations against the same database
before the production poller is upgraded. Bump `langRule` whenever the rule
widens. Discover's "nothing here matches your settings" note uses the JS
mirror, `matchesLanguage`; its language chips still show detected tags only.

**Library streams are exempt from PreferredStream and LangFilterStream.** They
carry a `webtorio|<resourceID>` bingeGroup (`libraryBingeGroupPrefix`); both
filters skip anything with that prefix, because the user already opted into
those exact torrents by adding them to their Vault. Without the PreferredStream
exemption a 4k library title — or a series episode whose filename carries no
resolution token (→ `"other"`) — silently vanishes from results.

### File index is persisted, not re-derived at /stream time

Each library `StreamItem` needs the torrent **file index** (`FileIdx`) — it
goes into the `/resolve` JWT and the ⚡ availability check, and is the
`content_id` rest-api's `/resource/<hash>/export/<idx>` expects.

`FileIdx` is stored on the `movie` / `episode` rows (`file_idx` column,
migration 60) at enrich time. The value comes straight from rest-api's
`ListItem.Index` — the file's position in the torrent's natural file order
(`r.Files`), authoritative and independent of the sorted/paginated `/list`
order. `Library.getStreamItem` reads it via `resolveFileItem` and derives the
filename from the path basename — **no rest-api call on the `/stream` hot
path**.

This replaced the old behavior where `retrieveTorrentItem` paginated
`/resource/<hash>/list` on every request, counting files until the path
matched. For files deep in large season packs that meant 2–3 sequential
rest-api round trips, and under the `CompositeStream` 5s per-service timeout it
intermittently dropped the **entire** Library result — vault streams silently
missing in Stremio, addon streams left on top. See migration 60 for the
rationale.

`resolveFileItem` falls back to the legacy `retrieveTorrentItem` list-walk when
`file_idx` is `NULL` (rows enriched before the column existed). The fallback is
nil-safe (a path no longer in the listing yields no stream, not a nil-deref)
and returns the matched item's **`ListItem.Index`** — the torrent's natural
file index — not a positional count over the sorted list. The old positional
count resolved the *wrong* file whenever the torrent's natural `r.Files` order
didn't match the folders-first/name sort (e.g. a season pack with scrambled
file order).

An upload (`uploads.HomeHosted`) always takes the list-walk, stored index or
not: its files change order with no change of size or count (the live copy
lists the directory walk, the Vault copy sorts by path), so a stored index may
name another file. A path no longer in the listing gives no stream. The price
is `/list` requests on every `/stream` of an upload; a torrent keeps the fast
path.

**Self-heal.** Adding a resource to a library calls `jobs.Enrich`, but enrich
short-circuits for already-enriched resources (`TryInsertOrLockMediaInfo`
returns nil), so a pre-migration-60 resource would keep `file_idx = NULL` and
fall back to the slow/legacy path forever. `Enricher.backfillFileIndex` closes
that gap: on the skip branch it fills `file_idx`/`file_size` directly from
rest-api `ListItem.Index/Size` (`models.FillFileIndex`), gated by
`HasNullFileIdx` so it issues no rest-api call once populated. A one-time
backfill seeds existing rows; self-heal covers everything added afterward.

> Cross-service note: `ListItem.Index` requires rest-api ≥ the release that
> added it. Bump the `github.com/webtor-io/rest-api` pin in `go.mod` after that
> release; until then enrich stores `file_idx` from a stale index field and the
> Library fast path may resolve the wrong file. Deploy rest-api first.

### Stream presentation (marker + title)

Library streams carry a `⭐` prefix on their `name` badge (added in
`EnrichStream.enrichStream` for any `isLibraryStream`), so the user's own
entries are unmistakable next to addon results.

`Library.makeStreamTitle` builds a Torrentio-style multi-line **`Title`** from
data already on the row — no extra fetch. It MUST go in `Title`, not
`Description`: Stremio (and addons like Torrentio) render `Title` and ignore
`Description` — a library stream that only set `Description` shows up in the
JSON but is invisible in the Stremio app.

```
The Tin Lamp Society · S05E14 [2012 BluRay 1080p]
💾 1.41 GB  ⚙️ Library
🇷🇺 / 🇬🇧
```

- line 1 — clean title (+ `S<season>E<episode>` for series) and a
  `[year quality resolution]` tag built from the ptn snapshot (`md`), each part
  optional;
- line 2 — `💾 <size>` from the persisted `file_size` column (`bigint`,
  migration 60, captured from `ListItem.Size` at enrich time) + the `⚙️ Library`
  source. No 👤 seeders line — vault content is cached, not P2P;
- line 3 — language flags via `ExtractLanguages(filename)` (`lang.go`),
  de-duplicated, omitted when nothing is recognised. **Known gap:** ptn rarely
  populates `md.language` (~0.05% of rows) and the filename often carries no
  language token, so most flags are missing. The planned fix is to extract
  languages into `md` at enrich time and read from there — see
  `project_stremio_library_languages_in_md` memo.

### The limit on stream lists

One `/stream` is a request to every addon and indexer of the account, and they
all see the few addresses web-ui goes out from. The public addons limit by
address, so one account can use up what everybody has.

On 2026-12-25…27 a script walked episodes with one token: up to 310 thousand
lists a day, where everybody together asks for 5 to 12 thousand. Torrentio
answered `429` from six to eight minutes into it, at 11–14 requests a minute;
in the hours with about 140 it had answered none. No harm to the other viewers
was measured (67–73% of their lists were empty during the burst, 63–85%
before it), the samples being small.

So an account has **60 lists in a row, then 3 a minute** (`streamRPS`,
`streamBurst` in `handlers/stremio/handler.go`), counted in redis
(`rl:stremio-stream`) for all replicas, by user and not by token. Past it the
answer is `429` with `Retry-After`: an empty list would read as "no streams".
The catalog, meta and playback are not limited. Without redis each replica
counts for itself (`libapi.RateLimiter`).

The numbers come from 68 ordinary hours of ingress logs (from 2026-12-22 00:00Z,
9,323 requests, 679 tokens):

| per token, within | 10 s | 60 s | 10 min | 1 h | 24 h |
|---|---|---|---|---|---|
| p99 | 5 | 11 | 20 | 35 | 78 |
| max | 11 | 20 | 68 | 99 | 390 |
| the limit allows | 60 | 63 | 90 | 240 | 4,380 |

Replayed over those hours the limit refuses nobody; 1 a minute with the same
burst would have refused one viewer 9 times. The nearest to it is ten minutes:
68 of 90. Refusals are `webui_http_requests_total` with the route and
`status="429"`; there is no log line per refusal.

## Binge-watching (auto-play next episode) — the non-obvious contract

This is easy to break and hard to diagnose, so read this before touching the
stream or resolve handlers. Mechanics are in `stremio-core`
(`src/models/player.rs`, `src/types/resource/stream.rs`):

1. **Matching is `bingeGroup` string-equality only.** `Stream::is_binge_match`
   compares `behavior_hints.binge_group` of the playing stream to each candidate
   of the next episode; nothing else (not the source type, url, or infohash). So
   the bingeGroup must be **identical across episodes** — webtor keys it by the
   torrent (`webtorio|<resourceID>`), which is stable for a season-pack.
2. **Next-episode streams are pre-loaded eagerly** when the player opens: Stremio
   reuses the playing stream's request and swaps the video id to the next
   episode, then loads `/stream/...:S:E+1`. If that response isn't `Ready` with a
   matching bingeGroup, the next-episode button falls back to source-select.
3. **Stremio validates the chosen stream's playback URL with a `HEAD` request**
   before auto-playing. Our playback URL is `/stremio/resolve/<jwt>`, so
   **`/resolve` must answer `HEAD`** (it mirrors `GET` → `302`). Gin does not
   auto-register `HEAD` for a `GET` route; a `HEAD` 404 makes Stremio treat the
   next episode's stream as dead and bounce to source-select **every time**.
   Guarded by `TestResolveRouteAcceptsHEAD`.

P2P addons (e.g. Torrentio without debrid) play via Stremio's torrent engine and
skip the HTTP HEAD probe, so they binge even when an HTTP addon does not — a
useful tell when debugging: if Torrentio binges and webtor doesn't, suspect the
playback URL (HEAD reachability / non-404), not the bingeGroup.

## The paywall clip

A free account's click on a stream that only Webtor's own servers could play
(no enabled debrid backend of the user has the file cached, and Webtor's
backend needs a paid tier) used to end in a `404` from `/resolve`, which the
Stremio player shows as a bare playback error. Measured 2026-09-16..23: 354
such clicks a week, from 74 addon tokens — people who installed the addon
and pressed play. The click now plays a 12-second clip instead:

1. "This stream plays through Webtor's servers" / "To watch it, you need a
   paid Webtor plan";
2. "Start a free trial", **webtor.io/trial** in large type with a QR code (a
   TV cannot follow a link, a phone can), and the small print "On Patreon, use
   the same email or Patreon account you sign in to Webtor with, or the plan
   won't be linked to your account".

Whoever has had the free trial (`claims.HadTrial`) gets a second clip,
`paywall-<lang>-plan.mp4`: its second screen says "Choose a plan" and leads to
**webtor.io/donate**, by the QR code too.

The small print is there because of how a tier reaches an account:
claims-provider looks the membership up by the Patreon ID when the Webtor
account signed in or was linked through Patreon, and otherwise by email. A
trial started under another email leaves the addon account free.

### When it plays

Not for a title the account may play on a trial ([below](#the-trial-title)).

`LinkResolver.ResolveLink` names the paywall: it returns
`link_resolver.ErrPlanRequired` exactly when it falls through the user's own
backends to Webtor's and the tier does not include it. Before this it was a
`nil` result, the same as "nothing to play". `resolve` (step 6,
`handlers/stremio/paywall.go`) then redirects to the clip — `302` to
`<DOMAIN>/pub/stremio/paywall-<lang>[-plan].mp4?v=<digest>` — when all of these hold,
and answers the old `404` (and logs the old `no URL generated for resolve`)
otherwise:

- **The promo plan has a trial the checkout can start** (`offer.Promo()` non-nil
  and `TrialDays > 0`). No catalog (self-hosted) — nothing to sell, no clip.
  A plan without a startable trial — no clip either: the clip is static and
  says "start a free trial", so it follows the rule `offer.Offer` follows for
  every trial it quotes (docs/offers.md: a trial nobody can start is not
  offered). Production today: Silver monthly, 7-day trial. The clip without the
  trial plays on the same condition.
- **A clip exists** for the account's language (`user_settings.lang`, read
  through `web.GetUserSettings`), or for English, which is the fallback for a
  missing or unrendered language. The clips are listed once at startup
  ("stremio paywall clips loaded" with the languages).

`HEAD` gets the same redirect as `GET` (for a title that may be tried and is not
chosen, `HEAD` alone gets the clip): it is Stremio's probe before
auto-playing the next episode (see the binge contract above), and a probe that
reached the clip plays the clip rather than bouncing to source selection.
Paid accounts, debrid hits, a result with no URL (`404`), a private torrent
(`404`, see the route table) and resolver errors (`500`) are untouched.

`?v=` is the first 8 hex of the file's SHA-256, read at startup: a re-rendered
clip is a new URL for every cache on the way, CDN included. Without it a
changed file could be served from an edge copy of the old one until that
expired, and whether a `pub/` file is edge-cached at all depends on the
cookies of whoever fetched it first.

Every redirect logs `stremio paywall video` (Info) with `hash`, `file_idx`,
`lang` (of the clip), `method`, `had_trial` (which of the two clips), `try` — where the account stands with the title
(`used`, `none`, on a `HEAD` also `available`; empty for a token without `cid` or a
read that failed) — and `user_hash` — `auth.LogHash`, the first 16
hex of `md5(user_id)`, which SQL can recompute as `left(md5(user_id::text),
16)` — and counts `webui_stremio_paywall_video_total{lang,method}`.

### `/trial`

`handlers/trial`. `GET /trial` (and `/<lang>/trial`, via the i18n prefix
routing) is the short link the clip prints. Since 2026-09 it is also where
every button on the site that starts the promo plan's trial links, as
`/trial?from=<surface>` (docs/offers.md, "The trial link"):

| Catalog | Answer |
|---|---|
| promo plan with a direct checkout (`Offer.URL`) | `302` to it — Patreon's trial checkout when the plan has a trial. The visit's utm parameters are not passed on: Patreon drops them |
| promo plan, no direct checkout (`USE_PATREON=false`) | `302` to `/<lang>/donate?utm_source=stremio&utm_medium=video&utm_campaign=paywall`; utm parameters the visit brought win over these, anything else is dropped. A visit with `?from` is a button on the site, not the clip: it gets only its own utm parameters (`/<lang>/donate` bare without any). The site's buttons link here only while the plan has a startable trial, so they reach this row only from a page rendered before the catalog changed |
| no promo plan | `404` |

Registered before the resource catch-all (`/:resource_id`, which answers
`/trial` today with a redirect to the home page and `error.invalid_resource`).
Not in the sitemap, and `noindex` like every page the sitemap does not list.
The QR code encodes `https://webtor.io/<lang>/trial?` + `trial.PaywallUTM`
(no prefix for English); the `-plan` clip's `/donate` with the same parameters,
which never passes here: its visits are page views of `/donate` in Umami.

Every visit logs `trial shortlink` (Info) with `target` (`checkout`, `donate`,
`none`), `lang`, `from` (a surface of `offer.TrialFroms`, `none`, `other` —
with the raw value, cut to 64 bytes, as `from_raw`), the three utm values
and, when the visitor is signed in, `user_hash`; and counts
`webui_trial_shortlink_total{target,campaign,from,arm}` (`campaign`: `paywall`,
`none`, `other`). This line is the measurement of the click: nothing from
the clip survives the trip through Patreon. The clip's visits are
`campaign="paywall"`, `from="none"` — the QR code carries no `from`, and
the clips were not re-rendered for it.

### Rendering the clips

`scripts/stremio_paywall_video/render.py` draws both screens from the
`stremio.paywall.*` keys of each `locales/<lang>.json` (Pillow, the site's
night palette, the logo polygons of `logo-night.svg`, the Comfortaa wordmark
embedded in `assets/src/styles/comfortaa.css`, Inter 4.1 downloaded once from
its pinned release and checked against a SHA-256 — the site's embedded Inter
is an ASCII subset) and encodes them with ffmpeg:
Inter has no Chinese glyphs, so the `zh` clip uses Noto Sans SC, pinned the same
way, and breaks lines between characters instead of at spaces.

The short way, from the web-ui root — it sets up the venv, renders both
clips of every language and runs the test that checks them against the locales:

```sh
make paywall-clips
make paywall-clips ARGS="--lang ru --frames /tmp/paywall-frames"   # one language, review frames
make paywall-clips FFMPEG="docker run --rm -v $PWD:$PWD -w $PWD jrottenberg/ffmpeg:8-alpine"
```

A re-render with unchanged copy is byte-identical with the same ffmpeg build
(checked 2026-09-23; the arm64 and amd64 variants of one image tag differ by a few
hundred bytes and not to the eye, 2026-12-26: leave such clips out of the commit), so
any other diff in `pub/stremio/` means the copy or the renderer changed. By hand:

```sh
python3 -m venv /tmp/paywall-venv
/tmp/paywall-venv/bin/pip install -r scripts/stremio_paywall_video/requirements.txt
# from the web-ui root; ffmpeg on PATH, or in Docker:
FFMPEG="docker run --rm -v $PWD:$PWD -w $PWD jrottenberg/ffmpeg:8-alpine" \
    /tmp/paywall-venv/bin/python scripts/stremio_paywall_video/render.py \
    [--lang ru] [--frames /tmp/paywall-frames]
```

The encode is the subset every Stremio player decodes in hardware — ExoPlayer
(Android, Android TV), libmpv (desktop), AVPlayer (Apple TV, iOS): H.264 High
@ level 3.1, 1280×720, yuv420p, BT.709, 25 fps, keyframe every 5 s; a silent
48 kHz stereo AAC-LC track (some TV players will not start a video without
audio); `moov` first (`+faststart`); 12 s (4.5 s screen 1, 0.5 s cross-fade,
7 s screen 2). About 290–340 KB a clip, 7.5 MB for all 24; the script
refuses a file over 600 KB. With the same ffmpeg image the output is
byte-for-byte reproducible.

Each clip records a SHA-256 of the five texts and the QR link it was drawn
from (`comment` tag, `webtor-paywall-src:<hex>`).
`handlers/stremio/paywall_clips_test.go` recomputes it from the locale files
and `trial.PaywallUTM`, both variants, so **a copy edit or a utm change without a re-render
fails the build**; the same file checks that every locale has both clips and their
keys, the container layout (ftyp, moov before mdat), codec, profile,
level, size, the audio track and the 10–14 s duration, and the copy rules
below. The served file (`video/mp4`, byte ranges, `noindex`) is checked in
`handlers/static/paywall_clip_test.go`.

Copy rules for `stremio.paywall.*`: **no numbers** — trial length, speed and
price are the catalog's, and a static clip cannot follow them; **no mention of
connecting one's own debrid backend** (owner's decision, 2026-09-23); no
"instantly". The test enforces the first two and the obvious spellings of the
third.

Known limit: the dark glow bands slightly in 8-bit video (visible as faint
rings on a bright screen). Dithering it away quadrupled the size; `aq-mode=3`
is what the encode does instead.

### Measuring it: saw the clip → opened /trial → got a plan within 7 days

Loki (`{namespace="webtor",app="web-ui"}`) has the first two steps, the
`web_ui` database the third.

1. **Saw the clip** — clicks and distinct accounts per week (`GET` only: the
   `HEAD` binge probe is not a view):

   ```logql
   sum(count_over_time({namespace="webtor",app="web-ui"} |= "stremio paywall video" | logfmt | method="GET" [7d]))
   count(sum by (user_hash) (count_over_time({namespace="webtor",app="web-ui"} |= "stremio paywall video" | logfmt | method="GET" [7d])))
   ```

   For step 3, export `user_hash` with its first `time` (`query_range` over
   `... | logfmt | method="GET" | line_format "{{.time}} {{.user_hash}}"`).
   Before this change the same clicks were the `Warn` "no URL generated for
   resolve"; that line now stands only for the cases that still 404.

2. **Opened /trial** — from the clip's QR code (`utm_campaign=paywall`) versus
   typed (`webtor.io/trial` carries no utm):

   ```logql
   sum by (target, utm_campaign) (count_over_time({namespace="webtor",app="web-ui"} |= "trial shortlink" | logfmt [7d]))
   ```

   Prometheus has both steps without the hashes:
   `sum(increase(webui_stremio_paywall_video_total{method="GET"}[7d]))`,
   `sum by (target, campaign) (increase(webui_trial_shortlink_total{from="none"}[7d]))`
   (`from="none"` leaves out the site's own trial buttons, which share the
   counter since 2026-09).
   A phone that scanned the code is usually not the account that clicked, so
   step 2 is a count, not a per-account join.

3. **Got a plan within 7 days of the first view** — `web_ui` DB. The step from
   free to a paid tier, a trial included (a trial grants the tier), writes the
   welcome notification `tier-welcome-<tier>` with the account's `user_id`
   and the time (`handlers/event/user.go`, on the webhook's `user.updated`
   event).
   `public."user".tier` is the tier now, without a date:

   ```sql
   SET statement_timeout = '60s';
   WITH v(user_hash, first_seen) AS (VALUES
       ('1677cad08bd5b077', timestamptz '2026-09-24 19:05:00+00')  -- from step 1
   )
   SELECT count(DISTINCT v.user_hash)                                   AS viewers,
          count(DISTINCT u.user_id) FILTER (WHERE n.user_id IS NOT NULL) AS got_a_plan_7d,
          count(DISTINCT u.user_id) FILTER (WHERE u.tier NOT IN ('', 'free')) AS paid_tier_now
     FROM v
     LEFT JOIN public."user" u ON left(md5(u.user_id::text), 16) = v.user_hash
     LEFT JOIN public.notification n
            ON n.user_id = u.user_id
           AND n.key LIKE 'tier-welcome-%'
           AND n.created_at >= v.first_seen
           AND n.created_at <  v.first_seen + interval '7 days';
   ```

   `got_a_plan_7d` is a lower bound: the welcome is written only when the
   event finds the account still free, and a page request that syncs the
   tier first (`services/claims`) leaves no row. `paid_tier_now` is the
   cross-check, without the 7-day window.

   Money (the first charge after the trial) is in the webhook database: the
   member's first event with `patron_status = 'active_patron'` and
   `is_free_trial = 'false'`, matched by email — read it at day 7 + 7.

Blind spot, by construction: a viewer who starts the trial under another
email and never links Patreon shows up as a Patreon trial with no account to
join, which is exactly the case the small print is there to prevent.

## The trial title

An account without a plan may choose one title, a movie or one episode, and play it
through Webtor in any release for a few days. How many titles, for how long and at what
speed are the terms of its tier; what the states mean and what the days are:
`docs/rewards.md`, "A title in Stremio". Here is how a press of play is one.

There is no button to choose it, only the label `[WT trial]` in the list of streams: the title is
chosen by the player's `GET` of a `/resolve` link. The
link's token names the title in `cid`, the id the stream list was asked for (`tt…`, or
`tt…:season:episode`; up to 128 bytes, a longer one is left out). A token minted before
that has none and gets the clip: a new one comes with the next opening of the list.

| The title is | `GET` | `HEAD` |
|---|---|---|
| the account's (`active`) | the link | the link |
| to be had: a try is left, or the latest one may still move | the link, then the choice is written, then the redirect | the clip, and nothing is written |
| neither, no `cid`, an account on a plan, a read that failed (Warn) | as without trials | the same |

- **`HEAD` chooses nothing**: Stremio sends it by itself, before the next episode. It gets
  no link either: one given without the choice written down would be a link for any title.
- **One `ResolveLink`**, with `requiresPayment=false`. The user's own backends still go
  first, and a link of theirs spends nothing.
- **The link comes first, the choice after.** A torrent rest-api does not know or
  refuses, its failure, an empty URL spend no try. A choice that cannot be written is a
  `500` without the link, or it would play uncounted; one that is no longer to be had is
  the clip. A link says nothing of the seeds, so a try may go on a release that does not
  play: another release of the same title does not cost anything, and the choice may
  still be changed.
- **The link's claims are a copy** of the request's (`titleClaims`): `rate` of the trial,
  the tier's when it has none; `hash`, so that torrent-http-proxy refuses the token on
  another torrent. It compares the two as written, hence the lower case.
- **What a request cannot tell.** The next episode started by autoplay is a `GET` like a
  press: inside the first half an hour it moves the choice to that episode. So does a
  player still open on a title given up for another one. Nor is it known whether a
  torrent is of the title: `cid` is the id the list was asked for, and what stands under
  it is each addon's word. How many torrents an account got links to on its try is in
  the log line below: `hash` by `user_hash`.
- **A library title without metadata** is known by its row, `wt-<movie_id>` or
  `wt-<series_id>`, and a re-enrichment, once a day at most, keeps that id for the same
  file and for a torrent's only series (`models.ReplaceMoviesForResource`,
  `ReplaceSeriesForResource`). Once metadata is found the catalogue lists it as `tt…`,
  which is another title for the try. The old id still answers with its streams, and so
  the title plays on from wherever Stremio itself kept it, but not from the catalogue.
- **A link lives on** for the lifetime of its own token whatever becomes of the
  title: a film started on the last day is watched to its end.
- **Whoever has the addon URL chooses**, as with everything else it opens. A new URL
  (`POST /stremio/url/regenerate`) returns no try.

Every link given out logs `stremio trial title` (Info) with `hash`, `file_idx`,
`outcome` (`started`, `changed`, `open`: the account's already), `rate`, `method` and
`user_hash`. A player asks for its link more than once, so `open` is not a count of
plays; the titles started are the rows of `reward`. A link of the user's own backend
has no such line.

## Where the bolt comes from

The cache index and who feeds it: `docs/cache_index.md`.
