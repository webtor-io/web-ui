# Links to media files in web-ui (url-import Э2, Э4)

A resource can be a link to a media file at someone else's site: no swarm, no
`.torrent`, the bytes are read from the source by link-seeder. This page is how
web-ui treats it. The other halves are in their own repositories: rest-api
opens the link and owns the door (`LINK_MEDIA_DOORS`), torrent-http-proxy
(THP) routes the bytes, link-seeder reads them, torrent-store keeps the
record. The form for web addresses and `link:<ID>` is `LINKS` (off by default).

## The class and its mark

- **The class is the ID.** A link's resource ID is 40 lower-case hex starting
  with `a71016d62482`; `links.Is(id)` (package `links` of the torrent-store
  module) says so. There is no "self-hosted" or "media door" flag in web-ui:
  every decision below is made on `links.Is` or on the `link` field. A torrent
  ID never matches, so with no links in the system every guard sleeps.
- **The `link` field.** rest-api's `POST /resource` and `GET /resource/<ID>`
  carry `link {kind, host, fp, fph, secure, strong}` for a link. web-ui reads
  it through its own shadow type `api.ResourceLink` (as `Resource.Private`) and
  does not import rest-api's response types. `host` is the source's host, never
  its address; `fp` and `fph` are 64-hex fingerprints (bare, and bound to the
  host). `GET /resource/<ID>.torrent` is 404 and there is no `magnet_uri`.
- **The ID in any case.** The site does not lower the case of an ID typed by
  hand (the JSON API does), so guards that decide on the class lower it first.
- Metrics say `kind="media"` (or `kind="clip"`, see "Clips") for
  such an insertion (`webui_link_opened_total`); the label is the class,
  never a host.

## The page

`/<ID>` (the route is the same as for a torrent) shows, for a link:

- the source row under the title (`resource/link_source`): "Source" (from
  `sm` only), the host in a chip (never the address; "source: `<host>`" only
  as its `title`), no size: the link is one file, and its Download button
  says the size right below (the size here wrapped under the chip on a
  phone; dropped 2026-12-11). The chip is the toggle: it is the `<summary>`
  of a `<details>` without JS, with an (i) at its end and the panel's heading
  in its accessible name, and the panel holds both explanatory paragraphs. On
  a phone the row is one line. The header card clips only across
  (`overflow-x-clip` on a box inside the rounded card: on the card itself
  WebKit cut the panel at its bottom), so the panel may open past its
  bottom edge;
- "Report a problem with this file" (the complaint form, see below) instead of
  the torrent's report button; below `sm` its label wraps inside the card;
- no ads and no preview frame (`thumbnail.Generate` answers `ErrNoSource` for a
  link: there is nothing to cut a frame from before the source is asked);
- the pledge button under `LINK_VAULT`, or the line saying why no copy is made
  (see "Vault (url-import Э3)").

Nothing on the page, in a log line, a label, a card, a job log or Umami carries
the address of the source (see "What web-ui never sees").

## Library and WebDAV

- **"Add to library" without a `.torrent`.** `models.AddLinkToLibrary` stores
  the row from rest-api's name and size: one `torrent_resource` with
  `torrent_size_bytes = 0` and no `upload_reserve`, plus the link's
  `link.kind` and `link.host` in `link_kind`, `link_host` (read uncached with
  `GetResourceWithLink`; a kind once stored is never overwritten; older rows:
  `enrich link-kinds`, docs/library.md). Both the site
  (`handlers/library/add.go`) and the JSON API (`handlers/api/library.go`)
  branch on the class before asking for a `.torrent`.
- **A tab of its own.** `/lib/links` ("Links", group Source) appears in the
  menu when the user has at least one link or has it open, with a count.
  Clips are links too: they are in Links and, by Media, in Clips
  (`/lib/clips`), never in Movies or Series (docs/library.md). "Torrents"
  leaves links out (`NOT LIKE <prefix>%`), and so does WebDAV `torrents/` and
  its by-name lookup, so a link is neither listed nor reachable by name there.
- **A link's row shows its host** (`· host`, from `link_host`), never the
  address; a clip's also its frame and its name without the file's extension.
  In the Clips tab a clip is a card instead (docs/library.md, "Clip cards").
- No folder `links/` in WebDAV yet.

