# Uploads

An account's own files, sent from the browser straight to a seeder through
torrent-http-proxy and kept there as one directory per upload, on the node
that took it (its home node). Only its owner sees it. It is temporary — the
cleaner may evict it when its files have not been opened for a while and the
space is needed — unless it is saved to Vault.

The interface never calls an upload "an upload": what the user sees is their
files, under one name, "My files" (the library tab, the badge over the title
on the page of their files, the profile's line, the Vault row), the way "My
subtitles" names its content. In Russian "загрузки" reads as downloads, in
Czech "nahrávky" as recordings. URLs and code keep "upload" (`/lib/uploads`,
the `upload.*` keys). `services/i18n` `TestOwnFilesGoByOneName` and
`TestOwnFilesTextsSayFilesNotUploads` hold it.

web-ui's part: the IDs, the on/off gate, write tokens and the per-user quota,
the upload's page, "My files" in the library, deleting, and erasing what
web-ui derived from an upload once it is gone. The seeder enforces the write
limit and keeps tombstones, its cleaner evicts; rest-api decides who may read
an upload.
Code: `services/uploads`, `handlers/upload`, `assets/src/js/lib/drop.js`,
`upload.js`, `uploadFile.js`.

## When uploads are on

`--upload-url` / `UPLOAD_URL` is the torrent-http-proxy address the **browser**
sends files to. Uploads are on when all of these hold (`uploads.Enabled`), and
the process says at start which (`uploads: on`, or `uploads: off, <why>`):

- `UPLOAD_URL` is set;
- `WEBTOR_API_SECRET` is set — without it rest-api trusts no request of
  web-ui's for a write token (`/internal/uploads` takes web-ui's internal
  claims only);
- rest-api is not reached through RapidAPI — there rest-api sees one account
  for every user and cannot keep an upload to its owner.

With uploads off `uploads.New` returns nil and nothing of them is served:
`/upload/*` is not mounted, the drop zone takes `.torrent` files only (no
`multiple`, no sign-in prompt), the tool page `/private-cloud-media-server` is
dropped from routes, sitemap and footer (`DropUploadPages`,
`docs/tool_pages.md`), and "Upload a folder" is not offered. "My files"
stays in the library menu while it has rows, to list and open them; its bulk
delete is not offered.

web-ui's own calls to the seeder (delete, seal) go through rest-api:
`api.DeleteUpload` and `api.SealUpload` send `DELETE` and `PUT
/internal/uploads/<id>` with web-ui's internal claims
(`services/api/uploads.go`), and rest-api sends its own service token to the
seeder by the address of its upload manifest. 204 and 410 are the answers;
anything else -- rest-api below M1 answers 404 -- is an error carrying the
status only, never rest-api's text. They do not depend on `UPLOAD_URL`, which
gates the browser's way alone (`/upload/*`, `Grant.URL`): a ban, a seal before
a pledge and an account deletion need `WEBTOR_API_SECRET` and rest-api not
through RapidAPI (`api.UploadCallsAvailable`), and rest-api with M1.

## IDs

40 lower-case hex characters: the prefix `9c5db5752b7c` (`models.UploadPrefix`),
one hex digit of kind, then 27 random hex (rest-api gives it: `POST
/internal/uploads/token` with `up` `new`). The prefix tells an
upload from an infohash without asking anyone:

- `uploads.HomeHosted(id)` — any kind: the content lives on its home node, not
  in a swarm. No folder archive, the Stremio library finds a file by its path
  (`docs/stremio.md`).
- `uploads.Owned(id)` — kind 0, a user's upload: one owner, who alone writes
  and reads it. Private by its ID, whatever rest-api's `private` says
  (`docs/share_previews.md`).

The minute caches of rest-api answers (`GetResourceCached`,
`ListResourceContentCached`) skip the whole prefix: an upload's files change,
and a deleted upload must stop answering at once. The predicates are strict:
an ID in upper case is none of them.

