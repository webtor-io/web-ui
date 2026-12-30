# Vault System

## Overview

The Vault system manages users' virtual points (Vault Points, VP) and their pledges to resources (torrents) for long-term storage.

### Core Concepts

- **Vault Points (VP)** — virtual points, **1 VP = 1 GB** of torrent size. Provided by subscription tier.
- **Pledge** — user's investment of VP in a specific resource. One pledge per user per resource.
- **Funding** — resource is funded when `funded_vp >= required_vp`.
- **Vaulting** — moving a funded resource to long-term storage.
- **Freezing** — pledge is locked for `VAULT_PLEDGE_FREEZE_PERIOD` (default: 24h) after creation. Freeze runs its full duration regardless of vault status.
- **Expiration** — resource marked expired when `funded_vp < required_vp`. Abandoned resources (no pledges) deleted after 1 day; resources with unfunded pledges deleted after 7 days.
- **Transfer Timeout** — if vaulting fails within `VAULT_RESOURCE_TRANSFER_TIMEOUT_PERIOD` (default: 7 days), VP is returned.

### Resource Lifecycle

1. **Created** → `funded=false`, `vaulted=false`, `expired=false`
2. **Funded** → `funded_vp >= required_vp`, `funded=true`
3. **Vaulted** → `vaulted=true`
4. **Expired** (optional) → `funded_vp < required_vp`, deleted after 1 day (no pledges) or 7 days (with unfunded pledges)

## Database Schema

All tables in `vault` schema.

### vault.user_vp

| Column | Type | Description |
|--------|------|-------------|
| user_id | uuid PK, FK→public.user | User identifier |
| total | numeric, nullable | VP balance. `NULL` = unlimited |
| created_at, updated_at | timestamptz | Timestamps |

- `total = NULL` means unlimited balance (premium/unlimited tier)
- Balance synced with claims system on every access via `UpdateUserVP`

### vault.pledge

| Column | Type | Description |
|--------|------|-------------|
| pledge_id | uuid PK | Auto-generated |
| resource_id | text | Resource identifier |
| user_id | uuid FK→public.user | User identifier |
| amount | numeric | Pledged VP amount |
| funded | bool, default true | Active status |
| frozen_at | timestamptz, default now() | Freeze start time |
| created_at, updated_at | timestamptz | Timestamps |

- Unique constraint on `(resource_id, user_id)`
- Freeze determined dynamically: `frozen_at + freeze_period > now()`

### vault.resource

| Column | Type | Description |
|--------|------|-------------|
| resource_id | text PK | Resource identifier |
| required_vp | numeric | Required VP to vault |
| funded_vp | numeric | Current funded VP |
| funded | bool | `funded_vp >= required_vp` |
| vaulted | bool | In long-term storage |
| funded_at, vaulted_at | timestamptz | State transition times |
| expired | bool | Underfunded after being funded |
| expired_at | timestamptz | Expiration time |
| name | text | Torrent name |
| created_at, updated_at | timestamptz | Timestamps |

### vault.tx_log

| Column | Type | Description |
|--------|------|-------------|
| tx_log_id | uuid PK | Auto-generated |
| user_id | uuid FK→public.user | User identifier |
| resource_id | text, nullable | NULL for tier changes |
| balance | numeric | Change amount (non-zero) |
| op_type | smallint | Operation type |
| created_at, updated_at | timestamptz | Timestamps |

**Operation types:**

| op_type | Constant | Description | balance sign |
|---------|----------|-------------|--------------|
| 1 | OpTypeChangeTier | Tier change | +/- |
| 2 | OpTypeFund | Pledge creation | always - |
| 3 | OpTypeClaim | Pledge removal, or its replacement by a new one | always + |

Logging rules: no tx_log for unlimited (NULL) or free tier (0) transitions.

### public.notification

| Column | Type | Description |
|--------|------|-------------|
| notification_id | uuid PK | Unique identifier |
| key | text | Dedup key (e.g. `vaulted-{resource_id}`) |
| title | text | Email subject |
| template | text | Template name |
| body | text | Rendered HTML |
| to | text | Recipient email |
| created_at, updated_at | timestamptz | Timestamps |

At most one notification per key per recipient every 24 hours.

## Data Models (Go)

Located in `models/vault/`. All methods accept `ctx context.Context` and `db *pg.DB` as first parameters.

### UserVP — `models/vault/user_vp.go`

Methods: `GetUserVP`, `LockUserVP`, `CreateUserVP`, `UpdateUserVP`

### Pledge — `models/vault/pledge.go`

Methods: `GetPledge`, `GetUserPledges`, `GetUserPledgesWithResources`, `GetResourcePledges`, `GetUserResourcePledge`, `GetFundedResourcePledges`, `GetUserPledgesOrderedByCreation`, `CreatePledge`, `UpdatePledgeFunded`, `DeletePledge`, `DeleteUnfundedPledge`, `SumFundedPledgesForResource`

### Resource — `models/vault/resource.go`

Methods: `GetResource`, `LockResource`, `GetFundedResources`, `GetVaultedResources`, `GetExpiredResources`, `CreateResource`, `RecountResourceFundedVP`, `RepairFunding`, `MarkResourceFunded`, `MarkResourceVaulted`, `UpdateResourceVaulted`, `MarkResourceExpired`, `MarkResourceExpiredAndUnfunded`, `MarkResourceUnexpiredAndFunded`, `DeleteResource`

### TxLog — `models/vault/tx_log.go`

Methods: `GetTxLog`, `GetUserTxLogs`, `GetUserTxLogsByType`, `GetResourceTxLogs`, `CreateTxLog`, `CreateChangeTierLog`, `CreateFundLog`, `CreateClaimLog`, `GetUserBalanceSum`

## Vault Service — `services/vault/vault.go`

### Configuration

| Flag / Env | Default | Description |
|------------|---------|-------------|
| `VAULT_SERVICE_HOST` | — | Vault API host (required) |
| `VAULT_SERVICE_PORT` | 80 | Vault API port |
| `VAULT_SECURE` | false | Use HTTPS |
| `VAULT_PLEDGE_FREEZE_PERIOD` | 24h | Pledge freeze period. `0`: no freeze, and the UI says nothing about one (no confirm line, no Frozen row in the status guide, no help-page step) |
| `VAULT_RESOURCE_EXPIRE_PERIOD` | 7 days | Deletion delay for expired resources with unfunded pledges |
| `VAULT_RESOURCE_ABANDONED_EXPIRE_PERIOD` | 1 day | Deletion delay for expired resources with no pledges |
| `VAULT_RESOURCE_TRANSFER_TIMEOUT_PERIOD` | 7 days | Transfer timeout |

### Constructor

```go
func New(c *cli.Context, vaultApi *Api, cl *claims.Claims, client *http.Client, pg *cs.PG, restApi *api.Api) *Vault
```

Returns `nil` if `vaultApi` is `nil`.

### Key Methods

#### UpdateUserVP

Syncs user balance with claims system. Uses `SELECT FOR UPDATE` in transaction.

- Gets VP from claims (`Claims.Vault.Points`), `nil` = unlimited
- Creates or updates `user_vp` record, logs difference in `tx_log`
- Calls `recalculatePledgeFunding` on balance change
- Special cases: no tx_log for NULL→NULL, 0→0, *→0, 0→NULL transitions
- Claims with `pass_unknown` (`claims.PassUnknown`) never lower an existing balance (`PointsLowered`; `nil` is unlimited, so any number is lower): the row stays as it is and `vault balance kept: claims could not read the gift pass` is logged (Info, `user_id`). Raising is allowed. Without a row the row is created from the claims as always — there is nothing to keep. A provider older than Friends Pass sends no pass part, so no flag and no guard

#### UpdateUserVPIfExists

Same as `UpdateUserVP` but only if user already has a `user_vp` record. Returns `nil, nil` if not found. Used in automated event processing.

Only two things call it: the `user.updated` event and a visit to `/vault`. The per-request claims middleware syncs `user.tier` but **not** the balance, so a membership that ends without an event keeps its VP until the reaper's resync (below).

#### GetUserStats

Returns `UserStats`:

```go
type UserStats struct {
    Total         *float64 // nil = unlimited
    Frozen        float64  // VP in frozen+funded pledges
    Funded        float64  // VP in all funded pledges (>= 0)
    Available     *float64 // Total - Funded, nil if unlimited (>= 0)
    Claimable     float64  // Funded but not frozen
    VaultedCount  int      // resources with vaulted=true
    LoadingCount  int      // funded but not yet vaulted (transfer in progress)
    ExpiringCount int      // resources with expired=true
}
```

Always syncs balance first via `UpdateUserVP`. Pledges are loaded with their resources via `GetUserPledgesWithResources` so content counters can be derived in the same pass as VP totals.

The pledges running rewards pay for, and a trial copy past its days that is about to go (`docs/rewards.md`), are left out of `Frozen`, `Funded` and its two halves, `Claimable`, and so of `Available`; the content counters count them. `EnrichedPledge.Reward` is the user's reward on its own funded pledge while the copy is to be deleted at the end of the reward's days; nil on any other, and once the balance keeps the copy (`RewardStays`).

#### VaultSaved, SavedOf, LoadSaved — `services/vault/saved.go`

