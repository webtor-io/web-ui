# The wait between a click and the result

Why it exists (Umami + Loki, 2026-09-19): from the first Watch click to the first frame
the median is **58 s**, p90 508 s, and only 4.8% of viewers are playing within 10 s. 59% of
streaming sessions pressed Watch more than once; two thirds of the clicks that recorded
nothing were the same button again, a median 17 s later. The wait is the swarm, so the
page has to say "working" where the eye is.

## Busy job-start buttons — `lib/actionBusy.js`

The six job starts (`/download-file`, `/download-dir`, `/preview-image`, `/stream-audio`,
`/stream-video`, `/file-info`). While the job runs the form carries `data-busy="true"`; its button keeps
its label, swaps its icon for a spinner and gets `.btn-busy` (dimmed, `pointer-events:
none`, `aria-busy`) — **not** `disabled`: it is working, not refusing. The job log stays
where it is, under the buttons.

- **Marked** at the press. For an anonymous visitor by `lib/turnstileAction.js`, before
  its check (about a second, up to 15 s silent, two minutes when Cloudflare wants a
  click: until 2026-10-14 the button looked idle through all of it); otherwise by
  `lib/async.js`, where the request begins. A second submit of a busy form is swallowed
  in both places -- in Turnstile's before the check, which would spend a token and
  write its step over the running job's log. Turnstile's own re-submit with the token
  carries `data-turnstile-ready` and is let through. A press dropped because another
  form's check is running closes the dialog its onclick opened (TAR/ZIP).
- **Waiting on the viewer** (since 2026-12, demo audit): while the Turnstile checkbox is
  up the wait is theirs, and a spinner said "working" over it. `awaitHuman` gives the
  button its icon back and leaves it inactive -- still busy, `.btn-busy`,
  `aria-disabled`, a press swallowed -- and marks the form `data-await-human`; the
  spinner comes back once the check ends (the box ticked, or the deadline), the request
  being ours to wait on again. Only `lib/turnstileAction.js` calls it, from the live
  widget's own `before-interactive-callback`; `clearBusy` drops the mark.
- **The transfer status keeps quiet meanwhile.** While Watch or Listen is busy the
  paused state's "nobody is downloading this right now" does not come up (style.css,
  `:has()` on a busy `/stream-*` form); one already on screen at the press stays
  (`data-keep-hint`, `markBusy`), or the press would move the button up. See
  docs/transfer_status.md, "Caching".
- **Released** by the job log (`lib/progressLog.js`, first thing in `renderMessage`) on
  `error`, `download`, `redirect`, and `close` of a job that rendered nothing; a job that
  rendered a player is released by `app/action.js` when the player is shown
  (`player_ready`, or `player_show` for a card or the grace popup before the first
  frame), or 30 s after the template as a backstop. Until 2026-10-14 `rendertemplate` released it: the player
  was still buffering out of sight, the button was live, and a press replayed the job
  over it. Also released by a failed request
  or a non-OK answer (`async.js`: a 400 -- Turnstile refused, bad arguments, the job did
  not start -- renders `action/post`'s card with no job log, so nothing else would ever
  release it; until 2026-10-14 the button stayed dead for the full backstop under a card
  that said "try again"); by `BUSY_MAX_MS` (15 min, a backstop for a lost SSE).
- **A card's form is the page's job too.** The no-peers card's "try again" and the slow
  card's "continue at slow speed" live inside the log they target; the response
  replaces the log and them with it. `markBusy` marks the page's own start form for that
  log and endpoint with them, and `clearBusyFor` releases every form busy for the log.
  `app/action.js` releases only the forms that were busy for its log when its response
  came in, and only while still busy from that press -- a newer press into the same log
  (Download after Watch) is not this job's to end.
- **The Turnstile script may not be there yet** (async, deferred: a slow phone; the
  `#action=stream` deep link presses at load). The press shows its step and waits until
  `SCRIPT_WAIT_MS` after the page loaded before it fails closed -- on stage, 3 of 7
  throttled loads used to be refused 0.5-3.4 s in. A check whose step went with its log
  (another file picked) is ended at the next press instead of holding every press on the
  page until its two-minute deadline. On a phone narrower than about 350 px the live
  checkbox is the compact one; once ticked, the line goes back to "Checking…".
- **One target, one working button.** Watch and Download of a file card share
  `#log-<item>`; a new job's response replaces the log, so `markBusy` releases any other
  busy form with the same target — nothing else could any more.