## The write token: `POST /upload/token`

Signed-in only (`auth.HasAuth`: 401 to a script). JSON body, exactly one of:

- `{"name": "<root>", "want": <bytes>}` — a new upload; `want` ≥ 1. Its
  `torrent_resource` and library rows are written in the transaction of its
  reserve, after rest-api answered with the ID and the token
  (`models.CreateUpload`), so a refusal leaves none.
- `{"id": "<upload>", "want": <bytes>}` — more files into an upload, or a
  renewal: `want` 0 renews at what the upload already holds.

`200 {"id", "url", "token", "apiKey", "cap", "used"}`: `url` is
`UPLOAD_URL/<id>`; the token is rest-api's (`uploads.Grant` →
`api.IssueUploadToken`): the viewer's seven claims (`api.ViewerOf`) bound to the
ID with `up` (`new` or `add`) and `lim`, the write limit, for 15 minutes
(`uploads.TokenTTL`); rest-api knows no quota and signs the `lim` web-ui sends.
Rules and the internal mark of the viewer's claims never reach it.

| Status | When |
|---|---|
| 400 | the body is not one of the two shapes, or `want` is negative |
| 401 | not signed in |
| 404 | the ID is not a kind-0 upload, or rest-api refuses it to this viewer (not theirs) |
| 409 `{"code":"frozen"}` | the upload is saved to Vault: the seeder takes no more writes |
| 410 | rest-api does not know the upload (gone) |
| 413 `{"code":"quota","used","cap"}` | no room left in the account's quota |
| 503 | rest-api or the quota check did not answer (10 s for the owner's check, 5 s for the quota check), or rest-api did not give the token (3 s, `grantTimeout`; any answer but 200 — the browser shows "No connection" and retries) |
| 500 | no claims, or a database failure |

## Quota

10 GiB on the free tier, 50 GiB on a paid one (`uploads.Limit`, by the tier in
claims). Table `upload_reserve` (migration 77): one row per account and
upload — `reserved_bytes`, `write_until` (the token's end), `gone_at`. A row is
written by the first token and removed only with the account; it is in the
data export (`docs/data_export.md`).

- **Used** (`models.UploadUsed`): the sum of the rows that count — a row weighs
  its `reserved_bytes` while its token is alive (plus 5 minutes,
  `uploads.WriteGrace`) or while it is not marked gone. An upload pledged in
  Vault does not count: VP pay for it.
- **Reserve** (`uploads.Reserve`, under the account's advisory lock
  `QuotaLock`): the upload's own bytes — the seeder's, as rest-api reports
  them, or its live reserve if larger, so a renewal or a second tab never
  shrinks it — plus `want`, as far as the cap minus the other uploads allows.
  Nothing left → 413.
- **Live check** (`Service.Quota` with `check`, on every token request): each
  counted row past its token and not yet gone is asked about at rest-api, as
  the viewer, at most 4 at once, 3 s each, in random order. The seeder's bytes
  are written down; a 404, or 403 `no_record` for the owner, marks the row gone
  and forgets the upload (below, `certain` false). Any other answer writes
  nothing: the row keeps its last known reserve.

The profile shows used of cap (`profile/uploads_quota.html`), and so does
My files, by its sort (`library.uploads.quota`): one count for the page,
from the reserves alone, no live check (`Service.Usage`). No claims, uploads
off or a failed count: no line.
Only the tool page about uploads (`Tool.Uploads`) states the cap, in the
badge under its drop zone, or the free tier's upsell; there is no badge
without claims. The home page and the other tool pages have no badge under
the zone at all (the owner's decision, 2026-11-27). That page also has no
magnet field, demo or torrent blocks around the zone (`docs/tool_pages.md`).

## The browser's way

`lib/drop.js` serves the drop zone of the home page and the tool pages, and an
upload's page ("Add files", or a drop anywhere on it). A drop of `.torrent`
files only opens them, as before; anything else loads `lib/upload.js` (a lazy
chunk). "Upload a folder" leads the row of links under the zone (before "Try
the demo" and "Speed test", alone on the own-files page); its picker sits
outside the zone's form, so a click on it opens the folder picker only. A
guest gets a sign-in prompt instead, from a drop and from that button alike:
"Sign in to upload your own files — only you will see them." and a button,
shown where a signed-in user's upload shows its progress (below), and
scrolled into view. Its button is an async navigation of main: `lib/drop.js`
rebinds the clone it puts in (`rebindAsync`).

`lib/upload.js` asks a token for the drop's total size and PUTs every file in
16 MiB parts, two files at once, to
`<url>/<path>?token=…&api-key=…&offset=…&size=…` — browser →
torrent-http-proxy → seeder. Path segments are NFC, `~` (the proxy's chain
separator) becomes `～`, at most 255 bytes. A new upload's root is the one
folder dropped, the one file's name without its extension, or, for loose
files, `upload.defaultName` in the page's language: "Files 2026-11-27 14.05",
"Файлы 27.11.2026 14.05" (`defaultName`). The date is the locale's
(`Intl.DateTimeFormat`) with `-` for `/`, which would split the name into
folders; English goes year first. The time has no `:`, which Windows refuses
in a folder name. The name is taken once per drop: the token's `name` and the
files' folder are the same. Uploads named before keep their names. What the
seeder, or the proxy in front of it, answers:

| Answer | The uploader |
|---|---|
| 204 / 201 | the part is taken / the file is complete |
| 409 `<n>` | resumes the file at byte n (the same folder dropped again resumes) |
| 409 `exists`, `deleted` | takes the next free name, `name (2).ext` (after a `deleted`, up to 5 times; then the file fails) |
| 409 `frozen`, 409 `root`, 410 | stops: the upload can no longer be written |
| 403 | renews the token once; a second 403 stops |
| 413 `size` | asks once more, for the files not started yet, and starts the file over; a second time it stops: the space ran out |
| 413 `files` | stops: too many files |
| 507 | the node is full: waits a minute |
| 429 | waits 5 s |
| 0, 502, 503, 504 | offline: retries with backoff up to 30 s |
| anything else | that file fails; the others go on |

The progress shows in the page's upload log (`partials/upload/log.html`,
above the search field on the home and tool pages (above the drop zone on
the uploads tool page, which has no search field); on `/<id>` across the card
of the files, between the folder's path and its rows (`partials/list.html`),
or under the header where an upload of one file has no such card): the same
log as a torrent's load (`lib/progressLog.js`), fed by the uploader instead
of a job's stream. One line, "Uploading your files", with files stored of
files dropped and the percent of the bytes sent, which fills the bar; a pause
(offline, node full) takes the line's numbers and is said to a screen reader.
Under it, the note that the upload is temporary, but not on `/<id>`, whose
state line under the header says it. A stop is the run's verdict, with the
subscription upsell under a quota stop. When the space runs out during the
run, or on a 413 `files`, no new file starts but the ones in flight finish:
the line goes on with them, and the verdict comes when they are done. The
files that failed are named in a warning at the end, ten at most. "Open" (the upload's page, a new tab) shows
once the first file is stored, except on `/<id>`, which is that page; "Sign
in" after a 401. Both are the run's own: the next run starts without them.

Done, it opens the upload's page (`/<id>`, `?pwd=` when it went into a
subfolder) the way a load does, with the log's redirect (an async link into
"main"; to the URL already shown it makes no history entry), after waiting at most a second for its two Umami events
(`docs/analytics.md`, "Uploads"). When an async navigation took the log away,
the outcome is a 10 s toast instead. On `/<id>` the card the log is in is
rendered anew when a file is picked, the listing paged or another folder
opened: the run's log, its verdict too, takes the empty log's place in the
new card (`keep` in `lib/upload.js`, as `keepJobs` in `lib/loadAsyncView.js`
moves a job's), until the next run, the redirect or the toast; not onto
another upload's page. One run per tab
(`window.__uploadBusy`); other tabs of the browser see the run through a
mark in `localStorage` (`upload-busy:<id>`). "Save to Vault" is held in all of
them while the run lasts: a pledge closes the upload for writing.

Deleting a file or a folder on the page (`lib/uploadFile.js`, only while the
upload is not saved): a bin on its row, the bulk bar's icon, as everywhere
a thing is deleted; it asks first, naming the file or the folder
(`upload.deleteFileConfirm`, `upload.deleteFolderConfirm`). Then a token
(`want` 1), and a DELETE straight to the seeder.

## The upload's page

`GET /<id>` for the owner, once rest-api answered for it (`keepUpload`): the
library row is kept with the upload's size and file count and its gone mark
cleared (`models.AddUploadToLibrary`); when the files changed since the last
enrichment (`torrent_resource.updated_at`), the stale enrichment and the
pictures are dropped and the upload is enriched again (the page waits up to
3 s). "Add files" while it is not in Vault, last in the row of actions;
"Delete all" for the owner, the last row of the library button's menu ("In
library ▾", where any other row of the library has "Remove from library":
`docs/library.md`, "Collections"); no Share, no folder archive. Neither
shows while uploads are off. "Delete all" asks first, naming the upload's
root folder, and adds that the Vault copy goes too when the upload is not
writable (saved, or Vault not answering).

Anyone else gets the 403 card (`error.upload_private_sign_in`,
`error.upload_private_no_record`); the owner of an upload that is gone,
`upload.gone` with a 404 (`docs/user_errors.md`, `docs/status_and_caching.md`).

Saving to Vault checks the owner's points against the finished files first:
short of them, nothing is sealed and the upload still takes writes. Then it
seals the upload on the seeder, and pledges; its pledge cannot be removed,
only the upload deleted (`docs/vault.md`, "An upload's pledge").

## Deleting: `POST /upload/delete`

Signed-in only. A form with `resource_id` or `resource_ids` (comma-separated)
— the page's "Delete all" (in the library button's menu; it asks first) and
the bulk bar of "My files".
Each ID (`deleteUpload`):

1. Not an upload ID → error. Kind other than 0 → only the viewer's library row.
2. rest-api shows it to the viewer (the owner): every Vault pledge of it is
   removed and its `vault.resource` too (the VP come back); the seeder deletes
   it (`api.DeleteUpload` through rest-api: 204 — tombstoned, it can never
   grow back; 410 — already gone; anything else is an error and stops here);
   the reserve is
   marked deleted (tombstoned: it weighs nothing at once); its pictures are
   erased; `models.PurgeResourceByID` takes every row.
3. rest-api does not show it (404, 403): the viewer's own pledge is released;
   a viewer who was ever given a token for it loses the pictures and the rows,
   anyone else only their library row.

Every step can be repeated: after a failure the same button carries on. One
upload failing does not stop the others; the first failure is what the viewer
reads. On success the viewer goes back to the page the form was on with
`toast.uploadsDeleted` — but from the deleted upload's own page, which is a
404 now, to `/lib/uploads` in the page's language.

## What goes when an upload goes

| When | Who calls | What web-ui erases |
|---|---|---|
| the owner deletes it | `POST /upload/delete` | its Vault copy, its files, its pictures, every row (`PurgeResourceByID`); `upload_reserve` stays, marked gone |
| a DMCA ban | NATS `resource.banned` (`handlers/event/banned.go`) | its files, its pictures, every row; retried every 30 s until all succeed, with or without `UPLOAD_URL` (`docs/adult_classification.md`) |
| the cleaner evicts it | NATS `resource.uncached` without `file_idx` (`docs/cache_index.md`) | marks it gone (`models.MarkUploadEvicted`); `uploads.Forget`, `certain` true: enrichment rows, pictures, watch history, user subtitle bindings |
| a quota check or the owner's page finds it gone | `Service.Quota`, `handlers/resource/get.go` `forgetGone` | marks it gone; `uploads.Forget`, `certain` false: enrichment rows and pictures only |
| its files changed | the owner's page | the stale enrichment and the pictures |
| the account is deleted | `handlers/profile`, after Vault's pledger lists (they read an upload's manifest): first its uploads on the seeder through rest-api (`deleteAccountUploads`: `DELETE /internal/uploads/<id>` for every ID of `upload_reserve`; 204 and 410 are done, anything else stops the deletion and the user tries again; with upload calls off, skipped with a warning), then `Service.ForgetUser`, before the account row | the directories on the seeder (a tombstone ends the reads by links already given out), then all of the `certain` set, for every upload the account was ever given a token for, saved or not |

