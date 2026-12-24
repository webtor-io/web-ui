# Adult content classification & blur pipeline

Every torrent landing in web-ui gets a per-resource classification row (`resource_metadata`) that records whether it parses as adult, sport, etc. The flag drives:

- **Server-side Gaussian blur** on the poster endpoint for adult resources
- **18+ overlay-badge** on cards in library, continue-watching, and the resource page
- **Adult footnote** under stream/download buttons (replaces the generic 16+ ageGate for anonymous users, adds on top for logged-in users)
- **Auto-purge** of resources rejected as CSAM (stoplist) or rights-restricted from `media_info` and every downstream table

Two opt-out paths exist for users who don't want the blur:
- **Global preference** (`user_settings.show_adult`) → server emits `/lib/poster/raw/...` URLs directly
- **Per-card click-to-reveal** → JS swaps to the `/raw/` URL in place, persists the resource_id in localStorage

## Tables

### `resource_metadata` (migration 57)

```
resource_id   text     PK, FK→media_info(resource_id) ON DELETE CASCADE
is_adult      boolean  NOT NULL DEFAULT false
is_sport      boolean  NOT NULL DEFAULT false
metadata      jsonb    full ptn.TorrentInfo snapshot (representative item)
created_at    timestamptz
updated_at    timestamptz
```

Partial indexes:
- `resource_metadata_is_adult_idx ... WHERE is_adult = true`
- `resource_metadata_is_sport_idx ... WHERE is_sport = true`

Sport is recorded but NOT blurred — broadcasts are legitimate content people would reasonably share. Stored for future filters.

`metadata` is the full ptn.TorrentInfo (resolution, codec, audio, quality, season/episode) of the largest video item. Stored open-shaped via jsonb so future card displays / library filters can read fields without further migrations.

### `user_settings` (migration 58)

```
user_id      uuid     PK, FK→user(user_id) ON DELETE CASCADE
show_adult   boolean  NOT NULL DEFAULT false
created_at   timestamptz
updated_at   timestamptz
```

Typed columns, not JSONB — the v1 setting set is small and we may want filter-by-flag queries (e.g. "how many users opted in"). Switch to JSONB if we ever start accumulating long-tail boolean flags that nothing queries.

Missing row reads as "everything default" (ShowAdult=false). Models load nil-safely.

## Population

`enrichMediaInfo` stores `newResourceMetadata` after parsing items for media-type detection. The aggregate is "any-true wins":

```
is_adult = OR over all torrentInfos + samples (any ti.Adult)
is_sport = OR over all torrentInfos + samples (any ti.Sport)
metadata = the largest-by-size video item's TorrentInfo (representative)
```

Both `torrentInfos` AND `samples` are scanned — adult releases often ship with a clean main file under a studio-named root folder, and the parser trips on the folder name regardless of which file is "the main feature".

**Non-video sidecar scan.** `is_adult` / `is_sport` also OR in `scanSidecarFlags(items)` — the parser run over every NON-video item's path. Scene releases frequently carry the only marker in a sidecar file (`00 -XXX- 00.nfo`, `art-of-zoo.txt`) while the video file (`01.mp4`) and its parent folder (`__HD____540_2026`) are completely clean. The video-only aggregation above never sees those filenames, so without the sidecar scan such a release classifies as non-adult and (pre-guard) even fuzzy-matched a real film. Both `enrichMediaInfo` and the `--metadata-only` backfill (`EnsureResourceMetadata`) run the scan, so a re-classification pass picks up already-stored resources.

The same two flags decide whether the torrent is searched for metadata at all: `docs/ai_enrichment.md`, "What is searched at all".

**Words that do not count (2026-12-20).** Two places in a mainstream release name carry words the adult patterns match, so `ptn.Parse` drops a hit found there (`adultOutsideReleaseTags`; every consumer, the path scan included, gets the result):