- **The register is the DOM**, not a module-level Map: `async.js` and `progressLog.js`
  live in different bundles and each gets its own copy of the module (see the
  "Общее состояние JS" row in `CLAUDE.md`).

Not done on purpose: restoring the busy state across a page reload.

### What the wait leaves behind — measured, 2026-10-14

Umami, 7-day windows before (09-12..18) and after (10-06..12) the busy button and the
sticky bar: a repeat Watch press on the same page within 120 s fell from 43.2% to 31.8%
of streaming sessions (mobile 49.1 → 38.0%), Download from 34.4% to 27.1%, and has not
moved since the first week. The feedback still renders below the buttons, under the fold
on 768–844 px tall screens, and nothing brings it into view.

Two measurements were added to follow it:

- `busy-press` (Umami, `countBusyPress` in `lib/actionBusy.js`, bound by `lib/async.js`
  to every action form): the first press on a working button in each busy spell, with
  `action` and `wait` (seconds busy so far). A busy button has no pointer events, so the
  press lands on its form and no `data-umami-event` sees it. The listener sits on the
  form, not on document: iOS Safari sends no click for a tap on an element without a
  click listener of its own (or an ancestor's below `<body>`) or `cursor: pointer`.
  A press while the button waits on the viewer's checkbox (`data-await-human`, no
  spinner) counts too, its `wait` the check's time so far; the event carries no flag for
  it (since 2026-12).
