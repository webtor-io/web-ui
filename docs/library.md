# Library sections

The library page splits one list of rows (`library`, one per user and
resource) two ways. Design: product research "library-collections-2026-12-12",
§3 and §6 (owner decisions of 2026-12-12).

## Two groups, one row each way

| Group | Section | Rows | `models` |
|---|---|---|---|
| Source | All | every row | `LibraryAll` |
| | Torrents | not an upload, not a link | `LibraryTorrents` |
| | My files | uploads (`9c5db5752b7c…`) | `LibraryUploads` |
| | Links | links (`a71016d62482…`), clips included | `LibraryLinks` |
| Media | Movies | `NOT isClip AND hasMovie`, a card per `movie` row | `GetLibraryMovieListFiltered` |
| | Series | `NOT isClip AND NOT hasMovie AND hasSeries`, a card per `series` row | `GetLibrarySeriesListFiltered` |
| | Clips | `isClip` | `LibraryClips` |
| | Other | `NOT isClip AND NOT hasMovie AND NOT hasSeries` | `LibraryOther` |

- **Predicates** (`models/library.go`): `isClip(a)` is `EXISTS` a
  `torrent_resource` row of `a.resource_id` with `link_kind = 'clip'`;
  `hasMovie(a)` and `hasSeries(a)` are `EXISTS` a `movie` / `series` row.
  `EXISTS` is never NULL, so `NOT` of it is safe. A comparison on `link_kind`
  is not: `link_kind <> 'clip'` is NULL for every torrent and would drop it.
- **Media is an exact partition**, priority clip > movie > series > other:
  with c, m, s the three predicates exactly one of c, ¬c∧m, ¬c∧¬m∧s, ¬c∧¬m∧¬s
  holds. Other is the complement: a torrent never enriched or still
  processing, an error, no media, music, books, a gone upload, a link whose
  kind is not stored. Accepted exception: a pack of N movies is N cards.
- **The guards hold it while enrichment is mid-way.** A clip keeps a stale
  movie row when its kind lookup fails before the delete
  (`services/enrich/enrich.go`, the clip branch); movie and series rows are
  replaced in two transactions. So the movie lists carry `NOT isClip` and the
  series lists `NOT isClip AND NOT hasMovie` (`moviesGuard`, `seriesGuard`) —
  in the page's card lists, which Stremio shares, and in
  `GetLibraryMovieTorrentList` / `GetLibrarySeriesTorrentList`, which the
  JSON API `type=movies|series` and WebDAV/S3 `movies/`, `series/` read. In a
  steady state they change nothing there; only the transient duplicates go.
- **Counts** (`GetLibraryCounts`): one query, a CTE with `clip`, `mc` (movie
  rows) and `sc` (series rows) per row, then the eight counts of
  `LibraryCounts` by `FILTER`. Movies and Series count cards, as their grids
  show them: `sum(mc) FILTER (WHERE NOT clip)`, `sum(sc) FILTER (WHERE NOT clip
  AND mc = 0)`.
- **Cost.** Three index probes per row (`torrent_resource` PK,
  `idx_movie_resource_id`, `idx_series_resource_id`), no pagination, inside
  the page's 10 s context.
- `TestLibraryMediaPartition` (`models/library_media_test.go`) pins the
  partition on nine rows, the agreement of the API/WebDAV lists with the tabs
  and of the counts with the lists.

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
  `unknown` and `failed`. Until a row is filled it sits in Other, not Clips.
- **Migration 80 waits 3 s at most** for its lock (`SET LOCAL lock_timeout`
  in a `.tx.` file: go-pg/migrations runs it in the transaction of the version
  bump). Under a long reader of `torrent_resource` the migration fails, the
  version stays 79 and `serve` exits with the error (it migrates first); the
  pod's restart retries. If it keeps failing, deploy at a quiet hour (22–03
  UTC). `TestLinkColumnsGiveUpOnALock` holds it.