What a Friends Pass recipient has saved, for the line about what goes once the gift ends (`docs/friends_pass.md`, «Vault at the gift's end»). `VaultSaved{Count, Bytes, DeleteAfter}`: the pledges that have a resource, their `amount` as bytes (1 VP = 1 GiB), and `DeleteAfter` = `GetExpirePeriod()` (`VAULT_RESOURCE_EXPIRE_PERIOD`); `Size()` is `helpers.Bytes`, `Days()` rounds up. `SavedOf(pledges, deleteAfter)` is nil when no pledge has a resource. `LoadSaved(ctx, db, userID, deleteAfter)` only reads (`GetUserPledgesWithResources`); unlike `GetUserStats` it never writes the balance. The profile takes the pledges `GetUserStats` already returned instead; the gift's end strip calls `LoadSaved` (`handlers/gift` `GiftVaultSaved`).

#### CreatePledge

Creates pledge in transaction with `SELECT FOR UPDATE`:
1. Checks available VP (skip for unlimited): `requireVP`, total less the funded pledges (without those a running reward pays for and a trial copy past its days that the total does not hold), under `required_vp` → `ErrInsufficientVP` (site: `vault.noPoints` through `handlers/vault` `pledgeErr`; JSON API: 403 `forbidden`). The same function checks an upload before its seal (below), so the two cannot count differently
2. Deletes the user's own pledge on the resource if it lost its points (`DeleteUnfundedPledge`, with its `OpTypeClaim` in the tx_log): a user has one pledge per resource (`pledge_resource_user_unique`), and points that came back without a balance change (another pledge removed) do not fund it again by themselves. A funded pledge stays, and a second one is refused by the index. The resource's row is locked first, in `RemovePledge`'s order: the other way round a removal of the same pledge would deadlock with this. `POST /api/v1/vault/pledges` still answers 409 to any pledge the user has
3. Creates pledge (`funded=true`, `frozen_at=now()`)
4. Creates tx_log entry (`OpTypeFund`, negative balance)
5. Recounts `resource.funded_vp` (below)
6. If resource becomes funded → calls `putResourceToVaultAPI`, marks vaulted if already completed. `funded_at` is set anew, and with it the transfer timeout. A copy the Vault is deleting (statuses 4–6) counts as none: it is queued again
7. If this pledge queued the transfer, takes off the row's `vaulted` mark: it may be left from a copy that is gone
8. A failure after step 6 rolls back and deletes the resource from the Vault only if this pledge queued it and nobody has a funded pledge on it by then (`takeBackTransfer`): any other transfer or copy is somebody else's. The resource's row is locked from that check until the Vault has answered the DELETE: a pledge under way at that moment is either counted, or asks the Vault after the DELETE and queues the transfer itself

The transaction is `pledge`, shared with `CreateRewardPledge`.

#### CreateRewardPledge — `services/vault/reward.go`

The pledge of a Vault reward (`docs/rewards.md`): `CreateRewardPledge(ctx, user, resource, maxGB, start)`. `POST /vault/add` with `reward=1` calls it. `UpdateUserVP` first, so the balance row exists; then the same transaction as above with its own check in place of `requireVP`, in this order:
1. The user's balance row is locked; no points are asked for
2. `start(tx)` writes the reward. Its error (`reward.ErrUnavailable`) comes back as it is. It comes before the resource is judged: a second click is told the reward is taken, not what the first click did to the resource
3. The resource is read again under `FOR UPDATE`: a finished copy → `ErrRewardStored`, larger than `maxGB` or of unknown size → `ErrRewardTooBig`. Somebody else's unfinished transfer is no obstacle. The lock is taken before the pledge is inserted: the insert holds a shared lock on that row (`pledge_resource_fk`), and two of them asking for the full one after it would deadlock

The locks are always taken in this order: the balance row, the account's rewards (`reward.Service.Start`), the resource. So two pledges of one account wait for each other and do not deadlock.

Any refusal rolls everything back, the reward included. What else differs from a paid pledge:
- The transfer is queued with `low_priority`
- On a transfer already under way `funded_at` stays: free pledges joining one after another would keep a dead transfer from ever timing out. A paid pledge moves it, as always

**`funded_vp` is counted, never added to or subtracted from**: `RecountResourceFundedVP` (`models/vault/resource.go`) sets it to the sum of the resource's funded pledges and says whether that covers `required_vp`. Every change of a pledge calls it after the change, in the same transaction; it locks the row itself. Until 2026-12-24 each caller did its own arithmetic: a pledge that had lost its points was subtracted again when it was removed, and the copy another member still paid for was marked expired and would have been deleted a week later; two pledges made at once counted as one. An account deletion takes its pledges along without a recount; the reaper's `RepairFunding` (below) sets that right within the hour.

#### RemovePledge

Removes pledge in transaction:
1. Deletes pledge, creates tx_log (`OpTypeClaim`, positive balance)
2. If the resource is not `vaulted`, deletes the pledger's reward on it that has no `ends_at` (`models.DeletePendingVaultReward`): the trial copy never came, so the account can take one again (`docs/rewards.md`). The same for a transfer that timed out and for a pledger who gave up on it; a reward whose copy is in stays, dated or not
3. Recounts `resource.funded_vp`; an unfunded pledge had left it already
4. If underfunded → marks resource expired and unfunded. A trial copy past its days that the balance does not keep (`overdue`) expires at the end of them, not now: the next reap takes it, as it would have with the pledge there

It returns whether a reward went back, and logs `vault reward returned` (Info, `user_id`, `resource_id`): the row is gone, so the line is the only trace.

Removing a pledge that is gone already changes nothing and returns `false`, without an error. The caller read the pledge earlier (two requests at once, `vault reap` walking its list), and by now the account may have a new pledge and a new reward on the same resource.

#### GetOrCreateResource

Idempotent. Returns existing resource or creates new one:
- Calculates `required_vp` from torrent size via REST API (`size / 1GB`)
- Extracts torrent name from API response

**An upload's pledge** (the owner's own files, `uploads.Owned`; the seal goes through rest-api, `api.SealUpload`):
- rest-api's first answer, with the pledger's claims, is the owner check, and is checked before the early return on an existing row: 404 → `ErrResourceNotFound`, no `reserved` → error, no finished file (`files_count == 0`) → `ErrUploadEmpty` (site: `vault.uploadEmpty`; JSON API: 409 `conflict`). A row left by a pledge refused for VP is not returned for an upload that is gone. An upload's ID in upper case is refused before any request: rest-api would answer it as the upload, and it would go the torrent's way.
- Without a row, the owner's points first (`requireVP`, the one `CreatePledge` uses): available VP against `size / 1GB` of rest-api's first answer — the finished files, what the modal asks for, not `reserved`, which also counts the parts the seal drops. Short of them → `ErrInsufficientVP` (site: `vault.noPoints`; JSON API: 403 `forbidden`), nothing sealed, no row, the upload still takes writes. Unlimited points skip the check. Until 2026-12-09 the seal came first and a refusal for VP left the upload sealed for good with its row.
- Then `api.SealUpload` (rest-api's `PUT /internal/uploads/<id>`) closes the upload for writing on the seeder (410 → `ErrResourceNotFound`, any other failure → error, no row), then rest-api is read again, uncached — the modal's answer from before the seal sits in the minute cache — and `required_vp` is `reserved / 1GB` of that answer: the finished files alone, the seal drops unfinished parts: the size checked, unless a file finished in between (below). No seal, no pledge: without upload calls (no `WEBTOR_API_SECRET`, or rest-api through RapidAPI) the pledge fails; `UPLOAD_URL` plays no part. The seal is for good.
- The check before the seal and `CreatePledge`'s are not under one lock (a `ponytail:` comment in `createUpload`): another pledge spending the points in between, or a file finishing between rest-api's answer and the seal, still gets the pledge refused after the seal — the upload stays sealed with its row, and the next pledge with points takes the row without sealing again.
- The pledge cannot be removed, on the site (`deletePledge`) or through the API (`removePledge`): the copy in Vault is the upload's only one. "Delete all" (`POST /upload/delete`) gives the VP back, frozen or not. `RemovePledge` itself has no guard: the reaper and the upload deletion call it.
- The upload's pledgers stay on Vault's uid list unfunded too (`GetPledgerIDs`): the owner keeps reading the copy while the pledge waits for points.
- The modal takes `Required` from the row when there is one (what `CreatePledge` compares with, for any resource), says `vault.uploadEmpty` instead of the Store button when nothing is finished, and warns `vault.uploadIncomplete` above it when a part is declared beyond the finished files (`uploadPledgeState`). An upload's lines say `vault.uploadNotice` where a torrent's say the freeze; `/vault` disables its box and draws no countdown; the profile splits the funded points into own files and torrents (`UserStats.FundedOwnFiles`, `FundedTorrents`).

#### IsPledgeFrozen, FrozenFor

Dynamic check: `FrozenFor(pledge)` is what is left of the freeze, `frozen_at + freeze_period - now()`, 0 once it is over, regardless of vault status; `IsPledgeFrozen` is `FrozenFor > 0`. One computation, so a page that says "frozen" always has a time left to say (`services/vault` `TestFrozenForIsTheFreezeLeft`). `GetUserStats` puts both on each `EnrichedPledge` (`IsFrozen`, `FrozenFor`).

#### recalculatePledgeFunding (internal)

Called when user's total changes. `planFunding` decides, for the pledges in creation order (oldest first), which are funded; the ones that differ are funded or defunded:
- The pledges running rewards pay for (`onTrial`, `docs/rewards.md`) are funded and take no points
- The others are funded while `total` lasts; one that does not fit is skipped and the next tried
- A trial copy past its days that the balance before did not hold either (`heldBy`: of the pledges that were funded; one that waited for points took none) is left funded for "Vault reward end (reaper)": defunded here, by a small plan taken in the hour before the reap or one that ended in it, it would live out the expire period with its letters

#### putResourceToVaultAPI (internal)

Called when resource transitions to funded. Checks Vault API status:
- If `StatusCompleted` → returns `vaulted` (caller marks the row)
- If not found, or being deleted (statuses 4–6) → calls `PutResource` to queue, returns `started`
- If queued, processing or failed (the Vault tries again by itself) → returns neither. When that transfer is at low priority and this pledge is a paid one, `PutResource` is called again without `low_priority`: it raises the transfer, which stays somebody else's (not `started`)

A trial that starts funding a reward's pledge meanwhile does not raise its transfer: no pledge is made, so nothing is put.

## Notification System

### Triggers

| Trigger | Key | Template | When |
|---------|-----|----------|------|
| Resource Vaulted | `vaulted-{resource_id}` | `vaulted.html` | Event `resource.vaulted` |
| Expiring Resources | `expiring-{days}` | `expiring.html` | Periodic CLI command, <7/3/1 days |
| Trial copy ending | `reward-ending-{resource_id}` | `reward-ending.html` | The same command, 24 to 48 hours before the end of a trial copy the balance does not keep |
| Transfer Timeout | `transfer-timeout-{resource_id}` | `transfer-timeout.html` | `vault reap` command |
| Resource Expired | `expired-{resource_id}` | `expired.html` | `vault reap` command |

An account whose trial copy the resource is (`docs/rewards.md`, "Letters") gets its own line in the first and in the transfer timeout: the date the copy is deleted, and that another can be taken. Everybody else's letters do not change by a byte (`TestVaultLettersTellTheRewardApart`).

### CLI Commands

**Send expiring notifications** (schedule daily via cron):
```bash
./web-ui notification send
```

**Reap expired resources** (schedule daily via cron):
```bash
./web-ui vault reap   # alias: ./web-ui v r
```

Selects resources where:
- `expired_at < now - VAULT_RESOURCE_EXPIRE_PERIOD` AND has pledges (unfunded), or
- `expired_at < now - VAULT_RESOURCE_ABANDONED_EXPIRE_PERIOD` AND has no pledges (abandoned), or
- `expired_at` is set, no pledges, and a `vault` reward on it is over (`ends_at <= now()`) that had not ended when it expired (`ends_at >= expired_at`): a trial copy, at the end of its days, or
- `funded_at < now - VAULT_RESOURCE_TRANSFER_TIMEOUT_PERIOD AND vaulted = false`

For each: removes pledges (returns VP), sends notifications, deletes resource. Partial failures logged and skipped.

Before that, each run resyncs balances — see "Balance resync (reaper)" —, settles the rewards — "Vault reward end (reaper)" — and then recounts the resources that disagree with their funded pledges (`RepairFunding`): sets `funded_vp`, and takes the expired mark off a resource they cover (Info `recounted funding` with the ids). If the recount fails, nothing is reaped in that run.

A resource written since the run listed it (a new pledge, a copy that has arrived) is left to the next run. `RemoveResource` deletes the row before it asks the Vault to delete the copy, in one transaction: a pledge made meanwhile refuses it, and the copy stays.

## HTTP Endpoints

Handler: `handlers/vault/handler.go` (registered only if vault service is not nil).

Files: `handler.go`, `index.go`, `add.go`, `reward.go`, `remove.go`.

Auth model: the route is registered without group middleware so the GET handler can do its own auth check; mutating `POST /vault/add` and `POST /vault/remove` are gated by per-route `auth.HasAuth`. Anonymous GET requests redirect to `/login?from=vault&return-url=/vault` (lang-prefixed via `i18n.LangPath` so `/ru/vault` round-trips correctly). The login page renders a contextual info card built from `vault.signInCard.intro` + `vault.signInCard.feature1..4` keys — the same keys are also rendered on the dedicated `/instructions/vault` page, single source of truth. The `signInCard` namespace is uniform across vault/library/discover; the card descriptor (which keys to render for a given `from`) lives in `handlers/auth/handler.go::loginCardFor` so the template stays declarative.

### POST /vault/add

Creates a new pledge. Auth required.

- Form: `resource_id` (required)
- Header: `X-Return-Url` for redirect
- Calls `GetOrCreateResource` → `CreatePledge`
- `reward=1`, optional `surface`: the account's trial copy instead of points (`handlers/vault/reward.go`, `docs/rewards.md`, "The Vault reward"). `createRewardPledge` refuses a link and an upload (`RewardTorrent`), a reward that is not `available`, and a torrent the user has a pledge on, all before `CreateRewardPledge`; the refusals read `vault.reward.unavailable` or, for the size, `vault.reward.tooBig`. A finished copy in the Vault reads `unavailable` too: it is somebody else's. The arm is not asked: a link from the offer may open in a control browser. A second click, in turn or at once with the first, is answered as the first. The start is logged: `reward started` with `kind`, `surface` (`reward.SurfaceOf`) and `user_id`
- Two requests for one torrent at once share the row the first of them made (`CreateResource`)
- Redirects with `status=success` or `err=<message>`

### POST /vault/remove

Removes pledges. Auth required (middleware).

- Form: `resource_id` (the resource page's remove modal) and/or `resource_ids`, comma-joined (the dashboard's "remove selected"). One field rather than a box per field: `lib/async.js` posts multipart, Go's multipart reader stops at 1000 parts and gin swallows that error, so a part per box arrived cut to nothing or to a tail. `web.FormBulkIDs` reads both, drops empty and repeated values (a repeat would fail its second removal as "no pledge for this resource") and refuses more than `web.MaxBulkIDs` (1000; the page's "Select all" stops there)
- Per id (`deletePledge`): an upload's pledge is refused first (`vault.uploadNotice`, see "An upload's pledge"); no row and no pledge of the viewer's are one answer (`error.not_found`; wrapped among several it reads as the generic error, as every `UserError` does there; see "Vault's word only to the resource's pledgers"); checks freeze status, error if frozen; calls `RemovePledge` — one transaction per pledge, as before
- One failure does not stop the rest (`deletePledges`): the ones before it are already committed, and the user gets as many as can go rather than a selection cut at an arbitrary row. The first failure is the one reported, wrapped as `failed to remove N of M pledges: …` — `ClassifyError` matches by substring, so `frozen` still reads as `error.pledge_frozen`. The dashboard says it: `GET /vault` reads `status=error&err=` into `ErrKey` and draws it above the table (the resource page's modal reads its own, `from=/vault/remove`)
- Redirects with `status=success` or `status=error&err=<message>`

### GET /vault

"My Vault" dashboard. Anonymous visitors are redirected to `/login?from=vault&return-url=/vault` (handler-level check in `handlers/vault/index.go`); authed users see `templates/views/vault/index.html`.

Reachable from the top nav via the dedicated Vault button (`templates/partials/nav.html`, layered-diamond icon matching the canonical Vault icon used in profile and the Save-to-Vault button, visible to everyone — `aria-label="Vault"`). The library button next to it shortened from "My Library" → "Library" (key `nav.library`) to make room.


Dashboard shows three blocks (the third with its "remove selected"):
1. **Content stats** (primary): Saved (vaulted), Loading (funded, transfer in progress — hidden when 0), Expiring (lost backing). Numbers tinted purple/cyan/pink to mirror the badge palette.
2. **Vault Points stats** (secondary, compact): Total / Available / Funded / Frozen.
3. **Active torrents table** with per-pledge status badges. When the table is empty, what gets rendered depends on tier:
   - **Free tier** (`Claims.Context.Tier.Id == 0`, mirrors `services/claims.IsPaid`): inline upsell card — vault icon + `vault.dashboard.upsellTitle`/`upsellSub` on the left, `btn-soft` CTA "Get a plan" linking to `/donate` (`data-umami-event="donate-vault"`, `data-umami-event-tier="free"`). Replaces the empty-state hint because a free user has zero VP and can't act on it.
   - **Free tier with a trial copy** (`docs/rewards.md`; not the control group of the next steps, for whom the reward is not even read): an offer card (`docs/uikit.html` §29). While the account can have one (`PledgeListData.Reason` `try`) the terms, "Open a torrent" to `/` and the plan button outlined; once it is spent (`used`) that the next torrent takes a subscription, and the button filled (`vault-page` in `docs/offers.md`). Any other answer, and a reward that cannot be read: the upsell card above (`TestEmptyVault`, `TestEmptyVaultIsUnchanged`).
   - **Paid tier**: empty-state illustration with hint pointing back to the "Save to Vault" CTA on resource pages.
   - The library marks its rows and cards with the same status (`docs/library.md`, "The Vault mark"): `vault.Pledge.State` repeats this column's order (not funded, then loading, else saved), and the column's `ShowProgress` and the mark's "Loading" ask the same `vault.Resource.Loading`. The column does not call `Pledge.State`: change its order and `Pledge.State` together.
   - **Remove selected** (`templates/partials/bulk_select.html`, `assets/src/js/app/bulk_select.js` — the same component as the library's, `docs/uikit.html` §23). "Select" beside the table's title puts the table in select mode: each row's first cell trades its icon for a checkbox, the title row sticks under the nav with "Select all / Remove (N) / Cancel", and Remove asks `vault.bulkRemoveConfirm` (points come back; a torrent left underfunded may be removed), or `vault.bulkRemoveTrial`, without the points, where one of those that can go is a trial copy, before posting the checked ids, comma-joined as `resource_ids`, to `POST /vault/remove`. A **frozen** pledge's box is rendered disabled with `vault.pledges.frozenDesc` as its title — "Select all" skips it, and the server would refuse it anyway. Offered only while at least one pledge is out of its freeze (`$removable` in the view): otherwise select mode would have nothing to select. JS-only: without it the toggle stays hidden and single removal stays in the resource page's modal. The selection survives the table's own reload when its status tokens are renewed (the ids are put back on the rows still there).

Data structures:

```go
type PledgeDisplay struct {
    PledgeID     string
    ResourceID   string
    Resource     *vaultModels.Resource
    Amount       float64
    IsFrozen     bool          // computed via IsPledgeFrozen
    FrozenFor    time.Duration // what is left of the freeze, said under the amount
    Funded       bool          // from DB
    CreatedAt    string        // formatted
    ExpiresIn    time.Duration // for unfunded pledges with expired resources
    ShowProgress bool          // funded but not yet vaulted — wires up live SSE row
    Reward       *reward.Status // a trial copy that goes when its days are over, nil otherwise
}

type PledgeListData struct {
    Pledges               []PledgeDisplay
    Stats                 *vault.UserStats
    FreezePeriod          time.Duration
    ExpirePeriod          time.Duration
    TransferTimeoutPeriod time.Duration
    IsFree                bool // tier-id 0 → render upsell instead of empty-state hint
    Reason                vault.Reason   // an empty page's, for a viewer without a plan
    Reward                *reward.Status // the terms Reason is of
}
```

Per-pledge states in the table: `Frozen` (the VP cell, cyan snowflake — not a pill — with the time left under the amount), `Expiring` (pink pill, clock, the time to removal under it), `Saved` (Vault's purple pill with its layers). These describe **VP claimability**, not the resource's content state — the dashboard subtitle calls this out for users.

**Frozen row** (2026-10-26). The amount keeps its snowflake (`role="img"` added to its `aria-label` `vault.pledges.frozen`: without the role some screen readers skip the label; not checked with one), and under it, as visible text — a `title` is all a phone never shows — `vault.pledges.frozenLeft` ("13 h 20 min left", `text-[11px] text-w-sub`, its own line like Expiring's time under its pill). The VP column is a fixed `w-24`, its cell `px-1`: daisyUI's td padding left 64 of the 96px to the text, which wrapped "13 h 20 min / left" even at 1280px and could not hold de's or pl's duration whole (77 and 82px at 11px Inter). Measured in a 360px iframe viewport (a real one: `sm:` off) with the built CSS, every locale's line fits without overflowing and its duration never splits: one line in en, nl, ru and tr, two in cs, de, es, fr, it, pl and pt ("noch / 13 Std. 20 Min."); the columns keep their widths (32/14/96/144px: the name column's 14px is the squeeze described under Width, not this line), no horizontal page scroll; at 1280px en is one line. The status guide's Frozen row (`vault.pledges.frozenDesc`, also the disabled box's title in select mode) states the configured period: "A new pledge is frozen for 24 h and can't be removed until then. The time left is shown under its points." — absent when no freeze is configured. `handlers/vault` `TestVaultFrozenRowSaysTimeLeft`.

**The trial copy's row** (`docs/rewards.md`). Under the badge the pledge taken as the Vault reward says until when the copy is kept (`data-vault-reward`, `text-[11px] text-w-sub` as Expiring's time, the text `vault/reward-state` shares with the modal), by `reward.StateOf` of `EnrichedPledge.Reward`:

- pending: "the days start once we have it" — the copy is still loading, nothing is counted yet;
- otherwise: until which date. Over, the same: the row goes with the next `vault reap`.

Not said once the balance keeps the copy, on a plan or not: the pledge is then one like any other (`EnrichedPledge.Reward` is nil).

It stands in the status cell and not under the name: at 320–360px the name's column is 0–14px wide. Measured 2026-12-24 in headless Chrome with the built CSS at 320, 360 and 1024px: every locale's line stays inside the cell, in two to four lines on a phone. `isFreeTier` is the tier's and knows nothing of the reward: the upsell stands where the table is empty, and an account with a trial copy has a row. The date is localized by `progress.js`, on a page with no live row too. A row without a trial copy did not change (`TestVaultPageFixtureIsCurrent`, `TestVaultRowSaysTheReward`).

**Durations** — the template func `duration $.Lang d` (`web.Helper.Duration`), here and on the help page: the two largest units in the page's language, from the download ETA's keys (`offer.eta.*`: abbreviated, so no plural forms and short enough for this column), one unbreakable token: every space in it is a no-break one, the one between its parts too — the strings keep a plain space there for the download ETA, and a phone broke "13 h / 20 min", the number a frozen pledge's line is there to say, in every modal. Rounded up to the minute (to the hour from 48 h), rounding before splitting ("1 h", never "60 min"): it counts a wait, and a rounded-down "13 h" of 13 h 20 min sends the user back into a refusal. Under a minute is "1 min". Days only from 48 h, so the 24 h freeze reads "24 h" and the 7-day expiry "6 d 23 h". It replaced `durafmt`, which is English only: the Russian help page said "замораживаются на 1 day", the dashboard's Expiring time "5 hours" in every language (`services/web` `TestDurationRoundsUpInTheViewersLanguage`). The Expiring time rounds up too — up to a minute (an hour beyond 48 h) more than is left before removal. A duration can end in a dot (de "Std.", pl "godz." and "d.", ru "дн."), so no sentence ends right on its placeholder: four ru and pl help-page sentences read "7 дн.." and "7 d.." (`handlers/instructions` `TestVaultHelpNamesTheRealButton` fails on a double stop in any locale; `TestVaultFreezeLinesInEveryLocale` on the modal's lines).

**Every status pill on the page is the transfer status's badge** (2026-09-25): the one element `templates/partials/status/badge.html` renders (`status/badge`) — the resource page's badge while nothing moves — with its classes, tones, icons and size, and the one renderer `assets/src/js/lib/statusBadge.js`. The pledge states are that element made in the template (`statusBadge "vault" "vault" (t … "vault.pledges.saved")`, `statusBadge "pink" "clock" …` — `handlers/resource` `Helper.StatusBadge`, no id: a page carries many), the status guide's two pills too (each the `<dt>` of its row in the guide's `<dl>`, the VP snowflake the first); the badge's icons are on the page once (`status/badge_sprite`, outside the async-reloaded table). `pink` is the Vault page's own tone (style.css `.tx-badge[data-tone="pink"]`), which statusview never sends. Before, `vault/progress.js` kept its own `BADGE_CONFIG` copied from the old badge, which had drifted: no `missing_idle` / `vault_missing`, the old pause glyph, green "Saved", no cyan "checking". Tests: `handlers/vault` `TestVaultRowsDrawTheStatusBadge`; `lib/statusBadge.test.js` (the resource page's badge and every pill here have one shape); `lib/vaultProgress.test.js` against a generated page with two live rows (each stream draws into its own row).

### Live progress rows

For pledges with `ShowProgress = true` (funded, not vaulted, not expired) the row becomes a live progress display:

- **Lightning icon (leftmost cell)** — single `text-w-pinkL` SVG with the `vault-pulse` class (gentle opacity pulse `1 → 0.45 → 1` on a 1.8s ease-in-out infinite loop, defined in `assets/src/styles/style.css`). Pure heartbeat — no fill / glow / motion paths. Still under `prefers-reduced-motion: reduce` (2026-10-03). Vaulted rows render the same SVG with `text-w-pinkL` but no `vault-pulse` class. Frozen / Expiring / unfunded rows render no icon.
- **Row-wide background fill (`<tr>`)** — JS sets `style.backgroundImage = "linear-gradient(to right, <tint> <pct>%, transparent <pct>%)"` on each SSE message. Tints (low alpha, the bar is a wash not a hard fill): `caching` `rgba(0,206,201,0.10)`, `cached`/`idle` `rgba(0,206,201,0.06)`, `vaulting` `rgba(108,92,231,0.12)`, `vaulted` `rgba(34,197,94,0.08)`. SSR ships the row with no `style=` attribute — the row is plain until the first SSE message lands, so there's no SSR/SSE flash.
- **Status badge** — the status badge element (above), rendered by the server as statusview's `checking` (cyan dots, "Checking activity…" — what statusview says of a torrent nothing has been asked about yet, `Torrent.Pending`) until the first message, which can take seconds (the stream waits for the seeder's first answer). A real state at the size of every other badge (24px tall), not an empty pill of dots that grew and re-centred when the stream filled it (`handlers/vault` `TestVaultRowsDrawTheStatusBadge` holds it to `statusview.Build`'s). Every message of the row's stream carries `badge`: `statusview.View.Badge` of the same status, built by the same `present` with **no viewer** (the dashboard draws none, and its stream never follows one) and the stream's own swarm hold, so a transfer from peers without the whole file does not blink "waiting for missing pieces" between its pieces (`handlers/resource` `TestPresent_DashboardBadgeHoldsThroughAGap`). Every state is the resource page's: "Vaulting 64% (9 seeders)", `vault_missing` "Waiting for missing pieces · 58%" once the seeder knows the peers' pieces, `vault_waiting`, `vault_failed`, and — should the Vault row be unreadable — the caching ones with `missing_idle`. `lib/statusBadge.js` writes tone, icon, pulse and words into the same nodes (`lib/vaultProgress.test.js`: node identity across every state, each ending where a fresh server render of its badge would). On `state == "vaulted"` the row takes the page's word, "Saved" (`data-vault-saved-label`), for the server's "Stored in Vault": it ends exactly as a finished pledge's pill is drawn, and the SSE source closes. A message without `badge` — a server from before it, during a rolling deploy or after a rollback — leaves the badge as it is (the fill and percent still move; no badge is made up from `state`, which would be a combination statusview never sends), and `vaulted` still ends as "Saved": the stream closes on it, and a row left on its first badge would stay so until a reload (`lib/vaultProgress.test.js`).
- **Width** — in this table the badge's words wrap (2026-10-03; `#vault-pledges .tx-badge .badge-text`: `white-space: normal`, hyphenated by the page's `lang`, a word wider than the column broken anywhere). They used to end in an ellipsis with the whole text in a `title` (`partials/status/badge.html`, `lib/statusBadge.js` — still there, and still how the resource page's badge works), which a touch screen never shows: on a phone the column leaves the words 68px, and 12 of 14 states were cut ("Ждём сидо…", "Сохраняет…", "Vaulting 64% (9 seeders)" 41% of it, "Übertragung fehlgeschlagen…" 20%). Measured 2026-10-03 in headless Chromium with the built CSS at 360 and 390px: no state cut or out of its cell; most take two to five lines, de `vault_failed` seven (`Übertragung fehlgeschlagen, neuer Versuch 12% (3 Seeder)`); one line from `sm` for the common labels. The column is `w-36 sm:w-60 md:w-72`. On a phone the name column is squeezed to nothing by the VP and status columns (29px at 375, 68px at 414) — true before this change too (`w-24` + `w-36` of ~300px); giving the badge more of the row (a narrower VP column on phones, the swarm `.tx-bx` hidden there) is the owner's call.
- **Stream contract** — `GET /:resource_id/status` (the resource page's route: `/<hash>/status`, `/ru/<hash>/status` — prefixed but for English, `langPath`; there is no `/resources/…` path) without `session=1`: `state`, `progress`, `badge` (`{tone, icon, pulse?, label, extra?}`, localized), no `view`; ends after `vaulted`. A message carries only what the page and the dashboard read — `state`, `progress`, `pieces`, `active`, `missing`, `pieces_label`, `view`, `badge`, `final` (`TorrentStatus`; the rest is what the view is built from). The old fields (`label`, `swarm`, `seeders`, `leechers`, `peers`, `rate`, `rate_label`, `paused`/`paused_hint`, `no_seeders`/`no_seeders_hint`, `checking`, `pieces_done`/`pieces_total`) were dropped on 2026-10-03: nothing read them since bf27b9a8 (2026-09-26), and the smoothed `rate` changed every second, so the dedup let through messages that drew nothing new — on a download moving at a piece a second, 35 messages in 26 s instead of 16, 102 KB instead of 44 KB on the page's stream and 27 KB instead of 9.5 KB on a dashboard row's (`TestStatusStream_EveryMessageSaysSomethingNew`). The JSON the loop deduplicates on is the one written, not encoded again. The piece bar's data (`pieces`, `active`, `missing`, `pieces_label`) goes out only where the view draws a bar (`view.bar.mode == "pieces"`, statusview's `bar`: one policy, no second list of states in the handler), so never on a dashboard row's stream, which draws no bar — it was three quarters of a row's bytes (the same 26 s: 9.5 KB → 2.2 KB). The page's stream (`session=1`) has the badge in `view.badge` only, never `badge` as well. `handlers/resource` `TestStatusStream_DashboardCarriesTheBadge`, `TestStatusStream_DashboardBadgeIsThePagesBadge` (the dashboard's badge equals the page stream's `view.badge` for the same status with no viewer, and the page's stream has no `badge`). Cost of building the badge on this path, measured (Apple M3 Pro, `present` + `json.Marshal`, vaulting 64%): 8.5 µs, 9.6 KB, 125 allocs a message, against 2.3 µs / 2.6 KB / 37 before; about two a second per live row (the 1 s tick and the seeder's 1 s stats), no I/O (the offers are an atomic catalog). 100 live rows fleet-wide ≈ 1.2 ms CPU/s. Identical input for 60 ticks sends nothing new in any of the 14 states.
- **Wiring** — `assets/src/js/app/vault/progress.js`. One `EventSource` per active row pointing at the existing `/:resource_id/status` endpoint (`langPath`, `handlers/resource/status.go`); no new backend endpoint. Inactive rows stay static and don't open SSE. On `state == "vaulted"` the JS removes the `vault-pulse` class so the icon settles to fully opaque.
- **Dev preview** — the page's `debug_status=…` and the rest of the transfer status's debug params (`lib/statusDebug.js`, the same list the resource page forwards) ride along to every live row's stream, so any state can be looked at on `/vault`: `/vault?debug_status=vaulting&progress=58&peers=12&seeders=0&availability=0.73&debug_missing=holes&wanted_missing=5` (`vault_missing`), `…debug_status=vault_failed&progress=37&seeders=3`, `…debug_status=vaulted` (the row turns into "Saved"). Inert under release: the server's `gin.Mode()` check in `debugStatus` is the only gate (`lib/statusDebug.js` forwards from any URL), held by `handlers/resource` `TestStatusStream_DebugPreviewIsInertInRelease`.

### GET /vault/pledge → 301

Backwards-compat redirect to `/vault`. The page was renamed from "Pledges" to "My Vault" to ditch the financial connotation of "pledge/вклад" and align with the brand-driven CTA "Save to Vault".

## Future work

- **Clickable stat-cards as filters**: tapping "Expiring: 2" on the dashboard could filter the pledges table to that subset. The stat blocks already carry IDs that would make this cheap.
- **Auto-refresh for the Loading metric**: while transfers are in flight, polling the dashboard via `data-async-layout` would let users watch the count drop without a manual refresh. The per-row progress already covers this for individual rows; the aggregate `Loading` stat still requires a manual refresh.

## UI Components

### Vault Button — `templates/partials/vault/button.html`

Shown in the resource page's header for authenticated users when vault is available.
- "Save to Vault" (`vault.keepAvailable`) → opens the pledge add modal at its confirm step
- "Saved to Vault" (`vault.supporting`, the viewer's own funded pledge) → opens the same modal at its saved view, where Remove Pledge lives
- Uses `data-async-target` and `data-async-push-state="false"`

The help page (`templates/views/instructions/vault.html`) names the button by `vault.keepAvailable`, put into `instructions.vault.howStep1` as `{{.Action}}` at render time — the step had its own copy of the label, which stayed "Keep This Torrent Available" long after the button was renamed (`handlers/instructions` `TestVaultHelpNamesTheRealButton`).

### Pledge Add Modal — `templates/partials/vault/pledge-modal/add.html`, `add/success.html`, `card.html`

Two looks of one form. The control group of the next steps (`docs/next_steps.md`) has the one of this section's first half; everybody else the framed one ("The framed window" below), which says the same with other words and no points.

States: sufficient VP → confirm form; insufficient VP → upgrade link; success (just pledged: `?from=/vault/add&status=success`, honoured only over a pledge of the viewer's own, 2026-12-18) and saved (`Funded`: the viewer's own pledge is funded) — both `add/success.html`, vaulted or not; error.

**The freeze, before the click** (2026-10-26). A paying user pledged 103.50 VP of 250 to a 111 GB pack 2.7 s after opening this modal, then met the frozen dialog seven times and asked support how long the freeze is. Wherever the Store button is, the last line before it (below "What is Vault?") says what the click commits to: `vault.freezeNotice` "Saving freezes 103.50 VP for 24 h. After that you can remove the pledge at any time, and the points return to your balance." — the amount is `Required` as the table prints it, the period `VaultPledgeAddForm.FreezePeriod` (the configured one, never a hardcoded 24 h). Unlimited points get `vault.freezeNoticeShort` (no amount, no balance to return to: the pledge is still frozen). Not enough points: no button, no line. No freeze configured: no line. Not an alert and not in the button's label (a German label with the amount would not fit beside Cancel): it is a condition of the pledge.

**A frozen pledge offers no Remove.** The saved view — right after pledging and whenever the header button reads "Saved to Vault" — showed Remove Pledge, certain to be refused for the first 24 h. While the viewer's own pledge is frozen (`VaultPledgeAddForm.FrozenFor > 0`, from the pledge `prepareVaultPledgeAddForm` already loads whenever the resource has a row) the view says when it will work instead, `vault.frozenFor`: "This pledge is frozen for another 13 h 20 min. Every pledge stays frozen for 24 h after it is made. After that you can remove it here." — and "Got it!" is its only action. Not frozen: Remove Pledge as before. No live countdown: reopening recomputes, and a freeze only ever ends, so a Remove that is shown never becomes wrong. No amount in this line: an unlimited or a no-longer-funded pledge has none to return. Just after the click the time left rounds up to the whole period (the first minute at 24 h, the first hour from 48 h), and the line read "frozen for another 24 h. Every pledge stays frozen for 24 h" just after the confirm step had said 24 h: while the two read the same, the view says the period once, `vault.freezeNoticeShort` — "Once saved, the pledge is frozen for 24 h. After that you can remove it at any time." (`TestVaultJustFrozenPledgeSaysThePeriodOnce`).

The framed window (below) says it in one sentence instead, `vault.plan.frozen`: "In 13 h 20 min you can remove the copy from Vault." The control group's lines are one partial, `vault/pledge-modal/freeze-note` (`freeze-note.html`, called with the sentence): the dashboard's snowflake, `aria-hidden` (the words say frozen), `text-sm text-w-sub`. Which sentence a frozen pledge gets is `vault/pledge-modal/frozen-for` beside it, called with the modal's context by the saved view and the remove dialog alike.

**Stored by other people's pledges** (UX audit M2, owner 2026-12-13; reversed in part by the owner 2026-12-18). On a resource other people's pledges already keep, the badge next to the button said "В Vault" / "Vaulted" and the button "Save to Vault": the click read as a no-op or as the way to watch it, while it is the viewer's own pledge — the full `RequiredVP` (`services/vault` `CreatePledge`), frozen for the freeze period, the resource in "My Vault" and kept even if the others remove theirs. The button's label stays. The badge (`resource.status.vaulted`, the resource page and a link's undated copy) names the resource's state: "Хранится в Vault" / "Stored in Vault", never "Saved" (`vault.supporting`, the button once the viewer's own pledge holds it); the dashboard's rows still say `vault.pledges.saved`. The transfer chain on the same page says the badge's verb too: Vault's node (`resource.status.chain.saved`) reads «Vault: хранится ▸ Вы» / "stored", in every language the verb of its own badge (owner 2026-12-13; it was «сохранено» / "saved", the button's word). Whether people press Save to Vault on stored resources: Umami's `stored` on the three Save to Vault events, `docs/analytics.md` "Save to Vault on a stored resource".

**Vault's word only to the resource's pledgers** (owner, 2026-12-18). Vault is per-user storage deduplicated per resource. On 2026-12-13 the badge above was shown to every viewer, anonymous ones included, and a signed-in viewer without a pledge read in the modal "Already stored in Vault. Your pledge adds it to My Vault and keeps it there even if others remove theirs." (`vault.storedByOthers`); a private torrent's refusal said "A copy of this torrent is kept in Vault" to any signed-in viewer without a tracker record. To a stranger all of it read as Webtor sharing one user's stored files with others. Now the resource's Vault state is said only to a viewer with a pledge of their own on it: a `vault.pledge` row of theirs, funded or not (`vault.GetPledge` non-nil — the library's Vault mark asks the same; the header's "Saved to Vault" also needs that pledge funded, and the resource). Anonymous viewers never have one, and nothing is read for them; nor for a resource without a `vault.resource` row. Anyone else:

- **the status** shows a stored copy as the file whole in our cache ("Cached" / «В кэше», 100%, the cache node, no Vault word, no purple, no date) and a transfer under way, queued or failed not at all — the seeder's own status, as if nobody had pledged (`vaultShown`, `docs/transfer_status.md` "Who is shown Vault's states"). The bytes still come from the copy: dedup and serving do not change (rest-api's `~v`).
- **the pledge modal** says nothing of the resource's state, but for a viewer with a trial left, whom the framed window tells the torrent is cached, the badge's own word (`vault.plan.cached`, below): the line is gone, and `vault.storedByOthers` with it from all 12 locales. What the click costs is still said by the freeze line (`vault.freezeNotice`).
- **the saved view** (`add/success.html`, which says `vault.alreadyStored` for a vaulted row) opens only over a pledge of the viewer's: `?from=/vault/add&status=success` is anyone's to type, and without one it is the ordinary form (`prepareVaultPledgeAddForm` reads the viewer's pledge whenever the row exists, funded or not).
- **the private refusal**'s `private.page.vaultKept` is added only over a pledge of the viewer's (`Handler.vaultKept`, the status's `ownPledge` read).
- **Remove Pledge** with nothing of the viewer's to remove answers the same whether the resource has a row or not (`deletePledge`'s `errNoPledge`, `error.not_found` "Resource not found."), as the JSON API's 404 "no pledge for this resource" already did. It said "Resource not found." for no row and the generic error over someone else's: two clicks on `?pledge-remove-form=true` told any signed-in user whether someone else had the resource in Vault (`TestRemoveUploadPledgeRefused`, its last step).

The pledger's view does not change: the badge "Stored in Vault", Vault's node, the hints, a link's "Vault copy of <date>", the saved view, the My Vault rows. Not changed either, and not Vault's word: Discover's "Instant" chip and Stremio's `[⚡WT]` (`docs/cache_index.md`: they never name Vault), the Save to Vault button's label (per viewer already), the JSON API's `funded_vp` (pledgers only). Umami's `stored` stays the resource's fact at render, whoever the viewer (`docs/analytics.md`). `TestPledgeModalSaysNothingOfOthers`, `TestPledgeFormPageSaysStored`, `TestPrivateRefusalPage` ("kept in Vault"), and the status's in `handlers/resource/vault_shown_test.go`.

**The framed window** — `pledge-modal/card.html`, an offer card (`docs/uikit.html` §29) instead of the box above. `pledge-modal.html` draws it for everyone but the control group of the next steps, and for `?surface=no-peers` or `slow-peers` in either (below); the control group's box is byte for byte as it was (`TestVaultModalWithoutRewardIsUnchanged`, `TestVaultRemovalIsUnchanged`). One form at a time: after a removal on a page with `?pledge-form=true` in its address both are here, and the removal is drawn. No points in it but in the texts of uploads and links: a torrent takes gigabytes. The first row that holds:

| State | Says | Action | Lower row, left to right |
|---|---|---|---|
| success, or `Funded` | under "Saving a Vault copy" (`link.vaultCopying`) while the copy is on its way, "Saved to Vault" (`vault.supporting`) once it is in: that Vault is fetching it and a word comes (`vault.plan.kept`, on a trial copy `action.noPeers.wait.kept`: a letter; `vault.pledgeSuccess` for an upload or a link), or `vault.alreadyStored`; a trial copy's state; when it can be removed (`vault.plan.frozen`) | — | on a trial copy, not on a plan: the plan button, outlined; "Got it"; Remove unless frozen or an upload's |
| error | `vault.error` and the reason | — | "Got it" |
| an upload with nothing finished | `vault.uploadEmpty` | — | "Got it" |
| `Reason` `try` | `vault.reward.lead` + `.terms`: the size and the days of the terms; a private torrent's warning | starts the trial copy: `reward=1`, `surface`, `_csrf` to `POST /vault/add` | the plan button, outlined; "Got it" |
| `Space.Fits` | `vault.plan.lead`, what it takes and what is free, the bar, a private torrent's warning; small: kept while subscribed (`hasPlans` and on a plan), when it can be removed (an upload's `vault.uploadNotice`) | `POST /vault/add` for points | "Got it" |
| `Reason` `too-big`, `used`, `plan` | the trial's limit and the torrent's size; that more, or any, takes a subscription; with a trial left and a finished copy here (`Vaulted`), that the torrent is cached and the trial is for another one (`vault.plan.cached`: the page's own word, not Vault's, whoever keeps the copy) | disabled | the plan button, filled; "Got it" |
| no room | `vault.plan.short` with the numbers, the bar; to remove something, a larger plan, or both | disabled | "Compare plans" to `/donate` when a larger plan has room; "Got it" |

- **It reads and looks as the no-seeders card does** (`docs/warmup.md`), so that Vault is offered in one way: the trial's terms are one sentence in both (`vault.reward.terms`), a member's texts are the trial's without the letter (an instance may have no mail) and without explaining the Vault, the same icon, the action beside the title (42rem, so the card's wide layout holds), the same "Got it" (`action.noPeers.gotIt`) to close it whatever it says; "Cancel" is only the answer to "remove?". A torrent's window speaks of removing the copy, not the pledge (`vault.plan.takeOut`, `.takeOutConfirm`, `.frozen`); the word is left in what it shares with the control group: a refusal, a removal that gave the points back, an upload or a link just saved.
- The plan button is `vault/plan-cta`, surface `vault-window` (`docs/offers.md`). The button of the action says `vault.startInBackground` for a torrent, `vault.storeInVault` for an upload and a link: their bytes are here or a click away, there is nothing to wait for.
- **`VaultPledgeAddForm.Reason`** (`addReward`) is `vault.RewardReason`'s answer for a viewer without a plan, `Reward` the whole status with the terms. A pledge on a trial that the balance does not keep (`EnrichedPledge.Reward`, what `/vault` says its row by) is `own` for anybody: on a plan whose points are taken, and in the hour between the end of the days and the next reap. The saved view then has the copy's state (`vault/reward-state`) in place of `vault.pledgeSuccess` and `vault.alreadyStored`: a copy on its way may never come, and one that is in goes on its date. On its way, `action.noPeers.wait.kept` stands above it. In either group.
- **`Space`** (`VaultSpace`), read for this window alone: the sizes (`vault.GB`: what it takes is rounded up where it does not fit, so it never reads as less than what is free), the bar's percents, and `Larger`, the Vault of the smallest plan on sale with room for the torrent beside the rest (`offer.Service.VaultAbove`). Unlimited points: no bar, no "free".
- **`?surface=no-peers`**, and `slow-peers` on a slow swarm, is written only by an offer of the trial copy, the no-seeders card's for a guest and for a private torrent (`docs/warmup.md`; the rest start it on the card). The arm is a browser's, and such a link may be opened in another one, so the form is the treatment's in either. The surface goes on with the start; without one it is `modal`. A guest gets here only in the browser that asked for the sign-in letter: the way back is kept in its session (`return-url`, `handlers/auth`), not in the letter. A letter opened in another browser ends at the library and the profile, as after any other sign-in, and the trial copy is still to be taken from the torrent's page.
- **A refused start** (`vault.reward.unavailable`, `vault.reward.tooBig`: the trial was taken in another tab, the size turned out larger) is no error where the window itself says why and what next: with `Reason` `too-big`, `used` or `plan` the status is dropped (`saysWhy`). So it is for `vault.reward.unavailable` on a plan, taken in another tab: the window is the ordinary one of a member, with the space and the form on points. In the control group, for any other key and while the trial can still be had it is the error it was.

A reward that cannot be read is `plan`, with a Warn: a subscription is the way that holds for sure. `handlers/resource/reward_modal_test.go`: every state in every language (`TestVaultWindowFrame`), the words and the buttons (`TestVaultModalSaysWhy`, `TestVaultModalForAMember`), the numbers (`TestNewVaultSpace`), the refusals (`TestVaultModalAfterARefusal`).

### Pledge Remove Modal — `templates/partials/vault/pledge-modal/remove.html`, `card.html`

States: frozen; an upload's (never removed, `vault.uploadNotice`); confirmation; success; error. Outside the control group the same states and events in the frame of an offer (`card-remove`): Remove is the card's action, the way out stands in the lower row. Frozen — still reachable by its URL (`?pledge-remove-form=true`) and from a page an older deploy rendered: a line with the time left, `vault.frozenFor` in the control group, the shorter `vault.plan.frozen` outside it (`VaultPledgeRemoveForm.FrozenFor`, `FreezePeriod`), in place of "come back later when the freeze period expires", which gave no time (`vault.frozen`, deleted). Success says the points are back (`vault.removeSuccess`), unless there were none. `POST /vault/remove` decides it from the pledge it takes out (`Vault.TrialOf`), not from the viewer's plan: a trial copy (`docs/rewards.md`) took no points, whatever its owner has bought since. It says `vault.reward.removed` — saving the torrent again takes a plan — or, where that is not so (the copy was still on its way, which leaves the try to the account, or the owner is on a plan), `vault.removed` alone. The redirect carries the words in `message`, and the window knows them by it (`removedKey`, `VaultPledgeRemoveForm.Removed`).

`handlers/resource` `TestVaultConfirmSaysTheFreezeBeforeTheClick`, `TestVaultFrozenPledgeSaysWhenRemoveWorks`, `TestVaultJustFrozenPledgeSaysThePeriodOnce`, `TestVaultFreezeLinesInEveryLocale` (all 11 locales fill both lines' placeholders with their own durations, with no double stop). Measured from these templates with the built CSS in a 360px iframe viewport, all 11 locales: a line takes three to six lines (pl's frozen line six), nothing overflows, no duration splits across lines; screenshots at 360 and 1280px for en, de, ru, pl.

### Resource Handler Integration — `handlers/resource/get.go`

- Sets `d.Vault = s.vault != nil`
- `prepareVaultButton` → determines button text based on pledge status
- `prepareVaultPledgeAddForm` → calculates VP stats, required VP, torrent size; the freeze period, and `FrozenFor` of the viewer's own pledge; what a viewer without a plan can have and how much space the torrent takes (`addReward`)
- `prepareVaultPledgeRemoveForm` → `FrozenFor` of the viewer's pledge and the freeze period

## Vault API SDK — `services/vault/api.go`

HTTP client for external Vault API service.

### Resource Status Constants

| Status | Value | Description |
|--------|-------|-------------|
| StatusQueued | 0 | Queued for processing |
| StatusProcessing | 1 | Being processed |
| StatusCompleted | 2 | Fully stored |
| StatusFailed | 3 | Storage failed |

Helper methods: `IsStored()`, `IsFailed()`, `IsProcessing()`, `GetProgress()`.

### API Methods

| Method | HTTP | Endpoint | Returns |
|--------|------|----------|---------|
| `GetResource` | GET | `/resource/{id}` | Resource or 404 |
| `GetResourceCached` | GET | `/resource/{id}` | Cached (1min TTL) |
| `PutResource` | PUT | `/resource/{id}` | 202 Accepted. `low_priority: true` in the body for a transfer nobody pays for: the Vault runs at most `LOW_PRIORITY_MAX` (its own setting) of those at a time. `GetResource` answers the field. A Vault without it ignores it and fetches the resource as any other |
| `DeleteResource` | DELETE | `/resource/{id}` | 202 Accepted |

Constructor `NewApi` returns `nil` if `VAULT_SERVICE_HOST` is empty.

## Business Rules

1. **Balance**: non-negative, `NULL` = unlimited, synced with claims on every access; never pays for the pledge of a running reward
2. **Pledges**: cannot exceed available VP; cannot remove frozen pledge; one per user per resource; freeze determined dynamically
3. **Resources**: funded when `funded_vp >= required_vp`; abandoned expired resources deleted after 1 day, a trial copy nobody pledges for at the end of its days, expired with unfunded pledges after 7 days; vaulted resources can expire if underfunded
4. **Transactions**: all balance ops logged in tx_log; balance never zero; OpTypeFund always negative, OpTypeClaim always positive
5. **Concurrency**: `SELECT FOR UPDATE` for all balance-changing operations
6. **Copyright**: if torrent is blocked/removed by copyright holders, it may disappear from vault

## Migrations

| # | Migration | Description |
|---|-----------|-------------|
| 24 | create_vault_schema | Creates `vault` schema |
| 25 | create_user_vp | Creates `user_vp` table |
| 26 | create_pledge | Creates `pledge` table |
| 27 | create_resource | Creates `resource` table |
| 28 | create_tx_log | Creates `tx_log` table |
| 29 | alter_user_vp_total_nullable | Makes `user_vp.total` nullable |

All include `update_updated_at` triggers. Down migrations drop tables or revert alterations.


## Transfer status as the user sees it

Moved to [transfer_status.md](transfer_status.md) (2026-10-03): the resource
page's chain, badge, piece bar, hint, plan box and details, with Vault's
states on it (`vault_waiting`, `vault_missing`, `vault_failed`). The
dashboard's own rows are "Live progress rows" above.

## Ghost resources (reaper)

A ghost is a resource with `funded_vp > 0` and no *funded* pledge
(`GetGhostResources`). It was written for account deletion, where the pledges
cascade away with the user — but a pledger who merely lost their points leaves
an **unfunded pledge row behind**, and `vault.pledge` references the resource
`ON DELETE RESTRICT`.

The sweep therefore goes through the same path as any reaped resource
(`reaper.reapResource`): pledges removed and pledgers told first, the resource
last. Until 2026-09-21 it called `RemoveResource` alone, which deleted the
content from the Vault, failed on the foreign key, and left the row saying
`vaulted = true` — every hour, for the one resource it happened to
(2026-08-29 → 09-21). The message is "expired", not "transfer timeout": the
content was stored, its funding went away.

## Balance resync (reaper)

`user_vp.total` follows claims only through `UpdateUserVP`, which runs on `user.updated` or on `/vault`. A membership can end with neither: the 2026-07-13 `patreon.member` matview fix took bronze from expired trials without publishing anything, a `billing.member` runs out by date, a Patreon member ages out of the matview's `pledge_cadence + 5 days` window. On 2026-09-25 that was 117 accounts without a membership holding 1562 VP (~1.5 TB of the Vault's 25 TB), most of them untouched since spring.

So every `vault reap` run first calls `reaper.resyncUserVP`: for each user with a pledge, funded or not (`GetUserVPsWithPledges`), it compares the balance with the claims and calls `UpdateUserVP` where they differ. The defunded pledges then go the ordinary way — resource marked expired now, reaped with the "expired" letter after `VAULT_RESOURCE_EXPIRE_PERIOD`, un-expired by `fundPledge` if the tier comes back first.

Unfunded pledges count so that a balance lowered by mistake comes back by itself. A claims-provider rolled back below Friends Pass has no `pass_unknown`, so the next run reads every gift as free and defunds its recipients' pledges. Once the image is back, the next run raises those balances and funds the pledges again, without a visit to `/vault`, as long as the files are not reaped yet. Before the Friends Pass release only users with a funded pledge were checked, and a user whose pledges were all defunded was never looked at again. The cost is one claims lookup per run for every user with any pledge, one after another. The SQL stays cheap: the `EXISTS` uses `idx_pledge_user_id`, migration 62.

Three guards, because a lowered balance ends in content deleted from S3:

- **A claims error skips the user** — never read as "free". A failed lookup is not an absent membership. Logged per user: `failed to get claims for balance resync, skipping user` (warning).
- **`pass_unknown` in the claims** (`claims.PassUnknown`: claims-provider could not read the Friends Pass, `docs/friends_pass.md`) — the user is skipped too (`claimsPoints.Points` returns `errPassUnknown`), with no line in the log: such a failure hits everyone with pledges at once, so it shows only in `skipped`. `UpdateUserVP` does not lower a balance on such an answer either (see `UpdateUserVP`), so neither the resync nor a visit to `/vault` defunds a live gift's pledges.
- **`VAULT_VP_RESYNC_MAX_DROPS`** (default 200): if one run would lower more balances than that, it changes nothing and logs `balance resync would lower more balances than allowed` at error level. That many at once is a broken claims source (an emptied matview, a dropped view), not a wave of cancellations. Raises don't count. After a deliberate mass change, raise the limit for one run.

Every run logs `balance resync done` with `checked` / `changed` / `lowered` / `skipped` (users whose claims failed or came with `pass_unknown`). For agents reading the log: `skipped` close to `checked` is a `part="pass"` failure in claims-provider (`claims_context_errors_total{part="pass"}`), not a wave of claims errors per user — there are no per-user lines for it.


It returns the accounts whose balance is now what this run's claims give, already or after `UpdateUserVP`: "Vault reward end" below ends the trial copies of these alone. An account whose claims failed, whose update failed or kept the balance, is not among them, and nobody is when the claims look broken.

## Vault reward end (reaper)

A reward's free days (`docs/rewards.md`) start when `resource.vaulted` arrives: `handlers/event/resource.go` calls `models.StampVaultRewardEnds`, which dates every reward whose resource is `vaulted` and that has no date yet: `vaulted_at` plus the days in the reward's own row, the claims are not asked (Info `vault reward dated`, or Warn `failed to date vault rewards`).

Every `vault reap` run then calls `Vault.SettleRewards` with the accounts whose balance it knows:

1. `StampVaultRewardEnds` again, for what the event failed to date and for a pledge that found the finished copy in the Vault. It goes by the row's `vaulted`: an event that never came leaves the row saying the transfer is on its way, for a reward as for a paid pledge, and this does not help
2. `DeleteVaultRewardsWithoutPledge`: a reward left without a date and without its pledge goes back, with the same `vault reward returned` line as in `RemovePledge`. Two ways lead there: a copy that arrives while the reaper is timing its transfer out is deleted with the resource, and a release older than rewards, run on the same database, removes pledges without looking at `reward`. After step 1, so a reward whose copy is still there gets its date and stays spent
3. For each account whose reward is over with its pledge still funded and more funded than the balance covers (`GetOverfundedVaultRewardUsers`): `settleRewardUser` on the balance read under the row's lock. A plan that raised it since the account was chosen counts. The pledge of a reward that is over and that this balance does not hold beside the other funded pledges (`heldBy`) loses its funding and is deleted in the same transaction, with its `tx_log` entry (`EndFreeCopy`), and the resource's `expired_at` becomes the reward's `ends_at` when no pledge is left. The list of expired resources is read after that, so the copy goes with the same run. If the Vault does not answer, the row stays and the next run lists it again

This is the only place that deletes a pledge for its reward's end, so what it leaves alone matters as much:

- **An account whose balance is not known** ("Balance resync") waits for the next run with its pledge funded, whatever the reason: failed claims, a gift the claims could not read (`pass_unknown`), too many drops at once. Otherwise a paid plan nobody has told us of would lose its copy. One Warn a run, `vault rewards left: balance not known` with `count`
- **A reward's pledge without its funding before the pass** is one a paid plan covered and no longer does: `UpdateUserVP` took it off. It lives out `VAULT_RESOURCE_EXPIRE_PERIOD` like any other pledge of that plan
- **Somebody else's pledge** on the resource, funded or not, keeps the copy: unfunded ones for the expire period from now
- **The account's own ordinary pledges**. Points go to them first, by age, then to those started as a trial in the order their days end (`freeLast`), so the end of a trial takes nothing away from a copy the points pay for. The pass touches no other pledge: one that waits for points goes on waiting, and takes no copy's place, a kept trial's included. A pledge made on the torrent of a reward after the reward's own was removed is an ordinary one, whether the days are over or not (`rewardOf`)

A trial's pledge removed by hand while its days run leaves the copy until the end of the days or the abandoned period, whichever is first; removed after them, before the reap, until that reap.

Nothing else ends it: `UpdateUserVP` recalculates only when the balance changes, the end of a reward changes none, and a change of it leaves such a pledge funded unless the balance before held it. The pledge goes through `defundPledge` first, not a bare `funded = false`, which would leave `funded_vp` without a funded pledge: a ghost.

The order in a run: balances, rewards, `RepairFunding`, the list of expired resources. If the pass fails (Warn `failed to settle vault rewards`; for one account `failed to settle vault reward`), the run goes on and the trial pledges stay funded until the next one. Otherwise every run logs `vault rewards settled` with `dated` and `settled`, the accounts whose funding changed.

## Links (url-import Э3)

A link (a resource whose ID is of the link class, `links.Is`) is pledged only under `LINK_VAULT` (flag `link-vault`), with Vault configured (`vault.Configured`: `VAULT_SERVICE_HOST`, the predicate `vault.NewApi` and so `vault.New` are nil by). Without Vault the flag changes nothing: no pledge slot on a link's page, no ToS 12.5 (`linkVaultEnabled`). `vault.New` says which at start, with Vault or without: `link vault: on`, `link vault: off, LINK_VAULT is not set` or `link vault: off, LINK_VAULT is set but Vault is not configured` (`common.LinkVault`). Without it `Vault.GetOrCreateResource` refuses a link first, before rest-api and the database, with `ErrLinkNoVault`: the JSON API answers 422 `link_vault`, the site `link.vaultOff`.

A link's ID with upper-case letters is "not found" before rest-api is asked: the site does not lower the ID, and the Vault worker would take such an ID for a torrent's.

The resource is read with `GetResourceWithLink`, and one rule judges it, `vault.LinkRefusal`: no `link` field (rest-api below Э2, or rolled back) → `link_vault`; a link read over `http` → `link_insecure` (anyone on the way could have swapped the file). A link that passes goes the torrent's way: VP by its `size`, its name, no seal.

A clip without a strong `ETag` (`link.kind` `clip`, `link.strong` false) is pledged like any link (owner, 2026-12-11; until then it was refused with `link_clip_nocopy`, now gone). Vault copies such a clip in one go and starts over from byte 0 on any break, never resuming with a Range request: without piece hashes or a strong `ETag` the resumed tail could come from another encode of the clip and the copy would be silently spliced. A link pinned by a strong `ETag` or by `Last-Modified` (kind `direct`) resumes as a torrent does. That is Vault's side (vault c4bb6d2, PR vault#14, image `sha-76fc9b3`: it reads `link.kind`/`link.strong` from rest-api's `GET /resource/<id>` and starts over when it cannot), so it **deploys before this web-ui**: a web-ui that takes clip pledges in front of an older Vault would get spliced copies.

**Rollout and rollback of clip pledges.** `web-ui-alt` (stage, `web-stage`) shares prod's Vault and database, so even a stage deploy of a web-ui that pledges clips lets clip pledges reach prod's Vault: there is no stage-only trial of it. Deploy it, stage included, only once both are in prod: Vault `sha-76fc9b3` or later (a clip never resumes) and link-seeder `sha-881e309` or later with the per-locator fp check (link-seeder 881e3090: Vault reads the clip through link-seeder, and a locator replaced mid-copy could otherwise join two encodes of the same length in one response). Rollback: rolling Vault's image back below c4bb6d2 while clip pledges exist lets the old worker resume them with a Range request — the splice above. Before such a rollback set `links.vault` to false (`LINK_VAULT`, both `web-ui` and `web-ui-alt`) so no new link is pledged, and let the queued clip resources drain: none left `queued_for_storing`, `storing` or `store_error` in Vault (Vault retries a `store_error` row after `storeErrorBackoff`, 30 min, and keeps its multipart upload for that retry: the old worker would resume it). Rolling back only web-ui is safe: the older web-ui refuses new clip pledges (`link_clip_nocopy`), the pledges already taken stay Vault's, and only its status panel draws a vaulted clip as one that keeps nothing (no Vault node).

The resource page draws the pledge button, or in its place the line `link.vaultInsecure` (`ExtendedResource.LinkVaultKey`, template `resource/pledge_button`, the same on the server-rendered slot and on its async refresh). Without `LINK_VAULT` a link's page has neither `#pledge-button` nor the pledge modal. A link's pledge modal adds `link.vaultPledge`: what a Vault copy is, kept while pledges support it.

The copy is served by the `~v` mod, not by web-ui. rest-api adds `~v/<name>` to the export address of a file of a link whose copy Vault keeps; THP hands such a read to Vault's mod listener (Service `vault-mod`), which answers 302 to s3-cache, or back to the source. An address given out before the copy existed goes to the source until the page is reloaded. web-ui neither builds nor parses `~v` and never sees the copy's address.

The switch: `LINK_VAULT=false` closes new pledges of links, and the copies already made keep playing. `LINK_VAULT` without the mod is not supported: the pledge would be taken with nobody to serve the copy (contract v2 §6.5).