- `download-start` (Umami, the "start download" link of `action/download_file`, props
  `kind` file|dir, `cached`, `tier`, `own`) over `webui_download_ready_total{kind,cached}`
  (Prometheus, counted where the job emits that card): how many finished downloads the
  viewer actually starts. The card needs a second click and used to render off-screen.
  Read the ratio as a trend per `kind` and `cached`, before and after a change, not as a
  conversion rate: a replayed card (the same visitor pressing Download again inside the
  job id's 10-minute bucket) sends another click and no counter, every click counts,
  copying wget/curl/URL is its own event (`download-copy`, prop `kind` wget|curl|url,
  since 2026-10-29), and blocked trackers are missing from the
  numerator. Deduplicate the clicks on (session, url, kind, 10-minute bucket) and divide
  by `sum by (kind, cached) (increase(webui_download_ready_total[1d]))`.
  Both events carry `own` (since 2026-11-28): `true` for the viewer's own upload
  (`uploadOwned` of the card's resource, `docs/uploads.md`), `false` for a torrent.
  `download-copy` with `own=true` is a link to one's own file copied: the share it is
  counted for.

## Where the result appears — `lib/stickyStatus.js` reveal

Measured on prod 2026-10-14 (headless Chrome, 390x844 to 1920x1080): the buttons sit
at y=640-680 on the unscrolled page and everything the job produced -- the Turnstile
step and checkbox, the countdown and percent, the no-peers and slow cards, the download
card, the player -- rendered in `#log-<item>` after the age footnote, at 736-775, under
the fold on 768-844 px tall screens. Nothing moved the page toward it.

- `#log-<item>` sits right under the button row (`partials/file.html`), the footnote
  after it. It is closed explicitly: it was `<div … />`, which HTML does not
  self-close -- #file was left open, #list was parsed into it, and the Vault and rating
  modals into #content, so picking a file wiped them.
- `reveal(el)` scrolls as little as possible: nothing when `el` is wholly between what
  is fixed at the top (`stickyBottom`) and the window's bottom; otherwise its bottom to
  the fold, but its top never under the bars (a player taller than the space shows from
  its top). Nothing inside a `<dialog>`, and nothing once the viewer scrolled themselves
  (wheel, touch, scroll keys; not Space on a button, which presses it -- Space on a link
  scrolls, and counts) after the press --
  `markBusy` notes the press (`notePress`), except for the player's own restarts
  (`resubmit`); order is kept as a sequence on `window.__reveal`, one record for every
  bundle. Not seen: the scrollbar dragged, Tab, a wheel over the Turnstile iframe; and
  one press counts for every job on the page. Smooth, or `instant` under
  `prefers-reduced-motion` (`auto` would follow `html.scroll-smooth`).
- `reveal(el, root, { card: true })` -- the shown player (and an image preview once it
  loads, `app/action.js`) and the live Turnstile checkbox (`lib/turnstileAction.js`):
  where the page has to move at all, the file's card (`#file`) goes from its top to
  just under the bars, when the card down to `el` fits the window; otherwise the
  least scroll as above. The least scroll put the player at the fold: on a desktop the
  header card was sliced under the navbar with no title left on screen, on a phone the
  video sat at the bottom edge and the trial banner was cut in half (2026-12-11 audit).
  The job log's own steps keep the least scroll. Outside a `#file` (an embed) `card`
  does nothing.
- Called by `app/action.js` on each new step, card, verdict (`inprogress`, `custom`,
  `error`, `warn`, a `done` with a message -- never `statusupdate`), on the shown player,
  and on a refused start's card, and on an image preview once it loads; by
  `lib/turnstileAction.js` on its step and on the live checkbox itself (its slot keeps
  65 px while the iframe sizes itself; revealing the whole block pushed it off-screen in
  a card's tall log); by `lib/toolIntent.js` on the file's buttons at once. The download
  card's "start download" takes focus (`preventScroll`), only while the viewer is still
  at the press and not typing elsewhere -- their Enter would start the download.
- The buttons on a phone (owner, 2026-10-14: variant D on the design canvas): Watch and
  Download share the width (`max-sm:flex-1` on their forms), the watched toggle is a
  44 px icon at the end of the row (label `max-sm:sr-only`, neutral instead of pink;
  since 2026-12 labelled by what it does, "Mark as watched", with no `aria-pressed`:
  a pressed "Mark as watched" would say the opposite), a file with only a download has it full width, and the size moves
  from the Download label to a line under the file name. 40 px tall, as before. File
  info (docs/file_info.md) is a 44 px outlined icon at the row's end (owner,
  2026-10-18: one line). With it the row is `data-crowded`: Download drops its icon
  (Watch keeps its own, the only sign of play/pause on a phone), both narrow their padding
  to 8 px and share the width by their labels (`flex-auto`), and a label too long for what
  is left ends in an ellipsis -- measured in 11 locales, at 360 px only beside the watched
  toggle in de/fr/es/cs/nl. From `sm` up the row is what it was, File info last and
  outlined.
- Watch / Listen pressed again while that file's player is on the page plays or pauses it
  instead of starting the stream anew (owner, 2026-10-18; `lib/streamToggle.js`). Its
  icon says what a press will do: pause while the player plays, play otherwise; the label
  stays (owner, 2026-10-18: a changing label read oddly and moved the row). The player
  carries `data-playing` (set on `play`, cleared on `pause`/`ended`/`emptied`/`error`) and
  the file card (`group/card`) swaps the icons with `:has()`, so a card rendered anew
  around a kept log reads the state from the player. Only a press toggles: restarts by
  code (Turnstile's pass, a preferred-language or passthrough restart) go through
  `requestSubmit()`, which clicks no button, and a busy form, a player without a source or a
  failed one mean a new stream. An audio file's button says Listen (`resource.listen`).

## The log in words — `lib/progressLog.js` with a `.job-stage`

The action log (`views/action/post.html`) used to be a monospace console in the job's own
jargon ("retrieving stream url", "probing content media info") with the only honest
progress -- the countdown to the no-peers verdict, then the warm-up percent -- as a grey
suffix "(37%)". Now:

- One line for the running step (`.job-stage`): its words (`inprogress`), its
  countdown or percent on the right (`statusupdate`), a native `<progress>` under it,
  indeterminate until a percent arrives. A late tick of an earlier step is ignored.
- The full step list is folded under "Show steps" (`<details class="job-steps">`), shown
  only once there is a step.
- Cards (`custom`) and verdicts (summaries) go to `.job-results`, outside the fold, and
  take the line's place. On `close` with nothing rendered the line stops spinning; a
  rendered player's line goes on until the player hides the log (app/action.js).
- A screen reader hears each new step and each verdict once -- a card by its heading,
  and only a heading: the download card has none and starts with a `<script>` holding
  the link, api-key and token (`[data-job-announce]`, role=status), never the
  per-second ticks.
- A job's tag is its step's own words (services/job: `InProgress` tags by the message),
  so progressLog never builds a selector from it (`byAttr`): an apostrophe ("Getting the
  torrent's details", French "l'URL du flux", Italian "dell'inizio") made
  `querySelector` throw and the message, a card included, was lost.
- The words are the `job.*` keys, rewritten as stages in all 11 locales on 2026-10-14
  ("Loading the start of the file", status "looking for peers · 34 s left", then "37%";
  "Speed test, 50 MB" for the bandwidth check; "Checking the file format", which audio
  and images go through too). Past the countdown with nothing yet the status is
  "looking for peers" with no deadline, and seconds round up -- never "0 s left". The
  magnet wait on the home page keeps its short "43 s" (`job.magnetCountdown`, m:ss from
  a minute, both rounded up) -- from its 10th second only (`countdownQuiet`,
  `jobs/scripts/load.go`, since 2026-12): a link being checked ("Checking the link") and
  a magnet resolving ("Getting the torrent from peers") mostly answer within seconds,
  and "57 s" on a link that opened at 12 promised a minute. Before it the step's words
  and its running bar. The dev-only `debug=magnet_*` countdown keeps all its 8 s.
  Only action.go and hls.go use them; nothing (agents, alerts) matches their text.
- Turnstile's check (`lib/turnstileAction.js`) draws the same line; when Cloudflare wants
  a click it says "Tick the box to continue" (`data-label-interactive` on
  `#turnstile-action`) and stops spinning: the wait is the viewer's then. Said when the
  visible widget's own `before-interactive-callback` comes, not when it is rendered: its
  box took 4-12 s to appear, under a line that already asked to tick it (demo audit,
  2026-12). The pressed button stops spinning at the same moment (`data-await-human`,
  above), and so does every button busy from the same press (a card's retry and the
  page's own Watch).
- Every log on the site looks like this one (owner, 2026-10-18): Download/Watch and the
  TAR/ZIP dialog, the magnet load on the home page and in Discover's stream modal, the
  crypto payment wait, sign-in, the login-link check and sign-out. Their hosts render
  `partials/job_log.html`; `StreamModal.jsx` draws the same markup (a test in
  `lib/progressStage.test.js` compares the classes), a retry in the modal swaps in the
  server's. Their words were rewritten as stages too ("Getting the torrent from peers",
  "Checking the payment", "Logging out"; provider and network errors no longer
  lowercased). A job's `info` line -- "we don't have this torrent yet", "still waiting,
  you can close this page" -- is a note under the line (`.info-summary`, the line stays);
  a card or verdict takes it away with the line.
  Until 2026-10-18 nobody ever saw one: services/job tags an info with the step before
  it, and the log took it for a repeat of that step and dropped it. Only the embed keeps
  the plain log: off on prod from 2026-11-01, and its own stylesheet.

## Sticky torrent status — `lib/stickyStatus.js`

A fixed bar under the navbar (`resource/status_sticky` in `views/resource/get.html`,
rendered at the top of `main`, outside the cards — inside one it sat under
`overflow-hidden`). It carries the very same transfer status block as the card
(docs/transfer_status.html; no compact variant, no torrent name): `resource/status.js`
clones the card's `.tx` into `[data-status-mirror-for]` once (`mirrorBlock`, ids
suffixed `-sticky`), writes every SSE message into both, and broadcasts a
`torrent-status` event `{resourceId, state, moving}`.

Shown only when **both** hold: the real `#torrent-status` has gone under the navbar
(IntersectionObserver with `rootMargin: -72px`), and something moves: `moving` is the
view's `sticky` — the chain is up (bytes from the swarm, bytes to the viewer, the plan's
cap binding, or the viewer waiting for data; the chain gives way to the badge only 10 s
after the last movement). The badge — nothing moves — has no sticky bar. The mirror keeps
its last picture through a 1-second `unknown`/`idle` gap, and stays up with it (up to
8 s; one hold, the status view's: the event's `moving` is the held view's, and
`stickyStatus.js` has none of its own since 2026-10-03 — two timers on one rule could
drift apart). The hold outlives the status token's renewal.

- "Gone upwards" is `bottom <= rootBounds.top`, **not** `top < 0`: the observer fires at
  the crossing, when the top is still ~+28 px, and never again — `top < 0` worked on a
  flick and did nothing on a slow scroll.
- The observed element is re-acquired on the global `async` event (the status view
  reloads itself when its token expires).
- It slides out (`SLIDE_MS`) before `hidden` lands; state is tracked in a variable, not
  read back from `bar.hidden`.
- Keyboard focus and anchors stop below it while it is up: its height joins the navbar's
  in `html` `scroll-padding-top` (measured on every message), and goes when it does.
- No role and not live: the block is updated every second (what matters is said once by
  the card's `[data-tx-announce]`, docs/transfer_status.html).
- The player has `isolation: isolate` (`player.css`) so its internal z-indexes (up to 41)
  do not compete with `z-navbar` (30) and `z-sticky` (20).
- Browser automation cannot verify it: a hidden tab runs neither IO nor rAF.

## Warm-up size

See `docs/warmup.md` → "Why the stream warm-up is 10MB".

## Picking a file reloads the Content section only

The file links in `partials/list.html` target `#content` (`views/resource/get.html`,
template `resource/content`: the file card `#file` + the browser `#list`). They used to
target `main`, which re-rendered the header, restarted the status SSE and threw the
sticky status away on every click, then scrolled to the top of the page.

- `#content` carries `data-async-update-title` (the title names the file on
  non-enriched resources) and `data-async-update-nav` (language links must point at the
  new URL). Nothing else above the section depends on the picked file.
- `get_ads` is a script block, not a slot; it sits above `#content` so a file click does
  not run it again.
- The view's JS (`resource/get.js`) is not re-run by this swap. It listens for the global
  `async` event and scrolls `#file` into view (`scroll-mt-36`: navbar + sticky bar) when
  the card is out of sight — it is above the list the viewer clicked in.
- The snippet travels as `X-Layout`, so it uses `has` guards
  (`services/web/has_guard_test.go`). A page without `#content` falls back to `main`.
- Still targeting `main` on purpose: directory links when no file is picked, and the
  watched toggles (they keep the header button in sync).

## The wget and curl commands

The download card copies `wget -c -O "<file>" -t 20 "<url>"`
and `curl -f -o "<file>" -C - --retry 20 "<url>"` (`action/download_file.html`, guarded
by `TestDownloadCommands`). The link goes to torrent-http-proxy, whose
session limiter answers 429 with `Retry-After: 5`, and whose claims check answers 403.

- `curl -f`: without it curl writes the error body into the file and exits 0 (on a fresh
  403 it leaves an empty or error-text file), and a later `-C -` resumes after that body.
  With a partial file, a 429 without `-f` ends in exit 33 "Cannot resume" and is never
  retried; with `-f` it is a transient error that `--retry` repeats after `Retry-After`.
  A 416 to the resume of an already complete file still exits 0.
- wget has no `--retry-on-http-error=429` on purpose. Without it wget does not retry a 429
  (exit 8, "ERROR 429: Too Many Requests"); running the same `-c` command again resumes.
  With it, wget older than 1.19.1 and BusyBox wget (Alpine, routers) refuse the whole line
  with "unrecognized option": at ingress on 2026-11-16 that was 3 of 25 wget clients over
  6 h (one `Wget/1.12`, two BusyBox, whose User-Agent is a bare `Wget`), against 7 of 312
  wget requests answered 429. A command that runs everywhere and stops visibly on a rare
  429 won over one that retries it but breaks outright for one client in eight.
- Measured 2026-11-16 with curl 8.7.1 and wget 1.25.0 against a local server: curl
  finishes a byte-identical file after 429s on a fresh and on a resumed download (wget
  stops, exit 8), both stop on a 403 without writing its body (curl exit 22, wget exit 8; wget leaves the empty file
  `-O` creates), and both exit 0 on a complete file. A connection dropped mid-file still
  ends curl with exit 18, which `--retry` does not cover; running the command again
  resumes.

## Who reads the job log

A job's log is one list that only grows (`services/job/job.go`). Every request for it
(`GET /queue/:queue_id/job/:job_id/log`) walks that list at its own pace
(`Jobs.Log`, `Job.since`): it gets every line once and in order, whenever it came, and
the script waits for no reader. A page that is reloaded or closed in the middle of a run
costs the run nothing. A pod that does not run the job replays it from Redis into a list
of its own, for all its readers and until the job ends; there a line published between the
read of the stored list and the subscription can still be missed (`subRaw`).

Until 2026-12-26 the script pushed each line to every reader and waited for it, up to
30 s. A reader who left was never taken off, so every next line waited 30 s: whoever
reloaded the page while the video was being prepared got it a minute later. And a reader
who came while a line was being written got it twice, or not at all: two players on one
page, or none. `services/job/log_test.go`.
