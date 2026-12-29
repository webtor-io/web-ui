# User-facing errors

How an `error` becomes the sentence a person reads, and which sentences exist.

## Mechanics

`services/web/user_error.go`:

- `UserError{Key, Err}` — an error that already knows its key (`NewUserError`).
- `ClassifyError(err)` — everything else: a switch over the error, falling back
  to `error.generic`. It opens with `errors.Is` cases for the query errors of
  `common.ResolveQueryHash` (below) — by identity, not text, because the form
  wraps them as `wrong resource provided query_len=<n> query=<what was
  pasted>` (`common.RefusedQuery`: a magnet or text, redacted and cut to
  200 bytes; a link's `scheme://host` or nothing, see
  `docs/private_torrent_logs.md`), and a pasted title containing
  "Unavailable" or "PermissionDenied" would otherwise match a backend class;
  text relayed from rest-api still can. The rest is a substring switch over `err.Error()`. Order
  matters: the more specific wrappers (`forbidden`, `not_found`,
  `resolution_not_supported`, `status=415`) sit above the broader
  streaming-chain classes, and `failed to parse magnet` sits above
  `wrong resource provided`, which is what wraps it.
- `StatusForErrKey(key)` — HTTP status for the error page; retry-able classes
  (`service_unavailable`, `upstream_unavailable`) answer 503.

Render points: the job progress log (`jobs/jobs.go` errorFormatter), the error
page (`services/web/middleware.go`), redirects with `?err=` (`services/web/helper.go`),
and the 404 home page of a resource URL that names nothing
(`handlers/resource/get.go` `notFound`: `error.invalid_resource` /
`error.not_found` / `upload.gone`, see `docs/status_and_caching.md`). An unknown legal page
answers 404 with `error.page_not_found` (`handlers/legal`).
Every render logs one structured line — `user error shown` with `err_key` and
`surface=job|page` — so the distribution, and the share still landing in
`error.generic`, can be read off Loki:

```
{app="web-ui"} |= "user error shown" | logfmt | err_key != ""
```

A client that left is not an error to show. When an error attached to the
request is `context.Canceled` and the request's own context (taken before the
chain ran) is done, the error page (`services/web/middleware.go`
`ErrorHandler`) logs it at info as `client closed request` instead of
`request failed`, renders nothing and records nginx's 499
(`web.StatusClientClosedRequest`) in gin's log and `webui_http_requests_total`
— the same rule as torrent-http-proxy's `clientGone`. Both halves are needed:
a cancel of the chain's own with the client still connected, and a failure
that reaches the handler as itself (a deadline of our own, go-pg's
`pg: connection pool timeout`, a gRPC error) before the client left, stay 500
and `request failed`. A handler that already answered (a redirect, its own
`AbortWithError` status) keeps its status; only the line's level changes.
Before this, one viewer closing a page with dozens of status streams still
passing the auth middleware produced a burst of `error.generic` 500s on
`/:resource_id/status` (305 on 2026-09-27, 33 in one second).

What the rule cannot see: a Postgres failure that go-pg was retrying when the
client left. go-pg retries EOF, a reset or refused connection and a network
timeout (`PG_MAX_RETRIES`, 3 in common-services, 100 ms–1 s apart) and sleeps
between tries on the request's context; when the client leaves during that
sleep it returns a bare `context.Canceled` and drops the failure (go-pg
v10.15.0 `base.go` exec/query). "Postgres failed, then the client left" is
then indistinguishable from "the client left while waiting for a pool
connection", and is a 499 at info too. So a 499 means the client left, not
that nothing failed. In the PG failover of 2026-09-27 01:19–01:35Z this shape
was 45 of 1324 `request failed` lines (25 with nothing written, 499 now; 20
already answered, which keep their status and drop to info). The outage stays
visible at error level through what go-pg does not retry: 308 pool timeouts
and 646 claims errors in that window. During a DB incident, 499s rising with
the pool timeouts are its tail, not viewers leaving.

## What the form accepts (2026-09)

The search field on the home page and the 20 tool pages (`POST /`, also the
`/magnet:?…` GET route, the extension's `/ext/magnet` and the embed's `magnet`
setting) goes through `common.ResolveQueryHash`. After trimming it accepts:

| Input | Outcome |
|---|---|
| a magnet URI, any case of `magnet:` | its btih; a 32-character base32 btih is upper-cased first (the library decodes only the upper-case alphabet: on 2026-09-23, 17 valid lower-case magnets were refused as broken, 35 submits) |
| a magnet inside other text (`url=magnet:?…`) | the magnet, up to the first whitespace |
| a magnet that does not parse | tried once more percent-decoded (`magnet:?xt%3Durn:btih:…%26dn%3D…`, a magnet that was itself a query value: `/magnet2torrent?magnet=…`), then the input's standalone 40-hex token (`magnet://?xt=…`, `magnet:? xt=…`, a word joiner after the hash); only then `error.magnet_invalid`. A btmh-only magnet stays `error.v2_hash` |
| the whole input is 40 hex or 32 base32, any case (also as `urn:btih:…`) | that infohash |
| a standalone 40-hex token anywhere (`common.V1HashTokenR`, the share target's rule) | that infohash — a resource-page link with or without a scheme, a .torrent cache that names files by hash, `Info Hash: <hash>`, `<name> <hash>` |

The `url=magnet:?…` shape used to come from our own `/show` redirect (where extension builds up to 0.1.12 send a clicked magnet): it wrapped the magnet in a second `url=`. Since 2026-09-23 `/show` passes the magnet unchanged (`handlers/migration`, test `TestShowMagnetRedirectCarriesTheMagnetUnchanged`); the rule above stays for links already out there.

Everything else is refused, and says what it was:

| Key | Error (`common.`) | Input | Share of the 1 126 submits refused on 2026-09-23, replayed through the new rules |
|---|---|---|---|
| `error.free_text` | `ErrQueryFreeText` ("no infohash found in query", the old wording) | anything that is not a link, a whole hash or a text with a 40-hex token: titles, site names, a name next to a cut hash | 66.5% |
| `error.webpage_url` | `ErrQueryWebPage` | an http(s) URL without a 40-hex token, not to a `.torrent` | 19.5% |
| `error.torrent_url` | `ErrQueryTorrentURL` | an http(s) URL whose path ends in `.torrent` and carries no hash | 2.0% |
| `error.magnet_invalid` | `ErrMagnetInvalid`, `ErrMagnetNoHash` | a magnet that does not parse or has no `xt` (cut short, a line break inside the hash), with no 40-hex token to fall back on | 5.3% |
| `error.hash_length` | `*HashLengthError` (`errors.Is` `ErrHashLength`) | the whole input is hash characters, but not as many as a hash has: 16+ hex with a digit and a letter, or 24–40 base32 in one case with two digits 2–7; the message quotes both numbers ("it has 39 characters, a full one has 40") | 0 (the old rule accepted these and failed in the load job, so they were not in that day's refusals) |
| `error.v2_hash` | `ErrV2Only` | a 64-hex SHA-256 digest (or the 68-hex `1220…` multihash, `urn:btmh:`), a btmh-only magnet | 0 |

The other 6.6% of those refused submits are now accepted: lower-case base32
magnets, magnets pasted after `url=`, a hash with a trailing space, and
(since the fallback of a magnet that does not parse) 26 submits whose hash
was readable: `magnet://?xt=…`, a typo in `urn:btih`, text after the hash.

`error.hash_length` is the one message with numbers. `web.ErrArgsOf(err)`
returns them, `RedirectWithErrorAndPath` puts them next to `?err=` as
`err_count` and `err_full` (and drops stale ones from the return URL),
`web.ErrArgsFromQuery` reads them back for the home and tool pages (only a
count of 1–1000 and a full length of 40 or 32 pass), and the page renders
`tn` with them (plural forms in the locale files). The job log formats it the
same way (`jobs/jobs.go`). A page that shows `ErrKey` with a plain `t` would
print `<no value>` for the count, so a new render point for this key needs
`ErrArgs` too.

## Form input: why these rules

- **Nothing shorter than 40 hex is cut out of a longer string.** The old rule
  took the first run of 5–40 hex anywhere (`[0-9a-f]{5,40}`): "S01E02" became
  `btih:01e02`, a URL with a numeric id became its digits, and ~490 such
  inputs a day (2026-09-23, "encoded length 5…35" in the log) reached the load
  job and ended on the "This magnet link is broken" card. `common.SHA1R` still
  exists as a sanity check of the resource id in `GET /:resource_id`, not as a
  parser.
- **A standalone 40-hex token is taken wherever it stands**, with the share
  target's `\b` guards: a link to a resource page or to a hash-named .torrent,
  `webtor.io/<hash>` without a scheme, `Info Hash: <hash>`, a name next to the
  hash. Production has always accepted these, and `/share` does too; the
  guards are what keep the fragments out — a token cannot be cut from
  "S01E02", a numeric id, a 41-hex run or a 64-hex v2 digest. A token that is
  not an infohash (a file checksum) ends on the dead-magnet card, as it always
  did.
- **A hash of the wrong length is told so.** A 39- or 41-character hash is a
  copying slip, and "Webtor doesn't search by title" answered the wrong
  question. The shape is kept narrow (see `hashLength`): no word is 16 hex
  letters long, a long plain number is not a hash, and a run-together title
  rarely has two of the digits 2–7 and none of 0, 1, 8, 9.
- **A `.torrent` link is not fetched.** The form never did (it only worked when
  the URL carried the hash); the embed does fetch `torrentUrl`, through its
  own restricted client. The message says so and asks for the file.
- **64 hex is refused, not cut.** The old first match took its first 40
  characters, a v1 hash that exists nowhere; v2-only IDs are not supported
  anywhere in the pipeline (btmh-only magnets were already refused), so the
  answer is "use a magnet with a v1 infohash, or the file".

The submit button says `home.open` ("Open") and the field shows an arrow
instead of the loupe: on the tool pages since 2026-09-23, on the home page
since 2026-12-09 (owner). The Umami event stays `search` on both, with
`page=<tool url>` on tool pages. The navbar's field on other pages keeps its
loupe and `home.search`. Test tables: `TestResolveQueryHash_FormInputs`
(services/common), `TestClassifyError_FormInput` (services/web),
`TestIndexFormSaysOpen` (services/template).

## Streaming-chain classes (2026-09)

| Key | Matches | What happened | What the user can do |
|---|---|---|---|
| *(card)* `load/errors/magnet` | `*scripts.MagnetError` from the load job | the magnet did not become a torrent: `dead` (no peer had the metadata within the wait, 60 s by default), `invalid` (broken link) or `private` (a magnet without a tracker, no `tr=`, resolved to a private torrent rest-api has not stored, and rest-api answered 422 `api.ErrPrivateMagnet`: such a torrent works only through its tracker; a magnet with `tr=` is stored as usual); the load job renders a card instead of a red line, with a countdown while waiting | dead: "try again for 10 minutes" (`magnet-wait=long`; the form targets the log host `#log-load` whose `data-async-layout` re-renders `partials/load/progress` with the new job — same shape as the streaming retries into `#log-<item>`; rest-api and magnet2torrent cap at 10 min; the card holds the infohash only and the retry takes the submitted query from the host, see `docs/private_torrent_logs.md`), .torrent or another source; invalid: fix the link; private: upload the .torrent file from the tracker, or use a magnet link that includes the tracker's address ("use", not "paste": the card also answers Discover) — the card carries the upload (a file input posting to `/` into `#log-load`, so it works in Discover's stream modal too), no retry, nothing sold. An upload and a magnet with `tr=` run as the user's own load job, `sha1(infohash/lang/uid)` (uid empty for a guest), never kept for replay (`DoNotCache`), and an upload always runs again; a bare magnet runs the shared `sha1(infohash/lang)`, so an upload never replays its stored card (a dead one too), and the private card is not kept for replay (`DoNotCache`): it answers the link, not the torrent; Umami `magnet-private-shown` / `magnet-private-upload` instead of `magnet-failed-shown`. Dev: `/magnet:?xt=urn:btih:<40 hex>&debug=magnet_dead\|magnet_dead_long\|magnet_invalid\|magnet_private` |
| `error.magnet_no_metadata` | `failed to magnetize`, `magnet timeout` | magnet2torrent found no peer with the metadata within the 60 s deadline; measured 2026-09-04: such magnets stay unresolvable on a warm client too (5/60), i.e. dead magnets | use the .torrent file or another source; retrying rarely helps (504) |
| `error.magnet_invalid` | `common.ErrMagnetInvalid` / `ErrMagnetNoHash`, or the text `failed to parse magnet` from elsewhere | the magnet link itself is broken (infohash missing / cut short) | copy the full link or upload the .torrent (400) |
| `error.private_magnet` (422) | `api.ErrPrivateMagnet` by identity (rest-api's 422 to `POST /resource`; a `*api.PrivateError` with code `private_magnet` is it too), above the `failed to magnetize` text it rides in | the magnet has no tracker (no `tr=`) and is of a private torrent rest-api has not stored; it stored nothing. The load job shows the `private` card; this key is the plain line where no card is drawn (an embed) and the card's `err_key` | upload the .torrent file from the tracker, or use a magnet link that includes the tracker's address |
| `error.private_sign_in` (403) | `*api.PrivateError` by type, right after `UserError` and above every text (rest-api's English says "access is forbidden" and may ride in a `PermissionDenied` wrapper, which would read `error.forbidden`): code `private_torrent`, reason `sign_in`. Reason `token_in_query` or none → `error.generic` (web-ui sends no `?token=`) | a private torrent, and nobody is signed in | sign in: it plays only for a signed-in user who added it with their own .torrent file |
| `error.private_no_record` (403) | `private_torrent`, reason `no_record` | signed in, but this user never added the torrent with their own tracker | download the .torrent file from the tracker and upload it |
| `error.private_needs_account` (422) | `private_needs_account` | a private .torrent file uploaded without an account; nothing was stored | sign in and upload it again |
| `error.private_no_tracker` (422) | `private_no_tracker`, `private_too_many_trackers` (one text, S28) | the private .torrent file has no usable tracker address, or more than rest-api accepts | nothing here: this file can't be added |
| `error.private_tracker_refused` (422) | `private_tracker_refused`, any class (`key`, `account`, `unregistered`, `client`, `other`): one text with every reason (S28); the class stays in `PrivateError.Reason` for the JSON API and Umami | the tracker did not accept the user's key | the text lists the usual reasons (key not recognized after a passkey change, account restricted, torrent not on the tracker, Webtor's client not let in); the tracker's own reply is never shown |
| `error.private_verify_unavailable` (503) | `private_verify_unavailable`, any 429 (`rate_limited` when it names no code) | the check with the tracker did not answer, or hit its limit | retry in a minute |
| `error.private.unavailable` (403) | `private_unavailable`, `private_torrent_file` (S28) | this server keeps no private records (no S3 or key), or the .torrent file of a private torrent was asked for | nothing; the text is neutral because Vault shows it too, for a pledge rest-api answered with it |
| `error.vault_private_no_record` (422) | `vault.ErrPrivateNoRecord` through `handlers/vault.pledgeErr`: rest-api answered the pledge's check (`GetOrCreateResource`, before every pledge) with `private_torrent` | a pledge on a private torrent the user never added with their own tracker; nothing was pledged | upload their own .torrent file from the tracker first |
| `error.service_unavailable` (503) | `store_outdated` | rest-api's store predates private records | retry later |
| *(card)* `embed/private` | the embed job (`jobs/scripts/embed.go` `renderPrivate`, tag `rendering private`): a `torrentUrl` whose .torrent has private=1 (`private_torrent.IsPrivate`, checked after `Load` has counted it and before anything goes to rest-api), a `*MagnetError` of kind `private` from the load (any 422 of rest-api to the magnet), or a hash the lookup found private (`respPrivate`) | the torrent is private: it plays only for a signed-in user who added it with their own tracker, and an embed never carries a user (no uid), so rest-api could only refuse it with "sign in" | open the torrent on this server: the card links to `<domain>/<infohash>` in a new tab; no retry |
| `error.upstream_unavailable` | `failed to retrieve resource / stream url / download link`, `stats returned status`, `warmup returned status` | rest-api / thp / seeder did not answer | retry in a minute (ours to fix) |
| `error.probe_failed` | `failed to get probe data` | content-prober could not read the media | download instead |
| `error.upstream_unavailable` (File info) | returned as a `UserError` by `jobs/scripts/file_info.go` `probeError`: a probe failure that is not content-prober's own `probing failed` (thp's 502 or empty 500, a transport error), or one where ffprobe was cut off (`context canceled` / `deadline exceeded` in the body) | the prober, not the file | retry in a minute |
| `error.resolution_not_supported` | `over 1080p is not supported` | transcoder refuses >1080p non-h264 | download instead |
| `error.transcode_failed` | `transcoder session creation failed status=415`; `transcoder restart limit reached` (a 503 on the session playlist, `jobs/scripts/hls.go` `pollSessionPlaylist`) | transcoder refused the source (codec, container), or FFmpeg died on it six times in a row without a segment and the transcoder stopped restarting it (broken subtitle mapping, some AVI/m4b; ~49 sessions a day in 2026-09, which until then polled to the buffer deadline and got the no-peers modal) | download instead |
| `error.transcode_unavailable` | any other `transcoder session creation failed` | the converter itself failed to start | retry, or download |
| `error.stream_stalled` | `session buffer timeout exceeded`, playlist fetch/parse failures, `no video variant`, `too many failed auto-restarts` | session produced no playable segments in time | retry in a minute, or download |

Any other code of a `*api.PrivateError` reads `error.generic` (500). In a
job, rest-api's 403 or 422 with a code counts as `rejected` in
`webui_jobs_total`, like the stoplist, and logs `job rejected by stoplist` at
warn (the text Loki is read by stays); a 503 or 429 stays `error`.

Every class names an action — a generic apology was the thing being replaced.
Adding a class: a `case` in `ClassifyError`, a row in
`TestClassifyError_StreamingChain`, the key in all 11 locale files, a row here.

## Uploads (2026-11)

An account's own upload (`uploads.Owned`, `docs/uploads.md`) is seen by its
owner alone: no tracker, and no .torrent of anyone's opens it. Each of these
is a `UserError` with its key set where it is raised, not a `ClassifyError`
case.

| Key | Where | What happened | What the user can do |
|---|---|---|---|
| `error.upload_private_sign_in` (403) | `web.NewPrivateRefusal` for an upload's ID: rest-api's `private_torrent`, reason `sign_in`; the card's title is `private.page.uploadTitle` | nobody is signed in | sign in (the card's button) |
| `error.upload_private_no_record` (403) | the same, reason `no_record` — unless the viewer is the owner and still has the library row, which is `upload.gone` | another account opened the link, or the owner's upload is gone with its library row | nothing: the card offers no .torrent upload and no Vault line |
| `upload.gone` (404) | `handlers/resource/get.go` `uploadGone`: the viewer's own upload, rest-api 404 or 403 `no_record`, the viewer's library row there; the home page answers 404 (`docs/status_and_caching.md`) | the upload's files are gone: a temporary upload evicted, a Vault copy no longer funded | the text says what keeps an upload: Save to Vault |
| `vault.uploadNotice` | `handlers/vault/remove.go`: removing the pledge of an upload, before the freeze check | an upload's Vault copy is its only one, its pledge is not removed | delete the upload to get the VP back |
| `vault.uploadEmpty` | `vault.ErrUploadEmpty` through `handlers/vault/add.go` `pledgeErr`: rest-api shows no finished file (JSON API: 409 `conflict`) | there is nothing to save yet | finish uploading a file first |
| `vault.noPoints` | `vault.ErrInsufficientVP` through `handlers/vault/add.go` `pledgeErr`, any pledge: before an upload's seal, or in `CreatePledge` (JSON API: 403 `forbidden`) | not enough available Vault Points; an upload is not sealed | free points or upgrade the plan |
| `link.vaultOff` | `vault.ErrLinkNoVault` through `handlers/vault/add.go` `pledgeErr` (JSON API: 422 `link_vault`) | a link's pledge where this server makes no copies of links (LINK_VAULT off) or rest-api sent no link field | watch or download the link |
| `link.vaultInsecure` | `vault.ErrLinkInsecure` through `handlers/vault/add.go` `pledgeErr` (JSON API: 422 `link_insecure`); the same line stands on the link's page in place of the button | a link read over http: a Vault copy is made only from https | watch or download the link |

