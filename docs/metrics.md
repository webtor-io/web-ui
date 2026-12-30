# Prometheus metrics

`web-ui` exposes Prometheus metrics on the platform's metrics port (`8083`,
`/metrics`) through `common-services` (`cs.RegisterPromFlags` / `cs.NewProm`),
the same way `torrent-http-proxy` does. Flags: `USE_PROM` (default on),
`PROM_HOST`, `PROM_PORT`. The Helm chart already declares the `httpprom`
container port and a `ServiceMonitor`, so a deploy of this code is scraped
without an infra change.

The collectors live in `services/metrics`, on the default registry, namespace
`webui`.

## Metrics

| Name | Type | Labels | Meaning |
|---|---|---|---|
| `webui_http_requests_total` | counter | `route`, `method`, `status` | Requests answered by the Gin engine |
| `webui_http_request_duration_seconds` | histogram | `route`, `method` | Wall time per request; buckets 5 ms … 30 s |
| `webui_http_requests_in_flight` | gauge | — | Requests currently in the handler chain |
| `webui_panics_total` | counter | `route` | Handler panics recovered by `web.RecoverToLog` |
| `webui_jobs_total` | counter | `job`, `outcome` | Async job script runs, `outcome` ∈ `ok` / `error` / `rejected` |
| `webui_jobs_in_flight` | gauge | — | Job scripts currently executing |
| `webui_stremio_paywall_video_total` | counter | `lang`, `method` | Stremio playback clicks answered with the paywall clip (`lang` of the clip; `HEAD` is Stremio's pre-play probe, not a view) — docs/stremio.md |
| `webui_stremio_streams_total` | counter | `kind`, `hls`, `headers`, `paid` | Streams in the Stremio addon's `/stream` answers, counted in `EnrichStream` as their sources sent them: `kind` ∈ `infohash` / `url` / `yt` / `external` / `nzb` / `archive` / `other` (`metrics.StremioKinds`; `other` is a kind outside the set, a bug; a `url` with an `infoHash` beside it is `url`), `hls` — a `url` whose path ends in `.m3u8` or `.mpd` (`false` for every other kind), `headers` — the addon sent `proxyHeaders`, which are never passed on, `paid` — `claims.Paid`, web-ui's one predicate: the viewer's tier is not free, or there are no claims to read one from. No host, path or query: a debrid link keeps the user's key in its path; the hosts are on the `stremio url streams` log line instead (docs/stremio.md, "Stream pipeline"). All 32 series exist at 0 from the start. Demand for proxying url streams (decision № 2 of url-import Ф95): `sum by (kind, hls, headers) (increase(webui_stremio_streams_total{paid="true"}[30d]))` |
| `webui_trial_shortlink_total` | counter | `target`, `campaign`, `from`, `arm` | Visits to `/trial`: `arm` ∈ `treatment` / `control`, set by the server from the visit's next-steps bucket (docs/analytics.md, "Next-steps control group"), `target` ∈ `checkout` / `donate` / `none` (nothing on sale), `campaign` ∈ `paywall` / `none` / `other` from `utm_campaign`, `from` ∈ the site surfaces of `offer.TrialFroms` / `none` / `other` from `?from` (docs/offers.md, "The trial link"). The series a link on the site makes (`checkout`/`donate` × `campaign="none"` × every surface and `none`) exist at 0 from the start, for both arms: a series born at 1 has no earlier sample, and `increase()` lost the first click of every surface after every restart (2026-10-03: the player's label 46 against 79 in the log over a week) |
| `webui_onboarding_checklist_total` | counter | `arm`, `outcome` | Requests of signed-in users in which a page asked for the onboarding checklist (`services/web` loadOnboarding; the navbar asks on every page, and the answer is kept for the request; in treatment an action that may finish a step asks too, `StepPending`, which adds a little to that arm alone): `arm` ∈ `treatment` / `control` as on `webui_trial_shortlink_total`, `outcome` — what answered. `query`: the progress was read from the database, one `SELECT`, whatever it then said; in treatment a page that finds nothing left to do also sends one `UPDATE`, the done mark (a page that finds the mark there counts as `done`). The others answered "no checklist" without a query — in control `window` (the account is past the activation window), in treatment `done` (`"user".onboarding_done_at`), `hidden` (`user_settings.onboarding_hidden_at`) and `nosettings` (the settings could not be read, so whether the person hid the checklist is unknown). `other` is an outcome outside the set, a bug. Every pair exists at 0 from the start. The database's share of the pages, by arm: `sum by (arm) (rate(webui_onboarding_checklist_total{outcome="query"}[1h])) / sum by (arm) (rate(webui_onboarding_checklist_total[1h]))` |
| `webui_status_view_total` | counter | `key`, `mode` | Resource page status streams that showed a state: once per stream and pair, the first time a message carries it (`handlers/resource` statusLoop). `key` ∈ statusview's keys (the rows of docs/transfer_status.html; the browser's refinement of `tier` into `tier_dl` / `stream_ok` / `stream_stall` is not seen here) / `other`, `mode` ∈ `chain` / `badge` / `other`; every pair exists at 0 from the start. Which states viewers meet, and how often: `sum by (key) (increase(webui_status_view_total[7d]))`. The Vault dashboard's rows are not counted |
| `webui_ai_calls_total` | counter | `provider`, `call`, `result` | Calls through `services/ai_client` (recommendations, chips, enrichment): `provider` ∈ `anthropic` / `openai`, `call` ∈ `tool` / `stream`, `result` ∈ `ok` / `error` / `canceled` (the caller's context ended — a viewer leaving, not a provider failure). All twelve series exist at 0 from the start. A provider that stops answering — credit spent, a model name the API rejects, a refusal — is `error`; alert `WebUIAICallsFailing` watches its share — docs/ai_recommendations.md, "Observability & cost" |
| `webui_download_ready_total` | counter | `kind`, `cached` | Download jobs that ended in the card with the link (`jobs/scripts/action.go` download): `kind` ∈ `file` / `dir` (TAR/ZIP), `cached` from the export's cache flag (for `dir`, the whole directory). Replays of a stored result are not counted; all four series exist at 0 from the start. The denominator of Umami `download-start` — docs/job_wait_ux.md, "What the wait leaves behind" |
| `webui_link_opened_total` | counter | `kind` | Links the form passed under `LINKS` that rest-api opened (`jobs/scripts/load.go` `storeLink`): `kind` ∈ `torrent` (a torrent's page or a `.torrent` that became a torrent), `media` (a resource of the link class, `links.Is`: a link to a media file), `clip` (rest-api's `link.kind` `clip`: a video of a platform's post, url-import Э4). A `link.kind` web-ui does not know counts as `media`: the label is a `metrics.LinkKind*` constant, never anything from the answer (`linkKind`). All three series exist at 0 from the start; a link's run is never replayed, so every count is a run. Success of url-import's first stage over 7 days: `sum(increase(webui_link_opened_total{kind="torrent"}[1d]))` ≥ 0.7 × coverage × 358 a day (≈ 21 at 8.4 % coverage, ≈ 122 at 48.9 %) |
| `webui_link_precheck_total` | counter | `class` | Pre-checks of a link's source before Watch, Download or File info (`jobs/scripts/link_gate.go` `linkGate`: `GET` with `Range: bytes=0-0` through torrent-http-proxy, the viewer's export URL, ≤ 20 s), by `class` ∈ `metrics.LinkPrecheckClasses`: `ok` (206 or 200); link-seeder's `X-Link-Error` on its 404/424 — `gone`, `denied`, `changed`, `no_range`, `refused`, `blocked`, `off`, `verdict`, `unreachable`, `busy`; `blocked` also a bare 403 (the proxy's gate on a banned ID); `busy` also the proxy's 429 and link-seeder's 503 `X-Seeder-Reason: busy`; `error` — another 5xx or no answer; `other` — anything else (a class of a later stage). All thirteen series exist at 0 from the start; a torrent is never pre-checked. Temporary for `LinkPrecheckFailing` (url-import 2.16): `unreachable`, `busy`, `off`, `verdict`, `error` — the same set in the alert's expression (plan `2026-12-04-link-seeder.md`, Task 9). The card each class draws — docs/user_errors.md, "Links (url-import Э2, 2026-12)" |
| `webui_transcoder_capability` | gauge | `answer` | One-hot: what content-transcoder last said about HEVC passthrough (`GET /capabilities`), `answer` ∈ `on` / `off` / `unknown` (nothing heard since this pod started) — docs/discover.md, "Transcoder capability" |
| `webui_transcoder_capability_checks_total` | counter | `result` | The background questions behind it, every 30 s: `result` ∈ `on` / `off` / `failed` (no answer; the last answer stays) |
| `webui_passthrough_fallback_total` | counter | `reason`, `class` | Stream starts that restart a file whose HEVC passthrough failed in the browser (`decode-fallback`, site and embed): `reason` ∈ `codecs_rejected` / `decode_error` / `media_error` / `src_unsupported` / `no_frames` / `user` / `other`, `class` ∈ `hevc8` / `hevc10` / `hevc8-2160` / `hevc10-2160` / `unknown` — docs/player.md, "Passthrough: errors and fallback". Also a restart after the multichannel audio a declaration made failed, on any route: `class` ∈ `dolby` / `aac51` (docs/player.md, "Multichannel audio and the fallback") — the HEVC fallbacks are the other classes. `codecs_rejected` > 0 is a build fault of ours |
| `webui_collection_ops_total` | counter | `surface`, `op` | Operations on collections that succeeded (`metrics.CollectionOp`): `surface` ∈ `site` / `webdav` / `s3` / `api` (`metrics.CollectionSurfaces`), `op` ∈ `list` (a view of the list or of one collection) / `create` (a collection made, from the list or by a new name in "To collection", or by MKCOL, or by an S3 marker or a copy into a new one) / `rename` / `delete` / `add` (items put in one) / `remove` (items taken out of one; a WebDAV MOVE between collections is one `remove`, plus one `add` when the item was new there) / `put_denied` (a WebDAV or S3 PUT of bytes into `collections/`, refused before its body is read: the GET+PUT signal of design §5.2) / `other`. Every surface × op series exists at 0 from the start. For the decisions design library-collections-2026-12-12 §5.7 waits on (the Stremio catalog's trigger, WebDAV's GET+PUT), which `webui_http_requests_total` cannot tell apart: `sum by (op) (increase(webui_collection_ops_total[7d]))` — docs/library.md, "Collections" |

