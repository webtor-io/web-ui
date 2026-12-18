# JSON API

A documented HTTP API for paid accounts: the public Webtor resource API, plus
the account-scoped things rest-api knows nothing about — the library, the Vault
and profile preferences.

## Two halves, and why

```
handlers/api   routing, authorization, the endpoints
services/libapi  mount path, key middleware, host middleware, errors, account DTOs
services/api     the existing rest-api client — /resource, /list, /export go through it
models/          the library rows — same functions the library UI calls
services/vault   the same service the vault UI calls
```

| Half | Endpoints | Contract |
|------|-----------|----------|
| **Pass-through** | `/resource`, `/resource/{id}`, `/resource/{id}/list`, `/resource/{id}/export/{content_id}` | rest-api's, verbatim — paths, parameters and response bodies |
| **Account-scoped** | `/library`, `/collections`, `/vault`, `/profile` | ours; rest-api has no notion of an account |

The pass-through half returns **rest-api's own structs** (`ra.ResourceResponse`,
`ra.ListResponse`, `ra.ExportResponse`), not a re-modelled copy. That is the
whole point: code written against `api.webtor.io` works here with the base URL
and the auth header swapped, and a field added upstream appears here without a
change on this side. Anything that reshapes those payloads is a bug, not a
feature.

What the pass-through adds is **who is asking**: the request is re-signed with
claims built from the account behind the API key, so tier limits, rates and
grace apply exactly as they do in the web UI.

The library half is the same library WebDAV ([webdav.md](webdav.md)) and S3
([s3.md](s3.md)) serve — the same rows, so a torrent added here shows up in a
mounted drive immediately. Those two protocols expose it as a filesystem;
this API exposes it as what it is, a list of torrents.

> An earlier draft of this API mirrored the WebDAV/S3 filesystem instead
> (`/fs`, `/content`). It was dropped: it invented a third way to address the
> same content, and a client that wanted a stream URL had to walk a fake
> directory tree to get one that `/export` returns directly.

## Surface