- **R1, the episode title.** A hit that starts at or after the end of the season/episode marker does not count when the name has one contiguous marker (`S04E17`, `S01.E01`, `1x05`, `Season 1 Episode 3`) and a title in front of it: `Show.Name.S04E17.<episode title>.mkv`. Without the title in front the words are the scene name (`S01E13.<scene>`); without a season it is a numbered clip (`Bonus E04 <scene>`); a season and an episode match apart from each other are loose hits on a date or a hash (`DD.MM.YYYY <names> 3 <Studio>` reads a season from `3 E` and an episode from `.02.2026`); a scene date in front of the marker makes a scene release whose marker is part of the scene name (`<Studio>.YY.MM.DD.<names>.<series>.Season.2.Episode.10.<scene>.XXX`), where a mainstream air date follows the marker (`<Show> - S10E22 - 2005-02-16 - <guest>`). All four stay adult.
- **R2, `中文字幕`** ("Chinese subtitles") does not count in a name with a resolution or source tag: it is the note every mainstream CN release carries (`【<site banner>】<title>[国语配音+中文字幕].Show.Name.S01.2026.2160p.WEB-DL...`). Alone or after a JAV code (`PPPD-350-中文字幕`) it still flags, so does any other CN marker anywhere in the name, and so does a name with a scene date: `[中文字幕]<Studio>.YY.MM.DD.<names>.4k` is a scene release with CN subtitles, and `4k` is a resolution.

The parser records only the first pattern that matches, so the check runs every pattern over the whole name again, every occurrence, and keeps the flag if any hit lies outside these spans: in `Show Name Brazzers S01E01 <word>` the recorded hit is the keyword in the episode title, but the studio in front of the marker keeps the flag. A name that meets neither rule's preconditions (no contiguous marker after a title, no `中文字幕` next to a release tag) is not scanned again. A flag the caller set on the `TorrentInfo` before `Parse` is never cleared.

Measured on exports of prod resources (2026-12-20), OR over every segment of every exported path as enrichment does: of 2,524 adult resources matched to a series, 1,462 clear (732 by R1, 730 by R2, no overlap); of 2,281 adult resources with `中文字幕` in a path, 986 clear, all by R2. No resource turns adult. The contiguous-marker guard keeps 4 releases of a listed studio adult and costs 4 mainstream ones whose marker the parser misreads anyway (an anime episode numbered `S10E03 - 192 -`, two copies; a short numbered `1999x44`; one stream). The date guard keeps 15 CN-subtitled scene-release names adult and loses no mainstream clear; it changes no resource in these exports only because every file of that releaser also carries a site prefix that flags. Known wrong clears in those samples: 3 scene releases of adult studios that are not on the list, named like `<Studio>.YY.MM.DD.S01E02.<names>.XXX.2160p`; 2 resources of an adult web series released like a show (`<Series> – s04e03 – <scene>`), which R1 cannot tell from a sitcom by the name and is its inherent limit; 2 JAV releases with a code not on the list whose `4K` comes from a site tag. Borderline: ecchi TV anime, and Korean erotic films among the CN clears (2 in a sample of 30). Rejected alternatives: "a title matched to a film or series is never adult" (about 70% of a sample of what still flags after R1 and R2 is adult scenes matched to some mainstream title), and turning R1 off when a scene date is present (it kept the 3 scene releases but also 4 talk-show episodes named with their air date). Stored rows change only after `enrich run --metadata-only --adult` (see Backfill): both rules only clear the flag, so the 171k resources now flagged are the whole set that can change.

**Frame sizes (2026-12-21).** The parser reads `1920x1080` as a resolution, no longer as season 20 (`1280x720` as season 80 episode 720), so it is a release tag for R2 just like `1080p`, and it is no marker R1 can clear behind. Re-measured on the same two exports: no resource changes in either. 11 file names of one tube-site rip (`<clip> - 1280x720 (<site>).mp4`) flag again, where R1 used to clear them through the misread `S80E720`; all of them are in resources that other files flag anyway. None of the 2,758 distinct `中文字幕` names carries a frame size. Outside these exports nobody has measured it, and there it can go either way. A name that R1 cleared only through a misread frame size turns adult again; `--adult` skips rows that are already clear, so only `--force` reaches those. A `中文字幕` name whose only release tag is a frame size turns clear.

