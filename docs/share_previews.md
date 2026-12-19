# Share previews, the embed creative and llms.txt

What a link to webtor.io looks like when it is pasted into a chat or a social
network, and what the site says about itself to crawlers that read `llms.txt`.

## Which image a page shares

| Page | `og:image` | `twitter:card` | Where |
|---|---|---|---|
| Homepage, the 20 tool pages | `/og-card.png` (brand card) | `summary_large_image` | `templates/views/index.html` block `og` → partial `og_card` |
| Every other page on the main layout (`/about`, `/donate`, legal, profile…) | `/og-card.png` | `summary_large_image` | `templates/layouts/main.html` block `og` (default) → partial `og_card` |
| Friends Pass link (`/gift/<code>`) | `/gift-card.png` (gift card, one for every link) | `summary_large_image` | `templates/views/gift/get.html` block `og` |
| Resource page (`/<hash>`) | `/lib/poster/<resource_id>/og.jpg` (1200×630, `services/poster_resolver`); the brand banner for a private resource | `summary_large_image` | `templates/views/resource/get.html` block `og` |

**The `twitter:card` tag belongs inside the `og` block, next to the image it
describes.** A view that brings its own image overrides the whole block, and
its card type with it. Until 2026-09 the layout printed `twitter:card=summary`
after the block, unconditionally, so a resource page said `summary_large_image`
and `summary` at once. `services/template/share_preview_render_test.go`
renders the head of the homepage, a tool page, the layout default and a
resource page and checks there is exactly one of each tag.

The `og_card` partial (`templates/partials/og_card.html`) writes `og:image`,
its type, width, height and alt (`meta.ogImageAlt`, translated into all 11
locales), and the `twitter:card`. Before 2026-09 the `og:image` everywhere was
the SVG favicon, which no platform renders as a preview.

## The brand card: `pub/og-card.png`

1200×630 PNG, about 120 KB (budget: 300 KB). Served at `/og-card.png` like
every file in `pub/` (`handlers/static`), and exempted from the default
`X-Robots-Tag: noindex` (`services/web/robots.go`, `isIndexableAsset`);
`handlers/static/pub_test.go` checks the served size, type and header.

Content: the logo (`assets/src/images/logo-night.svg`) and the `webtor`
wordmark, the line "Stream & download torrents in your browser", and under it
"magnet links · .torrent files · no client to install". Centred, so a square
crop of the middle still carries the message.

How it was drawn (Pillow 12 with raqm, fontTools with brotli; the whole image
is drawn at 2× and scaled down with Lanczos):

| Element | Font | Size | Colour | Position (1× px) |
|---|---|---|---|---|
| Background | — | — | `#0a0e1a` (`w-bg`) plus a radial glow centred at (600, 250), radius 560: `rgba(232,67,147,.18)` → `rgba(108,92,231,.09)` at 35% → transparent at 75% | full canvas |
| Logo | the two polygons of `logo-night.svg` (`#f670b3`, `#0f172a`) | 76×76 | — | top 92, left edge of the centred lockup |
| Wordmark `web` + `tor` | Comfortaa 300 (`assets/src/styles/comfortaa.css`) | 92 | `#f1f5f9`, `tor` `#e84393` | 26 px right of the logo, x-height centred on the logo |
| Line 1 "Stream & download torrents" | Inter, `wght` 800 (`assets/src/styles/inter.css`) | 70 | `#f1f5f9` | top 262, centred |
| Line 2 "in your browser" | same | 70 | 135° gradient `#e84393` → `#a29bfe` (`.gradient-text`) | top 348, centred |
| "magnet links · .torrent files · no client to install" | Inter, `wght` 500 | 28 | `#94a3b8` (`w-sub`) | top 480, centred |

The fonts are the site's own: the base64 WOFF2 in the two stylesheets, decoded
and saved as TTF with fontTools. The Inter subset covers ASCII plus `·`, `–`,
`—`, `©`; a tagline outside that set needs the full font.

**Replacing the card:** social platforms cache the preview image by URL, some
of them until the page is re-scraped by hand. A redrawn card should get a new
file name, with the partial and the test pointing at it; overwriting
`og-card.png` in place leaves old previews in circulation.

## The gift card: `pub/gift-card.png`

The `og:image` of a Friends Pass link (`docs/friends_pass.md`). 1200×630 PNG,
about 84 KB, served, exempted from `noindex` and checked like the brand card.

It names no tier and no term: one static image serves every link, and each
link carries its own. The link's tier and term are in `og:title`;
`og:description` is the reassurance first (no card, no subscription, back to
free by itself: a messenger shows two lines), then what that tier includes
(when the catalog is loaded).

Drawn the same way as the brand card (Pillow 13 with raqm); the background,
the glow, the logo and the wordmark are those of the brand card, so only the
middle differs. "Top" is the font's ascender line, for both cards. A redrawn
gift card gets a new file name too, for the reason above.

| Element | Font | Size | Colour | Position (1× px) |
|---|---|---|---|---|
| Background, logo, wordmark | as in the brand card | | | |
| Gift icon: the site's stroke icon (viewBox 24, stroke width 2, the one on `/donate`), drawn with librsvg (`sharp` from `node_modules`), as Pillow draws no SVG arcs | — | 120×120 | stroke `#f670b3` | top 232, centred |
| "Friends Pass" | Inter, `wght` 800 | 70 | `#f1f5f9` | top 384, centred |
| "webtor.io" | Inter, `wght` 500 | 28 | `#94a3b8` (`w-sub`) | top 480, centred |