## Links (url-import Э1, 2026-12)

Under `LINKS` the form passes a web address to rest-api (`POST /resource/`, the address as the body). A refusal it names by a `link_*` code is a `PrivateError`: `privateErrKey` maps `link_<x>` to `link.<x>` for the closed set below, and any other `link_*` code (a later stage's) reads `error.webpage_url`, never a raw key. The card is `private/refusal` under the heading `link.title` (`link.titleWait` for 429 and `link_clip_broken`), with no sign-in and no .torrent upload. `OwnFile` (link_file, link_cloud) adds `link.ownFile`, only where uploads are on (`Jobs.uploadsOn`, `privateRefusalCard`).

| Code (HTTP) | Key | Heading | What happened | What the user can do |
|---|---|---|---|---|
| `link_none` (422) | `link.none` | `link.title` | the page has no magnet and no .torrent | paste a magnet or a page that has one |
| `link_listing` (422) | `link.listing` | `link.title` | a catalogue page, many torrents | open one torrent's page |
| `link_several` (422) | `link.several` | `link.title` | several torrents; with `candidates` the load job draws the choice card `load/errors/link_pick` instead (`Jobs.renderLinkPick`: names, sizes, a clip's length, picks, no magnet and no link in the job log; one form per candidate posts the candidate's `pick` — a torrent's infohash, a clip's position — to `/` into `#log-load`, the link comes from `data-load-query`; a rest-api that sends no `pick` gets the infohash as one (`errorFromResponse`); a post's clips have no infohash and are headed `link.severalClips` (`LinkPickData.Clips`); `bindArgs` keeps `pick` only as 40 hex or `0`–`19` via `common.PickHash`; Umami `link-pick`; not kept for replay); without candidates the ordinary card | pick one |
| `link_protected` (422) | `link.protected` | `link.title` | the site guards against automated access | open the page in a browser, copy the magnet |
| `link_refused` (422) | `link.refused` | `link.title` | the site refused | the same |
| `link_timeout` (422) | `link.timeout` | `link.title` | the site did not answer in time | try later |
| `link_local` (422) | `link.local` | `link.title` | the address leads into a private network | a public address |
| `link_file` (422) | `link.file` | `link.title` | a link to a file, not a torrent | own file: My files (if uploads are on) |
| `link_cloud` (422) | `link.cloud` | `link.title` | a cloud drive page | own file: My files (if uploads are on) |
| `link_platform` (422) | `link.platform` | `link.title` | a video service | none here |
| `link_signed` (422) | `link.signed` | `link.title` | the address carries an access key | a link without it |
| `link_door` (403) | `link.door` | `link.title` | rest-api has links off | nothing |
| `link_rate` (429) | `link.rate` | `link.titleWait` | too many links in a row | wait a minute |
| `link_busy` (429) | `link.busy` | `link.titleWait` | the site or the service is busy | try later |

The job for a link has its own ID (`uid + nonce`), is `DoNotCache` (never replayed), waits 60 s (600 s on the long retry). A dead card has no hash: the retry takes the link from `data-load-query` of the log host, and sends the `pick` that led to it, if any. `rejected` (not an error count) is 403/422 and 429 `link_rate`/`link_busy`. A 400 from an older rest-api reads `error.webpage_url` / `error.torrent_url`. Any other failure reads `error.load_failed` and carries rest-api's status alone, `failed to load resource by link: status=500` (`api.LinkFailure`; the Go type of a failure with no answer), never its text, which may quote the link in any form (host case, escaping, `user:pass@`). The address is in no log, key or card. A refusal with a `link_*` code is logged as `link refused: status=… code=…` (`PrivateError.Error`, the line `user error shown`), any other coded refusal as before (`private torrent refused: …`). `/ext/magnet` given a web link loads nothing and redirects home with the same `error.webpage_url` / `error.torrent_url`.

The form's own refusal of a web link past ten in a row and six a minute reads the same `link.rate`; everything else the form takes is counted apart ("Limits per visitor").

Adding a link class: a name in `linkCodes` (`services/web/user_error.go`), a row in `TestClassifyLinkError`, the key in all 12 locale files, a row here.

## Links (url-import Э2, 2026-12)

A media link (a direct file) is inserted through the same form; rest-api refuses it with the codes below, read by `linkErrKey` through the same closed set (`linkCodes`), same card, heading `link.title`. Э4's `link_clip_*` read their own texts (next section).

| Code (HTTP) | Key | Heading | What happened | What the user can do |
|---|---|---|---|---|
| `link_norange` (422) | `link.norange` | `link.title` | the site does not serve parts (no Range) or reports no size and version: cannot be streamed | none here |
| `link_type` (422) | `link.type` | `link.title` | the file is not video or audio | a link to a video or audio file |
| `link_changed` (422) | `link.changed` | `link.title` | the file changed at its source during the insertion; no button here: the ID of the new version is unknown on an insertion (the button is only on the action card, Task 9) | paste the address again |
| `link_blocked` (403) | `link.blocked` | `link.title` | the resource is banned (complaint or rules) | nothing |
| `link_gone` (422) | `link.gone` | `link.title` | W2-3: on "Open the new version" the source no longer serves the file, or there is no record `link:<ID>`; the same text as the pre-check class `gone` | paste the address again if the file moved |
| `link_own` (422) | `link.own` | `link.title` | the file is served by this service itself (a torrent's file pasted from THP; rest-api `LINK_OWN_HOSTS`, the same hosts link-seeder never reads) | open the torrent's page |

After Э2 two older rows read wider: `link_file` is also "the media door is closed or torrent-store is below 2.2"; `link_door` is also the host ban (`LINK_DENY_HOSTS`, W2-2) on an insertion, on the link's page and on its export; the page of a link never says "blocked" for it.

### The link's card before an action (pre-check)

Watch, Download and File info on a link (`links.Is`) first ask its source for one byte (`jobs/scripts/link_gate.go` `linkGate`: `Range: bytes=0-0` through torrent-http-proxy, the viewer's export URL, ≤ 20 s): the request is web-ui's server's, so it reads `X-Link-Error` without CORS. A refusal — link-seeder's 404 or 424 with `X-Link-Error`, or the proxy's own answer — draws `action/errors/link_source` by its class instead of a warm-up (a link has no swarm, no no-peers watchdog); the same card, class `unreachable`, takes a deadline of the action on a link (the probe's), which on a torrent is the no-peers card. The card is `DoNotCache`: "Try again" asks the source again. The class is counted in `webui_link_precheck_total` (docs/metrics.md) and sent to Umami as `link-source-shown` / `link-source-retry` with `class`; no address anywhere. Mid-view it is the player's card (`player-recover-card-shown`, `reason: link`, `cause` = the class; the same text, `LINK_CARD_KEYS` in `assets/src/js/lib/player/network-recovery.js`, held to this table by `TestPlayerLinkCardKeysAreTheCards`): thp since W2-1 answers the class from its memory from the second request on (the first is nginx-vod's 502, which hls.js asks again after 1 s); a thp older than W2-1 exposes no class, and the card is `network`.

| Class | Key | Heading | Action |
|---|---|---|---|
| `gone` | `link.gone` | `link.title` | none |
| `denied` | `link.denied` | `link.title` | Try again |
| `changed` | `link.changed` | `link.title` | Open the new version (Task 9) |
| `no_range` | `link.norange` | `link.title` | none |
| `blocked` (also a bare 403: the proxy's gate on a banned ID) | `link.blocked` | `link.title` | none |
| `refused` | `link.unavailable` | `link.title` | none |
| `unreachable` (also a deadline on a link) | `link.unreachable` | `link.titleWait` | Try again |
| `busy` (also the proxy's 429 and link-seeder's 503 `X-Seeder-Reason: busy`) | `link.sourceBusy` | `link.titleWait` | Try again |
| `off`, `verdict`, `other` (anything else) | `link.unavailable` | `link.titleWait` | none |
| `error` (another 5xx, no answer) | `link.unavailable` | `link.titleWait` | Try again |

## Links (url-import Э4, 2026-12)

A pasted address of a public post of a video service is refused or opened through the same form. rest-api's clip codes read their own texts through `linkCodes`, same card.

| Code (HTTP) | Key | Heading | What happened | What the user can do |
|---|---|---|---|---|
| `link_clip_unavailable` (422) | `link.clip_unavailable` | `link.title` | the video was removed, is restricted (region included) or is seen only after signing in | nothing here |
| `link_clip_noformat` (422) | `link.clip_noformat` | `link.title` | there is no single https file with video and sound | nothing here |
| `link_clip_broken` (422) | `link.clip_broken` | `link.titleWait` | our engine fails on that site, not the video | try later |
| `link_clip_none` (422) | `link.clip_none` | `link.title` | the reader found no video in the post and the page has no torrent either: the post has none, the link is a channel or profile, or the site shows its video only in its app (rest-api: resolver `unsupported`, then the page probe's `none`) | nothing here |
| `link_clip_private` (422) | `link.clip_private` | `link.title` | the post is in a private channel or group (the resolver's `signed`: the address matches the rule's secret pattern) | nothing here |

A clip also refuses with the older codes: `link_timeout`, `link_local`, `link_signed` (a secret form of the address, refused by rest-api before the reader is asked), `link_norange` (no validator), `link_busy` (`Retry-After` up to 900 s: the site's circuit breaker), `link_gone` on "Open the new version". A site host without an enabled rule goes the old way (`link_platform`). A post's `link_several` draws the choice card by number (`link.severalClips` heads it). There is no "Open on the site" button: web-ui never gets the post's address (contract §2.6), and the pasted address does not reach the card.

## Route refusals (HEVC passthrough, 2026-09)

A browser that takes part declares what it decodes (`docs/player.md`, "The declaration"), and
content-transcoder names why it refused a session in `X-Video-Route-Reason`
(`api.TranscoderRefusal`). `ClassifyError` reads the refusal **by identity, first**
(`routeRefusalKey`), and only where the route is the cause; everything else goes on by the text as
before, byte for byte:

- no reason (a transcoder that predates routes) or `no_declaration` (a start that declared
  nothing — since stage 5 (2026-09-28) a browser that decodes no HEVC, one opted out with
  `?passthrough=off`, or a page opened before that deploy) → the old keys above. A start that
  declares audio tokens only (`aac51`/`ac3`/`ec3`, multichannel audio) is a declaration: a
  transcoder that knows them gives the video reason of a browser that declares no HEVC
  (`needs_2160`, `not_hevc`, `passthrough_off`, …), so its 4K refusal reads the route's text below —
  true for a browser that answered it decodes no HEVC. One that does not know them yet says
  `no_declaration`;
- a 415 whose body is not the over-1080p refusal → the old keys: a deployment that encodes no video
  at all (`DISABLE_VIDEO_TRANSCODING`, `video transcoding is disabled`) names a route reason too, and
  none of these texts — all about 4K — is true for a 1080p file there;
- a reason this build does not know → the old keys.

| Reason (status) | Key | What the viewer reads |
|---|---|---|
| any, on a restart after a passthrough failed in this browser (`decode-fallback` with a video class; the restart declares nothing for the file, so the reason is `no_declaration`) — 415 | `error.video_route.fallback_uhd` | this browser could not show this 4K HEVC film; download |
| `declaration_pending` (415) | `error.video_route.checking` | we were still checking the browser; press Stream again |
| `probe_failed` (503, `Retry-After: 5`) | `error.video_route.source_check_failed` (HTTP 503) | the file's format could not be checked just now; retry or download |
| `needs_2160`, `needs_main10`, `needs_main`, `needs_high_tier` (415) | `error.video_route.needs_uhd_hevc` | 4K HEVC this browser does not decode; download, or a browser that plays 4K HEVC |
| `needs_pq` (415) | `error.video_route.needs_pq` | 4K HDR, this browser does not decode HDR; download |
| `too_large` (415) | `error.video_route.too_large` | beyond the 4K shown in the browser (larger, or a more demanding level); download |
| `dv5`, `dv7`, `dv_base`, `dv_unknown`, `pix_fmt`, `profile`, `interlaced`, `no_hvcc`, `hlg_later` (415) | `error.video_route.unsafe_format` | a format we do not show in the browser — it would look wrong or not play; download. One text, no format name (stage 3 spec, D9); the reason is in the log and `route_reason` |
| `passthrough_off` (415) | `error.video_route.passthrough_off` | showing 4K in the browser is switched off right now; download |
| `not_hevc` (415) | `error.video_route.uhd_other_codec` | 4K is shown only in HEVC, this file is another format; download |

A restart after the file's multichannel audio failed (`decode-class` `dolby` / `aac51`, docs/player.md
"Multichannel audio and the fallback") is not the first row's: it declares its video tokens as the
first start did, so a refusal is the route's own and reads the row of its reason
(`DecodeRequest.IsAudioFallback`; `fallback_refusal_test.go`).

Nothing here speaks of plans: the cap is explained by the transfer status's own card. The texts are
the stage 3 spec's defaults (question 1 to the owner there), with two changes: the English "Watch"
became the button's real label, **Stream** (`resource.stream` in each locale), and `too_large` has its
own text (an 8K file is not "a format browsers show wrongly"). Tests: `user_error_route_test.go`
(`jobs/scripts/fallback_refusal_test.go` for the job's Fallback mark).

## Reviewing the texts

Dev-only, on any resource page: `#action=stream&debug=error:<key>` renders the
key in the job log. `error.generic` should be rare enough to read as a bug
report; when a new message shows up in the Loki count above, it belongs in
the table.

## Limits per visitor (2026-12)

What one visitor may ask of the service in a row, and how fast after that. Each limit is a `libapi.RateLimiter` with its own namespace in redis, one bucket for all replicas; without redis each replica counts for itself. A visitor is the account when signed in, else the address (`api.VisitorKey`: behind Cloudflare the real one, for IPv6 its /64).

| What | In a row | Then | Key | Redis | The refusal |
|---|---|---|---|---|---|
| a torrent through the form or a magnet link (`POST /`, `GET /magnet:…`) | 60 | 6 a minute | visitor | `rl:load` | `error.load_rate` |
| a web link through the form (`LINKS`) | 10 | 6 a minute | visitor | `rl:link` | `link.rate` |
| a stream list in Stremio (`docs/stremio.md`) | 60 | 3 a minute | account | `rl:stremio-stream` | 429 |
| an indexer search in Discover (`POST /discover/torznab/streams`) | 60 | 3 a minute | account | `rl:torznab` | 429, `error.source_rate` |
| an addon's manifest: add, batch-add (one per address), refresh | 200 | 6 a minute | account | `rl:addon-probe` | `error.source_rate`; batch-add skips the rest of the list |
| an indexer's caps: add, refresh | 20 | 6 a minute | account | `rl:indexer-probe` | `error.source_rate` |

Why: each is work somebody else pays for. A load needs no sign-in and no captcha (Turnstile guards the start of a download or of playback, not the load), and a torrent not seen before searches the swarm and matches its files to titles, which spends the metadata quotas and the AI fallback everybody shares. The rest are requests from the service's few addresses to sites the user names, and those limit by address: in 2026-12 one script got Torrentio to answer the service 429 (`docs/stremio.md`).

Where the numbers come from (2026-12-20…27): in four samples of three hours the busiest session opened 6 torrents in a minute, 12 in ten minutes and 26 in an hour; the busiest account of 30 days added 10 torrents to its library in a minute and 171 in an hour; analytics saw 560 to 800 loads an hour from everybody in them (blockers hide some: the server's logs have about 1,400 `POST /` an hour), so one address may make about a quarter of the site's loads before it is refused. An account had up to 172 addons, and Discover refreshes all the stale ones when it opens; up to 79 were added in a minute. No account had more than two indexers.

A script's call, the page's own included, is refused with 429, `Retry-After` and the text in `error` (`web.TooManyRequests`); the page stays as it is and shows the text: `lib/async.js` as a toast (a line under the form inside a dialog, which would cover the toast), Discover in its stream modal. A browser's own navigation gets the usual redirect with `?err=` (`web.RefuseTooMany`), and so do the two add forms of the profile, which shows it. In the logs a refusal is `too many requests` or `redirect with error`, both with the `error_key`; Stremio's stream list is a bare 429 with `Retry-After` and neither line; every 429 is in `webui_http_requests_total` by route; batch-add answers 200 and logs `batch-add: too many addon checks, the rest is skipped`. Not limited: `POST /embed`, which loads a torrent for a page on somebody else's site; `/api/v1` has its own limit per key (`docs/api.md`).
