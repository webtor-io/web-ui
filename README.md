# web-ui

Some features to mention:

1. Lightweight - less JavaScript code, no frontend frameworks, fewer bytes sent to the client.
2. Based on [webtor REST-API](https://github.com/webtor-io/rest-api).

## Roadmap

- [x] Torrent/magnet upload
- [x] Torrent listing
- [x] Direct file download
- [x] Direct folder download as ZIP-archive
- [x] Picture preview
- [x] Audio streaming
- [x] Video streaming
  - [x] Base player
  - [x] Subtitles support
  - [x] OpenSubtitles support
  - [x] Chromecast support
  - [x] Embed control
  - [x] Subtitle uploading support
  - [ ] Subtitle size control
- [x] Authentication
  - [x] Passwordless authentication
  - [x] Patreon account linking
  - [x] Google authentication
  - [x] Patreon authentication
- [x] Ads and statistic integration support
- [x] Misc
  - [x] Feedback form
  - [x] Allow magnet-url as query string
  - [x] Add dark/light theme switch
- [x] Chrome extension integration
- [x] Embed support
  - [x] Base version
  - [x] Extended version
- [x] Library
  - [x] Torrents
  - [x] Movies
  - [x] Series
  - [x] Watched/Rate
- [x] Content enrichment
    - [x] OMDB
    - [x] Kinopoisk Unofficial
    - [x] TMDB
- [x] Vault
- [x] Discover
  - [x] AI Recommendations
- [x] Integrations 
  - [x] Stremio
  - [x] Stremio Addons
  - [x] WebDAV
  - [x] S3
  - [x] RealDebrid
  - [x] TorBox
- [x] i18n

## Setting up connection to Webtor RestAPI

You have to set up connection to [Webtor RestAPI](https://github.com/webtor-io/rest-api) before using WebUI.

If you have already installed [backend part](https://github.com/webtor-io/helm-charts),
then you have to proxy rest-api from your k8s instance to your local machine with [kubefwd](https://github.com/txn2/kubefwd):
```
sudo kubefwd svc -f metadata.name=rest-api -n webtor
```
or with [kubectl](https://kubernetes.io/docs/tasks/tools/#kubectl):
```shell
kubectl port-forward svc/rest-api 9090:80 -n webtor

# you have to setup additional environment variables before starting application
export REST_API_SERVICE_PORT=9090
export REST_API_SERVICE_HOST=localhost
```

If you have [RapidAPI subscription](https://rapidapi.com/paveltatarsky-Dx4aX7s_XBt/api/webtor/)
you can just do the following:

```shell
export RAPIDAPI_KEY={YOUR_RAPIDAPI_KEY}
export RAPIDAPI_HOST={YOUR_RAPIDAPI_HOST}
```

### SESSION_SECRET (required)

The application refuses to start without it:

```shell
export SESSION_SECRET=$(openssl rand -hex 32)
```

There is deliberately no default. This one value is the HMAC key for session
cookies, CSRF tokens, Stremio playback links, one-click unsubscribe links,
and — unless `S3_SIGNING_SECRET` is set separately — the derivation of every
user's S3 secret access key. A shared or guessable value therefore makes all
of those forgeable by anyone who knows it, which is why a working default was
removed rather than kept for convenience.

Keep it stable: changing it invalidates every existing session and every
issued S3 credential at once.

### Who may open a resource page or follow a magnet link

A resource page (`/<infohash>`) opens for anyone holding the link by default,
and a magnet link loads for anyone. Four independent switches narrow that;
with several on, the strictest wins:

| Variable | Default | Effect |
|---|---|---|
| `ONLY_AUTHORIZED` | off | on: every page of the web interface requires signing in |
| `RESOURCE_LINKS_REQUIRE_SIGN_IN` | off | on: an anonymous visitor opens only the torrents they added themselves, the torrents in their guest library (`GUEST_LIBRARY`) and the demo torrent (`DEMO_MAGNET`, by infohash). Any other resource link sends them to `/login?from=resource` and back to the same page, language and query kept; scripts get an empty `401`. The file actions (download, stream, preview, file info) and the player's track choices answer such a visitor `401` too. Signed-in users open every link. A link to a torrent that does not exist is still a `404` |
| `MAGNET_LINKS_REQUIRE_SIGN_IN` | off | on: an anonymous visitor following a magnet link in a URL someone else built (a site, an app, the browser extension) is sent to `/login?from=magnet` and back to the same link afterwards; scripts get an empty `401`. Nothing is loaded and nothing counts as their own add. The demo torrent, a torrent they added themselves through the form and one in their guest library still load; signed-in users follow every link |
| `USE_DIRECT_LINKS` | on | off: a resource page opens only if it was added in this session or is in the visitor's library (the signed-in user's, or else the guest library); everyone else is sent to the home page |

"Added themselves" means through this site in this browser: the form, and a
`/magnet:?…` or `/share` link that `MAGNET_LINKS_REQUIRE_SIGN_IN` lets
through. A link to a torrent page or a `.torrent` file through the form
(`LINKS`) counts too: it has no infohash until rest-api answers, so the load
job's redirect carries a token (`?own=`, ten minutes) signed for a key this
session holds, and the page records the add from it, then redirects to the
same URL without the token; in another browser the token opens nothing. The
async navigation fetches through that redirect and would push the address it
asked for, so the resource page's script takes the token out of the address
too (`history.replaceState`, `lib/historySeed.js` `dropOwnToken`). A reload
is no worse for it: the add is in the session from the first load, with the
token or without it, before its ten minutes are up or after. The list lives in the session cookie, which lasts 30
days from the session's last write, and keeps the last 50 adds. It is kept
only where something reads it: for anonymous visitors under
`RESOURCE_LINKS_REQUIRE_SIGN_IN` or `MAGNET_LINKS_REQUIRE_SIGN_IN`, and for
everyone with `USE_DIRECT_LINKS` off.

What `RESOURCE_LINKS_REQUIRE_SIGN_IN` does not cover:

- with `MAGNET_LINKS_REQUIRE_SIGN_IN` off, a `/magnet:?…` or `/share` link is
  an add, so anyone holding a torrent's magnet opens it without an account:
  the flag asks for one, it does not hide a torrent;
- `/embed` stays open while embeds are on (`USE_EMBED`); with both on, the
  embedded player's track choices are answered `401` and not saved;
- the JSON API, the Stremio addon, WebDAV and S3 have their own authentication.

What `MAGNET_LINKS_REQUIRE_SIGN_IN` covers: `GET /magnet:?…`, its
percent-encoded form `GET /magnet%3A%3F…` (the installed app's `magnet:`
handler, see `docs/pwa.md`), both also under a language prefix, and
`GET /ext/magnet?url=…` (the browser extension); `GET /show?magnet=…` and
`GET /share` redirect to these and are covered with them. What it does not
cover:

- the form (`POST /`): a pasted magnet, an uploaded `.torrent`, the home
  page's demo button and the extension's `.torrent` hand-off
  (`/ext/download`) all load without an account. The flag asks for one, it
  does not hide a torrent;
- a magnet without a readable infohash, which gets the same error as before;
- `/embed` while embeds are on (`USE_EMBED`): a site embedding the player
  hands it the magnet in the request body, and it loads without an account;
- the JSON API, the Stremio addon, WebDAV and S3 have their own authentication.

After signing in, the visitor comes back to the URL they were sent from. It
is kept in the session, which is bounded, so a return URL over 1024 bytes is
shortened: a magnet drops its trackers, then everything but its infohash, and
comes back as `/magnet:?…`; any other URL drops its query.

An empty `DEMO_MAGNET` exempts nothing; one without a readable infohash exempts
nothing either and is logged once at start. Each refusal is logged at info as
`user error shown` with `err_key=error.unauthorized`, the flag as `reason`
(`resource_links_require_sign_in` with `surface=page|action`,
`magnet_links_require_sign_in` with `surface=magnet` for the `/magnet:` route
or `surface=ext` for `/ext/magnet`) and the `status` answered. Nothing of the
torrent is logged.

### Guest library (`GUEST_LIBRARY`)

`GUEST_LIBRARY` (off by default) lets a visitor without an account save torrents
to a library and keep watch positions; both move into the account on sign-in.
It needs the Redis session store and Postgres. The start says `guest library: on`,
or `guest library is off` with what is `missing`. Turning the flag off stops new
saves only: what was saved still opens, lists, can be removed and moves on
sign-in until it expires, 30 days after the last save or visit to `/lib`. Under
`RESOURCE_LINKS_REQUIRE_SIGN_IN` a guest saves only what they may already open.
Details: `docs/guest_library.md`.

### Links to torrent pages (`LINKS`)

`LINKS` (off by default) lets the form take the `http://` or `https://`
address of a torrent's page or of a `.torrent` file. web-ui passes it to
rest-api as the body of `POST /resource`; rest-api fetches it and answers
with the torrent behind it, which the load job opens as it opens a magnet.
Off, such an address gets the refusal it always had (`error.webpage_url`,
`error.torrent_url`). On or off, an address without a scheme (`www.…`) is
refused as before, and one with a standalone 40-hex token is read as that
infohash, as before. On, the home page also says under the field what it
opens (`home.accepts`; docs/links.md «The site names the platforms»).

Whether rest-api opens links at all is its own switch, `LINK_DOORS`: in
front of a rest-api whose doors do not list this site, a link gets
rest-api's `link_door` refusal. Each submit of a link is a load job of its
own (no lookup by hash, never replayed to the next visitor). At start
web-ui logs `links: on` or `links: off, LINKS is not set`; links rest-api
opened are counted in `webui_link_opened_total` (`docs/metrics.md`).

### Platforms on the site (`LINK_PLATFORMS_FILE`)

`LINK_PLATFORMS_FILE` names the clip platform list rest-api and the link
resolver read: in the cluster `/etc/webtor/links/platforms.json`, key
`platforms.json` of ConfigMap `links`, mounted as a directory. The site
names a platform of that list only with `LINKS` on and only when its rule

- is `enabled: true`,
- serves this site's door, the host of `DOMAIN`: listed in `doors`
  (case-insensitive) or `doors` empty,
- has a `site` entry: `{"label": "…", "slug": "…-downloader"}`, and for a
  platform whose posts are a thing of their own, `"noun": "clips"`.

The platforms' names live in the deployment values, never in the code. The
label is letters, digits, spaces and `.&+()-`, up to 32 characters; the slug
is lower-case words joined by `-` and ending in `-downloader`, so it can
never take a route the site already has. The noun, optional, is one
lower-case word naming the copy of the platform's page: `clips` is
`tool.platformClips.*` over the shared `tool.platform.*` ("Clip Downloader",
clips of one's own channel, never past broadcasts or live streams), for a
platform whose links open clips only; `channels` is `tool.platformChannels.*`
(videos of posts of one's own public channel, only those the platform plays
in a browser without its app), for a platform whose links open posts of
public channels. A noun with no copy in the locales
adds no page (`platform page skipped`, `reason=keys`). A rule with a bad name, label,
slug or noun, or a name or slug taken by a rule before it, is skipped with a warning
`platform site skipped` that names its number and the field, not the value;
a rule off or without `site` is left out silently. Other fields of a rule
are ignored, as rest-api ignores `site`.

The file is read again every 30 s. A platform turned off (`enabled: false`,
its door taken out of `doors`, `site` removed) leaves the site within 30 s
of the file changing; kubelet updates the mounted ConfigMap in about a
minute. What the site builds from the list at start keeps that start's
`label`, `slug` and platforms: a new label or slug, or a platform turned on
later, reaches it at the next start. A missing file is an empty list; a file
that does not read or parse keeps the list read before, with a warning on
every read.

At start web-ui logs one line:

| Configuration | Line |
|---|---|
| `LINKS` off | `platforms on the site: off, LINKS is not set` |
| no `LINK_PLATFORMS_FILE` | `platforms on the site: off, LINK_PLATFORMS_FILE is not set` |
| platforms named | `platforms on the site: x, y (<path>, re-read every 30s)` |
| none | `platforms on the site: none (<path>, re-read every 30s)` |

and `platforms on the site: …` again whenever the set changes.

Whether a platform's posts open is rest-api's to decide (its own switches,
`LINK_DOORS` and `LINK_MEDIA_DOORS`, which the site does not see).

Each platform on the site also gets a tool page at `/<slug>`, served while
the list has the platform and 404 otherwise (`docs/tool_pages.md`, "Страницы
площадок").

### The demo torrent (`DEMO_MAGNET`)

The code names no demo: what it plays comes from the deployment values.

| Variable | Default | What it gives |
|---|---|---|
| `DEMO_MAGNET` | empty | the demo torrent: the "Try the demo" button (the menu's default), its sign-in exemption, the torrent of the `/embed/example` pages and of the webtor-cli card on the home page |
| `DEMO_TORRENT` | empty | the address of that torrent's `.torrent` file, for the `torrent_url` embed example |
| `DEMO_FILE` | empty | a file in that torrent as the embed SDK's `path` takes it (`/<name>.mp4`), for the `path` and `pwd_with_file` embed examples and the card's "launched vlc" line |
| `DEMO_IMDB_ID` | empty | the IMDb id of that torrent's film, for the `imdb` embed example |

Without `DEMO_MAGNET` (and without `DEMO_EXAMPLES`) there is no demo button,
`/embed/example` answers 404 and the card shows the command with a placeholder;
an embed example whose own value is empty is not listed and answers 404. At
start web-ui logs which examples are off and why: `embed examples: off,
DEMO_MAGNET is empty`, `embed examples: on, but path (DEMO_FILE is empty), …
off` or `embed examples: on`.

### Demo menu (`DEMO_EXAMPLES`)

`DEMO_EXAMPLES` (empty by default) turns "Try the demo" into a split button:
its main part plays the first `torrent` example (the first entry when there is
none) at once, its arrow opens a menu of all the public examples, a JSON list
in the order shown:

```json
[{"kind": "torrent", "url": "magnet:?xt=urn:btih:…", "credit": "…", "license": "https://…",
  "title": "…", "poster": "/pub/demo/torrent.jpg"},
 {"kind": "page", "url": "https://…", "hash": "<40 hex>", "play": "/<dir>/<file>.mp4"},
 {"kind": "file", "url": "https://…", "id": "<40 hex>"},
 {"kind": "post", "platform": "<a name of the platform list>", "url": "https://…"}]
```

A `torrent` is what the field reads as one (a magnet or an infohash); the
other kinds are `https` addresses without a user. A `page` carries `hash`,
the infohash of the torrent behind it, which rest-api gives for the page. `credit` (up to 80
characters, no `<>{}`) links to `license` and is shown on the item's page
only, under its header, never in the menu: so only the torrent items (`torrent`,
and a `page` by its `hash`) show one, and a `file` or `post` item has to be an
example that asks for no credit, unless it names its page by `id` (the
link's resource id, 40 hex). `title` (as `credit`) and `poster` (a path of
this site under `/pub/`, a 2:3 picture) make the item's row in the menu, and
its page's name and picture instead of the resource's own. Every item starts
playing once loaded: `play` names the file (a path from the resource's root),
otherwise the page's own choice. An
entry that does not hold is skipped with a warning `demo example skipped`
naming its index and field, never the address. The examples live in the
deployment values, never in the code.

What is shown follows the dependencies: a `torrent` always; a `page` or a
`file` only with `LINKS`; a `post` only with `LINKS` and while the site names
its platform (`LINK_PLATFORMS_FILE`, live: a platform turned off takes its
post with it), labelled from the list. One item left is the one button it
always was; none is the `DEMO_MAGNET` torrent, as without the variable, and
with no `DEMO_MAGNET` either there is no demo at all. Each
item is a form posting to `/` like the field, so a guest adds it to their own
session and opens it under `RESOURCE_LINKS_REQUIRE_SIGN_IN`; only
`DEMO_MAGNET` is exempt from the sign-in by hash. No demo item's page shows
ads: a link's page has none, and a torrent's page with the infohash of
`DEMO_MAGNET`, a `torrent` item or a `page` item's `hash` has none for
anyone and carries the item's `credit` (docs/links.md «Demo menu»). At start
web-ui logs
one line: `demo examples: off, DEMO_EXAMPLES is empty: the demo is
DEMO_MAGNET`, `demo examples: off, no entry of DEMO_EXAMPLES holds: the demo
is DEMO_MAGNET` (both end in `DEMO_MAGNET is empty too: no demo button` when
it is), or the kinds and platforms, `demo examples: torrent, page,
file, post x`. More in docs/links.md «Demo menu».

## Usage

```shell
./web-ui help
NAME:
   web-ui - runs webtor web ui v2

USAGE:
   web-ui [global options] command [command options] [arguments...]

VERSION:
   0.0.1

COMMANDS:
   serve, s  Serves web server
   help, h   Shows a list of commands or help for one command

GLOBAL OPTIONS:
   --help, -h     show help
   --version, -v  print the version
```

## Development

```
npm install
npm start
```

## Building

```shell
make build
```