A 410 to an account deletion's `DELETE` also comes from a node other than the
upload's home -- a drain by role labels, or no ready seeder there -- and the
directory then stays until the cleaner. The line `account deletion: uploads
deleted on the seeder` counts those under `gone`, apart from `tombstoned`.

`uploads.Forget` keeps the library row, the name in `torrent_resource` and
`upload_reserve` — the owner still reads "this upload is gone" — and leaves an
upload whose Vault copy is funded or stored alone: the copy outlives the
directory. `certain` false keeps the watch history and the subtitle bindings,
which nothing brings back, because a gone inferred from rest-api is wrong
while the upload's home node is away. Pictures (`thumbnail.Service.Erase`) are
keyed by content: a blob goes once no other resource's row names it
(`docs/share_previews.md`).

## The library: "My files"

`/lib/uploads` lists the account's uploads; the Torrents section and WebDAV
`torrents/` no longer do (`models.LibraryTorrents`), Movies and Series count
them like torrents, an upload neither is in Other, and the library's All
(`/lib/`), the JSON API's `GET /library`, WebDAV `all/` and the data export
list them with the rest (`models.LibraryAll`, `docs/library.md`,
`docs/api.md`, `docs/webdav.md`). "My files" sorts by date added, by last update
(`torrent_resource.updated_at`, which moves when the size or the file count
changes) and by name.

