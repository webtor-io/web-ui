# AI enrichment fallback

When a torrent is added, `enrich.Enricher.Enrich` runs the parsed `(title, year)` through the metadata mappers in priority order — TMDB → OMDB → Kinopoisk Unofficial. For most releases at least one mapper hits and the pipeline persists posters, plot, rating, and IMDB id, plus genres when TMDB is the source (`docs/genres.md`).

For some releases every mapper misses. The most common causes:

- Foreign-language films whose original title is transliterated to Latin in the filename (Russian `Mednyy.kit.2026.iT.WEB-DLRip.AVC.mkv` → TMDB only indexes the Cyrillic `Медный кит`, KPU only indexes the Cyrillic).
- Release-group quirks that confuse the title parser (extra dot/underscore patterns, codec/audio tags glued to the title).
- Films that exist in TMDB only under an obscure alternate title.

The AI enrichment fallback asks the configured AI provider (Anthropic or OpenAI) to **normalize** the parsed title — translate Latin transliterations back to the native script, suggest the canonical English title, expand abbreviations — and re-runs the same TMDB/OMDB/KPU mappers against each candidate. The model does **not** identify the IMDB id directly: that would force it to recall facts past its training cutoff (newer films wouldn't be known). Pattern-recognising "Mednyy kit" as Russian transliteration of "Медный кит" is on-the-other-hand cutoff-free.

The same provider has a second, shorter job: the **judge** says whether an entry the mappers found is the work in the file, before the row is linked to it. See [The judge](#the-judge). And a third: in a pack of films it reads the whole file list and names the films the file names alone do not tell. See [A pack as a whole](#a-pack-as-a-whole).

The last check needs no AI: a film whose runtime is not the length of the video file loses its link. See [The length check](#the-length-check).

## Pipeline

```
mapMetadata(title, year, ct, filePath)
  → hint video id (the title the visitor opened)  ── hit ─→ done
  → adult / sport / course torrent, or no film sign in filePath ─→ nil (not searched)
  → TMDB.Map      (parsed title + year)           ── hit ─→ done
  → OMDB.Map      (parsed title + year)           ── hit ─→ done   ← errors logged + skipped
  → KPU.Map       (parsed title + year)           ── hit ─→ done
  → path titles (each folder's title) through the same mappers  ── hit ─→ done
  → tryAIFallback(pathHint, parsed title, year, ct)       ← not in a pack read as a whole (analysePack)
        → upload or private torrent ─→ nil (no AI call, no cache read or write)
        → AIResolver.SuggestCandidates → []TitleCandidate{title, year, language}
        → for each candidate:
              for each mapper (TMDB, OMDB, KPU):
                  candVC = {Title: cand.Title, Year: cand.Year}
                  m.Map(candVC) ── hit ─→ tryUpgrade ─→ done
        → all missed → nil

link(row, entry)                      every row mapMetadata found an entry for
  → refused by the length check earlier ─→ no link, sure or not, --force or not
  → sure match, or no AI resolver ─→ link written
  → verdict stored, no --force ── right ─→ link written
                               ── wrong / unsure ─→ no link
  → upload or private torrent ─→ link written (a stored verdict decides)
  → queued

judgeLinks                            once all rows are mapped, 8 calls at a time
  → AIResolver.JudgeLink ── right ─→ verdict stored, link written (a series: its episodes too)
                         ── wrong / unsure, the entry's year in the name of the file or of its disc's folder ─→ asked once more, after all the first answers: with the entry's other titles, a film's row as a film
                         ── wrong / unsure ─→ verdict stored, no link
                         ── call failed ─→ link written, no verdict (a stored one decides); the second one's ─→ no link
  → Enrich returns when all, analysePack too, are settled or after 3 s, the rest goes on in the background

analysePack                           a public pack of films, 30% of its files with film signs, some row still without a link
  → answer stored, no --force ─→ used without a call
  → AIResolver.AnalysePack(file list) ── answer ─→ stored
                                      ── call failed ─→ nothing stored, nothing linked (a stored one is used)
  → each such row in a film of the answer: name in the files, original title, title through the same mappers
        → hit ─→ link, as every weak match: a stored verdict or the judge, within the same 64 links
        → miss, or the entry refused ─→ the next title

offerEarlier                          a row still without a link that had one before the run (keepEarlier has the conditions), or whose search met a film of another year; one entry a row
  → film signs on the path ─→ link, as every weak match; past the 64 links written without an answer
                                         └ only the entry's year speaks for it, and the judge is never asked ─→ no link, but on a stored "right"
  → no film signs ─→ link written, the AI is not asked
  → a film of another year (rule Y) ─→ the judge; only its "right" links it

probeLinks                            web server only, once all of that is done: files of the weak links written
  → content-prober's length of each, 8 files at most ─→ CheckDuration's rule

CheckDuration                         a file is played and content-prober told its length
  → the length fits the linked film's runtime, or either is unknown ─→ nothing
  → it does not ─→ verdict stored (model "duration"), link removed
```

For series, `pathHint` is the torrent's **root folder** (first non-empty segment of the representative episode path) rather than the per-episode filename. A pack named `Show.Name.S13.Complete/01 - first joke.mkv` would otherwise hand Claude `01 - first joke` as both `parsed_title` (via the parser overwriting Title with the last path segment) and `pathHint`. Stripping back to `Show.Name.S13.Complete` keeps the series-title signal alive even when individual episode filenames are bare numbered indexes.

## What is searched at all

Two local rules decide, before any request, whether a row of a torrent is searched by title: by its own key, by its folder titles and by the AI (2026-12-22). They hold for the torrent path only (`enrichMediaInfo` → `mapMetadata`), not for `LookupByTitleYear` / `LookupByVideoID`.

- **Resource gate.** When the torrent as a whole is adult or sport (the `resource_metadata` answer: any video, sample or sidecar with a marker) or any of its videos is a course, no row is searched. The gates used to look at one row's path, and 904 of 7,527 AI calls in 15 days (12%) were for torrents `resource_metadata` itself flagged adult: the marker was in another file.
- **Unnumbered packs.** A `SeriesCompilation` (no episode number read) is searched as a series only when more than half of its files have a season, their own or a folder's (`namesSeason`, since 2026-12-27; before, never): specials (`<Show>.S04E00`), season folders over titled files, `<Show> 6X4`. The rest are courses, clips, discs and film collections, some with one odd file that reads as a season. Of 263 public non-adult ones 88 get an entry, from prod's cached TMDB searches; 9 of the 88 are another series of the name or franchise, before the judge. An `SNN` that numbers a scene or a disc is no season (`numbersScene`): before a name at the start of a file name (`S01 <name>.mp4`; `S1 (3).avi` and `S1 E5 <title>.mkv` keep it) and in one adult network's `<Site>_s01_<Name>_1080p.mp4` without a release source; the title search would send the names to the AI. Nor are scene files searched (`Scene01`, `SeriesSplitScenes`), and a pack under `Videos` or `Movies` counts as untitled, its root names no work. The network's names with two performers the parser marks adult.
- **Film signs** (`hasFilmSigns`). A row is searched only when some segment of its file's path (a series: of its first episode's), parsed on its own, has a year, a season, an episode, a release source (BDRip, WEB-DL) or a year to come after a word and a space or a dot ("Gullhaven 2049"), and no segment has a date (`23.08.22`, a dated clip). A resolution or a codec is no sign, nor is the file's own `.ts` extension, which the parser reads as a telesync. Any other source the parser reads counts, a `VIDEO_TS` folder and the word `cam` too. A year to come, one later than the next by the calendar (`yearToCome`), is no year and, beside a dash, no episode unless it starts the name (since 2026-12-28): it is a title's, or the `2048.cc` an adult site puts on its clips, which made each of them a film to search for (~370 torrents in three weeks).

Measured on 1,057 labelled prod links of all types, weighted: precision 89.1% before, 95.7% with both rules, 94% of the right links kept (before the `.ts` exception, not measured on its own). The 204 links whose playback duration is known agree: the cut ones matched the film's runtime 2 times of 12.

The deployment names the films of its demo itself: `DEMO_IMDB_ID` (`DEMO_MAGNET`'s torrent) and `imdb` of a `DEMO_EXAMPLES` item are the hint of every enrichment of that resource, before a visitor's own (`Enricher.Known`, `common.DemoFilms`), for each of its film rows, rule H or not: they are versions of one work. Their files are called by the title alone, so without that the demo page lost its description at the first refresh after these rules.

A hint is not subject to either rule: the visitor named the work. It is not stored, so on a refused torrent the first refresh without a hint (a visit a day or more later) replaces the rows and has nothing to search: the link lasts only as an earlier one (`keepEarlier`, below), never on an adult, sport or course torrent. A refused row is an ordinary miss: it stays without metadata, the resource ends `Done`, and one Info line per resource (`no title search: …`) says why. In a pack of films a row without film signs can still be found by the [pack analysis](#a-pack-as-a-whole), which reads its file among the others. Known cost: a dated release of a daily show (`<Show> 2026-03-01 …`) is refused with the dated clips, and so is a `numberSiblings` pack (`<Show> NN <episode title>`, below) with no other sign: its episodes come from the pack, not from a segment. Links stored before the rules go when their resource is enriched again, but for those `keepEarlier` keeps.

**The link a row had** (`keepEarlier`, `offerEarlier`, 2026-12-28). An enrichment writes the rows anew, and a link it did not find again used to go without a question. That took right ones too: of 155 old torrents enriched again on prod and labelled blind by a model, 51 got better and 29 lost or spoilt a right main link. Now a row that is still without a link after the search, the judge and the pack analysis is offered the one it had, if:

- the entry's title, two words or more, is in the file's path, as whole words;
- no rule of the search refuses the entry for the row (`precisionRule`, the section folders below);
- the row is of the entry's kind, film or series, a film's file is the same, and the torrent is searched at all: not adult, sport, a course or an unnumbered pack.

The entry's year in the path, the file's name or a folder, stands in for the first two (`byYear`, the same day): the path may have a translated title (`/Stille Fähre 2001.mkv` for "Quiet Ferry") or lack a subtitle (rule E). On its own it is a coin toss, so such a link only goes to the judge. It is dropped where the judge is never asked (no AI resolver, a torrent that is not public) and said no "right" before, on a path without film signs, and for a row whose title is unreadable (`isGarbageTitle`): that is mostly the dated name of a clip, `26.08.2001_WEBDL_….mp4`, which the AI does not see otherwise. A year in such a date does not count at all (`clipDateRe`). These links are offered after the others, not to take their calls.

With film signs on the path the link is a weak match: a stored verdict or the judge decides, and where there is no judge it is written. Without them the link is written with no question, so that the names of unmarked adult clips stay away from the AI, and only if the file is titled as the entry, a title of two readable words (`readableMovieTitle`); a film's file still goes to the length check. Of the links the 155 torrents lost, the title rules keep 18 right and none wrong, and leave out 20 right, 68 wrong and 2 unclear. On 3,659 old torrents they keep 102 links, 49 of them without the judge; by the names 3 of the 49 look wrong, a common title of another work.

The year was added after a second 200 torrents, enriched with the title rules on: 59 of the 152 labelled got better, 23 lost or spoilt a right main link. Of the links both runs dropped, 25 have the year in the path, 13 right and 12 wrong (four torrents of adult clips not counted). The model of the judge, asked with the judge's prompt but not through its API call, and without the second look, kept 11 of the 13 and 1 of the 12, by the majority of three answers. The year of a folder brought 4 of the 11 and none of the wrong. The judge itself was not measured on them.

Past the judge's cap the link stays without an answer, for the next run would not find it either. It is lost for good when the pod stops first, when its own write or a write of the search fails, when a second look fails or when another run of the resource overtakes this one; and one kept for its year alone, when rest-api does not say whether the torrent is public, for that counts as private.

## Weak-title and fuzzy-match guards

`TMDB /search` returns substring / prefix fuzzy matches and the mapper takes `results[0]` with no validation. A weak parsed title therefore resolves to an arbitrary obscure entry: the adult torrent `/BWA34___720_2026/01.mp4` parsed to title `01` and matched an obscure 2026 film (**"0187 Comet"** here, `vote_count=0`). The same `01` matches a *different* junk film for every year, polluting `tmdb.query` (audit 2026-06-20: 1814 pure-numeric titles resolved to `vote_count=0` TMDB entries; 10225 / 57494 = 17.8 % of all `movie_metadata` pointed at `vote_count=0` rows). Two layers in `services/enrich/title_match.go` guard this — **note neither consults popularity / `vote_count`**, so a genuinely rare or brand-new film still resolves as long as its title matches:

- **`isWeakSearchTitle` (pre-filter, in `searchAllMappers`)** — skips the mapper chain entirely for pure-numeric titles with a leading zero (`01`, `0006`, `007`). Those are part / episode / disc numbers harvested from filenames, never real titles. Numeric titles (`1936`, `417`) carry no leading zero and pass.
- **`acceptableTMDBMatch` (post-filter, in `TMDB.Map` — both the fresh-search and the cache-hit paths)** — rejects a result whose title doesn't resemble the query. **The alignment check fires ONLY for low-signal queries** (`isLowSignalQuery`): a single token that is pure-numeric (`01`, `9`), very short (`R`, `v34`, `Up`), or `isGarbageTitle`-shaped. A **confident** query — two or more tokens — is trusted *regardless* of how differently the match is titled, because that is how legitimate localized / alternate-title matches resolve: `A Pescadora → The Fisherwoman`, `La guerre des cerfs-volants → War of the Kites`, `Mayak Kapitana → The Captain's Lighthouse`. Gating those on title similarity would detach ~50 % of all foreign / aka matches (104 949 of 294 301 movie matches share zero tokens with their result title — most are correct translations). For the narrow low-signal set the rule is: the query's and the result's *significant* tokens (articles + bare years dropped) are equal once squashed together (`Zib` ↔ `The Zib`, `UK` ↔ `U.K.`); diacritics folded (`Rene` ↔ `René`). A shared token is not enough (2026-12-21): a low-signal query is one token, and "it appears somewhere in the result" let a root folder cut at the year to `UK` match `Wedding Island UK`. The prod TMDB query cache held 7,272 movie and 456 series rows of a 1–3 character query resolved to a title it does not equal (`s` → a title with a possessive `'s`), and 626 series links used them. The parser side of that report: `parseItem` keeps the file's own title over a low-signal root title when the raw root folder name repeats it (`rootRepeatsFileTitle`, `NZ - 2016 - The Harbour Clerk - Series 1 …/2016-03-01 - The Harbour Clerk - 01 - …`); a short series name in the root over an episode subtitle still wins. Non-Latin queries/results skip the gate untouched.

**A single word is judged too** (2026-12-21, `singleWordMatch`). A Latin query of one token with 4+ characters (digits inside allowed, `Saltmarrow7`) used to be a confident query, so a one-word folder over numbered files matched a film that merely contains the word (`<Word>` → `On the <Word>`). Its match is now accepted only when, squashed (case, diacritics, punctuation, `the`/`a`/`an` and bare `19xx`/`20xx` years dropped, spaces removed), the result title or its **original-language title** equals the word, or one of them is the word followed by a subtitle after `:` or a spaced dash (`<Word>: <subtitle>`, `<Word> - <subtitle>`, also `–`/`—`). `<Word> 2`, `<Word> Returns` and `The <Word> Affair` are other titles. Two equality details, measured on the rejected prod rows before adding them: the squash is also compared with the articles kept, because a query typed without spaces glues them on (`theharbourclerk` → `The Harbour Clerk`, 70 cached rows); and letters NFKD keeps whole are folded (`ø ł ı đ ð þ æ œ ß`, `Skjørvik` ↔ `skjorvik`, 50 rows), in the squashed strings only, so `isLowSignalQuery` counts a token's letters as typed (`Vaß` stays three). Other separators were measured and left out because they mostly pair a word with a longer, different title: `/` (14 rows), `,` (95), `(` (23), an unspaced hyphen (49), `. ` (24), ` ~` (5). The original title comes from TMDB's `original_title` / `original_name` (search result on a fresh search, `tmdb.info` on a cache hit) and Kinopoisk's `nameOriginal`, carried in `VideoMetadata.OriginalTitle` (not stored) so `searchAllMappers` judges with it as well; OMDB has none, so an OMDB match must be the word itself or its subtitle form. Queries of 1–3 characters keep the strict equality above; two or more tokens (hyphenated and apostrophe words included) and non-Latin queries or results are trusted as before. `isLowSignalQuery` keeps its meaning (`rootRepeatsFileTitle` reads it).

Measured on prod 2026-12-21. Cached `tmdb.query` rows with such a query: 35 312 movie, 5 382 series; the rule rejects 16 955 and 1 522 of them that the old trust accepted (kept by subtitle form 670 / 126, by original title 955 / 181). On 600 labelled pairs (60 per split × type), the 435 in scope: 203 of 224 false matches rejected, 85 of 132 legit ones kept. The sample is stratified, so those raw counts are not the prod mix. Weighted by each stratum's prod population, the rejected cached rows are about 12 940 false, 1 120 legit and 2 390 unsure for movies (11.5 : 1), but about 750 false, 500 legit and 280 unsure for series (1.5 : 1): for series the margin is thin. The cost is concentrated in translations and romanizations whose original title is non-Latin or another word (a Japanese series under a romanized abbreviation, a Spanish word for an English film): 27 of 42 legit series pairs of that kind are lost, about 360 legit series rows for 107 false ones. Trusting a single word whenever the original title is non-Latin and the word is not inside the result would keep 21 of those 47 lost legit pairs for 3 false ones; weighted, about 600 legit for 120 false movie rows and 210 legit for 27 false series rows (1 252 movie and 295 series cached rows counted directly). Not done, by the owner's rule for matching (2026-12-22): cut false matches as far as possible and let the AI fallback pick up the rest. A romanized word is exactly what the fallback is for: it turns the word back into the native script, and a native-script query is trusted (`acceptableTitleMatch`). A series-only version (no digit in the word, the word not inside the result) was merged as #239 and reverted before deploy: it kept about 214 legit for 27 false series rows, and for films review labelling of the flipped prod rows read about as many false as legit. Stored links going through a newly rejected cached query: 3 722 series rows, and 1 657 movie rows on a 1/16 sample of resources (the full movie table times out at 60 s).

The cache-hit path re-validates too, so `tmdb.query` rows cached before the guard existed stop resolving on a plain re-enrich (not only under `--force`). A search result the single-word rule rejects is cached with its id, not as a miss (2026-12-21), so that judging on every read also lets a later change of that rule reach keys first searched under the current one, with no purge. A miss cached for a rejection (`tmdb_id NULL`) stays a miss for good: `--force` searches again but `ON CONFLICT DO NOTHING` keeps the row. The first repeat of such a key fetches its details into `tmdb.info` once, as for any cached id `tmdb.info` lacks; for a one-word key that is no more than before the rule, when the match was accepted and its details fetched at once. A low-signal query's rejection (1–3 characters, digits, salt) is still cached as a miss: its results are the obscure entries `tmdb.info` should not collect, since `ListRecentPopular` (the AI recommendations' recent-releases block) reads it with no vote-count floor. Misses cached by earlier rejections stay misses.

The same rule (`IsRejectableMatch`) also runs in `searchAllMappers` on **every** mapper's result, OMDB and Kinopoisk included: their searches take the first result too, so a weak title TMDB refused could otherwise come back from them unchecked. A wider "weak" (a token mixing letters and digits counted as a code, not a word) shipped on 2026-12-11 and was reverted the same day: it also turned season marks (`Kazemaru S2`) and leet spellings (`N1ght Ch01r`) weak, and `cleanup-matches` flagged 148 752 stored matches instead of 52 685, about a third of the new ones right. A refused result logs `rejected a match unrelated to a weak title` with the mapper and moves on to the next mapper. `enrich cleanup-matches` applies the same function to stored matches, whichever mapper made them.

**Container folder names are never titles** (2026-12-20). A folder whose whole title is one of `video(s)`, `movie(s)`, `film(s)`, `clip(s)`, `media`, `download(s)` (case and punctuation aside, so `~Videos` too) gets no title in `parseItem`: it is not a path-title candidate, does not gap-fill the file's title, and is not the series root (a leading one hands the root to the folder after it). `runCandidates` skips such an AI candidate too, fresh or cached. Before this, 2254 files in 26 resources were linked to one unrelated film with the word in its title: `Videos` reached the search as a path title or as an AI candidate (the route per resource is not verified) and was trusted as a confident single word. The guard is in the parser, not in `acceptableTMDBMatch`: a single real word like `videos` was a confident query there until the single-word rule above, which refuses a film that only contains the word but not one titled with it exactly. A file's own name is exempt, so a film actually titled with one of these words still resolves from its file. The same day's re-enrichment showed two more folder shapes, and the rule covers them too. One is such a word and a single digit (`Videos 1`): `Videos 1`..`Videos 5` linked 186 files of one resource to 10 unrelated titles, because two tokens are a confident query and skip the alignment rule. Two digits stay a title, since `<word> NN` is the commoner real-film shape (6 of the 8 numbered cached keys whose result bears exactly that title are two-digit). The other is `extra(s)`, a bonus-material folder: `Extra` linked 117 files of another resource to 3 unrelated titles, 115 of them to one. Works are titled so too, so an `extra(s)` folder with its own year or season (`Extras (2021)`, `Extras S01`) keeps its title, and so does an AI candidate with a year (defensive: no cached AI candidate names either shape). A folder word ending in `e` glued to a number (`Archive12` parses as title `Archiv`, episode 12) is still a path title. It kept 46 files of a third resource on one title because every file took the folder's episode and so did not count for the section-folder rule below; since files no longer take an episode from a folder over other videos (see "What a file takes from its folders"), that rule refuses such a folder over 3 or more readable titles. Tests: `TestParseItem_MultiSegmentPath`, `TestMapMetadata_ContainerFolderNotACandidate`, `TestRunCandidates_SkipsContainerFolderName`.

**A section folder is not the title of the works under it** (2026-12-21). When a movie's own title misses, `mapMetadata` tries every folder title on its path (`path_titles`), root first, and takes the first hit. Measured on prod (a 1/16 sample of resources, 240 groups labelled by two independent judges who agreed on 222 of 222): 50 % of all movie links came through this route and ~82 % of those were wrong, ~400k links DB-wide. The typical wrong one is a section folder over many differently named works, `/Evening Talks/Saltmarrow/<83 distinct talks>.mp4`, where `Saltmarrow` happens to title an unrelated film. The typical right one is the film's own release folder, which carries its year: `/The Harbour Clerk (2010) (1080p BluRay x265)/Featurettes/…`. A folder match is now refused when both hold: the folder holds at least 3 distinct readable titles among the resource's movies below it, and the folder's own segment has no year within ±1 of the match's (a match without a year never agrees). On the sample this removes ~67 % of the wrong folder links and ~2 % of the right ones. The sample counted only the titles linked through that folder; the code counts every readable movie under it, so it refuses at least as often as measured. The folder is the first segment from the root whose parsed title is the candidate, and "below it" is at a segment boundary (`/Saltmarrow` does not hold `/Saltmarrowfen/…`). A title is readable with at least 2 words of 3+ letters or digits containing a letter, outside a list of file, disc, release and part words; movies with an episode or season do not count (`services/enrich/section_folder.go`). A refused match logs `rejected a path-title candidate: …`, and the next candidate is tried, then the AI fallback. Movies only: a series' hint is the torrent root, with no folders in it. Stored links change only when a resource is enriched again. A refused movie then goes on as a plain miss: it can spend AI calls (within `resourceAIBudget`). Not covered: the AI fallback can still propose the same folder title, and its answer is not checked against this rule. Tests: `TestEnrichSectionFolderMatch`, `TestRejectFolderMatch`, `TestReadableMovieTitle`, `TestSectionFoldersSkipEpisodes`.

**What a file takes from its folders** (2026-12-21). `parseItem` parses every path segment alone and fills the file's empty fields from its folders. Title, Year and the other fields take the first value from the root, because the root names the work: a nearest Year would have moved 136 rows of 2 correctly linked series (1/256 of prod) from the show's year to a season's, and a nearest Title would name `/<Show> (2010)/Disc 1/1080p.mkv` after the disc. Season and Episode take the nearest folder's. Under a range root the root-first fill read `/Saltmarrow S01-S03/Season 2/Episode 5.mkv` as season 1 and made three season folders of `- 01` files three S1E1 rows. Across the measured corpora, 299 distinct paths change season: 289 in 13 resources where the nearer folder is `S02` or `Season 2` under a range root (mostly featurettes of complete-series packs), and 10 in 2 where the nearer folder's season is parser noise. A folder's episode reaches a file only when the folder holds no other video of the resource (`dropSharedFolderEpisodes`, run before the media type is picked). Such a folder is the episode (`<Title> - Episode 5/<Title>.mkv`); over more files the number is a count or noise. `UK - 2015 - <Title> - Series 1 - 6 (1280x720) Episodes/` gave each dated file episode 6, and `strange10/` gave episode 10 to a folder of differently named clips, which also kept them out of the section-folder count. On 1/256 of prod this clears the episode of 12,247 rows in 20 resources and keeps it for 82 rows in 20 (mostly numbered lesson folders with one video each); 14,278 rows in 22 resources change in all. A pack that loses every episode this way becomes a compilation, titled from its root; a fragment root (`UK`) gives way to the file's title by the same `rootRepeatsFileTitle` rule as in `parseItem`. Not covered: two parts of one episode in its folder (`<Title> S01E05/CD1.avi`, `CD2.avi`) lose the episode too, and so does a one-episode release folder whose main file has an obfuscated name next to any other video (`<Title>.S02E05.1080p/4f9a1c2e7b.mkv` and `Promo.mp4`): with no episode left the pack becomes a compilation, searched as a series by its season (since 2026-12-27), and only the episode number is lost. Neither shape was seen: on 1/256 of prod no file takes its episode from a shared folder whose own name carries a season and an episode (0 of 3,193 resources), and the 35 such folders in a 1/16 sample of leaking rows hold ads beside a main file whose stored episode is the folder's, so presumably its own `SxxEyy` name (not checked file by file), which keeps its episode while the ads lose theirs. The fixes considered each trade it for another unmeasured shape: keeping such a folder's episode while no video under it has its own would give every generic file of a range folder (`<Title>.S01E01-10/video1.mkv`, …) episode 1 again, and giving it to the largest video needs file sizes and still drops one of two parts. A single-file parse (`MakeTorrentInfo` for subtitle hints) still takes a shared folder's episode, having no siblings to count. Tests: `TestParseItem_MultiSegmentPath`, `TestDropSharedFolderEpisodes`, `TestEnrichSectionFolderMatch`.

**Season markers in names (2026-12-21).** The name parser reads `Season 2` and `Series 1` anywhere in a segment, and no longer reads a season out of a fansub CRC (`[2E0F5096]`), a frame size glued to letters or a `p` (`HD1920x1080`, `1920x1080p`), or the `5 1 E` of an audio track; see the Season and Resolution comments in `services/parse_torrent_name/main.go`. Many fansub packs were series only through a CRC misread as a season: without it one file named apart (an NCOP, a `057-058` double, the batch's movie) turned `sameTitle` off, and `getMediaType` called the pack MovieMultiple, which keeps one row per title. `getMediaType` now also calls a season-less pack of 3+ files a series when more than half of its files carry an episode under one title (`episodesMostlyUnderOneTitle`). Replayed through `parseItem` and `getMediaType` on a 1/256 sample of resources against the base parser, a re-enrichment would leave 914 files without a row instead of 257 (2,029 without the rule): the gap is adult and course clip packs that a misread season had made series, now films deduplicated by title, plus 13 files of 3 anime packs: two whose episodes the parser does not number (`<Show> 01 <title>.mkv`, `<Show>_10_SD.avi`) and a 2-file pack. 7 anime packs, 797 files, go back to series. A season-less pack of fewer than 3 files is a series only when every file names itself an episode (see the next paragraph); otherwise `getMediaType` calls it MovieSingle. An explicit special (`S00E01`, `S00SP01`) keeps season 0: it used to take the season of a `Season 1` folder above it and duplicate that season's episode (1/16 sample of names with a season word: 192 rows of 17 resources, 98 on a pair the pack already had); see `seasonZeroRe`. Stored rows change only when a resource is enriched again.

**Replay against main, second pass (2026-12-21).** The branch was replayed resource by resource against `main` on five local corpora (a 1/256 prod sample of 3,193 resources and four 1/16 samples by shape: season words, frame-size residue, episode leaks, CRC-tagged names), through `MakeTorrentInfo`, `dropSharedFolderEpisodes`, `getMediaType` and the row builders. Before this pass the 1/256 sample got 29,564 movie rows to main's 15,562 and 17 linked series packs left series. What changed, each with a test and a reverted-rule check:

- Parser: a season word between a title and a year stays in the title (`seasonWordGuard`); `2nd Season` and `Second Season` are read before the word form; `4x3` and `16x9` are frame sizes; `T01E02`, `<Word>1x02` (not before a letter or digit), `Chapter1 EP04`; the season word in other languages (`seasonWordAlternation`); a year given twice is claimed where it first stands (`matcher.go`), which also made the earlier `Episode == Year` rule redundant, so it is gone; episode numbers of fansub names with no `- NN`: `[Grp] <Show> NN (...)`, `[Grp] <Show> NN SD`, `[Grp] <Show> #NN`, `第NN話`, `[Grp][<Show>][NN]`, `<Show> - NNNN [`. See the comments at those arms.
- `getMediaType`: a pack of fewer than 3 files whose every file carries an episode and a CRC tag, the fansub form (`[Grp] <Show> - 19 [1080p].mkv`, since 2026-12-28: 109 of the 129 such single files stored as films in six days become series, 7 of them had a film's entry) or an episode word (`EP07`), and no film word in its title, is SeriesSingle (`markedEpisodes`; on main 9 single CRC-tagged files of the 1/256 sample were series only through a misread season, one of them a film part, `<Film> Movie - Episode of <X> - 02`, which stays a film). A pack of differently titled files with more than 100 titles and at most one year among them is a compilation, not MovieMultiple (`titlesWithoutYears`): on the 1/256 sample the hits are a 12,071-file course, clip dumps, a game's assets and series stored as films, none a film collection, and 25 of them were MovieMultiple on main too (11 linked, all to clip or course packs). Episodes under one title count the titles that begin with it (`episodesMostlyUnderOneTitle`), which keeps sub-series collections series.
- `parseItem`: a root Title that is the file's title with more words after it (`<Show> 1-13 Complete`, `<Show> - TV + SP`, `<Show> BD-BOX`) does not replace it (`rootExtendsFileTitle`): 1,881 rows of 104 resources across the corpora, worse in 6 of them, where the root completes a cut-off file title (`<Show> Movie` under `<Show> Movie 29 <subtitle>`).
- After the type is picked, a creditless opening or ending numbered like a real episode of the pack loses its number (`dropCreditlessOnEpisodes`): 135 such rows of 26 mapped series packs on main, 13 of 2 now.

Result on the 1/256 sample, main → branch: 15,562 → 10,429 movie rows, 259 → 216 files without a row, 16,330 → 3,455 rows sharing a mapped series' (season, episode). 182 resources change type, most often MovieSingle → SeriesSingle 74, SeriesMulti → SeriesSingle 29, MovieMultiple → compilation 25. Four linked series packs leave series, all with garbage episodes on main: a motocross day (sessions read as `S2E125`), a mixed 6-file tokusatsu pack and a clip pack (seasons out of CRCs and hashes), and one known miss, a 101-file anime pack named `<Show> NN <episode title>.mkv`, which no arm numbers. A pack-level "numbered siblings" rule would catch that one, but on the same sample it also turns 66 MovieMultiple and 17 compilation packs of main into series and was not taken (the third pass takes a narrower one). Not measured against prod: the corpora are exports, and stored rows change only when a resource is enriched again.

**Replay against main, third pass (2026-12-21).** An independent review and replay of the second pass found the following; each is fixed with a test and a reverted-rule check:

- Parser: a number in front of the season word is the season (`2 сезон`, `1. Sezon`, `4 Season`), and the number after the word is the episode when it is numbered in front of its own word (`1 сезон 4 серия`, `1. Sezon 18. Bölüm`, `(8.sezon.14.seriya.iz.24)`). The word arm had read that episode as the season in 114 rows of 5 resources; `seasonWordGuard` (was `filmSeasonGuard`) now hands such a match to the next arm. Also read: the episode in front of `серия`, `seriya`, `bölüm`, `выпуск`, `ser`; `épisode`; `[Cap.509]`, season 5 episode 9 in the names of Spanish releases (since 2026-12-27 its season too, not only beside a `Temporada 5` or `Temp.5`: a single `<Show> [HDTV 720p][Cap.103]` was a film, ~44 torrents a day; of 220 of them 65 had an entry, 42 of those a film, and 122 have one now, all series; TMDB alone, from prod's cached searches). A film's `Season 3` stays in its title with a release tag before the year (`<Word>.Season.3.XviD.2010`).
- `parseItem`: `rootExtendsFileTitle` does not hold when the root has one word more and that word is the file's episode number, so `/<Word> 17 (2025)/<Word>.17.2025.mkv` stays the film `<Word> 17`.
- `makeMovies` keeps one row per title and episode number, so a collection's `<Film> Chapter 2` and a pack's numbered OVA no longer lose their row to a file the parser gave the same title.
- `numberSiblings`: 10 or more files of one folder, more than half of the pack, named `<Show> NN <episode title>` with distinct numbers and at most a tenth of 1..max missing, take the number as their episode. On the corpora it read 3 packs, all series and all linked at the time (without a film sign such a pack is no longer searched, "What is searched at all" above); each condition dropped alone adds 1 to 9 packs that are not series.

Result on the 1/256 sample, main → branch: 15,562 → 10,357 movie rows, 259 → 175 files without a row, 16,330 → 3,457 rows sharing a mapped series' (season, episode). 184 resources change type. Three linked series packs leave series, all with garbage seasons on main: the motocross day, the mixed 6-file tokusatsu pack and the clip pack. 16 clip and course packs that main kept series through misread seasons still become films, +1,527 movie rows.

Regression coverage: `services/enrich/title_match_test.go` (single word: `TestSingleWordQuery`, `TestSearchAllMappers_OriginalTitle`, `TestTMDBMap_SingleWordOriginalTitle`; a rejection cached with its id: `TestTMDBMap_RejectedMatchJudgedAgain`; a low-signal rejection stays a miss: `TestTMDBMap_LowSignalRejectionStaysMiss`); every mapper: `TestMapMetadata_GuardHoldsForEveryMapper` (`upgrade_test.go`); the cleanup listing and detach: `TestListMetadataMatchesOriginalTitle`, `TestDetachOnlyTheJudgedLink` (`models/match_audit_test.go`).

### Discs

An unpacked disc is one work cut into streams: `/<Film> 2001/BDMV/STREAM/00001.m2ts`, `/<Film> 2001/VIDEO_TS/VTS_01_1.VOB`, or a DVD's `VTS_…` files without their folder. Neither its files nor its own folders name anything (`services/enrich/disc.go`, 2026-12-29). A file with a year or an episode in its own name is not such a stream.

- **The title** comes from the folder above the disc (`discFolder`). A folder that only numbers or describes the disc is passed over up to the root: `Disc 2`, `DVD1`, `Vol.1`, `BDROM`, `Bonus`, `1080p`. The adult, sport, course and sample flags are still read from the whole path.
- **What tells the disc is cut off the title** (`discTitle`): "DVD5 by …", "BDRemux HDCLUB", "Blu-Ray", "Disc 1" behind the name, "DVD 1 -" in front of it. In the replay below 219 torrents of 1,645 had such a word in a title, now 25 (files beside the discs, mostly). The guard against a box's card (`sectionFolders`) knows the cut names. It is not the parser's business: among all torrents, 24,358 sampled, under 0.5% have one.
- **Folders of one title, year, season and episode side by side are one work**: "<Film> Disc 1", "<Film> Disc 2". Not those numbered as episodes, "<Film> EP1 DVD9".
- **A film has one row** (`discFiles`), for the largest title of its first disc, a bonus disc aside. A DVD's `VTS_01_1`, `VTS_01_2`, … are one title, and the first has the row; `VTS_01_0` is a menu. A stream without a row is the film's when the disc, or the torrent, has one row only (`models.DiscOf`, `pickMovieRow`). A re-enrichment offers the judge the best card any stream of the same folder had (`earlierOf`), not one of "<Film> Disc 2" beside it: none of the 1,677 had a card of its own there.
- **A series has a row for each file of its discs' main titles**, those at least half as large as the disc's largest: "Continue watching" goes from one to the next. They have a number only when the disc's folder has one and there is one such file.
- **A numbered folder with a year** (`/<Box>/02. <Film> (1986)`) is a film of a box, not an episode (`boxedFilm`).
- **The search** takes a disc without a film sign, unless a segment has a date: that is a concert. The AI resolver and the pack analysis do not get its name, it may be an unmarked adult disc's (a `VIDEO_TS` folder reads as a release source, so those DVDs do go there, as before). The judge sees it if a mapper found an entry.

Before, every stream was a file with a title of its own. In prod 4,428 torrents hold a disc: 1,504 were linked to a film called "Video" and 158 to one called "Stream", after the disc's own folders, and 182 library rows drew 5,856 film cards, up to 602 for one torrent. A disc of over a hundred streams was no film at all (`titlesWithoutYears`), a trilogy of remuxes, each a `00000.m2ts`, was one title over many files, and a Blu-ray without a year in its name had no film sign, so an enrichment took the right cards of such torrents away.

Replayed on the file lists of 1,677 of them (every readable one stored as another type than MovieMultiple, and a random part of the rest), base → rule: torrents offered `VIDEO`, `STREAM` or `BDMV` as a title 1,260 → 1; not searched 312 → 27 of the 1,645 that are not adult, two of them searched before; movie rows 26,815 → 5,801; the adult flag of none changed. 227 of the searched have no film sign of their own and so no AI resolver.

Known cost: a series on several discs without a season in the names is taken for a film, about 2% of the torrents, and has at best the series' card, without episodes. And, each in at most 7 of the 1,677 where no other number is given:

- A compilation's title comes from the root folder and is not cut.
- When a torrent holds other works too, the files of a film's second disc have no row (`pickMovieRow`).
- A film marked as watched does not mark the files of its second disc: 26 torrents more than before the discs of one title were joined.
- A name behind the disc's word goes with it: "<Box> Disc 1 - <Film>".
- Two discs of one title and different years ("Slack Tide (1978)", "Slack Tide (2018)", an artist's concerts) share a row.
- Numbered clips beside a film's disc make a series of it, and so do the numbers of a box of films without years.
- A season's disc loses the rows of episodes less than half as long as its longest.

The other 4,130 of prod's disc torrents, those not adult, were enriched again on 2026-12-30: "Video" and "Stream" cards on 1,568 of them → 0, film rows 88,044 → 10,184. In a random 175, labelled blind: torrents with a false card 103 → 1, with a right one 76 → 98. Of 205 new cards 174 were right, 13 wrong, 18 unclear. 226 torrents lost a right card. The main reasons for the 194 left without any: the judge refused it (97), rule E (43), the search did not find it again (34), rule Y (18).

The judge refused right cards because it was asked about the stream, "/<Film> 2018/BDMV/STREAM/00000.m2ts": a card with the folder's title on a file that is "a different work" is what its prompt calls wrong. It is told the disc's folder now when the name has the entry's year ("What is sent" below). A disc refused before that stays so until `--force`.

In the Stremio library a DVD without a card plays only its first part (one with a card always had one stream, `DedupStream`). Stored rows change only when a resource is enriched again.

Tests: `services/enrich/disc_test.go`, `models/video_ref_test.go`.

### Repairing already-stored false positives

The code change stops *new* and *cache-hit* FPs but does not detach matches already written to `movie` / `series`. Use the dedicated command (dry-run by default, reuses the exact runtime guards via `enr.IsRejectableMatch`):

```bash
# report only — counts + a sample, writes nothing
./server enrich cleanup-matches

# actually detach (nulls movie_metadata_id / series_metadata_id; the
# shared *_metadata rows are kept — they're video_id-keyed and may back
# a legit match elsewhere)
./server enrich cleanup-matches --apply
```

Only the link that was judged goes: a row enriched again between the scan and the detach keeps the link it got meanwhile.

In-cluster, mirror the metadata-only backfill pattern:

```bash
kubectl exec -n webtor deployment/web-ui -- sh -c \
  "nohup ./server enrich cleanup-matches --apply > /tmp/cleanup.log 2>&1 & echo PID=\$!"
```

A single-word row is judged against its result's original title too, as at runtime. `movie_metadata` / `series_metadata` do not keep it, so the listing reads it from the `tmdb.info` row its `video_id` names (an IMDb id, or `tmdb<id>`), only for a title of one letter-and-digit run: reading it for every row took a 1/16 movie scan past 60 s; gated it took 32 s, the scan without it 29 s (one run each, the first one cold). A row with no `tmdb.info` entry (OMDB, a Kinopoisk-only `kp…` id) is judged without one, as an OMDB match is at runtime; a Kinopoisk match had `nameOriginal` at runtime, so such rows can be detached where a re-enrich would keep them. The command also judges the stored parsed title, not the AI candidate that may have found the match, so an AI-resolved one-word row can be detached and found again on the next enrichment. Dry-run counts expected from the 2026-12-21 measure, single-word rows the previous rule kept: 5 412 series (209 of them `kp…`) and 3 732 movie rows on a 1/16 sample.

Rows whose path parsed to no title are not scanned. Such a row stores a stand-in title (its file or root folder name) and carries `metadata.untitled = true`. It was never searched by title, so only a hint video id can have linked it, and a short stand-in (`E01`, `4K`, `S01`) would read as a low-signal query and get the hint link detached.

Estimated scope (2026-06-20): ~9 964 movie matches + ~377 series matches (≈3.4 % of all linked matches; of those 4 316 are leading-zero numerics). Detached resources show as un-enriched and re-resolve correctly on the next `enrich run` since the cache-hit guard now rejects the poisoned `tmdb.query` rows.

## Precision first

The owner's rule for matching (2026-12-22): cut false matches as far as possible; the AI fallback picks up the rest at the end. Before it, about 30 % of the live movie and series links were false (a 1/64 prod slice ×64: ~232k false, ~549k legit).

Six rules follow from a measurement on that slice. Five of them are precision rules in `title_match.go` (`precisionRules`), judged in `searchAllMappers` after `IsRejectableMatch` on every mapper's match. They judge a torrent file's search keys only: its own title, and the keys it borrows, a folder title from `path_titles` and an AI candidate (fresh or locked, or a title from the pack analysis). A rejected match is a miss for that mapper: the chain goes on to OMDB and Kinopoisk, then to the next key and the AI fallback, as for any miss. Each rejection logs `rejected a match by a precision rule` with `rule=<id>`, `mapper`, `title` and `resolved_id`, so Loki can count them per rule. `LookupByTitleYear` (LLM recommendation titles, `services/recommendations`) passes no key and is not judged: a recommended `<Saga>: <Part>` against the catalogue's `<Saga>: <Part> Part One` would fall to E, and the rules are not measured there (`TestLookupByTitleYear_NoPrecisionRules`). The sixth, H, sits in `enrichMediaInfo`.

| Rule | What is rejected | False links removed | Legit links lost |
|---|---|---|---|
| LS | A low-signal Latin query (digits, 3 characters or fewer, a code; `isLowSignalQuery`) for a **movie**, unless the query year is within ±1 of the match's. Series are left alone (5 legit SxxExx pairs). | 55 pairs, ~19.3k | 0 |
| O | An OMDB match for a query with a non-Latin letter. | 9 pairs, ~0.6k | 0–1 pair |
| EPy | A TMDB or OMDB match through a folder title or an AI candidate for a **movie** file whose stored parse (`Metadata`, after `dropSharedFolderEpisodes` and `numberSiblings`) has an episode number, unless the year confirms (±1). The own key and Kinopoisk (no type; it rightly answers with the series) are left alone. | ~12k beyond the others; 11 of 173 labelled AI answers | 0 |
| H | A hint video id (`Enrich(hint)`, AI Discover) for a pack of more than one movie: `lookupByHint` stamped it on every film with no title check. A single movie and a series keep it. | one id on 3+ films: 6 packs, 137 slice links, ~8.8k, 37 false labelled pairs; smaller fans in packs: 43 links, ~2.8k, 3 false labelled pairs | fan of 3+: 0; smaller fans: 3 pairs (a film with its sample, episodes typed as films), 34 unlabelled |
| Y | A **movie** match whose year and the key's (for an AI candidate, the candidate's) are both known and more than 1 apart: remakes, extras, dates read as years. A title of two or more words equal to the match's (title or original) may be 2 years off, a festival year against the release date (added after the holdout, below). Series are left alone: their year is often a season's. Since 2026-12-30 the judge is asked about what only this rule refuses ([Another year](#the-judge)). | ~10.9k beyond the others | ~2.4k in the design; ~1.3k after the 2-year exemption (a year read out of a title number, extras dated by their own release) |
| E | A match whose closer name (title or original title) is the query plus more words (`<Show>` → `<Show>: The Movie`), unless the query is the part after the name's first separator (`<Brand> - <Part>`). Latin queries of 2+ words and non-Latin queries that are not low-signal; one Latin word stays on `singleWordMatch`. The subtitle head (`<Show>` → `<Show>: <Subtitle>`) is not exempt. Series are judged too, at a worse ratio: of the pairs E removes, 7 false and 5 legit labelled series pairs (movies 77 and 16); on the holdout 5 and 3 (movies 32 and 8). | ~21k Latin + ~11.8k non-Latin beyond the others | ~4.8k (18 pairs) |

How to read the numbers. They are the design measurement: a 1/64 slice of prod links, each cached hit of each key replayed through `mapMetadata` with the real predicates, the pair labels scaled by link count ×64. "Beyond the others" counted the full proposed set, which also held F and K (below). The labellers were not independent: one model, one dataset, and one of the four label files was a script with per-class defaults, so the 94–100 % agreement is partly shared defaults; no pair was checked by a person, and the rules were chosen and measured on the same labels. A few large packs carry most of the weight of EPy, H and the folder classes, so those numbers are wide.

Replay of the implemented code (same slice, same labels, `zz` probe calling `precisionRules`): LS, O, Y and E decide every one of the 36,269 cached hits as the design probe did. EPy reads the stored parse instead of a fresh one and fires on a different set of rows (572 both, 597 probe only, 777 implementation only). The five rules together (LS+O+EPy+Y+E, without F and K) remove 183 false and 24 legit labelled pairs, ~121k false and ~6.9k legit prod links (26 legit pairs and ~8.0k before the 2-year exemption of Y). 429 of the 2,121 slice links they detach re-link to another cached match, mostly still wrong; counting those as still linked, ~98k false and ~6.3k legit. The false share of live links goes from 29.8 % to 17–20 % before H, before the false links the AI adds back (estimated, not measured, ~6 % of fresh calls) and before any re-enrichment of stale links. On the 173 labelled AI answers, legit share 62 % → 80 % (one legit answer lost to Y, its candidate year was wrong).

Holdout. A second labeller, who had not seen the design labels but did see each pair's rule ids, labelled 100 of the 995 pairs the set removed (drawn at random) and 150 of the pairs it keeps in the affected classes. Removed: 78 false, 18 legit, 4 unsure; by rule E 37 / 11 / 3, Y 18 / 7 / 1, H 14 / 0 / 0, LS 10 / 0 / 0, EPy 5 / 0 / 0, O none drawn. Weighted by links, one pair of 510 numbered scene files on one id dominates; without it 86 % of the removed links are false, 11 % legit. Where a file's own title of two or more words equals the match, Y removed more legit than false (5 legit, 4 false, 1 unsure; 3 of the legit 2 years off), which is why such a title may now be 2 years off; that brings back 11 slice pairs, 5 labelled legit, 0 false, 6 unlabelled. With it the removed sample is 78 false, 15 legit, 4 unsure, and Y 18 / 4 / 1. The exemption was found on the holdout, so the holdout does not test it. Kept: 124 legit, 21 false, 5 unsure; 16 of the 21 false are in two classes, a Kinopoisk match for the file's own title (8 of 13 pairs; K, below, is aimed at it) and a one-word title (8 of 44). Labelling 100 pairs bounds the legit share of the removed pairs only loosely (95 % interval 12–27 % before the exemption); one model labelled both rounds and no pair was checked by a person.

Regression coverage: `TestPrecisionRule`, `TestSearchAllMappers_PrecisionRuleContinuesChain`, `TestLookupByTitleYear_NoPrecisionRules` (`title_match_test.go`); `TestPrecisionEPy_BorrowedKeys`, `TestPrecisionY_CandidateYear`, and through `Enrich` `TestEnrichPrecisionEPy_StoredParse` (a folder over two videos gives neither an episode), `TestEnrichPrecisionH_HintForOneWork` and `TestEnrichPrecision_RefusalKeepsPack` (`precision_test.go`; no resource there may end in Error).

Not done yet:

- **F** (a folder-title match needs the folder's own year within ±1, or a release-root folder with release tags or a disc layout) and **K** (a Kinopoisk match for a Latin-only query must equal or be contained in the query unless the year confirms). Both rely most on the AI picking the work up again (F: ~42.6k false for ~1k legit beyond the others; K: ~14.8k false for ~7.6k legit) and wait for a measured AI pickup on detached keys, per link, with a pass threshold set in advance.
- **Stale links.** The rules decide new matches and the cached keys a re-enrich replays; links stored by older code (~517k false prod links in the stale folder and guard classes) go only when their resource is enriched again. A non-forced re-enrich deletes a link the current code does not reproduce, but for one `keepEarlier` keeps; it has to be spread over days under the Kinopoisk quota, and `--force` must not be used (live TMDB searches and an AI call for every key). `cleanup-matches` judges only a row's own title and does not apply these rules.
- The extra lookups. A refused match sends its key on to OMDB and Kinopoisk, which TMDB's match used to spare; the cost to their daily quotas is not measured. A spent Kinopoisk quota is a silent miss, so it can starve Kinopoisk-only matches of other resources.
- Labelling by a person. Both label rounds were by one model; the holdout saw the rule ids.

## The judge

A found entry can still be another work: a film that shares the folder's title, another part of the franchise, a film for an episode. So a match that is not sure goes to a short AI call that says whether the entry is the work in the file, and only "right" links the row (`services/enrich/judge.go`, 2026-12-22).

**What is sure.** A hint (the visitor named the work), or a TMDB match for the file's own key: two or more words that are the entry's title once squashed (`squashTitle`), both years known and at most 1 apart (`matchCase.sure`). On the labelled links those were right 82 of 82, 14 of them series, and 38% of the searched links (weighted) are sure. A movie's own key is what its file name parses to: `parseItem` titles a numbered or untitled file by its folder ("Quiet Ferry (2001)/05 - Lamps of Gullhaven.mkv" is searched as "Quiet Ferry"), and such a match is doubtful (`namedByFile`). A series is the whole torrent, so its root folder's title is its own. Everything else is doubtful too: a folder title, an AI candidate, OMDB, Kinopoisk (upgraded to TMDB or not), one word, a part of the name, no year.

**What is sent.** The file's path (a series: its first episode's; the last 1,024 bytes of a longer one, which is also what the verdict is stored under; line breaks become spaces), film or series (what TMDB has the entry as; the row's type when it does not know it and for a link the row had before), the entry's title, original title (not of a link the row had before: it is not stored) and year, and the first 200 characters of its plot. The model, timeout and provider are the fallback's. An upload and a private torrent are not judged (next section): their link is written as found unless a verdict is stored. Without an AI resolver every link is written, a judge's stored verdict or not. In neither case is one a row had before and keeps for its year alone (`byYear`), but on a stored "right", nor a film of another year (below), without a resolver not even then; the length check's still holds.

Of a disc's nameless stream the judge is told the disc's folder instead, "/<Film> 2018" or "/<Show> 2018/Vol.2", if the name has the entry's year (`foundLink.asked`). Without the year it believes any film of that title: told the folder all the same, it let 14 of 165 wrong entries through, with the year 2 of 180.

| Answer | Link | Stored |
|---|---|---|
| `right` | written | yes |
| `wrong`, `unsure` | none: the row stays without metadata | yes |
| no answer (timeout, provider error, spent credit, a word that is none of the three) | written, as without a judge | no: the next enrichment asks again |
| no answer about a film of another year (below) | none | no: the next enrichment asks again |
| refused, then no answer to the second look | none, as refused | no: the next enrichment asks again |
| no answer under `--force`, with a verdict stored earlier | what that verdict says | the earlier one stays |

**The second look** (`judgeAgain`, 2026-12-27). A film often goes by its title in one country (`Still Boat 2001 WEB-DL.mkv` for "Quiet Ferry"), and the entry's title and original title do not tell that. So a link refused although the file's own name (a disc's stream: its folder's) has the entry's year is asked about once more, with up to 30 of TMDB's alternative titles on a line of their own (`Other titles: …`), and the second answer is the verdict. A film's row is told as a film then: a mini-series in one file has a film's name, and TMDB's "series" had it refused. With no such titles and nothing else to tell the first answer is the verdict. When TMDB (5 s) or the second call fails, the link is not written and nothing is stored, so the next enrichment asks again; a verdict stored earlier decides, as under `--force` below. The second looks begin once every link has its first answer and take what is left of the 5 minutes. A verdict stored earlier is not looked at again without `--force`. A second look costs what the first does, plus one or two TMDB requests.

**The entry's type and the disc's folder** (2026-12-30). Links labelled blind, asked the old way and the new one, `claude-haiku-5-5`; the numbers are those let through:

| | right | wrong |
|---|---|---|
| discs, refused before: 605 links, 20 of them unclear (0 → 2) | 5 → 89 of 172 | 3 → 10 of 413 |
| film rows with an entry TMDB has as a series, refused before: 130 | 1 → 93 of 95 | 0 → 2 of 35 |
| the same, accepted before: 34 | 24 → 23 of 26 | 6 → 4 of 8 |
| episodes with an entry TMDB has as a film: 58 | 6 → 10 of 12 | 18 → 0 of 46 |

The year for the folder and the film for the second look were chosen on part of these. On the 148 links asked about after that, all refused before, 64 of 74 right ones and 5 of 68 wrong ones are let through. The numbers below are from before the change.

The titles are not given at once, and not without the year. Two samples, `claude-haiku-5-5`: 449 labelled links of all kinds (364 right, 73 wrong), of which the first call keeps 344 right and writes 10 wrong; and 135 links prod's judge had refused on 23–27 December with the entry's year, give or take one, in the path (57 right, 69 wrong, 9 unclear, labelled before the run), of which the first call now writes 5.

| | 449 links: right, wrong written | 135 refused: right, wrong, unclear written |
|---|---|---|
| no other titles | 344, 10 | 5, 0, 0 |
| other titles in the first call | 346 (8 more, 6 others lost), 9 | 33, 9, 5 |
| a second look, the year in the path, give or take one | 351, 10 | 35, 9, 5 |
| a second look, the same year in the path | 350, 10 | 34, 6, 5 |
| **a second look, the same year in the file name** | **350, 10** | **32, 4, 5** |

So of what the second look brings back about one in eight is wrong, more than among the judge's other links: the rule was chosen for the fewest wrong ones, on these same samples. On the fresh links a year apart was another work three times of four; a year in the folder alone lets in the extras of its film.

**Another year** (`resourceRun.apart`, 2026-12-30). A film that only rule Y refuses is not lost at once: the first one a row's search met, by the file's own title or a folder's, goes to the judge if the row has no link in the end (`offerEarlier`). The year in a name is often a disc's, a broadcast's or a mistake, and more often that of a remake or a sequel, so only a "right" links it, now or stored earlier: no answer, no call left of the 64 or a torrent that is not public mean no link, and so does a missing AI resolver, a stored "right" or not. Such a link does not count as one the row had before, so an enrichment whose search fails to find the film again loses it until one finds it. These films are the last to take the judge's calls. One entry a row is asked about here: where a link the row had before is, the film waits for the next enrichment. Not put up are an entry rule E refuses too, one only an AI candidate or the pack analysis found, one for a file with an unreadable title or no year but a date's (`isGarbageTitle`, `clipDateRe`, as for the earlier links), and one a path title found that the folder's other files do not bear out (`rejects`).

Measured on 393 such links, one a torrent, labelled blind by a model before the calls, `claude-haiku-5-5`, half of them kept for a single check at the end. Let through:

| | right | wrong | unclear | right among those written |
|---|---|---|---|---|
| torrents enriched since 27 December: 234 | 58 of 90 | 5 of 140 | 2 of 4 | 89% |
| torrents enriched before 22 December: 159 | 39 of 53 | 7 of 105 | 1 of 1 | 83% |
| of both, the half kept for the end: 196 | 53 of 77 | 7 of 117 | 2 of 2 | 85% |

So about one in seven of these links is not known to be right, more than among the judge's others. Most of the wrong ones are a newer film of the same title or the next part, which the search did not offer. Asked the same once more, the judge changed its answer on 5 of the 393, so a second "right" would sort out one wrong link. Telling it a disc's folder instead of the stream brought nothing either: of 112 discs' links, 34 of them right, 22 right and 6 wrong were let through, against 25 and 5. The numbers leave out adult torrents and entries. The sample was replayed with the answers in prod's cache, so films a new search would find are not in it.

There is no second search after a `wrong`: the next mapper or candidate is not tried, which keeps the calls at one or two per entry. Three kinds of row have more than one entry to ask about: one that had another link before (`keepEarlier`), one whose search met a film of another year (above), and a film of a pack, up to three titles and those calls for each entry they find: [A pack as a whole](#a-pack-as-a-whole). Failures log one Warn per resource (`ai_enrich: judging failed for some links`), whose error says what failed first: the call, TMDB's other titles, the link's write or the verdict's. A judged link logs one Info (`ai_enrich: judged a link`, with `verdict`, `video_id`, `resource_id`, `title`, which is the row's, `entry`, the title found, and `stored`). A link the database refused is not written, and the resource is still `Done`: the next enrichment tries again. An entry's `movie_metadata` / `series_metadata` row is written together with the link, so a refused entry leaves none.

**When.** The calls of one resource run 8 at a time after all its rows are mapped. `Enrich` waits for them at most 3 s and returns with the resource `Done`; the rest goes on in the background and writes each link as its answer comes, a series' episodes after it. The calls have 5 minutes in all (each round of the pack analysis and the one for the earlier links have their own 5); one cut off by that is a failed call. A pod that stops in between loses the open answers, and those rows stay without a link until the next enrichment, which no longer knows of one they had before (`keepEarlier`). An answer for a row a newer enrichment has replaced, or for a purged resource, changes nothing: a link is written to the row as it was read, by its id and `created_at`, and a verdict needs the `media_info` row. A newer row of the same file has the same id: the Stremio addon knows a title without metadata by it (`docs/stremio.md`, "The trial title"). `enrich run` waits for the background (`Enricher.Wait`) before it exits.

A picture asked for before a late link is written (the thumbnail, or the brand banner on the share card) stays in the poster service's memory for 5 minutes under a key without the match. A pod that served it in that time also serves it under the new `?v=<match>` URL, and browsers and the edge then keep it there for a day. Accepted: it takes a judge slower than 3 s and both requests on one pod within those minutes, and the picture is the resource's own frame or the banner.

**Bound.** At most 64 links per enrichment, those about the pack analysis' finds included, with a second look or not. Rows beyond that get no link, but for the one they had (`keepEarlier`), and a Warn says how many (one a round, when the pack analysis goes on; none for the films of another year); the next enrichment takes the stored verdicts and asks about the next 64. Under `--force` it asks about 64 again, and beyond them the stored verdicts decide.

**Storage.** `ai_enrich.verdict` (migration 85), one row per resource, path and video id: `verdict` 1 right, 2 wrong, 3 unsure, and `model`, free text naming what gave it: the AI model, or `duration` for [the length check](#the-length-check). A judge's stored verdict is used without a call; `--force` asks again and falls back to it. Re-enrichment keeps the rows, since it replaces `movie` and `series` rows but not `media_info`; deleting `media_info` (a ban, a deleted upload) removes them by cascade. A change of the prompt or the model does not ask again on its own.

Measured on the 1,057 labelled prod links of "What is searched at all", weighted, with `claude-haiku-5-5` and thinking disabled, as prod runs it: precision 99.0% (90% interval 98.4–99.5) against 95.7% without the judge, and 92% of the originally right links kept against 94%. With adaptive thinking 99.1%. An independent check on playback durations: of 166 links the judge called right, 162 match the film's runtime. A link costs $0.0001 and takes 0.8 s in the median, 0.9 s at p90. Not measured with other models, the default `claude-haiku-4-5` and OpenAI included; the prompt (`judgeSystemPrompt`) is the measured one, so a change of its wording needs a new measurement.

Tests: `services/enrich/judge_test.go`.

## A pack as a whole

In a pack of films the folder has the collection's name and the files a number, a short or a translated title, so one file name often does not tell the film. One AI call that reads the whole file list can (`services/enrich/pack.go`, 2026-12-22). It gives search titles and nothing else: the entry comes from the mappers, and the judge confirms it.

**When.** Media type `MovieMultiple`, an AI resolver, the torrent public and neither adult, sport nor a course, and at least 30% of its video files with film signs (`hasFilmSigns`, samples left out as everywhere). It runs in the judge's background work, once that has answered, and only when a film row is still without a link: missed, not searched for lack of film signs, or refused. The 3 s `Enrich` waits cover it. In such a pack the per-file fallback is not used; packs below the 30% keep it.

**What is sent.** The files' paths, numbered from 1 and grouped by folder: the first 300, fewer when the list reaches 60,000 bytes, with line breaks in names turned into spaces. The call has its own limits, 16,000 tokens and 2 minutes, instead of the resolver's. An answer cut off by the token limit is a failed call; a field of an unexpected type costs that field alone.

**What is used.** Of the works the model reports, the films. A row whose file is in one is searched by the name as the files write it, the original title and the title, in that order, with the year when it comes from the name or from certain knowledge. They are AI candidates (`runCandidates`), under the same precision rules, and what they find is a weak match: a stored verdict or the judge decides, then [the length check](#the-length-check). The titles are searched one a round, and the judge answers between the rounds: a film that has its link is done, one whose entry was refused goes on to its next title. The judge is not asked about an entry again in a later round of one enrichment. Series and skipped files get nothing: on series the same scheme was wrong 19 times, so they are not covered. The model's own doubt (`sure`) is stored and not used.

**Storage.** `ai_enrich.pack` (migration 86), one row per resource: `works`, films and series both, with their files by path, and `model`. No works is an answer too. A stored answer is used without a call, so the daily refresh has the same links at once; `--force` asks again and falls back to it. A failed call stores and links nothing, and the next enrichment asks again. The row goes with `media_info`, as the verdicts do.

Each analysed pack logs one Info (`ai_enrich: analysed a pack`, with `resource_id`, `shown` and `files`, `films` and `tv`, `rows`, those without a link, `found`, how many of them an entry was found for, and `stored`); a failure one Warn (`ai_enrich: pack analysis failed`).

Measured on 400 labelled packs with `claude-haiku-5-5` and no thinking, which a forced tool call skips: of 213 film links 203 right, none wrong and 10 the labellers could not tell or did not see. It finds 71% of the films in such packs, the search by file names 64%. About 25% of the packs pass the gate. A call takes 1.0 s in the median, 1.4 s at p90 and 12 s at worst, and costs $0.0002. Not measured with other models. The prompt and the tool (`packSystemPrompt`, `packTool`) are the measured ones, the order of the tool's properties included.

Tests: `services/enrich/pack_test.go`.

## The length check

A film's runtime is known (TMDB's `runtime`, stored in `tmdb.info.metadata` for practically every film), and so is a video file's length once content-prober has read it. When the two do not agree the link is wrong, whatever found it, the judge included (`services/enrich/duration.go`, 2026-12-22).

**The rule**, d the file's minutes and r the film's. The link fits when any holds:

| | |
|---|---|
| 0.85 ≤ d/r ≤ 1.4 | the film, or an extended cut |
| 0.45 ≤ d/r ≤ 0.6 | one file of a film in two |
| \|d − r\| ≤ 3 | a short |
| 0.45 ≤ d/r ≤ 2 | a file named as the film: the row's title and year are the entry's (`squashTitle`, the year to the digit) |

Measured on 192 real plays of linked films: of 162 links from reliable classes 160 fit, of 30 from unreliable ones 3. So it costs about 1% of the right links it looks at. The last row was added on 2026-12-23, before the first deploy: of 1,620 films played in two weeks under the film's own title and year, the first three rows refused 32. In 31 of them the file is 0.6 to 0.85 of the runtime, 26 of those being torrents of three fresh releases whose runtime on TMDB was off; the last one was a namesake short, 11 times shorter. A fit is weak evidence, films are often equally long: it confirms nothing and is not stored.

**No opinion**, and the link stays: an unknown length or runtime, an entry without a `tmdb.info` film row (a Kinopoisk id, a film nobody fetched from TMDB; the check asks TMDB nothing), a file of a disc, which is a slice of the film (inside a `VIDEO_TS` or `BDMV` folder, or a `.vob`, `.m2ts` or `.mts` without it), any other MPEG stream (`.ts`, `.mpg`, `.mpeg`: ffprobe misreads one joined from parts, whose timestamps start again), and a file without a movie row of exactly its path: a trailer played beside the film must not cost the film its link. Files of one title share a row, and it stands for the first of them at least half as large as the largest (`mainFile`), so not for a trailer that comes first. A row written before that rule (2026-12-22) may still stand for one; playing it takes the film's link, and the next enrichment gives it back, for the verdict is on the trailer's path. Series are not checked: 3 of 10 right ones fail the rule.

**At playback.** A stream's start probes the file anyway (`jobs/scripts/action.go`, `streamContent`); after a successful probe `CheckDuration` runs in the background and neither delays nor fails the start. The page being opened still shows the old title. The resource's own picture, made only where there is no poster, waits for the check. The check holds for every resource, uploads and private torrents too: nothing leaves the service.

**After an enrichment** (`probeLinks`). Most films are never played, so the links most often wrong are checked without waiting for it: a movie link found through a folder's title, an AI candidate or the pack analysis, or for a row without a year, and one the row had before or of another year (`offerEarlier`): `trustWeak`. Without the last two kinds they are 5% of the links and 54% of the false ones that survive the judge. Once such a link is written, by the judge or at once where nobody judges it, the file's length is asked of content-prober the way the thumbnail does it (export with internal claims, download URL, `~cp`) and the same rule applies. Sure links, a hint's and own titles with a year are left to playback, but for a film of another year. The limits, because a probe starts the torrent and a cold one may have no peers:

- only in the web server (`Enricher.ProbeLengths`, set in `serve.go`): `enrich run` and the other commands go through thousands of torrents;
- only a public torrent, the answer that also lets it go to the AI provider (`isPublic`); a link to a media file counts as one;
- the files of a resource one after another, 8 at most, those with nothing to compare included, 60 s each, and none after the first that fails: a cold swarm fails for all;
- 4 resources at a time in a pod. With all four taken the resource is skipped, not queued.

`Enrich` does not wait for it. A file with nothing to compare, no runtime or a disc's file, is not probed. Each resource logs one Info (`enrich: probed the files of weak links`, with `resource_id`, `files` and, when it stopped early, `cause`), a skipped one `enrich: no slot to probe a weak link's file`. The next enrichment of the resource probes again: content-prober keeps an answer in Redis for 7 days by infohash and path, so that is cheap and shared with playback; a broken file's failure it keeps for an hour, and a probe that ran out of time not at all, so a cold torrent costs up to 60 s of a slot each time.

**Not measured:** what the probes gain in production, that is how many weak links' torrents are alive enough to answer in 60 s and how many false links go that way. The two log lines are there to count it.

**Storage.** A mismatch is a row in `ai_enrich.verdict`, `wrong` with `model = 'duration'`, over the judge's if there was one, and a judge's answer that comes later does not replace it; then the link of that file goes, if it still points to the same entry. From then on the verdict alone decides: the file is not linked to that entry again, for a sure match, a hint, under `--force` or without an AI resolver, and the judge is not asked. `link` logs it as a judged link with `stored`. Another entry for the same file is a new question. Nothing takes the verdict back but the end of the `media_info` row: after a corrected runtime on TMDB, delete the row by hand and enrich again.

A removal logs one Info (`enrich: unlinked a film the file's length does not fit`, with `resource_id`, `video_id`, `minutes`, `runtime`), a failure one Warn (`enrich: length check failed`). The file then has no video id (`models.ResolveVideoFromResourcePath`), so finishing it marks no film as watched; see [user_video_status.md](user_video_status.md). The resource's page, share card and poster show another linked film of the torrent if there is one (`models.GetMovieWithMetadataByResourceID`).

Tests: `services/enrich/duration_test.go`, `jobs/scripts/duration_check_test.go`, `enrich_probe_lengths_test.go`.

## AI privacy

An upload (`models.UploadPrefix`) and a private torrent never go to the AI provider (`isPublic`); the mappers are searched for them as usual. Private is rest-api's answer (`LookupResource(...).Private`), asked once per resource and only right before its first AI call, the judge's included, so nothing is asked without a resolver or when every match is sure or has a stored verdict. A pack read as a whole asks too when a row is left without a link, its answer stored or not, so does a row that is offered the link it had or a film of another year, even when no AI call follows, and so does a weak link in the web server, for [the length check](#the-length-check) probes only what may go to the AI. A failed or empty answer counts as private. Adult torrents do not get that far: the resource gate above.

## Adult-content prefilter

Adult releases (porn studio sites, JAV codes, explicit keywords, Chinese uncensored markers, Russian explicit verbs) are never enrichable through TMDB/OMDB/KPU and were filling the `ai_enrich.query` negative cache with ~30% pure waste (2026-05-11 telemetry: 693 of 2333 cache rows match by `parsed_title` alone, with the full-path Go-side check catching more).

The resource gate (`resourceRun.noSearch`, "What is searched at all" above) stops them when `TorrentInfo.Adult` fires on any path segment of any file of the torrent. This skips the mappers, the Claude call **and** the `ai_enrich.query` write.

The `Adult` flag is set by patterns in `services/parse_torrent_name/main.go`:
- Adult studios / sites (Blacked, Brazzers, MyLF, OnlyFans, Manyvids, Hegre, JulesJordan, NubilesPorn, Stickam, Voyeur-russian, etc.)
- Explicit English keywords (porn, hentai, gangbang, stepmom/sis, creampie, hotwife, gloryhole, etc.)
- JAV studio code + numeric serial (`ABP-123`, `IPVR-00265`, `FC2PPV-1311003`, `SSIS-xxx`)
- BBC = "Big Black Cock" paired with an adult anchor (`bbc cock`, `bbc hungry`, `bbc treat`) — `BBC News` etc. don't match
- OnlyFans abbreviation `of - ` at the start of a title
- Bestiality phrases (`art of zoo`, `dog sex`, `zoo fuck`)
- Cam-girl "bate" + 6-digit timestamp convention (`bate 090607`)
- Russian explicit verbs (трах-, еб-, инцест, шлюх-, минет, дрочи, кримпай, пизд-, сперм-) with a non-Cyrillic prefix guard so `страх` (fear) doesn't false-match `трах`
- Chinese uncensored / leaked markers (`无码`, `無碼`, `流出`, `内射`, `中出`, `探花`, etc.)

Regression coverage: see `services/parse_torrent_name/main_test.go` adult-content section — 35 cases, half positives (one per pattern class), half negatives (mainstream titles that merely contain a trigger word, e.g. BBC News, Naughty Dog, Страхование жизни) that must NOT trip.

The system prompt carries a duplicate "adult is out of scope" rule (`services/enrich/ai_resolver.go`) as second-line defense for paths that slip past the parser. Even if the parser misses, Claude returns `candidates: []` and the negative result is cached cheaply.

## Per-resource AI budget

A single `enrichMediaInfo` call can iterate dozens of files (`MovieMultiple` packs, mis-classified episode packs with sameTitle=false). Without a cap, each file with a unique parsed_title fires its own Claude call — for a uniformly-unenrichable pack (5 JAV files in `ipvr00265-1..5`, 17 cartoon episodes mis-classified as movies) that is N tokens spent learning the same negative answer N times.

A pack read as a whole ([above](#a-pack-as-a-whole)) does not use the fallback at all; this is for the packs with fewer film signs. `resourceAIBudget` is a one-shot exhaustion flag for the fallback (the judge has its own cap, above), scoped to the enrichMediaInfo run:

- Created once, shared by the movies loop AND the series block.
- Lives in `resourceRun`, what the rows of one run share.
- `tryAIFallback` checks `budget.available()` at entry and short-circuits when exhausted.
- A successful AI hit returns early and never reaches the exhaustion branch (so legitimate multi-resolve packs still get full AI on each file).
- A miss — empty candidates OR candidates that produced no mapper hit — calls `markExhausted()` so all subsequent files in the same resource skip AI.

The non-torrent flow `LookupByTitleYear` calls `searchAllMappers` directly, with no budget and no precision-rule key (no path → no AI).

The mapper loop is fault-tolerant: a single mapper returning an error (e.g. OMDB "Request limit reached!" on a free key) is logged and skipped instead of aborting the chain. When every path fails the row is a miss, whatever the mappers said: the rows after it are searched, and the resource ends `Done`, the first mapper error of a row without a match in `media_info.error` (the request's URL, which holds the API key, left out; `TestEnrichMapperError`). The next load of the torrent a day or more later asks again and clears it, except for an upload that was kept, which is not enriched again; `enrich run --force-error` takes the library's resources with an error, whatever their status; one that was only streamed has no `torrent_resource` row and needs `--id`. Until 2026-12-27 a mapper's error put the whole resource in `Error`, which nothing retries on its own: 14,042 resources by that day (Kinopoisk 8,933, OMDB 4,785, TMDB 324), 56 of them from Kinopoisk's 502-504 answers on 2026-12-26. Those rows stay in `Error` until such a run. The providers' HTTP client waits 20 s for an answer, and after three requests in a row to a host that waited 10 s or longer in vain it fails the next ones at once for a minute (`outageGuard`, `outage_guard.go`): a visitor waits for every title of a pack. The mappers' stored queries answer all the same.

A spent Kinopoisk Unofficial quota (HTTP 402, also 429; resets daily) is a miss inside the mapper (2026-12-20), without a trace in `media_info.error`, which would otherwise mark every title no mapper has on a day the quota is out: it logs a Warn (`kinopoisk unofficial quota exhausted, counted as a miss`, with the title/year or kp_id and the status in `error`) and returns a miss without writing `kinopoisk_unofficial.query`. The resource ends `Done`, so it is enriched again on its first visit at least a day later; it resolves once such a retry lands before that day's quota runs out, which nothing guarantees while the quota is spent daily. Every other upstream failure, KPU 5xx included, is a mapper error as above.

## Why candidates instead of an IMDB id

| Approach            | Pros                                | Cons                                                     |
|---------------------|-------------------------------------|----------------------------------------------------------|
| Claude → imdb_id    | One step                            | Knowledge cutoff: 2026+ films are unknown to Claude      |
| Claude → candidates | No cutoff; same recall as TMDB/etc. | One extra round of TMDB.Map per candidate (cached)        |

The pivot to candidates lifts the cutoff barrier entirely. Claude's job becomes "what real script is this transliteration of", which is a pattern-recognition task it can do regardless of whether the actual film is in its training set.

## No bespoke cache

Earlier iterations stored every AI outcome in `public.ai_enrich_resolution`. We dropped it because the table didn't carry its weight:

- **`TryInsertOrLockMediaInfo` already gates re-runs.** A `Status=NoMedia/Error` resource is filtered out before `mapMetadata` is even called, so without `--force` (`--force-error` for Error) Claude is never re-asked for it. `Done`, `Forbidden` and `Processing` rows are taken again once their `updated_at` is a day old: the daily refresh, a lifted ban (no event announces one; while the ban holds the run stops at rest-api's 403 before any mapper), and a run that died before its final write.
- **`--force` should re-ask Claude.** The whole point of force is "ignore caches and re-fetch". A negative-cache row that says "Claude said no last time" defeats this — a film that wasn't on TMDB last week might be there today, and the user invoking `--force` expects a fresh round-trip.
- **TMDB.query and KPU.query already cache the per-(title, year) miss/hit.** Once Claude's `"Медный кит"` candidate hits TMDB and resolves to `tt9000005`, that result lands in `tmdb.query` automatically. The next torrent with the same parsed title pays one Haiku call (memoised in `ai_enrich.query`) and zero TMDB API calls, because the candidate-search piggy-backs on the existing cache.
- **Race protection lives in `media_info`.** The claim takes the row `FOR UPDATE SKIP LOCKED`, but that lock lasts only the claim's transaction; for the run itself a second claimant is kept out by the claimed row's fresh `updated_at` (set on insert and by the trigger on the claim, untouched until the final write) for the 24 h `expire` Enrich passes. Web runs end at 30 min and the longest CLI run seen took 24 min, so two parallel enrichers on the same hash never both reach AI. `--force` on an existing row skips the claim and is not covered.

What we'd lose in audit (which model resolved which torrent) is recoverable from logs.

## Configuration

The feature is off by default. Enabling requires `ANTHROPIC_API_KEY` or
`OPENAI_API_KEY` (shared with AI recommendations). Anthropic takes precedence
when both keys are configured. Selection is configuration-only; API errors do
not switch providers. See [AI provider selection](ai_recommendations.md#ai-provider-selection).

| Flag                          | Env                          | Default                      | Meaning                                                  |
| ----------------------------- | ---------------------------- | ---------------------------- | -------------------------------------------------------- |
| `--ai-enrich-enabled`         | `AI_ENRICH_ENABLED`          | `false`                      | Master switch for the fallback, the pack analysis and the judge |
| `--ai-enrich-model`           | `AI_ENRICH_MODEL`            | (provider default)          | AI model id                                           |
| `--ai-enrich-max-candidates`  | `AI_ENRICH_MAX_CANDIDATES`   | `3`                          | Cap on (title, year) suggestions per call                |
| `--ai-enrich-timeout-seconds` | `AI_ENRICH_TIMEOUT_SECONDS`  | `30`                         | Per-call timeout (the pack analysis has its own, 2 minutes) |
| `--anthropic-api-key`         | `ANTHROPIC_API_KEY`          | `""`                         | Shared Anthropic key                                     |
| `--anthropic-effort`          | `ANTHROPIC_EFFORT`           | `""`                         | Shared `output_config.effort`; empty for Haiku 4.5       |
| `--anthropic-no-thinking-models` | `ANTHROPIC_NO_THINKING_MODELS` | `""`                    | Shared; models sent `thinking: disabled`                 |
| `--openai-api-key`            | `OPENAI_API_KEY`             | `""`                         | Shared OpenAI key                                        |
| `--openai-base-url`           | `OPENAI_BASE_URL`            | `https://api.openai.com/v1`   | Responses API base URL                                   |

The shared `ai_client.Client` is constructed by `services/ai_client.New`.
Both recommendations and enrichment use it. Enrichment calls a forced tool
(`return_candidates`, the judge `report`, the pack analysis `report_works`), translated by the adapters into Anthropic `tool_use` or
OpenAI Responses `function_call`. Candidate validation, mapper lookup and DB
cache semantics stay shared. The default model is `claude-haiku-4-5-20251001`
for Anthropic and `gpt-4.1-mini` for OpenAI; an explicit `AI_ENRICH_MODEL`
overrides it and must belong to the chosen provider. On Anthropic it must
also accept a forced tool call — Claude Haiku 4.5 or 5.5, not Sonnet 5.5 or
Opus 5.5 (see [Claude 5.5 models](ai_recommendations.md#claude-55-models)).

Regression coverage: `services/enrich/ai_provider_test.go` exercises the OpenAI
HTTP request, model resolution, native-script candidates and nullable years.
The latency and token measurements below describe Anthropic, not OpenAI.

## Cost & latency

The judge's cost and latency are in [its section](#the-judge), the pack analysis' in [its own](#a-pack-as-a-whole). The fallback's latency is paid only on the miss path: ~95% of releases resolve via TMDB/OMDB/KPU and never reach it. Haiku 4.5 returns in roughly 0.5–2 s for this single-shot, low-output prompt. Each AI hit then triggers up to `max_candidates × len(mappers)` extra mapper search calls, but TMDB and KPU cache misses internally so the second torrent of the same parsed title re-uses those caches.

Token cost per call is dominated by the system prompt (~1.6k tokens, identical across calls — caches well) plus the filename (~30 tokens) and ~100 tokens of output.

## Worked example: `Mednyy.kit.2026.iT.WEB-DLRip.AVC.mkv`

```
TMDB.Map("Mednyy kit", 2026)                  → nil (no result for transliteration)
OMDB.Map(...)                                 → error "Request limit reached!"  (skipped)
KPU.Map("Mednyy kit", 2026)                   → nil
AIResolver.SuggestCandidates(...)             → [
                                                  {title: "Медный кит",       year: 2026, lang: "ru"},
                                                  {title: "The Copper Whale", year: 2026, lang: "en"}
                                                ]
TMDB.Map("Медный кит", 2026)                  → tt9000005  ✓
movie_metadata: "The Copper Whale" / 2026 / poster / plot / rating 7.0
```

## Abuse cleanup

`ai_enrich.query` rows that were first triggered by a now-banned resource are purged from the `resource.banned` NATS handler (`handlers/event/banned.go`). The `resource_id` column is a non-unique diagnostic field — PK is `(parsed_title, parsed_year, content_type)` — so deletion is best-effort: if the same title arrives later from a legitimate hash, the memo gets re-populated on next lookup. Without this cleanup the diagnostic trace of a CSAM title persists in the table indefinitely (no `force` path otherwise removes it).

`ai_enrich.verdict` and `ai_enrich.pack` rows go with the resource's `media_info` row, by cascade.

## Files of interest

- `services/ai_client/` — shared provider selection, API-key flags and SDK adapters.
- `services/enrich/ai_resolver.go` — `AIResolver`, `RegisterFlags`, `New(c, client, _)`, `SuggestCandidates`, the fallback's system prompt — all in one file (mirrors the pattern in `services/tmdb/api.go` and `services/kinopoisk_unofficial/api.go`).
- `services/enrich/judge.go` — the judge: `link`, `judgeLinks`, `JudgeLink`, its system prompt, `Wait`. `models/ai_enrich/verdict.go` — its storage, the length check's too.
- `services/enrich/pack.go` — the pack analysis: `filmPack`, `analysePack`, `AnalysePack`, its system prompt and tool. `models/ai_enrich/pack.go` — its storage.
- `services/enrich/duration.go` — the length check: `durationFits`, `CheckDuration`, `probeLinks`.
- `services/enrich/enrich.go` — `mapMetadata` is fault-tolerant (per-mapper errors → log + skip) and calls `tryAIFallback` after the loop. `tryAIFallback` iterates candidates through the mapper chain.