## Actions and the pre-check

A link has no swarm, so the usual warm-up and the "no peers" watchdog make no
sense. Before Watch, Download and File info web-ui asks the source for one
byte (`jobs/scripts/link_gate.go`, `linkGate`):

- `GET` with `Range: bytes=0-0` through THP, **the same path as the probe**:
  the viewer's own export URL, token included, with a 20 s limit. The body is
  never read (a source that ignores `Range` answers 200 with the whole file).
  The URL is in no log line, error or label.
- THP in production runs with `ENFORCE_SESSION_IP=false`, so the viewer's token
  passes from the web-ui server. With `true` THP may answer 403 on the token or
  the IP and the pre-check would read it as `blocked`; that combination is not
  checked.
- The answer is one class, counted in `webui_link_precheck_total{class}`:

| Answer | Class | Card key | Button |
|---|---|---|---|
| 200 or 206 | `ok` | (the action goes on) | |
| 404/424, `X-Link-Error: gone` | `gone` | `link.gone` | none |
| `denied` | `denied` | `link.denied` | Try again |
| `changed` | `changed` | `link.changed` | Open the new version |
| `no_range` | `no_range` | `link.norange` | none |
| `refused` | `refused` | `link.unavailable` | none |
| `unreachable`, and a deadline of the action | `unreachable` | `link.unreachable` | Try again |
| `busy`; THP 429; 503 with `X-Seeder-Reason: busy` | `busy` | `link.sourceBusy` | Try again |
| bare 403 (THP's gate on a banned ID) | `blocked` | `link.blocked` | none |
| `off`, `verdict`, anything else (`other`) | the same name | `link.unavailable` | none |
| another 5xx, no answer | `error` | `link.unavailable` | Try again |

- The card is `action/errors/link_source`, a temporary one: it is `DoNotCache`,
  so "Try again" asks the source again instead of replaying the failure. A
  deadline on a link draws this card (class `unreachable`) and never the
  torrent's "no peers" card: a link has no peers.
- `webui_link_precheck_total` is the source of the `LinkPrecheckFailing` alert
  (`unreachable`, `busy`, `off`, `verdict`, `error`). Reading the classes in the
  alert: the table above, and docs/user_errors.md, "The link's card before an
  action".

## A source that fails in the middle of a view

The pre-check sees the source at the start; it can refuse later (W2-1):

- THP remembers a 424 from the source the way it remembers a 404 (15 s, same
  key) and exposes `X-Link-Error` and `Retry-After` to CORS
  (`Access-Control-Expose-Headers`).
- The first answer the viewer's browser gets is still nginx-vod's 502, which
  hls.js retries after a second. From the second request on, it is the
  remembered code with `X-Link-Error`.
- The player (`network-recovery.js`) reads `X-Link-Error` from the failed
  fragment or playlist (hls.js `networkDetails`). For a class of the closed set
  on a 404 or 424 it does not retry: the player card shows the class's text
  (`LINK_CARD_KEYS`, kept equal to the Go table by
  `TestPlayerLinkCardKeysAreTheCards`). Its button restarts the stream, and the
  restarted job goes through the pre-check again. On either route hls.js
  first reports the refusal as not fatal: through the transcoder (`~hls`,
  EVENT variants) a fragment's is skipped as a gap; through nginx-vod
  (`~vod`) a fragment's is asked again up to `fragLoadingMaxRetry` (100; read
  off hls.js 1.6.14's source, not measured in a browser); a playlist's is
  asked again up to `levelLoadingMaxRetry` (100). Only a subtitle `.vtt`'s is
  fatal at once. So the player gives up at the first refusal, fatal or not,
  whatever the route, and stops loading (`observe`); before this the card
  never came and the viewer asked ~70 times a minute (`~hls`, the stage
  domain, 2026-12-05).
- Without W2-1 in THP the headers are not visible cross-origin, and the viewer
  gets the old "network" card after the retries. Ship THP first; web-ui is safe
  without it.

## A host turned off

`LINK_DENY_HOSTS` (rest-api and link-seeder, a ConfigMap, up to about 90 s to
take effect, W2-2):

- **The page and the export** of a link on a denied host: 403 `link_door`, the
  card "links are off on this server". The page never says "blocked" for it.
- **The bytes**: link-seeder answers 424 `off`, so the pre-check and the player
  show "temporarily unavailable".
- **A new action** asks rest-api for the link's export first. It gets 403
  `link_door` and shows that card, within 60 s of the deny reaching rest-api
  (W2-14).
- **A request straight to THP** (the player in the middle of a view, an export
  link handed out earlier): THP's private gate reads rest-api's 403 `link_door`
  on an ID of the links class as "public", because a link is never private
  (W2-22). The request reaches link-seeder, which answers 424 `off`, and the
  player shows its card, "temporarily unavailable". It is never a bare 403,
  so nothing says `blocked`.

## A new version

The source changed the file (`changed`): the ID is a function of the source
and its validators, so the new version is a different resource. The card
offers "Open the new version". It posts the form with the body `link:<ID>`
(`common.LinkVersionQuery`), and rest-api answers with the ID of the version
the source serves now. The load job keeps `Link` true for such a query (it does
not read it as an infohash). Only under `LINKS`; with `LINKS=false` the button
leads to the old version.

If the source no longer serves the file, or there is no record of `<ID>`, the
answer is 422 `link_gone` (W2-3): the card "the site no longer serves this
file", an outcome `rejected`, never `error`. A `changed` refusal at insertion
(`link_changed`) has no button: the ID of the new version is not known there.

## Clips (url-import Э4)

- **A clip is a link.** A video of a platform's public post is a resource of
  the link class with `link.kind` `clip` and the post's host in `link.host`.
  Its page, "Add to library", the "Links" tab, the complaint by ID, the refused
  pledge, the pre-check, the player and the status panel are a file's: each
  decision is made on `links.Is` or `Link != nil`, none on `kind`
  (`TestClipPageIsALinkPage`). Two readers of `kind`: the counter
  (`webui_link_opened_total{kind="clip"}`, `linkKind`) and the status panel's
  cache (below).
- **No author, duration or "Open on the site"** on the page: rest-api does
  not give out the post's address (contract §2.6), and the pasted address does
  not reach the cards. The post's description and picture are shown (below).
- **A post with several clips** is `link_several` with `pick` `0`–`19` and a
  `duration`: the card `link.severalClips`, the choice by number
  (`common.PickHash`); each row starts with its number, `#1` for pick `0`
  (`LinkCandidate.Number`), since untitled clips share a name.
- **Insertion codes** — docs/user_errors.md, "Links (url-import Э4, 2026-12)".
- **Reading a clip.** link-seeder asks link-resolver for a locator. There are
  no new `X-Link-Error` classes: `busy` may carry `Retry-After: 900` (the
  platform's circuit breaker on the node), 404 `refused` is the resolver's
  filter, `off` is a link-seeder without a resolver or a platform turned off.
- **"Open the new version"** sends `link:<ID>`; rest-api reads the post again
  by the clip's key: a new ID, 422 `link_gone` (removed, closed, sign-in) or a
  clip's code (`TestLinkNewVersionOfAClip`).
- **The status panel.** The host in link-seeder's frame is the post's host.
  Without a locator in the pod's memory `?stats` does not ask the source and
  keeps the last state. A clip without a strong `ETag` (one platform of wave 1)
  writes no pieces, so the panel draws no cache for it (ruling R13):
  `statusview.Torrent.Clip` and `Strong` from rest-api's link (the page's on
  SSR; the stream reads `GET /resource/<ID>` on each open of link-seeder's
  `?stats`). The exception is a clip whose copy Vault keeps (`vaulted`): the
  viewer reads the copy, so the panel draws Vault's node and its details row,
  as for any link (`keepsNothing` is false there). See
  docs/transfer_status.md, "A clip that keeps nothing".
- **A complaint by the post's address.** The letter's `Source key` is a direct
  file's key (`links.SourceKey`); a clip's versions cannot be found by it. A
  complaint by the Webtor page (the ID) bans as any link's. For a letter with
  the post's address the operator inserts that address through the API (the
  same post gives the same ID), then bans by the ID and `fph`. No new command
  for it in Э4.