**Season markers (2026-12-21).** Three more parser changes move the marker R1 reads. A match now sits where it was found: it used to sit at the first place its text occurs, so a season read out of a year or a frame size could land on another number. `Season N` and `Series N` count anywhere in a name, not only at its start. A bare `NNeNN` / `NNxNN` needs a non-letter in front, so a volume tag (`V02E50`) is no season any more. Re-measured on the same two exports: in the series one 6 resources clear, all mainstream cartoons whose marker now lines up (`<Show> - S1948E21 - <title> - 1948-08-14`, `<Show>_Series_1_-_13._<title>`, the `1999x44` short among the costs above), and 1 turns adult (a cartoon numbered `V02E50`, whose episode title holds a listed word); the `中文字幕` one does not change. The clears reach stored rows with `--adult`, the one that turns adult only with `--force`. Reading `Season N` anywhere gave scene releases of a studio's series (`<Studio>.YY.MM.DD.<names>.<series>.Season.3.Episode.4.<scene>.XXX`) a marker with a title in front, and R1 cleared their `XXX`: 3 resources of the 1/16 sample of names with a season word went clear. R1 is therefore off when a scene date stands in front of the marker. Over both exports and the five replay samples (11,642 resources) this flags those 3 again and 3 more scene releases of the series export that the base parser also missed (`<site>.YY.MM.DD.S02E04.<scene>.XXX`, a cleared `XXX` behind a dated `s01-e02`), and changes nothing else. The alternatives measured worse: R1 off for any date turned 5 mainstream episodes adult (talk shows and cartoons carry an air date after the marker), and not counting the word form for R1 turned 4 adult (`<Show> Season 1 Episode 03 - <title>`).

**More markers (2026-12-21, second pass).** The parser reads more season and episode markers (`T01E02`, `<Word>1x02`, `Chapter1 EP04`, `2nd Season 05`, the season word in other languages, fansub episode numbers) and keeps a season word followed by a year in a film's title, so R1 sees a marker in more names. Re-measured on the 114,108 distinct path segments of the five replay corpora: no segment changes its flag (3,304 flagged with and without the change). The two prod exports above were not re-run in this pass.

`models.UpsertResourceMetadata` is `INSERT ... ON CONFLICT (resource_id) DO UPDATE`, so re-running enrichment (after a parser change, `--force`, etc.) overwrites the row in place.

## Backfill

`enrich run --metadata-only` is a lightweight backfill that runs ONLY the classification step — no mappers, no AI, no movie/series resolution. Use it after deploying a parser change to re-classify the whole catalog, or after first deploying this feature to populate the table for pre-existing media_info rows.

```bash
# Default: classify resources that don't have a resource_metadata row yet
./server enrich run --metadata-only

# Concurrency knob (default 4 — sized for the 2Gi pod limit when
# running alongside ./server serve; 8+ workers OOM'd in prod). Bump
# higher for local runs where memory is unconstrained.
./server enrich run --metadata-only --workers 4

# Force re-classification of every media_info row (use after a
# parse_torrent_name change, e.g. new adult-studio prefix).
./server enrich run --metadata-only --force

# Re-classify only resources now flagged adult: enough after a change
# that can only clear the flag (171k rows against 1.2M, 2026-12-20).
./server enrich run --metadata-only --adult

# Target a single hash
./server enrich run --metadata-only --id <hash>
```

The backfill is idempotent — interrupted runs resume from where they left off because `GetResourceIDsWithoutResourceMetadata` returns hashes that don't yet have a row.

Running in-cluster:
```bash
kubectl exec -n webtor deployment/web-ui -- sh -c \
  "nohup ./server enrich run --metadata-only > /tmp/backfill.log 2>&1 & echo PID=\$!"
```

`nohup` is essential — without it the process dies with the kubectl exec session when the bash-tool 10-minute timeout fires. Track progress via:
```bash
kubectl exec -n webtor deployment/web-ui -- grep 'metadata-only backfill: progress' /tmp/backfill.log | tail
# or directly against the DB:
SELECT COUNT(*) FROM resource_metadata;
```

## Stoplist auto-purge

When `retrieveTorrentItems` returns a "permanent rejection" error during classification, `EnsureResourceMetadata` runs the same purge as the `resource.banned` NATS broadcast handler:

