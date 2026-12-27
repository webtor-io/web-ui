# Status codes and caching

What the site answers for a URL that does not name a page, and how long the
edge and browsers may keep the built assets. Since 2026-09-23.

## Resource URLs that name nothing: 404 with the home page

`GET /:resource_id` (`handlers/resource/get.go`, `notFound`) answers **404
with the home page** — the form, and the reason above it — in three cases:

| Case | Key | Example |
|---|---|---|
| the ID is not one: no run of five hex digits (`common.SHA1R`) | `error.invalid_resource` | `/wp-login.php`, `/library`, `/index.html`, `/apple-touch-icon-precomposed.png` |
| rest-api has no torrent under it (answers 404) | `error.not_found` | a share link whose torrent is gone, a mistyped hash |
| the viewer's own upload (`uploads.Owned`) that rest-api no longer has — a 404, or a 403 `no_record` — while the viewer's library row of it is there (`uploadGone`) | `upload.gone` | an upload the cleaner evicted |

The third case is the second with its own text: the owner learns the upload
is gone rather than that it never was. It also erases what web-ui derived
from the upload's files — enrichment rows and pictures, not the watch history
or the subtitle bindings (`uploads.Forget` with `certain` false: the answer
is wrong while the upload's home node is away) — and the error block carries
the Umami impression `upload-gone-shown` (`docs/analytics.md`, "Uploads").
Anyone else, the owner without a library row included, gets
`error.not_found` or rest-api's refusal. A deleted upload has no library row
left: "Delete all" on its own page returns to `/lib/uploads` instead of
this page (`docs/uploads.md`).

The body is `index.Render` with an empty `index.Data` — the same page the
visitor used to reach through the redirect, now at the URL they asked for;
the hidden `instruction` field stays empty, so a dead path never becomes a
tool instruction. The X-Robots-Tag is the route's default `noindex, follow`
(resource pages are not in the sitemap). JSON clients get
`404 {"status":"error","message":<key>}`; the async navigation renders the
404 body like any other (`async.js` does not look at a 404's status). The answer
is `Cache-Control: private, no-store`: it is the home page of whoever asked,
signed-in navbar and continue-watching row included, and some of these URLs
end in a static extension an edge may cache 404s for. Each answer logs
`user error shown` with `err_key` and `surface=page`.

**Why.** The first two cases used to be `302 /?err=…`, i.e. a 200 home page with
`index, follow`. A search engine cannot drop a URL that answers 200: in
September 2026 one index held 2,335 stale hash URLs, about 27% of them
answering that redirect. In the 24 h to 2026-09-23 12:00 UTC the two
branches took 2,223 (invalid, 688 of them one icon probe) and 1,079 (not
found) requests.

**What still redirects**, deliberately:

- a refused resource — banned or stoplisted, rest-api answers 403,
  `error.forbidden` (3,785 in the same 24 h). Its handling is a separate
  policy and did not change;
- a failure on our side (rest-api or the database did not answer): it says
  nothing about whether the URL is dead;
- every form error — `POST /` and the `/magnet:?…` GET that shares its
  handler — through `web.RedirectWithError`, unchanged.

A banned hash whose torrent has already left the store is indistinguishable
from an unknown one: rest-api answers 404 for both, so it gets the 404 page
with `error.not_found`, as it got that message before.

## `/?err=…` is noindex

The home page and the tool pages (`handlers/index`) set `X-Robots-Tag:
noindex` when the query carries `err` — the state of one visit after a
failed form, not a page. The canonical still points at the clean URL.

## Legal pages

`/legal/<name>` renders `templates/views/legal/<name>.html`; a name without a
view answers 404 with `error/page` and `error.page_not_found` (it used to be a
bare 500 from the template manager — `template.Manager.HasView` is the
check). `/legal/terms` is a 301 to `/legal/tos` in the request's language,
and so is the bare `/legal` (without its own route the resource catch-all
took it for a torrent id). Aliases live in `handlers/legal/handler.go`.

## An async request for a fragment the page does not have: 406

An async request (`X-Requested-With: XMLHttpRequest`) carries the layout of
the block it is swapped into: `X-Layout` and `X-Update-*`, template bodies
taken from the block's `data-async-layout` / `data-async-update-*`
(`lib/async.js`). The template manager executes them against the view the
handler chose (`services/template` `HTML`). When that view defines no
template by a name the body calls, html/template refuses it while escaping,
before anything runs (`*template.Error`, `ErrNoSuchTemplate`): the block
belongs to another page. Seen in production, 23 in one day (2026-12-05),
each a 500: the resource page's status renewal (`resource/status_inner`;
`lib/statusStream.js` re-fetches `window.location`, which a click has
already moved on) reaching `/login`, the OAuth callback or Discover; `#main`
reaching `/ext/magnet`, a document of its own without `main`; `#content`
(`resource/content`) reaching the home page.

That answer is **406** with a plain-text body and a warning `requested
fragment is not in the view` (`view`, `route`). Everything else that fails
to render -- a helper's error, any other escaping error -- stays 500
(`services/template/layout_fragment_test.go`). On a 406 `lib/async.js` swaps
nothing in: a GET, or the GET a POST was redirected to, is loaded as a
document (`navigate`, `res.url`); a POST answered without a redirect is never
sent again and the page stays as it is; a background reload (`el.reload()`)
leaves the page alone, so a playing video is not taken away. Not chosen:
defining every resource template on the login page, or an empty `main` in
`ext/magnet` -- either swaps a wrong or empty block into the page.

Limits. `ErrNoSuchTemplate` does not say whose `{{ template }}` named
nothing, so an undefined name inside a partial also answers 406 to an async
request; the document load that follows fails on it with 500. A tab still
running the script from before the change swaps the 406 body in, as it
swapped the 500 one.

## A fragment is never stored: `private, no-store`

An async request goes to the URL of the page itself and gets
`<template data-async-fragment>` blocks for it: a click, a status block
renewing itself. Without a `Cache-Control` the browser kept that answer under
the page's URL. Chrome takes a tab it discarded to save memory, and a step
back, from its cache without asking the server, so it showed the blocks as the
page: no text and no styles, a white tab until a reload (2026-12, reproduced
with `chrome://discards`). A torrent page did it with nobody clicking, its
status block being renewed when the tab is returned to after an hour.

`services/template` `HTML()` therefore sends `private, no-store` with every
answer to `X-Requested-With: XMLHttpRequest`, the 406 and 500 above included.
The restored tab then loads the page anew. The header is the server's and not
`cache: 'no-store'` in `lib/async.js`, so that tabs still running an older
script are covered too.

To reproduce: the browser discards no tab with DevTools attached, and
Playwright's request interception turns the cache off.

## `/assets`: Cache-Control from the hash

`web.Helper.Asset` renders `/assets/<file>?<md5 of the file>` (release mode).
The route (`handlers/static/assets.go`) compares the query with the md5 of
the file it is about to serve (`static.AssetHashes`, the same type the helper
uses):

| Request | Cache-Control |
|---|---|
| query = current hash, answered 200/206/304 | `public, max-age=31536000, immutable` |
| no query (lazy chunks, images, source maps) | `public, max-age=1800` |
| query that is not the current hash | `no-store` |
| any other status: 404, directory, 416, 500 after a panic | `no-store` |

**Why compare and not just look for a query.** During a rollout a page from a
new replica asks for `style.css?<new>`, and the request can land on an old
replica that still has the old file. Marked immutable, the old bytes would be
kept under the new URL for a year at the edge and in every browser that got
them.

**Why errors are `no-store`.** A 404 here can be a chunk the answering replica
does not have yet; cached, it would outlive the rollout. The verdict
is taken before the file server runs (it writes the headers with the status),
and `cacheWriter` re-checks it on every `WriteHeader`: gin's static handler
first sets 404 and lets the file server overwrite it with 200, so the value
is re-applied rather than only cleared.

**At the edge.** The edge takes the origin's `max-age` as its TTL and raises
anything below its browser TTL (30 min) to 30 min for browsers, which is why
the short value is 1800: for unhashed URLs browsers see what they saw before,
and the edge keeps them 30 min. `no-store` is not cached. Before this change
the origin sent no Cache-Control at all; the edge answered every asset with
`max-age=1800` and kept it longer itself (ages up to 6,018 s observed on
2026-09-23).

Lazy chunks carry a content hash in their file name (`[name].[chunkhash].js`)
and could be immutable too; they are not, because the route has no way to
check that hash.
