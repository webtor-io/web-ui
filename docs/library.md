# Library sections

The library page splits one list of rows (`library`, one per user and
resource) two ways. Design: product research "library-collections-2026-12-12",
§3 and §6 (owner decisions of 2026-12-12).

## A link's kind and host

`torrent_resource.link_kind` and `link_host` (migration 80, nullable, no
default) are rest-api's `link.kind` (`direct`, `clip`) and `link.host` of a
link; NULL for a torrent and an upload. The host is never an address
(docs/links.md, "What web-ui never sees").

- **Written when a link is added.** `api.LibraryTorrent` reads a link with
  `GetResourceWithLink` (uncached: the cached `GetResource` drops `link`), and
  `models.AddLinkToLibrary(…, kind, host)` stores them. A row that has a kind
  keeps it; a row without one (added before migration 80) gets it from the
  next add by any user (`ON CONFLICT … DO UPDATE … WHERE link_kind IS NULL`)
  — but not from the JSON API's add by a user who has the row already:
  `POST /library` answers 200 before any write.
- **`TorrentResource.IsClip()` and `ShownName()`** read the column.
  `models.ShownName(name, clip)` is the one implementation of the shown name
  (a clip's without the file's extension); the resource page's header uses it
  too.
- **Backfill** for older rows, run by hand once after the deploy, in a web-ui
  pod (`kubectl exec`, not a Job):

  ```
  ./server enrich link-kinds --dry-run   # asks rest-api, writes nothing
  ./server enrich link-kinds
  ```

  One pass over the list taken up front: the links some library holds whose
  `link_kind` is NULL, ordered by ID (`models.GetLinkIDsWithoutKind`). Each is
  asked with web-ui's internal claims; a 404 or a link without a kind stays
  NULL, a failed lookup is logged and skipped. A second run asks only what is
  still NULL. The last line, `link-kinds: done`, gives `total`, `filled`,
  `unknown` and `failed`.
- **Migration 80 waits 3 s at most** for its lock (`SET LOCAL lock_timeout`
  in a `.tx.` file: go-pg/migrations runs it in the transaction of the version
  bump). Under a long reader of `torrent_resource` the migration fails, the
  version stays 79 and `serve` exits with the error (it migrates first); the
  pod's restart retries. If it keeps failing, deploy at a quiet hour (22–03
  UTC). `TestLinkColumnsGiveUpOnALock` holds it.