```
"found in stoplist"             → CSAM / abuse-store stoplist rule
"restricted by the rightholder" → DMCA / rights takedown
```

Both trigger `models.PurgeResourceByID` which:
1. Refunds funded vault pledges via `vault.tx_log` (OpTypeAbuseRefund=4)
2. Drops `vault.pledge` then `vault.resource`, and takes the hash off a reward used on it, which is over from then on (`docs/rewards.md`)
3. `DELETE FROM media_info` (CASCADE clears movie, series, episode, resource_metadata, ai_enrich.verdict, ai_enrich.pack)
4. Explicit deletes on library, watch_history, cache_index, torrent_resource, user_subtitle, ai_enrich.query

The cleanup SQL lives in `models/purge_resource.go` — single source of truth shared by the NATS handler (`handlers/event/banned.go`) and the backfill. Rationale for treating rightholder takedowns as permanent: historically they aren't lifted often enough to keep dead `media_info` rows around "just in case", and the bookkeeping cost of dead rows is permanent.

Other retrieval failures (DeadlineExceeded, network errors) stay retryable — logged and skipped, picked up on the next backfill run.

**A banned upload** (`uploads.Owned`, `docs/uploads.md`) has files and pictures no SQL removes. The `resource.banned` handler first deletes the upload on its seeder (`api.DeleteUpload`: rest-api's `DELETE /internal/uploads/<id>`, which reaches the seeder through torrent-http-proxy; a 410 — already gone — is no error), then erases its pictures (`thumbnail.Service.Erase`, while the thumbnail rows still name the objects), and only then runs `PurgeResourceByID`. The two calls share a one-minute deadline. Until all three succeed the rows stay and the message is NAKed with a 30 s delay — so is a failed torrent purge now, where it used to come back at once. Without upload calls (no `WEBTOR_API_SECRET`, or rest-api through RapidAPI) or with rest-api below M1 the handler cannot delete the files and keeps retrying; `UPLOAD_URL` plays no part. The stream keeps a message 24 h, so a ban failing longer than that is dropped without a final line; the files, pictures and rows stay.

## Poster pipeline

Single unified endpoint: `/lib/poster/<resource_id>/<file>` where `<file>` is `<width>.jpg` for card-sized resizes or `og.jpg` for the 1200×630 share canvas. The auth-gated variant `/lib/poster/raw/<resource_id>/<file>` skips the adult blur for opted-in users.

The endpoint is public for resources that are not private; a private resource's poster needs a viewer rest-api admits (see `share_previews.md`, "Posters of private resources").

### Source resolution (services/poster_resolver/resolver.go)

```
1. movie_metadata.poster_url       (IMDb poster, by resource_id)
2. series_metadata.poster_url
3. thumbnail row                   (generated at stream/download time)
4. nil → 404 (resize) or brand banner (og)
```

### Blur (services/poster_resolver/render.go)

For resources with `is_adult=true`, the resolver flips `Mode.Blur=true` at miss time. The renderer then applies:

```
sigma   = max(min(width, height) * 0.05, 5)   // pixel-scale-aware
darken  = -10                                 // brightness adjustment
quality = 60                                  // JPEG q (vs 85 unblurred)
```

Sigma scales with image dimension so a 240px card and a 1200×630 OG canvas look equally censored — a fixed sigma would over-blur thumbnails and under-blur the OG canvas. Quality drops to 60 because heavy Gaussian kills high-frequency content anyway, halving payload (~5–10 KB per card, ~20–30 KB per OG canvas).

`Mode.Raw=true` (set by the `/raw/` route) skips the blur entirely. Sport is recorded but never blurs.

### Cache keys (services/poster_resolver/render.go cacheKey)

```
poster/<source-cache-id>/<width>.jpg          // default
poster/<source-cache-id>/blur-<width>.jpg     // adult
poster/<source-cache-id>/raw-<width>.jpg      // /raw/ route
poster/<source-cache-id>/og.jpg               // OG canvas
poster/<source-cache-id>/blur-og.jpg          // OG + adult
```

where `<source-cache-id>` is:
- `imdb_movie-<videoID>` or `imdb_series-<videoID>` (IMDb poster)
- `thumb-<sha1>` (generated thumbnail)
- `default` (brand banner)

This means flipping `is_adult` for a resource doesn't invalidate the unblurred cache, and the `/raw/` and default variants live as independent S3 objects. Two resources matched to the same IMDb work also share the same cached object on the S3 layer.

### Two-tier cache

- **lazymap** (in-process, 5-min TTL): keyed by `<resource_id>/<file>`. Concurrent-request collapser and hot-path skip for the same resource view from the same pod.
- **S3** (persistent): keyed by `<source-cache-id>/<mode>`. Cross-resource sharing (two resources resolving to the same IMDb poster share the same S3 object) and cross-pod persistence.

## URL selection (server-side)

`web.PosterURL(resourceID, width, isAdult, ctx)` picks between the default route and `/raw/`. The /raw/ segment is slotted in **only** when both conditions hold:

1. The resource is classified as adult (`isAdult=true`)
2. The request user has `UserSettings.ShowAdult=true`

Non-adult resources never go through `/raw/` — the endpoint returns the byte-identical image (no blur to suppress) at the cost of an extra auth check. Anonymous users always get the default URL.

These call sites delegate to `web.PosterURL`:
- `getCachedPoster240(VideoContentWithMetadata, *web.Context)` — library card grid
- `getResourcePosterURL(*GetData, width int, *web.Context)` — resource page header
- Continue-watching template calls `posterURL` directly with `.IsAdult` + `$.Ctx`
- Library row list (`partials/library/torrent_list.html`) calls it for every row with a picture (`Library.HasPicture`) with `Library.IsAdult` (`GetLibraryRows` joins `resource_metadata.is_adult`) + `$.Ctx`: blurred for everyone but users who opted in
- Library clip cards (`partials/library/clip_list.html`, the Clips tab): the same, at 240, for both of a card's images (the picture and its blurred backdrop, one URL)

`web.PosterURL` is a package function so handler-side callers can use it directly; the `Helper.PosterURL` method wraps it for template registration via reflection (`{{ posterURL ... }}`).

### What never goes through `/raw/`

- **OG canvas** (`/lib/poster/<rid>/og.jpg`) — shared to third parties (Telegram, Twitter, Stremio addon clients) that haven't opted in. Always default → server-side blur for adult content. Defence in depth: the JS layout doesn't touch `og.jpg` URLs either, and the `/raw/` endpoint 401s for unauth requests.
- **Stremio addon meta** (`services/stremio/library.go makePoster`) — server emits default URL only, Stremio app fetches unauthenticated — so a private resource has no poster in the catalog: the request carries no session and gets 404.
- **Imdb-keyed legacy poster** (`/lib/:type/poster/:imdb_id/:file`) — used by Watchlist / Discover items that aren't bound to a resource_id. Untouched by this pipeline.

## UI

### 18+ overlay-badge

Rendered server-side via the `showAdultBadge` template helper:

```go
showAdultBadge(isAdult, ctx) = isAdult && !ctx.UserSettings.ShowAdult
```

False for non-adult resources (no badge needed) and for opted-in users (badge would clutter every card once the blur is gone). Templates wrap the overlay in `.w-adult-badge` with `data-resource-id` so the click-to-reveal JS can find it.

Badge appears on:
- `templates/views/resource/get.html` — both header variants (enriched + fallback)
- `templates/partials/continue_watching.html` — ribbon cards
- `templates/partials/library/video_list.html` — library grid cards
- `templates/partials/library/clip_list.html` — the Clips tab's cards: the grid cards' badge, over a picture only, in one layer with the picture and its backdrop (a picture that fails removes all three)
- `templates/partials/library/torrent_list.html` — library rows, over a blurred picture only: a 10 px label on a dark chip, not clickable (a tap opens the row); `.w-adult-badge` all the same, so a reveal stored from a card applies to the row

### Adult footnote

`templates/partials/file.html` swaps the generic 16+ ageGate for an adult-specific one when `isAdult` is true. Wired through two locale keys:

```
ageGate.adultFootnote       // logged-in users: short "you're 18+" confirmation
ageGate.adultFootnoteAnon   // anonymous: 18+ confirmation + TOS/Privacy links
```

The footnote is independent of the global ShowAdult preference — it's a legal/age-confirmation surface, not a UX clutter concern.

### Click-to-reveal

`assets/src/js/lib/adultReveal.js` is the per-card opt-in for users who haven't flipped the global preference. Tapping the 18+ badge:

1. Stores the resource_id in `localStorage['w-adult-revealed']` (max 500 entries, LRU drop)
2. Swaps the src of every poster `<img>` beside the badge to `/lib/poster/raw/<rid>/...` (a clip card has two: the picture and its blurred backdrop)
3. Removes the badge

On every initial render and async-fragment rebind, `adultReveal.apply()` replays the stored reveals — the user sees the unblurred poster from first paint on subsequent visits without re-clicking.

Disabled (skip every entry point) when `window._showAdult=true` (the global preference is on — no per-card UI needed) and silently ineffective for anonymous users (the `/raw/` endpoint 401s, so even if they click, nothing useful happens).

## Profile UI

Section `Preferences` on `/profile`, panel `Adult content` with the toggle `Unblur previews`. POST to `/profile/settings` with `show_adult=true|false`, persisted via `services/user_settings.Service.Set` (lazymap-cached, 5-min TTL).

Loaded into `web.Context.UserSettings` via the user-settings middleware so every template render reads from the gin context without an extra DB hit per handler.

## File map

| Path | Role |
|---|---|
| `migrations/57_*resource_metadata*` | classification + parsed-name cache |
| `migrations/58_*user_settings*` | per-user toggles (currently just show_adult) |
| `models/resource_metadata.go` | CRUD + GetResourceIDsWithoutResourceMetadata (backfill query) |
| `models/user_settings.go` | CRUD, nil-safe Get |
| `models/purge_resource.go` | shared cleanup SQL (used by NATS handler + backfill) |
| `services/enrich/enrich.go` | `newResourceMetadata`, `EnsureResourceMetadata` |
| `services/poster_resolver/` | source resolution, blur, S3 + lazymap cache |
| `services/user_settings/` | lazymap-cached service + middleware |
| `services/web/helper.go` | `PosterURL`, `ShowAdultBadge` (template-registered) |
| `handlers/library/poster.go` | legacy imdb-keyed poster (Watchlist/Discover) |
| `handlers/library/poster_resource.go` | unified `/lib/poster/...` + auth-gated `/raw/` |
| `handlers/event/banned.go` | NATS `resource.banned` consumer (delegates to PurgeResourceByID; an upload's files and pictures go first, `bannedUpload`; a failure is retried in 30 s) |
| `handlers/profile/handler.go` | profile page + `updateSettings` POST |
| `templates/partials/profile/adult_content.html` | toggle panel |
| `templates/partials/file.html` | adult footnote under stream/download buttons |
| `templates/partials/continue_watching.html` | badge + URL choice |
| `templates/partials/library/video_list.html` | badge + URL choice |
| `templates/views/resource/get.html` | badge + URL choice (both header variants + JSON-LD) |
| `assets/src/js/lib/adultReveal.js` | per-card click-to-reveal + localStorage |

## What we don't do (yet)

- **AI content scan** for adult content with innocent filenames AND no marker anywhere in the torrent. Detection is parse_torrent_name-driven over every file path — video items, samples, and non-video sidecars (studio names, scene-release prefixes, JAV codes, `XXX` tags). A release that carries the marker in any filename (incl. a `.nfo`/`.txt` sidecar) is caught; one where `vacation_2024.mp4` is the *only* clue with zero textual marker still slips through. Closing that last gap would require a Claude-backed visual/content scan at enrichment time.
- **Session-only reveals**. localStorage persists across sessions; the user has to clear it manually or wait for LRU eviction. Twitter-style "click every view" is doable via `sessionStorage` if the persist semantics ever annoy users.
- **Per-resource cross-device reveals**. Stored locally per browser. Would need a `user_adult_reveals(user_id, resource_id)` table.
- **Cron-driven re-classification**. Backfill is currently a manual `kubectl exec`. After every parse_torrent_name change someone has to remember to run `enrich run --metadata-only --force`. Could move to a helmfile CronJob.
