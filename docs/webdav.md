# WebDAV

A WebDAV view of a user's library, so they can mount it with `rclone`,
Finder, Windows Explorer, Cyberduck, etc. and browse/stream their torrents as
files. Mostly read: writes are `torrents/` (PUT a `.torrent` to add it,
DELETE to remove it from the library, MOVE to rename it) and `collections/`
(make, rename and delete collections, put items in and take them out, see
[Collections](#collections)). Paid-only (`claims.IsPaid`).

**The WebDAV address is the user's password.** The token in it always carries
`webdav:read` and `webdav:write` (`handlers/webdav/handler.go`), and there is
no other login: whoever has the address can read the library, delete from it
through `torrents/` and change the collections. The profile says so under the
address (`profile.webdav.secret`); rotating it is the circular-arrow button.

The filesystem itself is **not** WebDAV-specific — S3 ([s3.md](s3.md)) serves
the same tree, and the JSON API ([api.md](api.md)) serves the same library in a
non-filesystem shape:

| Package | Role |
|---------|------|
| `services/vfs` | `FileInfo` / `FileSystem` / `HTTPError` — the protocol-neutral contract |
| `services/libfs` | the library tree: roots, library-backed content, torrent files |
| `services/webdav` | RFC 4918 — a vendored, trimmed fork of [go-webdav] under `internal/` |
| `handlers/webdav` | routing, token management, and the WebDAV-only `PrefixDirectory` |

`services/webdav` re-exports the `vfs` types as aliases (`type FileInfo =
vfs.FileInfo`), so code and docs here keep reading as WebDAV code.

[go-webdav]: https://github.com/emersion/go-webdav

## Token management

Both routes are `POST`, under `auth.HasAuth` + `claims.IsPaid`, and render into
`templates/partials/profile/webdav.html`:

| Route | Purpose |
|-------|---------|
| `/webdav/url/generate` | Issues the token. **Idempotent** — `models.MakeAccessToken` keeps the existing token on conflict, so a second press never breaks a mounted drive |
| `/webdav/url/regenerate` | Rotates it (`models.RegenerateAccessToken`). **Destructive**: the old URL stops authenticating at once and every device with the drive mounted must be reconnected |

Rotation is the circular-arrow button inside the same `join` row as the URL and
`Copy URL`; the form's submit is the rotation and is wrapped in
`onsubmit="return confirm(...)"`, copying is a `type="button"`. Same shape as
the Stremio addon block — see `docs/stremio.md`.

## Request routing

The URL handed to the user (see `handlers/profile/handler.go:getWebDAVURL`) is a
short alias, e.g. `https://webtor.io/s/<code>/webdav/`. A single client request
is rewritten twice, in-process, before it reaches the WebDAV handler:

1. **`/s/<code>/...`** — `services/url_alias` resolves `<code>` to the real
   target `/<at-param>/<token>/webdav/fs/` and re-dispatches via
   `gin.Engine.HandleContext` (proxy mode).
2. **`/<at-param>/<token>/...`** — `services/access_token` strips the token into
   a `?<at-param>=<token>` query param, rewrites `URL.Path` to the remainder
   (`/webdav/fs/webdav/...`) and re-dispatches again.
3. **`/webdav/fs/*rest`** — `handlers/webdav.Handler.handleWebDAV` runs. It does
   **not** use the rewritten `URL.Path`; it re-parses `c.Request.RequestURI`
   (the *original* client path, untouched by `HandleContext`) and serves that.
   So the path the filesystem sees is the client-facing `/s/<code>/webdav/...`.

### Why the path still works: the `webdav` separator

`PrefixDirectory` (`handlers/webdav/prefix.go`) splits the path on the literal
string `"webdav"` (the `Separator` it is built with). It is the one piece of the
tree that stayed WebDAV-only — S3 addresses `services/libfs` directly as bucket
+ key and needs no prefix. The user-facing URL
deliberately ends in `/webdav/`, so a request to `…/webdav/all/` splits into
prefix `…/webdav` + inner path `/all/`. The prefix is re-prepended to every
`href` in the response (`libfs.AddPrefix`) so clients get absolute,
round-trippable paths. Below `PrefixDirectory` (all in `services/libfs`):

- `RootDirectory` — the virtual top-level dirs: `all`, `collections`,
  `movies`, `series`, `torrents`, listed sorted (it was map order).
  `collections` is WebDAV's alone for now: `libfs.New` adds it only for the
  `webdav` source, so S3 (which mounts the same tree) shows no bucket it
  cannot write yet (`TestS3HasNoCollections`). Deeper paths route to a child
  by name; COPY and MOVE are routed by the roots of the source and the
  destination (the matrix below), anything else between roots is a 403.
- `ContentDirectory` — library-backed (`all`/`movies`/`series`); lists the
  user's torrents and delegates into `TorrentDirectory` for file contents.
  The user's uploads (`docs/uploads.md`) are listed too: all of them in
  `all`, those with a recognized film or show in `movies`/`series`.
- `TorrentLibraryDirectory` — the `torrents` view. It hides uploads
  (`models.LibraryTorrents`; a name lookup there never finds one), as the
  site's Torrents section does since "My files" has its own. MOVE renames a
  `.torrent` inside `torrents/` only: a destination elsewhere or nested is a
  403, the name of another row a 412 (it renamed the row by the
  destination's base name whatever the destination was, and to a taken name
  made two rows of one name). The check is not under a lock: two renames
  onto one free name at the same moment both pass, as an add of a torrent
  of a taken name or the API's rename make two rows of one name anyway.
  S3's CopyObject inside `torrents` goes through the same Move: a nested key
  is 403 `AccessDenied`, a taken name 412 `PreconditionFailed`
  (`TestCopyObjectOntoTakenNameIs412`; it was a 500 the SDKs retried).
- `CollectionsDirectory` — `collections/`, see [Collections](#collections).
- `DebugDirectory` — wraps everything and logs every call (`Stat`,
  `ReadDir`, `Open`, `Create`, `RemoveAll`, `Mkdir`, `Copy`, `Move`;
  `path=…`, `dest=…`, `files=…`). This is how to see what a client actually
  requested in prod: `kubectl logs` and grep `msg="read dir"`, `msg=copy`.
  A refusal the client asked for (any 4xx: a stat of a name that does not
  exist yet, rclone's MKCOL of an item already in a collection) is logged at
  `level=warning`, a server fault at `level=error`.

`PrefixDirectory` strips the alias from a COPY or MOVE's `Destination` with
the same split: a Destination without the separator is a 400, one under
another WebDAV address (someone else's, or the user's old one) a 403.

## rclone / client compatibility (two hard-won invariants)

`rclone` is the primary client and the strictest. Two non-obvious things will
silently break listings if regressed — both are covered by tests in
`services/webdav/internal/server_test.go`.

### 1. PROPFIND/PROPPATCH body must parse without a `Content-Type`

rclone sends a valid XML PROPFIND body (Statfs/quota, directory listing) with
**no `Content-Type` header**. `DecodeXMLRequest` / `handlePropfind` must parse
the body regardless of the header — empty body ⇒ `allprop` (RFC 4918 §9.1),
non-empty ⇒ decode XML, malformed ⇒ 400. Gating on `application/xml` returns
`400 webdav: unsupported request body` and breaks `rclone mount` entirely.

### 2. The first `<propstat>` in each `<response>` must be the 2xx one

This is the subtle one. rclone, **when `vendor` is `owncloud`/`nextcloud`**
(a very common default), only inspects the status of the *first* `<propstat>`
of each `<response>` — `Prop.StatusOK()` reads `Status[0]`. If it isn't 2xx,
rclone **discards the entire entry** ("Ignoring item with bad status") and the
listing comes back empty with no error.

`NewPropFindResponse` therefore must emit the found props (200) **before** the
404 block for unknown props — see the two-pass loop in
`services/webdav/internal/server.go`. This mirrors `golang.org/x/net/webdav` and
keeps both lenient vendors (`other`, `fastmail`) and strict ones (`owncloud`,
`nextcloud`) working.

> Ordering is the actual fix, not "support every requested prop". A directory
> response always has a 404 block — `getcontentlength`/`getcontenttype` are
> file-only and `oc:*`/`nc:*` are vendor extensions we don't implement — so the
> 2xx-first ordering is required regardless of which props we expose.

### Properties we expose (`backend.propFindFile`)

- **All entries:** `resourcetype` (collection-or-not) and `displayname`
  (path basename).
- **Directories:** also `getlastmodified` — we have a real `ModTime` (virtual
  roots = now, library dirs = torrent `CreatedAt`). Without it clients show the
  epoch for every folder.
- **Files only:** `getcontentlength`, plus `getcontenttype` / `getetag` when
  set.

Everything else a client asks for (incl. `getcontentlength` on a directory and
the `oc:`/`nc:` extensions) falls into the trailing 404 propstat — which is fine
as long as it stays *after* the 2xx one (invariant above).

> Lenient vendors scan all propstats for a 200, so they tolerate either order —
> which is why this bug hid until someone used an owncloud/nextcloud remote.
> The symptom is specifically: `rclone lsd` shows entries with `vendor=other`
> but nothing with `vendor=owncloud`. To reproduce without prod, point rclone
> at a local `services/webdav.Handler` with a fake FS and
> `:webdav,url='…',vendor=owncloud:`.

## Collections

A collection (docs/library.md, "Collections") is a folder of `collections/`,
by its name; in it a folder per item, by the item's name as in `all/`; in
that, the item's files, as in `all/`. `collections/` is empty until the user
makes a collection, here or on the site (`/lib/collections`). An item is a
library row whole: a torrent, an upload or a link, never one file of it.
Nothing done in `collections/` removes a row from the library or touches its
bytes (`TestWebDAVCollections` counts the rows). Design:
library-collections-2026-12-12 §4.3, §5.2. Code: `services/libfs/collections.go`.

### Names

- **A collection's** is `models.CollectionName`'s, the site's validator, but
  not trimmed: a name it refuses is a 400 with the reason in the body (a
  trimmed name would not be the folder the client asked for). Compared NFC
  and case aside: `kids/` and `Kids/` are one collection.
- **An item's** is its `torrent_resource.name`, as in `all/`, compared NFC and
  case aside (macOS sends NFD). Two items of one name in a collection: the
  first put in (by `collection_item.created_at`, then `resource_id`) has it
  bare, the others get `name [last 8 hex of the ID]`. Putting one in never
  renames another, but **taking the first out renames the next**: a client
  then sees a new path (it downloads it again, a player loses "watched").
  So a DELETE of a shared name is not idempotent: sent again (a client's
  retry after a lost answer, or a stale listing) it takes out the item that
  now has the name. Only the membership goes, the row stays in the library;
  to be safe, take such items out on the site.
- **Times.** A collection's folder has the collection's `created_at`, an
  item's folder the time it was put in, the files `torrent_resource.created_at`
  exactly as in `all/` (`TestWebDAVCollectionModTimes`): rclone and sync tools
  see a copy as unchanged, and rclone's owncloud mode does not try to set the
  time.
- **Inside an item** a path is looked up as sent, else in NFC: a name stored
  NFD still matches as sent, and macOS's NFD finds one stored NFC. The answer
  names the path as sent: a listing asked for in NFD lists under the NFD
  folder, else rclone drops every child ("Item with unknown path received")
  and copies nothing, exit 0. A file's own name is listed as stored: asked
  for in NFD when it is stored NFC, `rclone cat`, `lsjson` and `lsf` of that
  single file print nothing and exit 0 (rclone filters its parent's listing
  by the leaf it sent); `rclone copy` and `copyto` of it work. `all/`
  compares exactly (S3 shares it), so an NFD path there is a 404.
- Path names `.` and `..` (and an empty one) are a 400.

### Methods

Paths after the address; C a collection, I an item, p a path inside it.

| Method | Path → Destination | Does | Answers |
|---|---|---|---|
| MKCOL | `collections/C` | makes C | 201; 405 the name (any case) is taken; 400 the name, with the reason; 403 the limit (100) |
| MKCOL | `collections/C/I` | nothing (see below) | 405 I is in C or in the library (by its name, or by the suffixed name a collection gives it); 409 no C and I is in the library by its name; 403 I is not in the library, C or no C, or no C and I is a suffixed name (a new collection is empty) |
| MKCOL | `collections/C/I/sub` | nothing | 405 sub is a folder of I (I in C, else of a library row of I's name); 409 no C and sub is a folder of a library row of I's name; else 403 |
| COPY | `all\|movies\|series/I[/p]` → `collections/C/I[/p]` | puts I in C, whole | 201; 204 I was in C; 404 no I or p; 409 no C; 412 `Overwrite: F` and I in C; 400 the item's name or p differ (the body says the destination expected); 403 two items of the library are named I ("add on the site") |
| COPY | `collections/C1/I[/p]` → `collections/C2/I[/p]` | puts I in C2 | as above; 403 C1 = C2 |
| MOVE | `all\|movies\|series/I[/p]` → `collections/C/I[/p]` | **puts I in C, the source stays** | as COPY |
| MOVE | `collections/C1/I` → `collections/C2/I` | moves I, one transaction | 201; 204 I was in C2; 403 a new name for I, a file, or C2 = C1 in any case; 409 no C2; 412 `Overwrite: F` and I in C2 |
| MOVE | `collections/C1` → `collections/C2` | renames C1; a new case is the same collection | 201; 412 C2 is another collection, whatever `Overwrite` says; 400 the name |
| DELETE | `collections/C/I` | takes I out of C | 204; 404 |
| DELETE | `collections/C` | deletes C, items or not; the rows stay in the library | 204; 404 |
| DELETE | `collections/C/I/p` | — | 403: an item leaves whole, `rclone purge …/collections/C/I` |
| PUT | `collections/**` | — | 403 before a byte of the body is read |
| COPY, MOVE | anything else: a whole root or collection, out of `collections/`, into `all/`, from `torrents/` | — | 403 |
| LOCK, PROPPATCH | as everywhere | — | 405; 207 with 403 |

- **MKCOL of an item adds nothing** (variant R of design §10.2, the owner's
  default): rclone takes the 405 for success without asking and goes on to
  the COPY that adds the item. So `rclone mkdir collections/A/X` for an item
  X of the library succeeds and shows nothing new. Adding by name there (P)
  or refusing (Q, 403: breaks `rclone copy`) is the one branch in
  `mkdirItem`. Without C, a 409 only where the COPY that follows can add:
  a name not in the library, a suffixed name and a sub that is no folder of
  I are a 403 (not the 409 that would make rclone create C and then fail,
  leaving an empty collection). One case still leaves it: a bare name two
  library rows share gets the 409, because a COPY from another collection
  can add it; a COPY from `all/` then fails as ambiguous and C stays, empty.
- **MOVE into a collection adds and leaves the source** (owner's decision of
  2026-12-12). It is not what RFC 4918 says a MOVE does; it is there so that a
  drag in Cyberduck and `rclone move` add without a byte moved. A client that
  trusts the RFC hides the item from `all/` until it lists `all/` again:
  `rclone mount` keeps it out of its directory cache until the cache expires
  (`--dir-cache-time`).
- **PUT is refused before its body is read** and counted
  (`webui_collection_ops_total{surface="webdav",op="put_denied"}`): a client
  that copies by GET and PUT (`cp -r` on `rclone mount`) reads every file
  through the streaming chain first and adds nothing. If the counter shows it,
  MKCOL of an item can go to 403 (variant Q) in one branch: the GETs stop, and
  `rclone copy` breaks.
- The metric counts `create`, `rename`, `delete`, `add`, `remove` (a MOVE
  between collections is one `remove`, and one `add` when the item was not in
  the destination yet) and `put_denied`, surface `webdav` (docs/metrics.md).

### Clients

Tried with rclone 1.75.1 (`handlers/webdav/rclone_test.go`, vendors `other`
and `owncloud`, run with `WEBDAV_RCLONE=1`); Cyberduck, Finder, Windows
Explorer, RaiDrive, Mountain Duck and `rclone mount` not tried: what is said
of them below is what they are documented to send.

- **rclone.** The remote:
  `rclone config create webtor webdav url=https://webtor.io/s/<code>/webdav/ vendor=other`
  (`vendor=owncloud` works as well). The URL is the password and now sits
  in `rclone.conf` in plain text.
  Make a collection: `rclone mkdir webtor:collections/Kids`.
  Put an item in: `rclone copy "webtor:all/X" "webtor:collections/Kids/X"`
  (MKCOL 405, then one COPY per file: the first 201, the others 204; no GET,
  no byte moved; into a collection that is not there, rclone makes it).
  Again: nothing to transfer. This is the way to add: it can be run again.
  When the collection holds another item of X's name, X goes in as
  `X [last 8 hex]` (the 400 says so): copy into that folder.
  `rclone move` adds as well (one MOVE; `all/X` stays), and moves an item
  between collections: `rclone move "webtor:collections/Kids/X" "webtor:collections/Other/X"`.
  But **`rclone move` fails when X is in the destination already** (run
  again, or added before): rclone sees the folder, sends no MOVE, tries to
  delete the source's files one by one and gets 403 for each ("Couldn't
  delete"; its stats count them as deleted). Nothing changes; to take X out
  of the source, `rclone purge` it there.
  Rename: `rclone moveto webtor:collections/Kids webtor:collections/Family`.
  **Not a rename of the case or the normalisation only** (`Kids` to
  `kids`): names are compared without them, so rclone sees the destination
  there, sends no MOVE and fails the same way. Rename on the site, or twice
  through another name.
  Take an item out: `rclone purge "webtor:collections/Kids/X"`. Delete a
  collection: `rclone rmdir` (empty only, rclone checks) or `rclone purge`
  (the items stay in the library). `rclone delete` of files in a collection
  is refused: an item leaves whole.
- **Cyberduck.** New Folder in `collections/` makes a collection, Rename
  renames it, Delete deletes it (the items stay in the library). Copy/Paste
  or Duplicate of an item's folder from `all/` into a collection is one COPY;
  a drag is a MOVE, which adds as well. Delete of an item's folder takes it
  out. A New Folder inside a collection is refused (403) unless it has the
  name of an item of the library (405, see MKCOL above); either way it makes
  nothing.
- **Drives mounted by a client** (RaiDrive, Mountain Duck, `rclone mount`,
  Explorer): a copy into a collection there may read every file and then
  upload it, which is refused (PUT above): it adds nothing. The instructions
  page sends users to `rclone copy` or Cyberduck to add.
- **Finder** mounts the volume read-only (`DAV: 1, 3`, no locking): it shows
  the collections and changes none.
- **Media scanners.** Point a player's library scan at `movies/` and
  `series/` only: `all/` and `collections/` hold the same items again, and
  every item would be found twice.