## The embed creative: `pub/webtor.jpg`

1280×720 JPEG: white Georgia Pro Black on black, "Watch this and / other
torrents at / webtor.io", the domain larger and underlined. Two users:

- the self-promotion slot of the embed player — the deployment-provided
  `templates/partials/extend.html` (`embed_ads`) points at `/pub/webtor.jpg`;
- the artwork of last resort for a resource page's share card: when a resource
  has neither a poster nor a thumbnail, `services/poster_resolver` renders this
  file into the 1200×630 canvas (`defaultOGBannerPath`).

The rendered canvas is cached on S3, and nothing expires it. Its key carries a
digest of the file (`poster/default-<sha256[:8]>/og.jpg`, `bannerCacheID`), so
a redrawn `webtor.jpg` reaches resource cards on the next miss; with the old
fixed key (`poster/default/og.jpg`, cached 2026-05-24) the previous artwork
would have been served indefinitely. The earlier creative said "instantly",
which a stream start that waits on the swarm cannot promise.

## CDN caching of these files

The origin answers a request without cookies with `Set-Cookie` (session,
language, the ingress affinity cookie), static files included, and the CDN
does not cache such a response. Files under `pub/` are therefore cached only
when the first request after expiry came from a browser that already had the
cookies: on 2026-09-23 `/pub/webtor.jpg` and the favicons were edge hits,
while `/webtor.jpg`, `/llms.txt` and the demo poster under `/pub/` bypassed the edge on
every request — and `/og-card.png`, fetched mostly by crawlers without
cookies, will too. Harmless at their volume (one static file per preview
fetch), but a changed image can still be served from an edge copy until it
expires: purge `/pub/webtor.jpg` and `/webtor.jpg` after replacing the
creative.

## Posters of private resources

`/lib/poster/<resource_id>/<width>.jpg` (and its `/raw/` variant) of a
private resource is served only to a viewer rest-api opens the resource to:
`poster_resolver.Service.Get` asks rest-api the same question the resource
page asks, with the viewer's own claims (`admit`, through the minute cache of
`GetResourceCached`, which an upload's ID never goes through: its answer is
asked every time). Everyone else — anonymous, another account, an app
without a session — gets 404. A failure to ask is a 500, never the picture.

- **Headers.** Every answer of the route that depends on the viewer — the
  private picture, a refusal, a miss, an error — carries
  `Cache-Control: private, no-store` and keeps `Set-Cookie`. Only the picture
  of a resource rest-api knows and does not call private, and the brand
  banner, carry `public, max-age=86400` without `Set-Cookie`, on 200 and on
  304; such a resource's miss (404, nothing to show yet) carries
  `public, max-age=3600` without `Set-Cookie` — every page of it asks for the
  picture, and enrichment may find one later. A 404 is logged at debug, not
  as a failed request.
- **Share card.** `og.jpg` of a private resource is the brand banner for every
  caller: crawlers fetch it without a session.
- **An upload is private by its ID** (`uploads.Owned`, `docs/uploads.md`),
  whatever rest-api's `private` says: a 200 without the flag does not make its
  picture public.
- **Frames.** A frame or a cover of a private resource is made when a viewer
  starts a stream or a download, with that viewer's claims — rest-api refuses
  the listing and the export to anyone without a right to the resource.
- **A resource rest-api does not know** (404) gets no frame, and the artwork of
  the title it was matched to is served with `private, no-store`: a 404 is no
  proof the resource is public. An upload rest-api does not know gets no
  picture at all (404): its enrichment rows can outlive its files.
- **Erasing.** An upload's pictures go with it: its thumbnail rows, and the
  blob and renders no other resource's row names (`thumbnail.Service.Erase`;
  objects are keyed by content). Callers: "Delete all", a DMCA ban of the
  upload, and — for an upload not saved to Vault — the cleaner's eviction, a
  quota check that finds it gone and the owner's gone page (`uploads.Forget`),
  a change of the upload's files (the page drops the stale enrichment and its
  frames with it). A frame made while its upload was being deleted is taken
  back once written (`thumbnail.Service.Generate`).
- **Caches.** The S3 keys and the in-process cache carry no viewer: one render
  for everyone, the right checked on every request, outside the in-process
  cache. A right revoked in rest-api still opens a torrent's picture for up
  to a minute on a pod; an upload's, not at all.

## `pub/llms.txt`

Served at `/llms.txt` (plain text, `noindex` like any page not in the
sitemap). It is what language models read as the site's own description, so it
follows the same rules as the site copy:

- Webtor plays, streams and downloads the torrents and magnet links users
  bring; it does not find or index content, and keeps torrent data only in a
  temporary cache or in the Vault of a paying user. Discover is a metadata
  catalogue, and its streams come from the user's own Stremio addons and
  Torznab indexers.
- No "instantly": a stream starts once the swarm has delivered enough of the
  file, and a torrent nobody seeds does not play.
- Limits are named: the speed of each plan, what a paid plan adds, that
  Webtor sees which torrents a user opens even though the user's IP does not
  join the swarm.

The plan numbers are copied from the live catalog (`webhook GET /prices`,
shown on `/donate`) with the date next to them. The file is static, so a
change in the catalog or in `handlers/common/tools.go` means editing it too:
`handlers/static/pub_test.go` (`TestLLMsTxtKeepsToTheFacts`) fails when a tool
page is missing from it or when a banned phrase ("instantly", "search for
movies", "/library", "no ads") comes back. The numbers themselves are not
checked against the catalog.