Base URL: `https://webtor.io/api/v1` (or `https://api.webtor.io/v1`, see
[Dedicated hostname](#dedicated-hostname)).

| Method | Path | Scope | Notes |
|--------|------|-------|-------|
| `POST` | `/resource` | `api:write` | Store a `.torrent` or magnet, returns the id |
| `GET` | `/resource/{id}` | `api:read` | Name, size, file count, magnet |
| `GET` | `/resource/{id}.torrent` | `api:read` | The torrent file itself |
| `GET` | `/resource/{id}/list` | `api:read` | Files and directories (`path`, `output`, `limit`, `offset`, `sort`) |
| `GET` | `/resource/{id}/export/{content_id}` | `api:read` | Download / stream URLs (`types`, `output`, `archive-format`, `paths`, `imdb-id`) |
| `GET` | `/library` | `api:read` | Your torrents, uploads and links (`type=all\|torrents\|uploads\|links\|movies\|series\|clips\|other`, the site's tabs, see [Library](#library); `sort=recent\|name\|year\|rating` and `watched=all\|watched\|unwatched` — year/rating/watched need a movies/series section; `collection=<id>` — only that collection's items, `404` for one that is not yours; `limit`, `offset`) |
| `POST` | `/library` | `api:write` | Add a stored resource to the library |
| `GET` | `/library/{id}` | `api:read` | One entry; `404` = not in your library |
| `PATCH` | `/library/{id}` | `api:write` | Rename the entry |
| `DELETE` | `/library/{id}` | `api:write` | Remove from the library; `409 conflict` for your upload: delete it on its page |
| `GET` | `/collections` | `api:read` | Your collections (100 at most), by name |
| `POST` | `/collections` | `api:write` | `{"name"}`: `201` new; `200` with the existing one when a collection has the name in any case; `409` past 100 |
| `PATCH` | `/collections/{id}` | `api:write` | `{"name"}`: rename (a change of case too); `409` when another collection has the name |
| `DELETE` | `/collections/{id}` | `api:write` | Delete the collection; its items stay in the library |
| `POST` | `/collections/{id}/items` | `api:write` | `{"resource_ids": [1–1000 ids]}`: `{added, items_count, not_in_library}` |
| `DELETE` | `/collections/{id}/items/{resource_id}` | `api:write` | Take the item out of the collection, not out of the library |
| `GET` | `/vault` | `api:read` | Points, content counters, pledges |
| `POST` | `/vault/pledges` | `api:write` | Pledge to a resource. Pledging an upload closes it for writing for good; its pledge cannot be removed through the API — delete the upload on the site to get the points back. Files that are not fully uploaded yet are dropped. A link (a resource of the link class) answers 422 `link_vault` where this server makes no copies of links (`LINK_VAULT` off), `link_insecure` for a link read over http; any other link, a clip without a strong validator included, is pledged as a torrent is, VP by its size |
| `GET` | `/vault/pledges/{id}` | `api:read` | One pledge, with transfer status and progress |
| `DELETE` | `/vault/pledges/{id}` | `api:write` | Claim points back |
| `GET` | `/profile` | `api:read` | User, tier, scopes, preferences |
| `PATCH` | `/profile` | `api:write` | Partial preferences update |
| `POST` | `/device/code` | — | Start device authorization: `user_code` for the person, `device_code` for the machine |
| `POST` | `/device/token` | — | Poll for the key; `authorization_pending` / `slow_down` / `expired_token` until confirmed |
| `GET` | `/docs/index.html`, `/swagger.json` | — | Reference and spec (public) |

The intended flow is `POST /resource` → `POST /library` → `/list` → `/export`.
**Storing and adding to the library are separate on purpose**: the store is
global and content-addressed, the library is yours. Streaming something once
does not put it in your library, and removing it from your library does not
take it out of the store.

`POST /resource/` (trailing slash) is registered as well, because that is how
rest-api documents it and `RedirectTrailingSlash` is off globally.
`GET /resource/{id}.torrent` is routed inside the `{id}` handler, the same trick
rest-api uses.

## Device authorization

How a browserless client (CLI, TV app) obtains a key — RFC 8628 shaped.
`POST /device/code` (public, per-IP limited) returns a secret `device_code`
for the machine and a short `user_code` for the person, who confirms it at
`/device` on the main site (session + paid plan, per-user attempt limit
against code guessing). The machine polls `POST /device/token` at the
advertised `interval`; polling faster answers `slow_down`, and the key is
delivered **exactly once** — the parked row is deleted in the transaction
that returns it.

Every confirmation issues its own `access_token` row named
`device:<label> · <user_code>`, so the profile's "Connected devices" section
can revoke one device without touching the account's `api` key or the other
devices (`POST /device/revoke`, prefix-guarded so it can never delete a
non-device token). Pending authorizations live in `device_auth`
(migration 63), minutes-lived, purged opportunistically on code creation and
listed in the GDPR export like every user-keyed table.

## Authentication

`Authorization: Bearer <key>`, or `X-Api-Key: <key>` where a proxy strips
`Authorization`. The key is an `access_token` row named `api` with scopes
`api:read` / `api:write` — the same row shape as the WebDAV and S3 credentials,
so issuing and rotating reuse `at.Generate` / `at.Regenerate` untouched. It is
stored, not derived (unlike the S3 secret): a leaked key can only be rotated,
never recomputed.

Two things line up, and they are the non-obvious part:

1. **`libapi.RegisterAPIKeyMiddleware`** runs *before* `services/access_token`'s
   own middleware (both are global `r.Use`, so registration order in `serve.go`
   is the only lever). It puts the key from the header into `?token=<key>`.
   Everything downstream — `auth.UserContext`, claims, the rest-api client's
   claims — then works exactly as it does for WebDAV, with no API-specific
   plumbing. Only values that parse as a UUID are forwarded, because the
   access-token middleware treats a malformed token as a 500 and a typo in a
   curl command must not read as "webtor is broken".

   > **The token param is rewritten, never merged.** A caller who could smuggle a
   > `?token=` through the query string would be authenticated as its owner while
   > presenting their own key — i.e. read any account whose key id they know. The
   > middleware therefore deletes any caller-supplied value first, even when the
   > request carries no key at all, and `handlers/api.authorize` re-asserts that
   > the two agree. Regression test: `TestSuppliedTokenCannotOverrideHeader`.

2. **`handlers/api.authorize`** replaces `at.HasScope` + `claims.IsPaid` on this
   group. Same checks, but it answers with an error document: a client shown a
   bare 403 with an empty body cannot tell "no key" from "wrong plan", and those
   are fixed differently. Write methods additionally require `api:write`.

Keys are issued with both scopes today. The write path still checks its own —
otherwise a future read-only key would silently be able to delete library
entries (`TestAuthorizeRejectsWriteWithoutScope`).

## Errors

Every failure answers `{"error": {"code": …, "message": …, "reason": …}}`.
**Clients branch on `code`, not on the status**: a status says "you may not", a
code says which of the several reasons applies. `reason` is present only where
a code has more than one cause (the private torrent codes below) and narrows
it; a client that does not know a reason acts on the code alone.

| Code | Status | Meaning |
|------|--------|---------|
| `unauthorized` | 401 | No key, or a key nobody owns |
| `forbidden` | 403 | Wrong scope, or the plan does not allow it |
| `payment_required` | 402 | Free plan |
| `not_found` | 404 | No such resource, file, library entry or collection |
| `conflict` | 409 | Pledge already exists, is still frozen, or belongs to an upload (delete the upload to get the points back), or the upload has no finished files yet; another collection has the name, or there are 100 collections already |
| `bad_request` | 400 | Malformed body or query |
| `private_torrent` | 403 / 422 | A private torrent you may not use. `reason`: `sign_in` (only a signed-in user who added it with their own tracker can play it), `no_record` (you have not added it with your own tracker: store its `.torrent` or a magnet with your tracker), `token_in_query`. `POST /vault/pledges` answers it 422 with `no_record` |
| `private_torrent_file` | 403 | A private torrent's `.torrent` is never served, not even to a user who may play it |
| `private_needs_account` | 422 | Only an account can store a private torrent |
| `private_no_tracker` | 422 | The private torrent names no usable tracker |
| `private_too_many_trackers` | 422 | The private torrent names too many tracker URLs |
| `private_magnet` | 422 | `POST /resource` with a magnet without a tracker (no `tr=`) of a private torrent that is not stored yet: send its `.torrent` file, or a magnet that includes the tracker. Nothing was stored; the same magnet gets the same answer. A magnet with `tr=` of a private torrent is stored as usual |
| `private_tracker_refused` | 422 | Your tracker refused the key in your magnet. `reason` is the class of the refusal: `key`, `account`, `unregistered`, `client`, `other` |
| `private_unavailable` | 422 / 403 | This deployment does not serve private torrents: 422 on store, 403 on access (`POST /vault/pledges` included) |
| `private_verify_unavailable` | 503 | Your tracker could not be asked now; `Retry-After` says when to try again |
| `link_vault` | 422 | `POST /vault/pledges` for a link where this server makes no copies of links (`LINK_VAULT` off) |
| `link_insecure` | 422 | `POST /vault/pledges` for a link read over http: a Vault copy is made only from https |
| `store_outdated` | 503 | Private torrents cannot be checked right now; try again later |
| `rate_limited` | 429 | Too many requests with this key, or rest-api's limit on tracker checks; `Retry-After` says how long to wait |
| `upstream_error` | 502 | The services behind this one failed |
| `upstream_timeout` | 408 / 504 | A magnet could not be resolved in time, or an upstream call ran out of time |
| `unavailable` | 503 | Vault or the DB is not available on this deployment |
| `internal_error` | 500 | Ours |

`upstream_*` is deliberately separate from `internal_error`: those are usually
worth retrying and `internal_error` is not.

An answer in which rest-api names a code, and any 429, reaches us typed
(`api.PrivateError`) and is passed on as rest-api sent it: its status, `code`,
`reason`, `message` and `Retry-After` (`TestUpstreamPrivateEnvelope`). That
message is rest-api's text for the client and names no URL or key; an empty one
becomes `private torrent refused`. The private codes in the table above are
rest-api's, word for word.

Everything else the rest-api client flattens into plain errors, so a message
substring is the only signal left about what actually happened — with two
exceptions it keeps by identity: 403 without a code (`api.ErrForbidden`, passed
on as `forbidden`) and rest-api's 422 without a code for a private torrent's
magnet without a tracker (`api.ErrPrivateMagnet`, passed on as
`private_magnet`). `upstreamError`
matches **the same substrings rest-api's own error middleware matches** to pick
its status (`not found`, `forbidden`, `failed to parse`, `timeout`,
`deadline exceeded`), which reproduces upstream's decision instead of inventing
a second, divergent one. The upstream text itself stays in the logs and never
reaches the response body — it carries internal URLs. Covered by
`TestUpstreamErrorMapsToUpstreamStatus`.

Two consequences of the same flattening are worth knowing:

- **A missing resource reaches `/list` as an empty listing, not as an error** —
  the client turns upstream's 404 into a zero value. Answering `200` with an
  empty `items` for a typo'd infohash is indistinguishable from an empty
  directory, so an empty listing is confirmed against `GET /resource/{id}`
  (cached) before it is served, and a resource that is not there answers 404.
- **Infohashes are lower-cased on every path that takes one**
  (`normalizeResourceID`), matching what rest-api does. Without it the same
  torrent could exist under two identities — one in the store and the library,
  another in the Vault — and a delete issued in the other case would miss.

## Links

Where links are enabled on the server (`LINKS`; rest-api opens them with its
`LINK_DOORS`), the body of `POST /resource` may also be the `http://` or
`https://` address of a page or of a `.torrent`: the server reads it and opens
the torrent. The address is never logged or echoed back. rest-api's error
text may quote it in any form (the host in another case, other escaping, a
`user:pass@`), so for a link neither the log nor the answer carries that
text: the error is rest-api's status and code alone (`api.LinkFailure`,
e.g. `status=500`, `status=422 code=link_timeout`), and the `message` of a
coded refusal is ours (`failed to store the resource by link`). Covered by
`TestPostResourceLinkLeavesNoAddress`.

- A page with several torrents, or a post with several videos, answers
  `422 link_several` with `error.candidates` — `[{"name", "size", "infohash",
  "pick", "duration"}]` (`duration`: a video's length in seconds, absent when
  unknown; a video has no `infohash`). Send **the same body again** with
  `?pick=` set to the candidate's `pick`. `pick` is 40 hex in any case
  (lower-cased) or a clip's number `0`–`19`; anything else is
  `400 bad_request` and never reaches rest-api. Covered by
  `TestPostResourcePick`, `TestPostResourcePickClip`.
- Refusals, passed on with rest-api's status, code, `reason` and
  `Retry-After`: `403 link_door` (links are off
  here); `422 link_none`, `link_listing`, `link_several`, `link_protected`,
  `link_refused`, `link_timeout`, `link_local`, `link_file`, `link_cloud`,
  `link_platform`, `link_signed`, and for a video of a post
  `link_clip_unavailable`, `link_clip_noformat`, `link_clip_broken`,
  `link_clip_none` (no video in the post can be opened), `link_clip_private`
  (a post of a private channel or group);
  `429 link_rate` and `link_busy` with `Retry-After`.

A resource opened from a link to a media file or to a video of a post carries
`link`: `kind` (`direct` or `clip`), `host` (the source's host — for a video,
the post's site — never an address), `fp` and `fph` (64-hex fingerprints of
its edges, bare and bound to the host), `secure` (the source is https),
`strong` (a strong validator). The body `link:<id>` opens the version the
source serves now. web-ui reads the field through its own type
(`api.ResourceLink`, as `Resource.Private`): `POST /resource` and
`GET /resource/{id}` answer with `api.Resource` as it came. Covered by
`TestResourceJSONCarriesTheLink`.

## Library

`type` maps onto the same queries the library UI's tabs use
(`models.GetLibrary{,Movie,Series}TorrentList`, `models.LibraryKind`), so
`movies` means exactly what the Movies tab shows: a torrent with at least one
recognized film. Classification comes from enrichment, which runs in the
background after `POST /library` — a torrent added a second ago is real, listed
under `all`, and not yet a "movie".

The eight types are the site's two groups of tabs
([library.md](library.md), design library-collections-2026-12-12 §3.1):

| Group | `type` | Lists | Item field |
|-------|--------|-------|------------|
| Source | `all` | every item | |
| | `torrents` | neither an upload nor a link | `source: torrent` |
| | `uploads` | your uploads | `source: upload` |
| | `links` | links, clips among them | `source: link` |
| Media | `movies` | a recognized film, not a clip — one row per film of a pack | `media: movie` |
| | `series` | a recognized show, neither a clip nor a film | `media: series` |
| | `clips` | a link to a video of a post | `media: clip` |
| | `other` | the rest: not enriched yet, no media, music, books, a direct link | `media: other` |

`source` comes from the id's prefix, `media` from one SQL expression
(`models.mediaExpr`) built from the same three predicates the tabs select
with, in their priority clip > movie > series > other — so an item's `media`
names the one Media type it is listed under, and the API cannot disagree with
the site (`TestListLibraryTypesAgreeWithSections`, `TestLibraryMediaPartition`).
`year`, `rating` and `watched` stay movies/series only; anything else with them
is `400` as before.

**Both sets are open.** A client reads a `media` it does not know as `other`.
The promise for all of `/v1`: `type=other` never narrows. A later "Audio"
arrives as `media=audio` and stays inside `type=other`; narrowing `other`
would silently drop items from existing clients, and a breaking change moves
the version prefix (see the reference's description).

Every item also carries `collections`: the ids of your collections holding
it, by name, `[]` when none — never `null`. `media` and `collections` cost one
query per page (`models.GetLibraryLabels`), not one per item; `GET`, `POST` and
`PATCH /library/{id}` answer with the same shape.

`collection=<id>` narrows any `type` to one of your collections. `watched`,
`limit`, `offset` and the other sorts work as without it; `sort=recent` orders
by when the item was put in the collection, newest first, as the site's
collection page does (design §4.1) — so not by `added_at`, which stays when the
item was added to the library. `items_count` counts what is left. The answer
echoes `collection`. An id that is not one of your collections — someone
else's, a deleted one, not a UUID, an empty `collection=` — answers `404`.

Paging is done in memory. Those queries have no `LIMIT` (the UI reads the whole
list to render counts), and a library large enough for that to matter does not
exist yet — worth revisiting the day it does, in `models/` rather than here.

`POST /library` fetches and parses the stored torrent rather than trusting the
request: the row carries name, size and file count, and those have to come from
the metainfo the store actually holds. It is idempotent — a resource already in
the library answers **200** with the existing entry, and only a real insert
answers **201**, so a retry after a timeout is both safe and honest about what
it did.

`DELETE` is **not** idempotent: removing something that is not there answers
404. Nothing here does copy-then-delete (the reason S3 has to answer 204), and a
script deleting an id that is not in the library has a bug worth surfacing.

`PATCH /library/{id}` renames the entry everywhere it is shown — library UI,
WebDAV, S3 — because they all read that row.

Membership is resolved with `models.GetLibraryByResourceID`, which returns nil
for both "no such row" and "someone else's row". The API must not distinguish
them: the difference is not the caller's business, and answering differently
would confirm that another account holds a given infohash.

## Collections

A collection is a private, flat, named set of your library items
([library.md](library.md), "Collections"); an item is a whole library entry
and may be in any number of them. The endpoints call the models the site's
forms call (`models/collection.go`), so the name rules, the limit of 100 and
the scope to your own collections are the same on the site, in WebDAV and
here.

- **`{id}` is a UUID.** Anything else is `404` before the database is asked.
  Someone else's collection and one that does not exist answer the same `404`
  everywhere, `GET /library?collection=` included.
- **Names.** 1–64 characters after trimming the spaces around them; no `/`,
  `\`, control characters, leading dot, trailing dot or space. `400` says
  which rule in `message`. Names that differ only in case are one
  collection: `kids` and `Kids` are the same `name_key`.
- **`POST /collections` is idempotent by name**, as `POST /library` is by
  id: a name a collection has already, in any case, answers `200` with that
  collection, unchanged; only a new one answers `201`. A new one past 100
  answers `409`; an existing name past 100 still answers `200`.
- **`PATCH /collections/{id}`** renames; a change of case alone renames too.
  Items stay: they belong to the id, not to the name.
- **Deleting** a collection, or taking an item out of one, never touches the
  library. `DELETE /collections/{id}/items/{resource_id}` is not idempotent,
  as `DELETE /library/{id}` is not: an item that is not in it answers `404`.
- **`POST /collections/{id}/items`** takes 1–1000 ids (`400` for none, more,
  or one that is not 40 hex once lower-cased), puts in those that are in your
  library in one `INSERT … SELECT FROM library ON CONFLICT DO NOTHING`, and
  answers `added` (new in the collection), `items_count` (in it now) and
  `not_in_library` (the ids that are not in your library, someone else's
  included, in the order sent). Adding again is safe: `added: 0`.
- **No `PUT`** and no `GET /collections/{id}`: the list holds 100 at most.
- **Metric:** `webui_collection_ops_total{surface="api"}` counts `list`
  (`GET /collections` and a `GET /library?collection=`), `create` (a new one
  only), `rename`, `delete`, `add`, `remove` ([metrics.md](metrics.md)).

```
KEY=<from the profile page>
API=https://api.webtor.io/v1
curl -H "Authorization: Bearer $KEY" "$API/collections"
curl -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
     -d '{"name":"Kids"}' "$API/collections"                 # 201, or 200 with the existing one
C=<id from the answer>
curl -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
     -d '{"resource_ids":["13579bdf02468ace13579bdf02468ace13579bdf"]}' "$API/collections/$C/items"
curl -H "Authorization: Bearer $KEY" "$API/library?collection=$C&type=movies"
curl -H "Authorization: Bearer $KEY" -X PATCH -H 'Content-Type: application/json' \
     -d '{"name":"Family"}' "$API/collections/$C"
curl -H "Authorization: Bearer $KEY" -X DELETE "$API/collections/$C/items/13579bdf02468ace13579bdf02468ace13579bdf"
curl -H "Authorization: Bearer $KEY" -X DELETE "$API/collections/$C"   # the items stay in the library
```

A library listed by type straight into a collection, a page at a time
(`jq` for the ids):

```
curl -s -H "Authorization: Bearer $KEY" "$API/library?type=movies&limit=1000" \
  | jq '{resource_ids: [.items[].resource_id] | unique}' \
  | curl -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' -d @- "$API/collections/$C/items"
```

`unique` because `type=movies` lists a pack once per film; the insert would
absorb the repeats, but they count against the 1000.

## Vault pledge status

Between "pledged" and "vaulted" the transfer is observable only through
`GET /vault/pledges/{resource_id}`: `status` walks
`waiting → queued → storing → vaulted`, with `progress` (percent) and
`stored_size` / `total_size` (bytes) while a transfer is measurable. The
vocabulary is deliberately finer than the UI's single "vaulting" badge — an
API client can act on the difference between a stuck `queued` and a `failed`,
a viewer cannot.

Two statuses need their semantics spelled out. **`failed` is terminal for the
attempt, not for the resource**: storage retries on its own schedule, so the
right reaction is to keep polling, not to re-pledge (there is nothing to
re-pledge — the pledge is fine). `expired` means the resource lost its
funding. Progress advances on the order of tens of seconds on the storage
side, so polling faster than every 10 seconds only reads the same numbers
again.

The status resolution is `libapi.NewPledgeStatus`, a pure function pinned by
`services/libapi/vault_test.go` — including the lag case where storage reports
finished before the completion event lands in our DB (that answers `vaulted`:
report the truth, not the lag).

## Export selection: `types` and `output`

`types` is rest-api's parameter, honored here with its exact semantics: a CSV
of export names, absent meaning all, an unknown name a `400`, and an export
that does not apply to the file silently absent from the response. It is what
makes an export call portable between the two hosts.

`output` predates the alignment and stays because it answers a question
`types` cannot: "give me exactly this one, and error if it is not there" —
a missing export answers `404` instead of an empty map. The two are mutually
exclusive (`400` when both are given): merging them would need a combined
semantics neither contract defines.

## Rate limiting

Requests are limited per key — sustained `API_RATE_LIMIT` per second with an
`API_RATE_BURST` burst (defaults 10 and 50; `0` disables). Past the burst the
answer is `429` with code `rate_limited` and a `Retry-After` header, counted
in seconds.

This limits *requests to the API*; it is separate from the tier limits on the
streaming chain, which meter traffic, not calls. The bucket lives in each
replica's memory, so the effective ceiling is the configured number times the
replica count — accepted: the limit exists to turn a runaway loop or a leaked
key into `429`s, not to meter usage. Limiting happens by key string before the
key is proven valid, so hammering with a wrong key is bounded the same way.

## Export URLs are short-lived

`/export` hands back URLs the streaming chain serves, each carrying its own
authorization and an expiry. **Resolve them when you are about to use them; do
not store them.** `output=…` filters the response to one export — the filtering
happens here rather than upstream, because the client we proxy through always
asks for the full set and everything is already in hand by the time we can
filter.

## Dedicated hostname

`API_DOMAIN=<host>` serves the API at that host's root; production uses
`api.webtor.io` (taken over from torrent-http-proxy on 2026-08-08 — its
clients moved to their own hostname). The DNS record is deliberately
NOT Cloudflare-proxied: CF bot challenges answer "Just a moment..." HTML
to programmatic clients.
`libapi.RegisterHostMiddleware` rewrites those requests onto `/api` and
re-dispatches, so:

```
https://api.webtor.io/v1/library   ==   https://webtor.io/api/v1/library
```

**The version stays in the path.** Dropping it (`api.webtor.io/library`) would
leave the dedicated host with no way to address a future `/api/v2`, and clients
pinned to "the host" rather than to a version is exactly the breakage a version
prefix exists to prevent.

Doing the rewrite in the app rather than in nginx keeps one moving part: the
session middleware's CSRF exemption and the API-key middleware are both keyed on
the `/api` prefix it produces, and a proxy-side rewrite would have to be kept in
sync with two things it cannot see. Registering a host also requires exempting
it from the canonical-domain redirect (`w.RedirectNonCanonical` in `serve.go`),
or every API request answers 302.

Unlike S3, nothing here signs the request path, so a header-rewriting CDN in
front of the endpoint is harmless — the dedicated host is about ergonomics, not
about keeping a proxy out of the path.

## Swagger

Annotations live on the handlers in `handlers/api`; the generated spec is
committed under `docs/swagger` and served at `/api/v1/swagger.json`, with the UI
at `/api/v1/docs/index.html`. Both are public — an API reference you need a key
to read is a reference nobody evaluates before signing up.

Regenerate after touching an annotation:

```
go install github.com/swaggo/swag/cmd/swag@latest
make swagger
```

`--parseDependency` is what pulls rest-api's response types into the spec, so
the documented `services.*` schemas are literally upstream's.

> **`docs/swagger` is compiled into the binary, unlike the rest of `docs/`.**
> `.dockerignore` drops `docs/` wholesale — it was prose until this landed —
> which made the build succeed locally and fail only inside the image with
> *"no required module provides package …/docs/swagger"*. The directory is
> excepted there (`!docs/swagger/`); keep the exception if either path moves.

> **The instance name must not be swaggo's default.** Every generated docs
> package registers itself globally by instance name at `init`, and rest-api's
> own spec — linked into this binary through `services/api` — already claims
> `swagger`. Two packages under one name **panic the process on startup**, not at
> the first request. Hence `--instanceName libraryapi`, the matching
> `ginSwagger.InstanceName` in `handlers/api/docs.go`, and the generated
> `SwaggerInfolibraryapi` symbol.

> **The UI route defends itself against path-rewriting middleware.** ginSwagger
> matches asset names against `RequestURI`, but serves them through a
> package-global webdav handler that strips `URL.Path` — with the strip-prefix
> frozen from the *first* matched request. Any middleware that rewrites
> `URL.Path` and leaves `RequestURI` intact (the i18n language prefix, the
> api-host rewrite) made the two disagree: every UI asset answered 404 and the
> reference rendered as a blank page until restart. `registerDocs` now aligns
> `RequestURI` with `URL.Path` before delegating, and `/api/` is excluded from
> language routing altogether (`services/i18n/middleware.go`) — API URLs are
> never language-prefixed, same as `/assets/` or `/token/`. Regression tests:
> `handlers/api/docs_test.go`.

### Key prefill

A logged-in reader gets "Try it out" preauthorized with their own key: a
snippet appended to `swagger-initializer.js` (`prefillJS` in
`handlers/api/docs.go`) fetches `GET /api-credentials/key` — session-only,
`Cache-Control: no-store`, `{"key": "..."}` or `204` when no key is issued —
and calls `ui.preauthorizeApiKey("BearerAuth", "Bearer <key>")`. The endpoint
sits outside the `IsPaid` gate on purpose: the profile page shows an issued key
to a lapsed account too, and the API itself still answers 402 to it. Everything
fails closed to the pre-existing behaviour (empty Authorize dialog): anonymous
readers get 401, the dedicated api host has neither the session cookie nor the
`/api-credentials` route, and any fetch error is swallowed. No new exposure
surface — the same session can already read the key off the profile page.

`registerDocs` overwrites the spec's host and base path at startup from
`libapi.PublicEndpoint`, so "Try it out" hits the origin this deployment
actually serves — a dedicated host or `<domain>/api/v1`.

## Configuration

| Flag / Env | Default | Description |
|------------|---------|-------------|
| `--disable-api` / `DISABLE_API` | off | Skips route registration entirely; the profile hides the block |
| `--api-domain` / `API_DOMAIN` | empty | Comma-separated hostnames serving the API at their root |
| `--api-rate-limit` / `API_RATE_LIMIT` | 10 | Sustained requests per second allowed per key, per replica (0 disables) |
| `--api-rate-burst` / `API_RATE_BURST` | 50 | Request burst allowed per key on top of the sustained rate |

There is no new table and no new secret: the key is an `access_token` row, which
the GDPR export already covers (`docs/data_export.md`).

## Testing

- `services/libapi/middleware_test.go` — the key-override invariant, header
  parsing, and the dedicated-host rewrite.
- `handlers/api/handler_test.go` — the authorize matrix (anonymous, unknown key,
  free plan, missing write scope, foreign scope) and that the docs actually
  serve the spec under the named instance.
- `handlers/api/collections_test.go` — every collection endpoint against
  Postgres, someone else's collection on each, the limit, idempotent create,
  bulk add with repeats and foreign ids, the guards that answer before the
  database, and `type=` against the site's own sections for one fixture.

Manual smoke test against a local instance:

```
KEY=<from the profile page>
curl -H "Authorization: Bearer $KEY" -d 'magnet:?xt=urn:btih:13579bdf02468ace13579bdf02468ace13579bdf' \
     localhost:8080/api/v1/resource
curl -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
     -d '{"resource_id":"13579bdf02468ace13579bdf02468ace13579bdf"}' localhost:8080/api/v1/library
curl -H "Authorization: Bearer $KEY" 'localhost:8080/api/v1/library?type=movies'
curl -H "Authorization: Bearer $KEY" 'localhost:8080/api/v1/resource/13579bdf02468ace13579bdf02468ace13579bdf/list?output=tree'
curl -H "Authorization: Bearer $KEY" 'localhost:8080/api/v1/resource/13579bdf02468ace13579bdf02468ace13579bdf/export/0?output=download'
```