### Label rules

Every label is drawn from a set fixed at build time. Nothing from a request
(paths with infohashes, query values, user ids) may become a label — each new
value would be a series kept for the life of the process.

- `route` is the router's template (`c.FullPath()`, e.g. `/:resource_id/status`),
  never the concrete path. A request no route claims (404s, probes for
  `/wp-login.php`) is `unmatched`. The language prefix is stripped by the
  i18n HTTP middleware before routing, so `/ru/profile` and `/profile` share
  a series.
- `method` is the request method when it is one the router can answer
  (standard verbs plus the WebDAV set); anything else is `other`.
- `status` is the code gin recorded. `499` (nginx's "client closed
  request") is a request the chain gave up on because the client left
  before anything was written (`web.ErrorHandler`, docs/user_errors.md). It is
  not in a `5..` match, and it is not proof that nothing failed: a Postgres
  failure go-pg was retrying when the client left comes back as a bare
  `context.Canceled` and is counted here too. During a DB incident, 499s that
  rise with `pg: connection pool timeout` errors are the incident's tail.
- `job` is the queue name: `load`, `enrich`, `embded`, `payment`, and the
  action names (`stream-video`, `stream-audio`, `download`, `preview-image`,
  `file-info`). For `file-info`, `error` is how often the probe without a
  warm-up fails for the file or the prober (docs/file_info.md); a probe that
  ran out of time ends in the no-peers card, which returns nil and counts as
  `ok` -- that share is not in this counter (Loki:
  `{app="web-ui"} |= "no peers / warmup deadline" |= "action=file-info"`).
- `lang` on the paywall counter is one of the locale codes a clip was rendered
  for (the English fallback included), never the account's raw setting;
  `campaign` on the trial counter collapses every `utm_campaign` but
  `paywall` and the empty one into `other` — the value is client-supplied.
  So is `from`: the surfaces the site's own trial links name
  (`offer.TrialFroms`: `promo-banner`, `download-nudge`, `limit-modal`,
  `status-bar`, `player-label`, `grace`, `no-peers`, `slow-peers`, `onboarding`, `donate`,
  `friends-pass-end`, `friends-pass-refused`, `pass-ending-email`,
  `email-reward-end`, `vault-window`, `vault-page`, `download-watch`,
  `download-tv`, `stremio-profile`) keep their name, a visit without the parameter is `none`, anything else `other`. Both are bounded inside
  `metrics.TrialShortlink`, which takes the raw query values — at most
  3 × 3 × 20 = 180 series. `arm` is bounded in the same function
  (`control`, anything else `treatment`), so the limit is
  3 × 3 × 20 × 2 = 360 series. A new surface is a new
  entry in `offer.TrialFroms`, never a value passed through.
- `rejected` is a torrent-store stoplist block, or rest-api's refusal of a
  private torrent (403 or 422 with a code) — working as intended, so an
  error-rate alert on `outcome="error"` does not fire on a burst of blocked
  hashes or refused private torrents.

### What is deliberately not measured

- **Held-open routes are excluded from the duration histogram.** A request
  whose response stays open for as long as the client listens measures the
  viewer's patience, not the server, and would pin every percentile at the
  top bucket. They are still counted in `requests_total` and in the in-flight
  gauge. The exclusion is a mark on the route definition
  (`metrics.Streaming` as the first handler), not a sniff of the
  `Content-Type`, so a handler that fails before setting headers cannot slip
  into the histogram. Marked today:
  - `GET /queue/:queue_id/job/:job_id/log` (job log SSE)
  - `GET /:resource_id/status` (status badge SSE)
  - `GET /discover/ai/chips/stream`, `/discover/ai/recommend/stream`,
    `/discover/ai/refine/stream` (AI recommendations SSE)

  Adding another SSE / long-poll route means adding `metrics.Streaming` to
  it. WebDAV and S3 are not on the list: torrent content is answered with a
  redirect to the streaming chain, only small `.torrent` bodies are served
  inline.
- **Job replays are not runs.** A job id that already has a stored result
  (another replica ran it) is replayed from storage and does not touch
  `webui_jobs_total`. A failure is counted once, at the script's return, even
  though the `got job error` log line is written twice (in `Job.Error` and
  again in `Jobs.retire`). A script that panics counts as `error`.
- **Requests the i18n HTTP middleware answers itself** (the language 302
  before Gin routing) are outside the engine and not counted.

## Placement of the middleware

`metrics.Middleware()` is installed *outside* `gin.CustomRecovery`:

```go
r.Use(gin.Logger(), metrics.Middleware(), gin.CustomRecovery(w.RecoverToLog))
```

The status is read once the handler chain returns, and a panicking chain
returns through recovery, which writes the 500. Placed inside recovery the
middleware would unwind first and count the request as a 200.
`TestMiddleware_PanicIsCountedAs500` fails if the order is swapped.

## Local development

`webpack-dev-server` listens on `8083` — the same port `PROM_PORT` defaults
to. With both running the Go process fails to bind and exits (`cs.Serve`
treats a listener error as fatal). Set `USE_PROM=false` or `PROM_PORT=8084`
in the run configuration.
