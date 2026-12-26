# Data Export (GDPR Article 20)

The `/profile/export` endpoint returns a single JSON document containing every
user-keyed row Webtor stores for the authenticated account. It implements the
GDPR right to data portability: machine-readable, self-contained, downloadable
by the user without any manual review on our side.

- **Route:** `GET /profile/export` (auth-gated via `auth.HasAuth`)
- **Content-Type:** `application/json; charset=utf-8`
- **Disposition:** attachment, filename `webtor-data-export-YYYY-MM-DD.json`
- **Cache-Control:** `no-store` (responses contain credentials)
- **Handler:** `handlers/profile/handler.go` → `Handler.export`
- **Builder:** `services/data_export/export.go` → `data_export.Build`; the
  handler adds `private_trackers`, which rest-api holds, after it
- **Never partial:** when the private tracker records cannot be read, there is
  no file: the handler redirects to `/profile` with `error.generic` ("try
  again"). A store without private records (`private_unavailable`) and a
  RapidAPI deployment (no request is sent) export `[]`

## Wire format

The top-level object has a `schema_version` integer. Bump
`data_export.SchemaVersion` whenever the JSON shape changes in a way that
breaks consumers.

```jsonc
{
  "schema_version": 1,
  "generated_at": "2026-05-17T12:34:56Z",
  "user": { "user_id": "...", "email": "...", "tier": "...", ... },
  "library": [...],
  "collections": [...],
  "upload_reserves": [...],
  "watch_history": [...],
  "movie_statuses": [...],
  "series_statuses": [...],
  "episode_statuses": [...],
  "movie_watchlist": [...],
  "series_watchlist": [...],
  "stremio_addon_urls": [...],
  "stremio_settings": { ... } | omitted,
  "user_settings": { ... } | omitted,
  "torznab_indexers": [...],
  "release_subscriptions": [...],
  "release_subscription_hits": [...],
  "embed_domains": [...],
  "streaming_backends": [...],
  "user_subtitles": [...],
  "access_tokens": [...],
  "private_trackers": [...],
  "vault": { ... } | omitted,
  "rewards": [...]
}
```

Empty lists are emitted as `[]` (not omitted) so consumers can detect
"feature exists, user has nothing" vs "feature not in this schema version";
so is the `items` of a collection that holds nothing.
Optional sub-objects (`stremio_settings`, `user_settings`, `vault`) are
omitted entirely when the user has never used the feature.

## Sources

| JSON field            | Source table / function                                            |
| --------------------- | ------------------------------------------------------------------ |
| `user`                | `models.User` (via `GetUserByID`)                                  |
| `library`             | `models.GetLibraryTorrentsList` (with `TorrentResource` join)      |
| `collections`         | `models.ListCollections` and `models.ListAllCollectionItems` (migration 81): `{id, name, created_at, items: [{resource_id, added_at}]}`, by name (case ignored), the items in the order they were put in; `added_at` is when the row went into that collection, `library[].added_at` when it went into the library. Every collection the user has, an empty one with `items: []` |
| `upload_reserves`     | `models.ListAllUploadReserves`: the quota each of the account's uploads holds, `{resource_id, reserved_bytes, write_until, gone_at}` |
| `watch_history`       | `models.ListAllWatchHistory`                                       |
| `movie_statuses`      | `models.ListAllMovieStatuses`                                      |
| `series_statuses`     | `models.ListAllSeriesStatuses`                                     |
| `episode_statuses`    | `models.ListAllEpisodeStatuses`                                    |
| `movie_watchlist`     | `models.ListMovieWatchlistItems` (joined view with title/year)     |
| `series_watchlist`    | `models.ListSeriesWatchlistItems`                                  |
| `stremio_addon_urls`  | `models.GetAllUserStremioAddonUrls`                                |
| `stremio_settings`    | `models.GetUserStremioSettings`                                    |
| `user_settings`       | `models.GetUserSettings`                                           |
| `torznab_indexers`    | `models.GetAllUserTorznabIndexers`                                 |
| `release_subscriptions` | `models.GetUserReleaseSubscriptions`                             |
| `release_subscription_hits` | `models.ListUserReleaseSubscriptionHits` (joined to the user's subscriptions) |
| `embed_domains`       | `models.GetUserDomains`                                            |
| `streaming_backends`  | `models.GetUserStreamingBackends`                                  |
| `user_subtitles`      | `models.ListAllUserSubtitles`                                      |
| `access_tokens`       | `models.ListUserAccessTokens`                                      |
| `private_trackers`    | rest-api `GET /internal/private-trackers/{uid}` (`api.ListPrivateTrackers`, web-ui's internal claims; uid = `api.GenerateSessionIDFromUser`), called by `Handler.export` after `Build`: `{resource_id, hosts, source, created_at, updated_at}` |
| `vault.balance`       | `vault.GetUserVP`                                                  |
| `vault.pledges`       | `vault.GetUserPledges`                                             |
| `vault.transactions`  | `vault.ListUserTxLogs`                                             |
| `rewards`             | `models.GetUserRewards` (migrations 88, 89): the paid features the account used free for a few days, `{kind, resource_id?, content_id?, started_at, ends_at?, days, rate?, email_norm, nx_bucket?}`, by kind, oldest first, the finished included. `content_id` is the file or the title when the torrent does not say it all; no `ends_at` means its days do not run yet; `days` and `rate` (Mbit/s, for a kind that changes the speed) are the terms it was started on; `email_norm` is the address the tries are counted by; `nx_bucket` is the next-steps bucket of the browser that started it (docs/analytics.md, "Next-steps control group") |

## Credentials

The export includes secrets the user supplied or that we issued back to them:

- `streaming_backends[].access_token` — RealDebrid / Torbox API key the user
  pasted into their profile. Already visible on the profile page UI.
- `access_tokens[].token` — Webtor-issued tokens that compose the Stremio
  addon URL and the WebDAV URL the user already sees on the profile page.

The export is delivered over an authenticated session and the user can see
the same values in-app, so the file does not reveal anything the user
doesn't already control.

That rule cuts both ways: a credential the UI never renders back does not
belong in the file either. `torznab_indexer.api_key` is stored in its own
column precisely so the feed URL can be shown without it, so the export
carries `torznab_indexers[].has_api_key` (bool) instead of the key.

`private_trackers` follows the same rule. torrent-store keeps a private
torrent's tracker URLs, with the user's key (passkey) in them, encrypted, and
nothing renders them back to the user, so the export carries each record's
tracker `hosts` only, as rest-api answers them.

`user_settings.lang` stays a nullable string in the export: `null`/absent
means "never observed on an authenticated request", which is a different
fact about the account than an explicit language choice. The two onboarding
marks, `user.onboarding_done_at` (nothing was left in the checklist that the
account can do) and `user_settings.onboarding_hidden_at` (the person hid the
checklist), are times, and the key is absent while the mark is not set.

## What is NOT exported

- `torznab_indexer.api_key` — write-only credential, never rendered back to
  the user; exported as the `has_api_key` boolean instead.
- Private tracker URLs and the keys (passkeys) in them — encrypted in
  torrent-store and never rendered back; `private_trackers[].hosts` instead.
- `ai_enrich.query` — global title-normalisation cache, not user-keyed.
- `ai_enrich.verdict` — the judge's and the length check's answers per
  torrent file, not user-keyed.
- `ai_enrich.pack` — the AI's reading of a film pack's file list per
  torrent, not user-keyed.
- AI recommendation quota counters — ephemeral Redis state that rolls over
  daily (`services/recommendations/quota.go`). Not "data we hold about the
  user" in the GDPR sense.
- `speedtest_result` — session-keyed, not user-keyed.
- Shared metadata tables (`movie_metadata`, `series_metadata`,
  `torrent_resource`, …) — public catalog data, not personal. The export
  references them by id so the user can rejoin against any future schema.

## Adding new user-keyed tables

**If you add a new table that contains user-keyed data, you MUST update the
export.** The flow:

1. Add a `ListAllX(ctx, db, userID)` (or equivalent) function in `models/`
   if there isn't one that returns the user's full set.
2. Add a DTO and a JSON field to `services/data_export/export.go`.
3. Populate it in `data_export.Build` (or one of its `fill*` helpers).
4. Bump `data_export.SchemaVersion` if you change an existing field, not for
   pure additions.
5. Update this table and the `5. Data Deletion & Portability` section of
   `templates/views/legal/privacy.html` if the new field is meaningfully
   user-facing (e.g. a new long-term preference, not a derived cache).

Missing a table here = a real GDPR Art. 20 compliance gap. Treat the export
as a hard requirement, not a nice-to-have, for every new user-keyed schema.