- web-ui never sees the post's address, the locator or its cookies.
- **Not checked:** a clip on a live platform — stage after the platform list
  with web-ui-alt's `doors` is on.

### Header, poster, enrichment (2026-12)

Three readers of `kind` more: the header (`ExtendedResource.IsClip`), the
thumbnail service and enrichment. And the library, from the stored
`torrent_resource.link_kind` (docs/library.md): the Clips section and
`TorrentResource.IsClip`.

- **Header.** `link.desc`, the post's description, under the source row as
  escaped text: no markup, no links made of its addresses, its own line
  breaks, clamped as the plot is; `og:description` carries it, the tagline
  otherwise. The name — `<title>`, `<h1>`, `og:title`, the poster's alt — is
  `ShownName`: a clip's without the file's extension (`models.ShownName`,
  which a library row's `TorrentResource.ShownName` uses too). A torrent's or a
  direct link's name stays as it is. `<title>` names the file picked
  (`/path | name`) only for a torrent of more than one file (rest-api's
  `files_count`, not `multi_file`: that is the torrent's multi-file mode,
  true for one file in a folder too): a resource of one file -- any link, a
  single-file torrent, one file in a folder -- is its name alone; the path
  repeated it, slash and all (2026-12-11 audit;
  `handlers/resource/clip_header_test.go`).
- **Poster.** The post's picture: `services/thumbnail` fetches thp's
  `poster.jpg` — the clip's export (download) address with `poster.jpg` for
  the file name, served by link-seeder — once, capped at `MaxImageBytes`; a
  jpeg, png or webp that decodes whole is stored as source kind 4
  (`clip_poster`). Anything else falls back to an ffmpeg frame at a quarter of
  the duration (1 s without one, no 30 s floor). A link other than a clip has
  no picture (`ErrNoSource`).
- **Load.** A link's load makes the picture before the redirect and waits for
  it `clipPosterWait` (10 s) at most, so the page does not get a 404 poster
  the edge keeps for an hour; past that it goes on in the background.
- **Enrichment** of a clip is classification only: `resource_metadata` (the
  adult blur) is written, then the clip's movie/series rows are deleted and
  the status is "no media" — no title search, no AI. The kind is asked after
  the classification: a failed lookup ends in an Error row (not retried
  without force) but the link is classified already.

## The site names the platforms (2026-12)

The site names only the platforms of the clip platform list rest-api reads
(`LINK_PLATFORMS_FILE`, `services/platforms`; which rules count is README
"Platforms on the site"): one source of truth, so a platform turned off there
leaves the site within 30 s of the file changing, without a release. The
names live in the deployment values only. Locales say `{{.Platforms}}`, the
labels joined by `home.listSeparator` (`、` in zh), and the code and fixtures
say `example`.

- **The field.** The placeholder of the home field, of every tool page's field
  and of the navbar's: `home.placeholder` without `LINKS`,
  `home.placeholder_links` with it, `home.placeholder_posts` ("…or a link to a
  page, file or post") while the list names a platform.
- **The line under the field** (`data-home-accepts`), on the home page only: a
  tool page has its own pitch, and the home page stays a torrent page. It is
  a footnote, not a pitch: `text-xs` in `w-muted` at 80% (about 4:1 on the
  page, below the token's own 5.6:1; owner, 2026-12-09: smaller and quieter). Only
  with `LINKS`: without it pages and files are refused. `home.accepts` names
  what the field opens; `home.acceptsPosts` adds "your posts on" the
  platforms named: the site is a tool for one's own content (owner,
  2026-12-09). Both end in "watch and download". The line hangs on `LINKS`
  alone, not on the list: with `LINKS` and no `LINK_PLATFORMS_FILE` it is
  `home.accepts`, so a release carrying it shows it at once wherever `LINKS`
  is on. Every render of the home view has it: `/`, `/<lang>/`, the job page
  the home form answers with, and a resource's not-found page
  (`handlers/resource/get.go`, empty data).
- **The texts** (`siteKeys`, `services/i18n/site_texts_test.go`): every key in
  12 locales, the placeholders of the English one, never "find"/"search" (en)
  or "ищ"/"найд"/"поиск"/"стрим" (ru): Webtor is a player, not a search
  engine. Nothing the resolver cannot do is promised: no private posts, no
  sign-in, no quality above what the platform serves.
- **A switch the site does not see.** "Video files" and the platforms' posts
  open only at a media door of rest-api (`LINK_MEDIA_DOORS`): elsewhere a file
  is refused `link_file` and a clip is closed (rest-api
  `services/links_clip.go`, `clipsBy`). That list, and `LINK_DOORS`, are
  rest-api's env, not the platform list. Emptied as the first means of
  rollback, they leave the site naming the platforms and every post pasted
  fails. To take the mentions off as well, turn the rules off (`enabled:
  false`, or drop their `site`) in the same window.

### Demo menu

"Try the demo" is a menu of public examples the site can play, one per kind
of input: a torrent, a web page with a torrent, a link to a video file and a
public post of each platform named. The list is `DEMO_EXAMPLES` (README
"Demo menu"), a JSON list of `{kind, url, platform, hash, id, imdb, title,
poster, play, credit, license}` in the deployment values: legal and stable examples
only (official accounts, public domain, free licences); the code and
fixtures say `example.org`.

- **What is shown** (`web.Helper.DemoExamples`, template `demoExamples`):
  `torrent` always; `page` and `file` with `LINKS`; a `post` with `LINKS`
  and while the list names its platform, so a platform turned off takes its
  post off the menu within 30 s, like its mentions. A post's item says the
  kind and the platform's label (`home.demo.post`, "Post with a video on
  {{.Platform}}"), never the account that posted it. One item is the old
  single button; none is the `DEMO_MAGNET` torrent, and without
  `DEMO_MAGNET` no demo at all (README "The demo torrent"); more is a split button
  (owner, 2026-12-16; `docs/uikit.html`, "Demo split button and menu"): its
  main part plays the torrent example at once -- the first item of kind
  `torrent`, the first item when there is none -- with the same form and
  `try-demo` as that item in the menu, and the arrow beside it opens a native
  `<details>` menu of every item, that one included, each a form of its own.
  The menu alone, from 2026-12-10, lost two thirds of those who wanted a
  demo: of 60 sessions that opened it (15-16.12), 19 chose an item, and none
  started a demo another way. The arrow is named "More examples"
  (`home.demo.more`). The menu opens downwards on a phone and upwards from `sm`: upwards, five
  items ran under the navbar on a phone even at the top of the page
  (2026-12-11 audit). It works without JavaScript; with it a click outside the open
  menu and Esc close it (`lib/demoMenu.js`, wired once per window on the
  document; the native `<details>` closed by its own button only).
- **A row is poster, title, kind** (owner, 2026-12-10, the "rich popup" of
  three layouts). `title` (up to 80 characters, no `<>{}`) is the content's
  name, not translated; `poster` is a picture of this site, a path under
  `/pub/` (`.jpg`, `.png`, `.webp`; anything else skips the item,
  `field=poster`), shown 40×60 (2:3). The deployment ships the files with
  the chart's `public` files (helmfile `values/web-ui/pub/demo/`, 320×480).
  Without a title the row is the kind alone, as before. Not from
  enrichment: of the five items of 2026-12-09 two had nothing to enrich
  from (an archive's identifier with a black first frame, a stock file's
  name with no picture).
- **The item's page says the same** (`GetData.ShownName`,
  `GetResourcePosterURL`): the header, `<title>` and `og:title` of a page
  without enrichment use the item's `title`, and the header's picture is
  its `poster`. A page is an item's by `common.DemoOf`, the id alone: a
  `file` or `post` item names its resource `id` (40 hex) in the values,
  stable for every visitor (checked 2026-12-09) but a function of the
  link's source key and version: when the source changes the page has a new
  id and shows its own name and picture again until the values follow.
- **The item starts playing** (`autoplay=1`, and `play`, the path of the
  file, when the values name one; without it the page's own choice of
  file). The log host of that submit (`partials/load/progress`) carries the
  file as a hidden input and `data-redirect-hash="action=stream"`;
  `progressLog.js` (`redirectURL`) puts both on the redirect, as `?tool=`
  rides: `/<id>?file=…#action=stream`, the resource view's own deep link,
  the one continue-watching uses. Never the load job, whose log is replayed
  to whoever loads the same torrent. The fragment survives because the
  redirect of a div host is an async link, pushed to the history before the
  page loads (a form's answer is pushed after, without it). The player
  autoplays as it does for every start; a browser that refuses sound
  without a tap (an iPhone) leaves it paused with its play button. The
  fragment stays in the address, as continue-watching's does: a reload
  starts again, `hasJob` keeps a swap of the view from starting twice.
- **Credit.** A free licence asks for one (CC BY): `credit` is shown as
  written in the values, linked to `license`, under the header of the
  example's resource page (`data-demo-credit`), where the work is shown --
  for the torrents above and for a `file` or `post` item with its `id`. The
  menu never shows it (owner, 2026-12-09: the credit on the page is
  enough). No film titles in it.
- **The page item says its page** (2026-12): a `page` item's resource is
  a torrent, and nothing on it said the demo was "open a web page, get its
  torrent" -- a line under the title says where it came from, by host
  (`home.demo.fromPage`, "From a page on example.org",
  `DemoExample.PageHost`, `www.` dropped).
- **The clip ends on a next step** (owner, 2026-12): the clips are 10-14 s
  and ended on a frozen frame. On an item's page a card comes up inside the
  player at `ended`, over the picture as the resume prompt does -- in
  fullscreen too; an iPhone's system player is left for it -- and goes at
  `play` or `seeking` (Watch again, Play, the
  viewer scrubbing back): "Try your own link" to the home page's field,
  "Watch again" (from the start, playing), and for a guest "Sign in" (back
  to the item's page after). The card's markup is the item page's
  (`partials/file.html` `<template data-demo-end>`, rendered only for
  `.Demo`), drawn by the player (`lib/player/Player.jsx` `pageCard`); the
  controls stay usable over it, the top bar (title, share) is hidden under
  it (`docs/player.md`). Until 2026-12-12 it was a row of buttons
  under the player (`lib/demoEnd.js`, removed). Umami `demo-end` with
  `kind` `demo` and `action` `own-link` / `replay` / `sign-in`. The file
  card's root says how its file ends (`data-end-kind`: `demo`, `film`,
  `episode`, `last-episode`); on the page of any video but a demo's the same
  `<template data-demo-end>` can hold a save or sign-in card instead
  (`docs/next_steps.md`, "At the end of a video"). Its links are async
  navigations of main, as the page's are: the player binds the card it draws
  (`docs/player.md`, "The cards' links are async navigations").
- **Umami.** `try-demo` on the item chosen, with `kind` and, for a post,
  `platform`. The series goes on from the old `try-demo` of the single
  button, which now also carries `kind`. Since 2026-12-15 also
  `demo-menu-opened` on each opening of the menu and `demo-end-shown` when
  the end card comes up (with `kind`, `demo` here; events from before it was
  added have none);
  since 2026-12-16 `try-demo` says where it came from: `via=button` (the
  split button's main part) or `via=menu`; the single
  button has none (`docs/analytics.md`, "The demo and the translation
  upsell").
- **A switch the site does not see** applies here too: with the site's door
  out of `LINK_MEDIA_DOORS` the `file` and `post` items are shown and fail.
  Take them out of `DEMO_EXAMPLES` (the pods restart with the values) when
  closing the media door.

### Platform pages

Each platform on the site has a tool page at its `site.slug` ("save your own
videos from <platform> posts", a tool for one's own content; its last line
links the terms, §12.6 `#own-content`; a platform with `site.noun: clips`
speaks of clips of one's own channel instead, never of past broadcasts), its copy written once under
`tool.platform.*` and derived per platform at start. It follows the list as
the mentions do: a platform turned off answers 404 and leaves the sitemap,
the footer and the related cards within 30 s of the file changing. The page
sits outside the torrent frame (no stats, trust strip, toolkit or shared
FAQ). How it is built, what is live and what waits for a restart:
`docs/tool_pages.md`, "Страницы площадок". The same switch the site does not
see applies: with the site's door out of `LINK_MEDIA_DOORS` the pages stay
and every post pasted there fails.

## Complaints

The support form (`handlers/support`) takes a link two ways (docs/support.md):

- **By ID.** A link's ID is banned like a hash, and the notice carries the
  fingerprint of the file bound to its host (`fph` of rest-api, 32 bytes in
  `PushRequest.Fingerprint`), never the bare `fp`: that would take the same file
  down on every other site. abuse-store keeps a fingerprint on the primary hash
  only, so the link's ID goes first. rest-api failing never holds up the ban.
- **By source address.** One `http(s)://` address in the field, nothing else,
  no 40-hex in it. Nothing is banned (W2-7): the complaint goes as a letter to
  support with cause `QUESTION` (or `CSAM_REPORT`), with the lines
  `Source key: <sk>` and `Cause: <the cause chosen>`, plus the reporter's name
  and statements the form collected for that cause. The address itself goes
  nowhere. An address with a 40-hex in it is banned by that hash, as before.

**What the operator does with the letter:** `torrent-store link keys --sk <sk>`
lists the IDs of the versions; after a look, the ban goes by the moderation
session (admin port of abuse-store) with those IDs, not by the `sk`. Until
the owner decides on automatic moderation of links (decision 11), the agent
only reports.

## Vault (url-import Э3)

A link is saved to Vault only under `LINK_VAULT`; without it the pledge is
refused (`ErrLinkNoVault`, 422 `link_vault`, `link.vaultOff`) and the page draws
neither the pledge button nor the modal. Under it `vault.LinkRefusal` refuses a
link read over http, and the page says why in place of the button. A clip
without a strong validator is pledged too (since 2026-12-11): Vault copies it
in one go and starts over on a break, never resuming (vault c4bb6d2, image
`sha-76fc9b3`; the rollout order and the rollback are in docs/vault.md). The
copy is served by Vault's `~v` mod, which web-ui never builds or sees:
docs/vault.md, "Links (url-import Э3)". A start after the save is a new job,
not the replay of one from before it (the job key carries the Vault state,
docs/player.md "Vault in the key"; owner 14.12).

A link's status reads Vault whenever Vault is configured, not by `LINK_VAULT`:
copies play with the flag off (pledges closed, rollback step 1, `web-ui-alt`
only during rollout step 5). To the link's pledgers the copy's states outrank
the source's (`statusview.linkCopyKey`): `link_copying` (badge
`link.vaultCopying`), `link_copied` ("Копия в Vault от YYYY-MM-DD", the day in
UTC; without a date "Хранится в Vault") and `link_copy_failed`
(`link.vaultFailed`). link-seeder's frames come without `~v` (TorrentStat), so
for a link that lives only in its copy the source says `gone` while the page
says the copy. Anyone else (anonymous, or signed in without a pledge of their
own) is shown a stored copy as the cache, whole ("В кэше", 100%, no date), which
a refusing source does not outrank either, and nothing of a copy being made or
failed: the source's own status (owner 2026-12-18; docs/transfer_status.md "Who
is shown Vault's states").

## Metrics

- `webui_link_precheck_total{class}`: 13 classes, all series at 0 from the
  start; a torrent is never pre-checked.
- `webui_link_opened_total{kind}`: links the form passed, `kind` ∈ `media`,
  `clip` (and `torrent` for a link that became a torrent).
- `player-recover-card-shown {reason: link, cause: <class>}` in Umami.

Alerts of the link-seeder side (`LinkSeederTrafficHigh`, `LinkResourceTrafficHigh`,
`LinkPrecheckFailing`, `LinkCacheShardHigh`, `LinkSeederPanics`,
`LinkSeederFdsHigh`) are in the infra plan; web-ui feeds only
`LinkPrecheckFailing`.

## What web-ui never sees

The address of the source. web-ui knows `link.host`, the fingerprints and the ID;
the address stays with rest-api and torrent-store, and the export URL with the
viewer's token lives only inside the pre-check request. From a complaint by
address only `sk` reaches the letter. A metric label or a Umami property is the
class, not the host.

## Roll-back

web-ui below the branch that holds Task 4: "Add to library" on a link answers
500 (the old code asks for a `.torrent`). Below Task 5: the badge says
"Torrent" and the report button is missing. Below Task 8: the player shows the
"network" card in the middle of a view. A closed door (empty `LINK_MEDIA_DOORS`
in rest-api) does not require rolling web-ui back: pages of existing links open.

## Not checked

- A build with the real `go.mod` and the torrent-store tag (the branch is
  built through `alt.mod`).
- `ENFORCE_SESSION_IP=true` with the pre-check.
- `Enrich` on a link's ID; WebDAV `all/` and `GET /library` rows for links.
- The whole path on a live link: stage after the door opens.