Its bulk bar deletes (`/upload/delete`) and says so, "Delete"
(`bulk.delete`); the other sections' bar says "Remove", and keeps an upload
selected in All or Other (below).

An upload marked gone (`upload_reserve.gone_at`, `models.UploadGoneIDs`), in
My files and wherever else a row list shows it (All, Other), has
its name and icon dimmed, says "Removed from storage" (`library.uploads.gone`)
where its size was, in the meta line every row has, and has no link: its page would only say the files are gone. Select mode
still deletes it. Three things write the mark, each only on a row a quota
check would ask about (its token over plus the grace, not pledged in Vault):

- the cleaner's event about the upload's directory, seconds after it removed
  it (`docs/cache_index.md`) — the usual way, and a certain one;
- the owner's page answering `upload.gone`, on rest-api's 404 or `no_record`;
- a token request's live check (above), on the same answers.

The last two catch what the event missed: an event lost on the way (the
cleaner publishes it once, without JetStream's acknowledgement), a home node
that died with its disk and said nothing, an eviction while the token still
lived. The mark is taken back only by the upload's page answering again
(`AddUploadToLibrary`) or a new token for it, and a dimmed row links to
neither: a gone wrongly inferred while the upload's home node was away stays
dim until the page is opened by its URL.

"Remove from library" does not take an upload out: it is deleted as a whole,
or its files, Vault copy and quota would be left with no link to them. The site
removes the rest and says so as a success, not an error: nothing failed
(`library.uploadKept`, "Removed. Your own files stay in My files"). The JSON
API's `DELETE /library/{id}` answers 409 `conflict`.

## Analytics

`upload-start`, `upload-end` and `upload-gone-shown`, and the SQL that counts
uploads and saves: `docs/analytics.md`, "Uploads".
