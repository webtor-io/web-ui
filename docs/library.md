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
  JSON API `type=movies|series` and WebDAV/S3 `movies/`, `series/` read.
  Otherwise they change nothing there but one case: a clip enriched before
  2026-12-07 (e9f49450, before which a clip went through the mapper) keeps
  the movie or series row it was matched to until it is enriched again (an
  add or a load of it once its `media_info` is a day old). Once `enrich link-kinds`
  stores its kind it leaves Movies and Series — on the site, in Stremio, in
  the API and in WebDAV/S3 — for Clips. That is clip > movie, and visible.
  How many, after the backfill:

  ```sql
  SELECT count(*) FROM library l JOIN torrent_resource t USING (resource_id)
  WHERE t.link_kind = 'clip' AND (EXISTS (SELECT 1 FROM movie m WHERE m.resource_id = l.resource_id)
     OR EXISTS (SELECT 1 FROM series s WHERE s.resource_id = l.resource_id));
  ```
- **Counts** (`GetLibraryCounts`): one query, a CTE with `clip`, `mc` (movie
  rows) and `sc` (series rows) per row, then the eight counts of
  `LibraryCounts` by `FILTER`. Movies and Series count cards, as their grids
  show them: `sum(mc) FILTER (WHERE NOT clip)`, `sum(sc) FILTER (WHERE NOT clip
  AND mc = 0)`.
- **Cost.** Three index probes per row (`torrent_resource` PK,
  `idx_movie_resource_id`, `idx_series_resource_id`), no pagination, inside
  the page's 10 s context. The page's row lists add `hasPicture`: three
  more index probes for a row without a picture (`idx_movie_resource_id`,
  `idx_series_resource_id`, `thumbnail_resource_id_idx`), one metadata-PK
  probe for each movie or series row the resource has, the `media_info` PK
  only with a thumbnail, so six for a row matched to a movie and a series
  without posters and with a thumbnail; OR stops at the first picture
  (1,450 probes for the 500 rows below). Each `EXISTS` is fenced with `OFFSET 0`:
  without it Postgres turned them into hashes of the whole `movie`,
  `series`, `thumbnail` and `media_info` tables, built on every query.
  Measured on a pgtest database (2026-12-12; 50k resources, 15k movies,
  5k series, 10k thumbnails, 50k other users' rows; one user with 500
  rows, 30% movie, 10% series, 20% thumbnail; `EXPLAIN (ANALYZE, TIMING
  OFF)`, median of 31, Docker on a Mac): All 27 ms without the column,
  123 ms unfenced, 40 ms fenced (1,450 probes, 694 → 4,294 buffers);
  Other (300 rows) 50 → 58 ms.
- `TestLibraryMediaPartition` (`models/library_media_test.go`) pins the
  partition on eleven rows, all eight combinations of clip, movie and series
  rows among them, the agreement of the API/WebDAV lists with the tabs
  and of the counts with the lists.

## The page

`/lib/<section>` (`handlers/library/index.go`), sections in
`handlers/library/shared/section.go`. URLs are flat: `/lib/` is All (it was
Torrents until 2026-12; All is a superset, so every old link to `/lib/` still
shows what it showed), `/lib/torrents`, `/lib/uploads`, `/lib/links`,
`/lib/movies`, `/lib/series`, `/lib/clips`, `/lib/other`. An unknown
`/lib/<x>` still answers 200 with an empty page.

- **Menu in two rows** (`templates/partials/library/menu.html`,
  `helpers.MakeMenu`). Row 1, `library/groups`: a segmented control
  (`<nav class="join">`) with a segment per group ("Source", "Media",
  "Collections"; `library.group.*`), no counts, above the sticky bar and not sticky itself;
  a group leads to its first tab with rows (`IndexData.Count`), or to its
  first tab while none has any: Source to All, Media to Movies, or to
  Series, Clips or Other when Movies is empty. It is neutral and a size up
  from the tabs (`btn`, 40px): the open group is filled (`bg-w-card`), not
  purple, so purple marks only the open tab. Full width on a phone, segments
  `flex-1 whitespace-nowrap` (the three groups fit 360px in all 12 locales,
  measured 2026-12-13 with the shipped labels: no segment's text overflows;
  the widest are tr "Koleksiyonlar", 125px of 336, and de "Sammlungen",
  123px); content width from `sm`. Row 2,
  `library/menu`, inside the sticky bar: the tabs of the open tab's group (`btn-sm` pills), each with its count
  (`text-xs tabular-nums`), the open one `aria-current="page"`. **The group is derived from the section**: each
  section is in one group of `baseMenu`, and `MakeMenu` marks the group whose
  item it marks. `MakeMenu` clones the groups and their items before marking:
  the menu is shared by every request, and marking in place showed one
  request's tab in another's (the same bug as `MakeSort`'s;
  `TestMakeMenuDoesNotShareActive`).
