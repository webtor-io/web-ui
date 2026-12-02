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

### Who may open a resource page

A resource page (`/<infohash>`) opens for anyone holding the link by default.
Three independent switches narrow that; with several on, the strictest wins:

| Variable | Default | Effect |
|---|---|---|
| `ONLY_AUTHORIZED` | off | on: every page of the web interface requires signing in |
| `RESOURCE_LINKS_REQUIRE_SIGN_IN` | off | on: an anonymous visitor opens only the torrents they added themselves and the demo torrent (`DEMO_MAGNET`, by infohash). Any other resource link sends them to `/login?from=resource` and back to the same page, language and query kept; scripts get an empty `401`. The file actions (download, stream, preview, file info) and the player's track choices answer such a visitor `401` too. Signed-in users open every link. A link to a torrent that does not exist is still a `404` |
| `USE_DIRECT_LINKS` | on | off: a resource page opens only if it was added in this session or is in the signed-in user's library; everyone else is sent to the home page |

"Added themselves" means through this site in this browser: the form, a
`/magnet:?…` link or a `/share` link. The list lives in the session cookie,
which lasts 30 days from the session's last write, and keeps the last 50 adds.
It is kept only where something reads it: for anonymous visitors under
`RESOURCE_LINKS_REQUIRE_SIGN_IN`, and for everyone with `USE_DIRECT_LINKS` off.

What `RESOURCE_LINKS_REQUIRE_SIGN_IN` does not cover:

- a `/magnet:?…` or `/share` link is an add, so anyone holding a torrent's
  magnet opens it without an account: the flag asks for one, it does not hide
  a torrent;
- `/embed` stays open while embeds are on (`USE_EMBED`); with both on, the
  embedded player's track choices are answered `401` and not saved;
- the JSON API, the Stremio addon, WebDAV and S3 have their own authentication.

An empty `DEMO_MAGNET` exempts nothing; one without a readable infohash exempts
nothing either and is logged once at start. Each refusal is logged at info as
`user error shown` with `reason=resource_links_require_sign_in`,
`surface=page|action` and the `status` answered.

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