- **Tabs on a phone: one line that scrolls** (owner, 2026-12-12; it
  replaces the wrap-on-phone of the header spec's §1.3). Below `sm` the tab
  row is a rail: `flex` with no wrap, `max-sm:overflow-x-auto
  max-sm:scrollbar-none`, from `sm` `sm:flex-wrap` as before. Why: with
  two-digit counts the Source row is 349–411px against the 336px of a 360
  screen in every locale but zh (en 349, it 356, fr 385, de 393, pl 397,
  pt 402, cs 404, es 405, nl 406, ru 409, tr 411), a tab wrapped alone onto
  a second line and the pinned strip grew from 57px to 95. With one-digit
  counts it overflows in 9 of the 12 (not en, it, zh). Only the tab row is
  a rail: the controls row still wraps, so no filter hides past an edge.
  - Full-bleed: the strip around the rail has no padding, the rail has the
    page's 12px as its own (`max-sm:p-3`), all round. The tabs scroll to the
    screen's edge and the first one rests on the page's 12px line;
    `overflow-x` also clips vertically, at the padding box, and the pill
    borders and the focus ring (4px out) fit in the 12px. The strip stays
    12 + 32 + 12 + 1px hairline = 57px in all 12 locales (measured in
    Chrome at 360, All and Movies, also with two-digit counts, and All in
    select mode).
  - An edge fades only where tabs are hidden past it (`rail-fade`,
    `assets/src/styles/style.css`): scroll-driven animations on the rail's
    own scroll set each edge's mask to the pixels hidden past it, up to
    24px (`animation-range`: the left over the first 24px of the scroll,
    the right over the last 24px). A row that overflows by 2px (ru Media
    at 390) fades 2px, its padding, not 24px over a pill on screen. A row
    that fits (Source in en, it and zh with one-digit counts, in zh also
    with two-digit ones) has no scroll range, an inactive timeline and no
    fade. Only where scroll timelines exist (`@supports`; Chrome, Safari
    26): elsewhere no fade, and the cut pill at the edge is the sign there
    is more. Longhands, no `animation` shorthand: the build expands it with
    `animation-duration: 0s`, which jumps both fades to their end (Chrome:
    24px on the left at rest); left out, the duration is `auto`.
  - `assets/src/js/app/library_tabs.js` (view root: the rail) scrolls it on
    load, on each render of main and when the rail's size changes (a
    `ResizeObserver`: a phone turned from landscape, where the row wraps,
    to portrait) just far enough to show the open tab
    whole, clear of the fade (the rail's `scroll-px-6`, 24px), by
    `scrollLeft`: no `scrollIntoView`, which also scrolls the page, and no
    animation. It does the same for a tab that takes the keyboard's focus
    (`:focus-visible` only: Chrome does not scroll a partly visible tab, and
    its ring was cut at the edge; a tap's focus is left alone, so the rail
    does not move under the finger before the click).
  - Without JS the rail still scrolls by swipe, from its start, and an open
    tab past the right edge stays partly hidden until swiped to: accepted by
    the owner. Pills need no `shrink-0`: DaisyUI's `.btn` is
    `flex-shrink: 0`.
- **An empty library has no menu** (`Counts.All == 0`): neither row
  renders, only the h1 and the empty card. Every tab would say 0, and the
  card says what to do; one row brings both rows back.
- **What sticks.** From `sm` the whole bar (tabs left, filters, sort and
  "Select" right; `justify-between`, so wrapped controls start at the left
  edge) sticks under the navbar, and from 948px it stops at the 900px
  column. On a phone the bar is `max-sm:contents`: only the tab row sticks,
  as its own 57px strip (72 + 57 = 129px pinned; the row is a rail and does
  not wrap, see above), and the controls scroll with the page; in select mode
  the tabs let go and the controls row, the selection's buttons by then,
  sticks instead, with no hairline (Vault's toolbar). Those buttons are
  outlined on a phone only: from `sm` they share the bar with the tabs, and
  outlined they read as more tabs. The quota line of My files sits over
  the list, not in the bar. Without JS a `<noscript>` "Apply" button
  submits the filter form (`library.applyFilters`).
- **Which tabs show.** All, Torrents, Movies and Series always. My files
  while uploads are on or it has rows (`docs/uploads.md`). Links, Clips and
  Other (`MenuItem.HideEmpty`) while they have rows or are the open tab.
- **Counts:** `IndexData.Counts` is `GetLibraryCounts`, `IndexData.Count(section)`
  the tab's number (cards for Movies and Series).
- **Each tab:**

  | Tab | Sorts | Filters | List | "Remove selected" asks |
  |---|---|---|---|---|
  | All, Torrents, Other | added, name | — | `torrent_list` | `library.bulkRemoveConfirm` |
  | My files | added, updated, name | — | `torrent_list` | `library.uploads.deleteConfirm` (and deletes) |
  | Links | added, name | — | `torrent_list` | `library.links.removeConfirm` |
  | Clips | added, name | — | `clip_list` (cards) | `library.links.removeConfirm` |
  | Movies, Series | added, year, rating, name | watched, genre | `video_list` | `library.bulkRemoveConfirm` |

  An upload in All's or Other's selection is kept, as on any tab but My
  files (`library.uploadKept`). Gone uploads (`annotateGone`) are marked in
  every row list, so in All and Other too.
- **Empty states** (`IndexData.EmptyKey`), in Vault's card
  (`bg-base-200/50 rounded-xl p-10`, a title in `text-base font-semibold`):
  My files, Links and Clips have their own title (`library.uploads.empty`,
  `library.links.empty`, `library.clips.empty`), in an empty library too.
  In a library that has rows, Movies and Series say nothing is recognized
  yet (`library.media.empty` + `library.media.emptyHint`), not "No torrents
  yet", and Other that everything is a movie, a series or a clip
  (`library.other.empty` + `library.other.emptyHint`).
  `library.noTorrents` with the "Open a torrent" and Stremio buttons
  (`docs/onboarding_empty_states.md`): Torrents always; All, Movies, Series
  and Other of an empty library.
- **Clips and Other say they are not in Stremio** (`library.notInStremio`,
  over the list): the addon's catalogs are Movies and Series, and an absence
  is explained, not hidden.
- **Rows** (`templates/partials/library/torrent_list.html`). Every row of
  every tab has one 40px slot with the row's `kind_icon`
  (`Library.IconKind`, by the sections' own tests: a clip's video camera,
  the resource page's type chip's, a link's chain, an upload, else a torrent's magnet), so every name starts at the
  same x; in select mode the box sits centred on the slot and the chevron
  goes. The resource's picture covers the slot in every row list, of any
  kind, where one exists (owner, 2026-12-12): exactly what
  `/lib/poster/<id>/96.jpg` serves (`poster_resolver.Resolve`: a matched
  movie's poster, else a series', else the resource's thumbnail — a cover
  file, an ffmpeg frame, a clip's post picture — while `media_info` still
  has it). The server knows which rows have one and emits the `<img>` only
  for them, so no row asks for a picture that answers 404: a miss costs a
  rest-api lookup and up to four queries, the resolver keeps it 30 s per
  pod, and the 404 is cached an hour (edge and browser) only for a public
  resource rest-api knows, no-store otherwise. `GetLibraryRows` (the page's lists; the
  API, WebDAV and the export keep `GetLibraryTorrentsList` without it) adds
  `hasPicture` as the column `has_picture`, read into `Library.HasPicture`
  (`pg:"-"`: scanned, never written), next to the model's own columns
  (`?TableColumns`, not `library.*`: go-pg fails on a column the struct
  lacks, and stage migrates the prod database before prod runs the code
  that knows it). A gone upload gets no image (its
  route has nothing to serve). Not mirrored, so `onerror` still removes an
  image and leaves the `kind_icon` under it: one movie row of a pack
  (Resolve reads an arbitrary one), a poster URL that answers 404, a
  thumbnail whose S3 object is gone, a resource rest-api does not know, a
  private resource (an upload, a private torrent) rest-api refuses this
  viewer (a no-store 404, and a refusal is not cached: a rest-api call per
  view), a thumbnail on an instance without the thumbnail service (no bucket). A
  private resource's picture that is served is no-store too, and an
  upload's right is asked of rest-api uncached: each view of a row with an
  upload's cover costs one rest-api call. The image is `object-top`: a 2:3
  poster keeps its top square (on 25 real posters the centre square cut
  the title through at an edge on 11, the top square on 1); a frame or a
  square cover crops as before.
  `posterURL <id> 96 .IsAdult` (the list joins `resource_metadata.is_adult`:
  an adult picture comes blurred, unblurred through `/raw/` to a user who
  opted in). A blurred picture carries the cards' 18+ (`showAdultBadge`),
  scaled to the slot: 10 px on a dark chip (`bg-black/55`; white alone
  read as nothing on a bright blur), and no button (the wrapper's
  `pointer-events-none` covers the label, so a tap on it opens the row).
  It is `.w-adult-badge` with the row's id all the same, so a reveal made
  on a card (`lib/adultReveal.js`) unblurs the row too. A clip's name without the file's
  extension (`TorrentResource.ShownName`). Names wrap at the dots and
  underscores of a release name (`softBreak`, a `<wbr>` after each), and
  only a part wider than the row is cut (`break-words`), inside their
  two-line clamp; the whole name is in `title`. **The row's source** ends
  its meta line, since a picture may cover the icon: a clip's and a direct
  link's host (never the address), a torrent's `library.source.torrent`
  ("torrent"), an upload's `library.source.upload` ("my files", the tab's
  name, as the resource page's badge pairs `resource.torrent` with
  `resource.upload`); a link whose host is not known yet, nothing. The
  word goes in its own tab (Torrents, My files), where every row would say
  it (owner, 2026-12-13); a host stays in Links, where it differs row to
  row (and on the Clips tab's cards, below). On a
  phone the source takes a line of its own, without the dot
  (`max-sm:block`, `max-sm:hidden` on the " · "); from `sm` it follows the
  time. The file count only above one, since
  a link is always one; `library.files` is a plural message (`tn`): "2 файла",
  "5 файлов", "21 файл".
  A row whose `torrent_resource` is
  missing (`library` has no foreign key to it, go-pg leaves `Torrent` nil)
  shows the library's own name and no meta line, instead of failing the
  page.
- **Clip cards** (owner, 2026-12-13: clips as cards, like the movies;
  `templates/partials/library/clip_list.html`). The Clips tab only: All,
  Links and a collection mix kinds and keep rows, a clip among them a row
  like any other; the API, WebDAV, S3 and Stremio do not change. The
  movie cards' frame and grid (`.w-card-frame`, `aspect-[2/3]`,
  `grid-cols-2 sm:grid-cols-3 md:grid-cols-4 gap-4`, `isolate` as in
  `video_list`), so the tab looks like Movies.
  - **The picture is contained, not cropped.** It is what
    `/lib/poster/<id>/240.jpg` serves (the post picture while `media_info`
    has it; 240, the movie cards' width, so one size in the cache), and only
    where `HasPicture`, as in the rows. A clip's comes in any aspect, a
    9:16 short video as often as a 16:9 one: a 2:3 crop keeps a 16:9
    picture's middle third. Under it a blurred, scaled-up copy of itself
    fills the frame (`object-cover scale-150 blur-lg brightness-50
    saturate-150`, `aria-hidden`, `alt=""`), so the frame reads as the
    picture's and not as black bars. A blur fades to transparent at its own
    edge; at 150% that edge lies outside the frame. Dimmed so the picture
    stands out from its fill (in the screenshots of 2026-12-13, 75% and
    saturated competed with it, 50% alone read brown).
  - **One URL, one request.** Both images have the same `src`; measured in
    headless Chrome (2026-12-13): one server hit per URL under the route's
    `public, max-age=86400` and under `private, no-store`, also for a 404,
    and one `/raw/` hit after a reveal. Measured above the fold only.
  - **One layer.** Both images and the 18+ sit in one element: `onerror`
    on the contained image removes it, so a picture that fails leaves the
    movie card's placeholder (the gradient with the name), not a backdrop
    with nothing on it, and no 18+ over nothing. `lib/adultReveal.js`
    swaps every poster image beside the 18+ (it swapped the first one), so
    a reveal unblurs the backdrop too.
  - **Placeholder name** breaks inside a word (`break-words`, which the
    movie card's lacks): a clip's name, a file name or run-on hashtags,
    may have no space, and `line-clamp-3` alone cut it mid-glyph at the
    frame's edge. Its `p-3` sits on the gradient, not on the clamped name:
    `overflow: hidden` clips at the padding box, so a padded clamp showed
    the top of a 4th line under the ellipsis (screenshots of 2026-12-13).
  - **Body:** the shown name (`ShownName`, without the file's extension)
    in `.w-card-title`, two lines (`line-clamp-2!`: `.w-card-title`'s one
    line is unlayered CSS, which a plain utility does not override), the
    whole name in `title`; then the host left (truncated; nothing when not
    known yet) and the added time right (`timeAgoLang`, as the rows), where
    a movie card has its year and rating. Where both do not fit, the time
    wraps under the host (`flex-wrap`): on one line a 360 phone's card cut
    the host to four letters.
  - **Overlays:** the movie card's 18+ (large, a button: a click reveals
    the picture), over a blurred picture only; the Vault mark in the bottom
    right corner; in select mode the box top left, value the resource ID
    ("Remove selected" asks `library.links.removeConfirm`, as before). No
    watched or rating badge and no genres: they need a movie's or a series'
    video ID, and a clip has none. The card opens the resource page, as a
    row does.
  - Not checked: real post pictures (the screenshots' stand-ins are
    generated gradients and boxes at 1080×1920, 1920×1080 and 1080×1080,
    resized to 240 as the route does); hover.
- **The Vault mark** (owner, 2026-12-13): a row or a card whose resource
  the user pledged says so, in the state the Vault page's status column
  gives the pledge (`vault.Pledge.State`, mirroring
  `views/vault/index.html`): not funded "Expiring" (pink), funded on a
  resource still loading "Loading" (cyan; the page's live "Checking
  activity…" drawn still), any other funded pledge "Saved" (purple). The
  nav's Vault icon at 16px, stroke 2 (`partials/library/vault_mark.html`);
  Expiring the Vault page's clock instead (owner, 2026-12-13), so it
  differs by shape and not by colour alone (Loading and Expiring read
  alike to a colour-blind eye),
  "Vault: <state>" in `title` and in an `sr-only` span, so a screen reader
  hears it in the link's name; the state's words are the Vault page's own
  keys (`vault.pledges.saved`, `vault.dashboard.loading`,
  `vault.pledges.expiring`). Not a control: the row or the card opens the
  resource, whose page has the Vault button.
  - Row: before the chevron; a gone upload's at the row's end, where the
    chevron would be.
  - Card (a movie's, a series', a clip's): the poster's bottom right
    corner (the watched and rating badges hold the top ones), on a dark round (`bg-black/70`, `size-7`), over the
    18+ layer, under the select-mode label.
  - Data: `IndexData.Vault`, the user's pledges by resource
    (`vault.GetUserPledgeStates`, one query on `vault.pledge` by
    `user_id` with its `vault.resource`); `IndexData.VaultState` for the
    templates. Only where Vault is configured (`web.Context.Vault`, the
    nav link's and the routes' gate): elsewhere nil and no query. A failed
    query logs a warning and the page shows no marks.
- Tests: `handlers/library/sections_test.go` (default section, group from
  section, hidden tabs, rows, empty states), `helpers/menu_test.go`,
  `TestUploadsGoneRows` (gone marks in My files, All and Other),
  `handlers/library/vault_mark_test.go` (`TestLibraryVaultMark`: state,
  tone and words per row and card, en and ru, none without Vault;
  `TestLibraryVaultStates`: the user's pledges only, no query without
  Vault), `models/vault/pledge_test.go` (`TestPledgeState`),
  `handlers/library/rows_test.go` (`TestLibraryRowPictures`: an image only
  with a picture, the icon under every one; `TestLibraryRowSource`: the
  source per kind and tab, en and ru; `TestLibraryRowAdultLabel`: the 18+
  only over a blurred picture), `handlers/library/clip_cards_test.go`
  (`TestLibraryClipCards`: cards in Clips and rows in Links and All,
  pictures only with one, one URL for both images, the layer's `onerror`,
  the 18+ and `/raw/`, the Vault mark, select box, name, host and time, no
  watched or rating badge), `assets/src/js/lib/adultReveal.test.js`
  (a card's reveal unblurs the row; a clip card's, its backdrop too),
  `models/library_picture_test.go`
  (`TestLibraryHasPicture`: every branch of `hasPicture` and each of its
  conditions, in every kind of list; adding and renaming a row still work;
  a column the model lacks does not break the lists).

## A link's kind and host

`torrent_resource.link_kind` and `link_host` (migration 80, nullable, no
default) are rest-api's `link.kind` (`direct`, `clip`) and `link.host` of a
link; NULL for a torrent and an upload. The host is never an address
(docs/links.md, "What web-ui never sees").

- **Written when a link is added.** `api.LibraryTorrent` reads a link with
  `GetResourceWithLink` (uncached: the cached `GetResource` drops `link`), and
  `models.AddLinkToLibrary(…, kind, host)` stores them. A row that has a kind
  keeps it; a row without one (added before migration 80) gets it from the
  next add by any user that brings a kind (`ON CONFLICT … DO UPDATE … WHERE
  link_kind IS NULL AND EXCLUDED.link_kind IS NOT NULL`: an add without a
  kind writes nothing, so never a host without a kind) — but not from the
  JSON API's add by a user who has the row already: `POST /library` answers
  200 before any write.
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
  `unknown` and `failed`. Until a row is filled it is not in Clips: a clip
  sits in Other, or in Movies or Series while it keeps an old row (above).
- **Migration 80 waits 3 s at most** for its lock (`SET LOCAL lock_timeout`
  in a `.tx.` file: go-pg/migrations runs it in the transaction of the version
  bump). Under a long reader of `torrent_resource` the migration fails, the
  version stays 79 and `serve` exits with the error (it migrates first); the
  pod's restart retries. If it keeps failing, deploy at a quiet hour (22–03
  UTC). `TestLinkColumnsGiveUpOnALock` holds it.

## Collections

A collection (migration 81, `models/collection.go`) is a user's private,
flat set of library rows; a row may be in any number of them, and an item
is a whole row: a torrent, an upload or a link, never one file of it
(design library-collections-2026-12-12 §4, owner decisions of 2026-12-12).
Free on the site for every signed-in user, 100 collections at most. No
sharing of any kind: no link to a collection, no public page; someone
else's collection is a 404 like one that does not exist. Built in Phase 2:
the data, the site, the export and the metric; in Phase 3 WebDAV's
`collections/` (docs/webdav.md, "Collections"). S3's bucket (Phase 4) and the
JSON API (Phase 5) are not, and no route of theirs knows collections yet: S3
mounts WebDAV's tree, but without `collections/` (`libfs.New`).

### The data

- **Tables.** `collection` (`collection_id`, `user_id`, `name`, `name_key`,
  `created_at`; unique `(user_id, name_key)`) and `collection_item`
  (`collection_id`, `user_id`, `resource_id`, `created_at`; key
  `(collection_id, resource_id)`). An item points at its collection by
  `(collection_id, user_id)` and at its library row by `(user_id,
  resource_id)`, so it never crosses users, and both cascade: a row leaving
  the library by any path (remove, purge on a ban or the stoplist, the
  account) leaves every collection, and a deleted collection takes only its
  items. Nothing done to a collection touches `library`, `upload_reserve`
  or any bytes. Migration 81 waits 3 s at most for its locks (its foreign
  keys wait for writers of `library` and `"user"`, not readers), as 80
  does; `TestCollectionsGiveUpOnALock` holds it.
- **Names** (`models.CollectionName`, the one validator for every
  surface): 1–64 runes after NFC; no `/`, `\` or control character, no
  leading dot (so no `.` or `..`), no trailing dot or space. It does not
  trim: the site and the API trim, WebDAV and S3 refuse. The stored name is
  the NFC form; `name_key` is it lowercased in Go, not by SQL `lower()`,
  whose result depends on the database's locale, so `kids` and `Kids` (and
  NFD and NFC) are one collection. Each refusal is its own error
  (`ErrCollectionNameEmpty`, `…Long`, `…Char`, `…Edge`) for the page to
  give the reason.
- **Calls.** `ListCollections` (by key, with `ItemsCount`),
  `GetCollection` (nil for an unknown id and for someone else's alike),
  `CreateCollection` (an existing key returns that collection, `created`
  false; a new one past `CollectionLimit` = 100 is `ErrCollectionLimit`; two
  creates racing at 99 can make 101), `RenameCollection` (a new case of
  the same name renames and keeps the items; another collection's key is
  `ErrCollectionNameTaken`), `DeleteCollection`, `AddCollectionItems`
  (only IDs that are rows of the user's library, into the user's own
  collection; says how many were new), `RemoveCollectionItems`,
  `CollectionsOf` (the ticks of the resource page's menu), `GetCollectionRows`
  (`GetLibraryRows` of one collection, `HasPicture` included; "added" is
  when the row was put in the collection), `GetCollectionItems` (the same
  with `AddedAt` and without pictures, for WebDAV), `MoveCollectionItem`
  (out of one collection and into another in one transaction, WebDAV's
  MOVE) and `ListAllCollectionItems` (every item of the user, for the
  export). `AddCollectionItems` and `RemoveCollectionItems` take a `*pg.DB`
  or a `*pg.Tx`.
- Tests: `models/collection_test.go` (`TestCollectionName`: every rule;
  `TestCollections`: create and its limit, rename keeps items, rows and
  sorts, another user's collection never reachable and its items never
  listed, removal and purge clear items, deletes keep the library and the
  upload's reserve), `migrations/up_test.go`
  (`TestCollectionsGiveUpOnALock`).

### Lifecycle

No code of its own (design §4.4): the foreign keys do it, and what holds
today is this.

| Event | Collections | By |
|---|---|---|
| A row leaves the library: "Remove" on the site, the JSON API, WebDAV/S3 `torrents/` | its items go | `collection_item_library_fk`, every path ends in a `library` DELETE (`RemoveFromLibrary`) |
| A ban, the stoplist, a rightholder's complaint | its items go, without a word, as the library row does | `PurgeResourceByID` |
| One's own upload deleted | its items go, everyone's | `/upload/delete` → `PurgeResourceByID` (`RemoveFromLibrary` only for an upload that is not one's own, or with no reserve held for it) |
| The account deleted | all go: `user → library → collection_item`, `user → collection` | `collection_user_fk` |
| An upload's files gone | the row stays, muted, in the collection too | `annotateGone` (`rowItems`) |
| One's own upload | can be put in, from its resource page (its library button's menu has no removal, but has the collections) or by select mode on any tab that lists it; taking it out of a collection leaves the upload | `RemoveCollectionItems` |
| A new version of a link | the item keeps the old ID, as the library does | — |
| A collection deleted | only its items | `collection_item_collection_fk` |
| Anything done to a collection | never `RemoveFromLibrary`, never `upload_reserve`, never bytes | design test 11 (`TestCollections`), `TestCollectionRemoveKeepsTheLibraryRows`, WebDAV's `TestWebDAVCollections` |

An item needs its library row (the foreign key, and `AddCollectionItems`
joins the user's library), so a collection reaches nothing its owner could
not open from the library: with `USE_DIRECT_LINKS=false` no access widens.

### The site

The third group of the menu, "Collections" (`SectionTypeCollections`,
`/lib/collections`), free for every signed-in user (design §5.1). While the
library is empty both menu rows are hidden, as on every tab, unless the
user has collections: they outlive their rows (a removed row only leaves
them), and the menu is the only way to see, rename or delete them.

- **The list**, `/lib/collections` (`templates/partials/library/collections.html`):
  a form for a new collection, then a row per collection (by key) with its
  item count, opening it; rename and delete sit behind one `⋯` per row, a
  `<details>` menu that opens without JS; with it a click outside and Esc
  close it (`data-demo-menu`, `lib/demoMenu.js`, wired by `app/layout.js`
  for every page): left open, its panel lay over the next rows' `⋯`.
  Delete says first that the items stay in the library. With none: an empty state saying what collections
  are and, where WebDAV is on (`IndexData.WebDAV`, not `--disable-webdav`),
  that WebDAV's `collections/` folder stays empty until a collection is made
  (design §5.1).
- **One collection**, `/lib/collections?c=<id>`: its rows through
  `library/list` and `torrent_list`, as a row tab lists them, sorted by
  "added" (when the row was put in the collection) or by name. Row 2 of the
  menu has two pills at most, "All collections" and the open one (its
  name cut to the pill, whole in `title`), however many collections there
  are. An unknown id, someone else's and a `c` that is no id are one 404:
  `index` looks the id up among the user's own (`ListCollections`, read on
  every tab anyway for `#bulk-collect`'s names), and an id never tells that
  it exists.
- **Select mode** in a collection posts to `/lib/collections/remove` with
  the collection riding along (`<input name="c" form="bulk-remove">`): it
  takes rows out of the collection, never out of the library, and says
  so. On every other tab select mode adds "To collection ▾" next to
  "Remove": a `<details data-demo-menu>` (end-aligned from `sm`) holding
  `#bulk-collect`, a form per collection (its id in a hidden `c`) and a
  form of its own for a "New collection…" field and "Create", each posting
  the same ids (`app/bulk_select.js` fills every `.js-bulk-ids`; no
  question asked, nothing leaves anything; Umami `bulk-collect` with the
  count, taken in the capture phase: `lib/async.js` stops a form's submit
  from bubbling). Not one form with a submit button per collection: Enter
  in the name field clicks a form's first submit button, which filed the
  selection into the first collection and never created the typed one,
  and `lib/async.js` sends no button's value (`new FormData(form)`; the
  submitter argument needs Safari 16.4, the site supports iOS 15). With
  nothing selected its summary is `aria-disabled` and does not open (a
  `<summary>` cannot be disabled); Cancel and the boxes are clicks outside
  it, so `lib/demoMenu.js` closes it.
- **The resource page** (`library/button`, owner's decision 2026-12-13,
  variant A: one button, no field or chips in the header card). Not in the
  library: "Add to library", as before (an anonymous visitor: the sign-in).
  In it: "In library ▾", a `<details class="dropdown" data-demo-menu>`
  whose menu holds a row per collection of the viewer, ticked
  (`aria-pressed`) where the resource is, posting by id (`c`) to
  `/lib/collections/remove` or `/add`; a "New collection…" field and
  "Create" (creates it and puts the resource in; a refused name comes back
  in the field with its reason under it); a line and "Remove from library"
  (pink, `/lib/remove`, no question, as the old button). One's own upload
  (design §4.4) gets the menu without the removal, its button saying "To
  collection": an upload leaves the library only as a whole. The
  collections part is `ExtendedResource.Collect`, set in `prepareGetData`
  for a row of the viewer's library; a failure to read the collections
  costs that part, not the page (the menu then has the removal alone, and
  an upload no button). The server opens the menu (`CollectForm.Open`,
  `collectOpen`): back from its own forms (`from=/lib/collections/…` in the
  redirect, async or not, so a toggle comes back with the menu open), and
  right after "Add to library" (`from=/lib/add`, success) only when the user
  has a collection to tick. A toggle has no toast, "Add" keeps
  "Added to collection". The list scrolls inside the menu (`max-h-60`);
  rows are 44px on a phone, 36px from `sm`. `#library-button` is
  `display: contents`, so the button is an item of the page's row of
  actions; on a phone the action row is `max-sm:relative` and the details
  `max-sm:static`, so the menu (absolute, no top: it stays under the
  button) is the row's full width; from `sm` it is `w-72` under the
  button, start-aligned, and moved left by as much as it would run past
  the header card's content box (the card is `overflow-x-clip`: last in the
  row at 640–710px the panel was cut) or the window: `lib/demoMenu.js`
  measures a menu marked `data-menu-fit` on every `toggle`, which comes for
  a menu swapped in open too, and once when it is wired (`layout.js` is
  async). End-aligned instead, it would run past the card's left edge where
  the button comes first in the row (no Vault). Keyboard: the summary is a
  button (Enter/Space), Esc closes and gives it the focus back. Every press
  swaps `#library-button`, and the focus is put back unless the viewer has
  gone elsewhere meanwhile (`lib/demoMenu.js`): a toggle, to the same
  collection's row in the menu come back (its `id`, `library-c-<id>`);
  Enter in the new name's field, to that field (`library-c-new`), which
  holds a refused name with its reason under it, or is empty for the next
  name after a create (the toast says it was made; the new row is ticked
  above); "Create", to itself (`library-c-create`), next to that field
  and the reason, refused or not; "Add to library", to the summary of the
  menu that replaced it, open or not; and
  "Remove from library", to "Add to library". The last two are not one
  control coming back but one taking another's place: `#library-button`
  carries `data-keep-focus`, which tells `lib/demoMenu.js` to put the focus
  on the first control of what came back when no open menu did.
- **Routes** (all POST, signed in, CSRF as every form): `/lib/collections/new`,
  `/rename`, `/delete` (field `c`, the id), `/add` (by `c`, the id of one
  of the user's collections, or else by `name`, creating the
  collection when no collection has its key; `resource_id` or
  `resource_ids`, capped at `web.MaxBulkIDs`; when none of the ids is a
  row of the library any more -- removed in another tab, by WebDAV, by a
  purge -- it refuses with `error.not_found` and creates nothing, while
  rows already in the collection are a success), `/remove` (`c` and the
  ids). Someone else's collection, an unknown one and a `c` that is no id
  are one answer: 404 on rename and delete; on remove and on add by `c`
  nothing of the user's is in it, so it succeeds changing nothing, with no
  toast (`RemoveCollectionItems` is scoped to the user, `add` reads the
  collection with `GetCollection` first; a name sent along is ignored): a
  404 there blanked `#library-button` (async.js swaps the error page's
  empty fragment), when the row's collection was deleted in another tab.
  Each answers by a redirect to the page the form
  was on (`X-Return-Url`); a refused name or the limit comes back with its
  own reason (`library.collections.err.*`), shown over the list or in
  the resource page's menu, and from "new" and "add" with the name in
  `?name=`, back in the field (up to 256 bytes, what 64 runes can be: a
  longer paste is not worth a redirect header too long for the ingress).
  Only "add" has a toast; the other changes are visible on the page.
- **Without JS** every form here works: the list's, the resource page's
  "Add to library", its menu's rows, its new name and "Remove from
  library". Each carries `_csrf` -- the session's CSRF check
  (`handlers/session`, gin-csrf) reads the token from the body or from
  the `X-CSRF-TOKEN` header, and only `lib/async.js` sends the header: a
  form without the field answered a plain post 400 "CSRF token mismatch"
  (so did "Add to library" and "Remove from library" until 2026-12-13).
  The body's token is read first, and a form posted by script carries its
  own: one swapped in after the session changed holds the newer token,
  `window._CSRF` the page's older one. Where `window._CSRF` is renewed
  (`useWatchHistory.js`, from a 400's `X-CSRF-Token`) the page's `_csrf`
  fields are renewed with it. In a `.join` the field sits between the
  items: a hidden input is still the `:first-child` or `:last-child` that
  daisyUI's corners and margin go by. With no `X-Return-Url` (a plain form
  post sends none) the redirect goes to `/lib/collections`, or, for one
  id, to the resource's page, in the page's language (`returnTo`; `/lib/add`
  and `/lib/remove` too; an id that would make it another host's,
  `/evil.test`, is not followed); any other form, the list's watched
  toggles among them, goes back to the page in the `Referer` when it is
  this host's (`web.ReturnURL`,
  `TestWatchedToggleWithoutJS`), and a browser sending none gets the old
  relative redirect, which no page answers. Select
  mode, and so the select bar's "To collection" menu, needs JS, as on
  every tab. `TestEveryPostFormCarriesTheToken` (`handlers/session`) holds
  every POST form in `templates/` to the field, and lists the few without
  it and why; `TestLibraryButtonFormsWithoutJS` posts each of the
  button's forms through the real middleware as a browser without JS
  would.
- **Metric** `webui_collection_ops_total{surface="site", op}`
  (`services/metrics`, docs/metrics.md): `list` per view of the list or
  of one collection, `create` (also by a new name in "To collection"),
  `rename`, `delete`, `add`, `remove`, counted on success only. All six
  series exist at 0 from the start (`TestCollectionOpsExistAtZeroAndAreBounded`). WebDAV counts as
  `surface="webdav"` (docs/webdav.md, "Collections"), with `put_denied` for a
  PUT it refuses in `collections/`; S3 and the API add their `surface` when
  they come. Design §5.7 wants it for the Stremio trigger
  and for WebDAV's GET+PUT decision, which `webui_http_requests_total`
  cannot tell apart.
- Tests: `handlers/library/collections_test.go` (someone else's
  collection on every route, remove keeps the library, add by name, add by
  id (`TestCollectionAddByID`: someone else's, unknown and no-id `c` change
  nothing and say nothing), add of
  rows gone from the library, the no-JS redirects, the reasons and the
  refused name, the list, the collection page, its pills and the select
  bar's menu, the menu of
  an empty library with collections, the hint quoting both buttons, the
  fixture of `bulkCollect.test.js`), `handlers/resource/collect_test.go`
  (the collections on a library row, one's own upload included, and when
  the menu opens: `TestCollectFormOnlyOnALibraryRow`, `TestCollectOpen`;
  every state of the button and its menu: `TestLibraryButtonTemplate`;
  its forms through the CSRF check without JS:
  `TestLibraryButtonFormsWithoutJS`), `TestAddButtonPrivateNoRecord` and
  `TestRemoveWithoutJSComesBackToTheResource` (the no-JS way back),
  `assets/src/js/lib/demoMenu.test.js` (where the focus goes after each
  press),
  `TestLibraryMenuGroupFromSection`,
  `assets/src/js/lib/bulkCollect.test.js` (the select bar's menu: shut at
  zero, ids, a button per collection, closed from outside),
  `assets/src/js/lib/asyncSubmitter.test.js` (the pressed button's value),
  the layout's menus in
  `assets/src/js/lib/player/layout-declaration.test.js`.

### Export

`/profile/export` has `collections` (`services/data_export`,
docs/data_export.md): every collection, an empty one with `items: []`,
`{id, name, created_at, items: [{resource_id, added_at}]}`, the items in
the order they were put in; the privacy page says so (§1.2, §5). Two reads
(`ListCollections`, `ListAllCollectionItems`); an item of a collection
created between them waits for the next export.
`TestExportCollections` (design test 15: fields, an empty collection,
order, nothing of another user's).
