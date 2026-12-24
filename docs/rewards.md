# Rewards

A reward is a paid feature an account uses free for a few days, once. One kind
exists, `vault`: one torrent kept in the Vault. `services/reward` holds the
gate, what an account's reward is now, and the start; the SQL is in
`models/reward.go` and, for what the Vault needs, `models/reward_vault.go`.

## Tables

Migration 88.

- `reward_kind` — what a kind gives: `kind`, `enabled`, `days`, `max_gb` (the
  largest torrent). The texts take the days and the size from here.
- `reward` — one row per started reward. One per account and per normalized
  address: `UNIQUE (user_id, kind)`, `UNIQUE (email_norm, kind)`. The row stays
  after the end, so there is no second one; only a `pending` reward can go back
  ("The Vault reward"). Exported to the user (`docs/data_export.md`), deleted
  with the account.

`ends_at`:

| `ends_at` | State | For `vault` |
|---|---|---|
| `NULL` | `pending` | started, the copy is not fetched yet: its days do not run |
| in the future | `active` | the free days are running |
| in the past | `ended` | over |

A torrent that is banned or in the stoplist spends the reward used on it:
`PurgeResourceByID` clears `resource_id` and ends the reward, the row stays.
Whoever reads `resource_id` has to expect `NULL`.

`email_norm` is `reward.NormEmail`: trimmed, lowercased, without the `+tag` (when
something stands before it); for `gmail.com` and `googlemail.com` the dots go too,
and the domain becomes `gmail.com`. Other domains keep their dots. It is only the
key of "once per address": no mail goes there, and it never goes to a log. The
rows keep the value they were written with, so a change of the rule needs a
backfill.

`nx_bucket` is the next-steps bucket (`docs/analytics.md`) of the browser that
started the reward, `NULL` without one. `Start` takes it from its `ctx`, so it
must get the request's context.

## The gate

`reward.New` settles it at start, from the configuration. It closes the offers
and the starts, never what is started: that runs to its `ends_at`.

| Dependency | Configured by | Missing: `off` names |
|---|---|---|
| The launch flag | `REWARDS` (`--rewards`, bool, default off) | `REWARDS` |
| The catalog client | `USE_PAYMENTS`, `WEBHOOK_SERVICE_HOST` | `no catalog client (USE_PAYMENTS, WEBHOOK_SERVICE_HOST)` |
| Postgres | `PG_HOST` | `no database` |
| A tier provider | `CLAIMS_PROVIDER_SERVICE_HOST` | `no claims provider` |
| An account per user | `OVERRIDE_USER_EMAIL` empty | `per-user accounts (OVERRIDE_USER_EMAIL is set)` |
| Vault, for `vault` | `vault.Configured` | `no Vault` |

What the log says:

| Line | Level | When |
|---|---|---|
| `rewards`, fields `on` (the kinds) and `off` (`kind: reasons`) | Info | once at start. `off` also names `no row in reward_kind` and `disabled in reward_kind`, as the table is at that moment |
| `rewards: failed to read reward_kind at start` | Warn | the table could not be read: a failure, so the kind is not listed in `off` for it |
| `rewards: promo plan has no trial, offers hidden` | Info, once per process | a loaded catalog whose promo plan has no trial the checkout can start: the end of a reward leads to that trial, so nothing is offered without it |

## The switch

This stops new rewards on every process that uses the database and leaves the
started ones alone. `Start` reads `reward_kind` itself, so it refuses at once;
pages read it at most once a minute per process, so the offers go within a minute:

```sql
UPDATE public.reward_kind SET enabled = false WHERE kind = 'vault';
```

To end the rewards whose days already run as well (the next hourly `vault reap`
takes the funding off):

```sql
UPDATE public.reward SET ends_at = now() WHERE ends_at > now();
```

Leave the rows with `ends_at` `NULL` alone: that copy is still being fetched, and
a date would make the reward `ended`, spent without a copy.

## Status, Offered, Start

`Status(ctx, user, claims, kind)`, in this order:

1. No account: `none`, with `Days` and `MaxGB` for the page to quote. No row of
   `reward` is read.
2. Paid (`claims.Paid`, so also "no claims to read"): `none`, no row read
   either.
3. A row: its state, whatever the gate says. So the pages that ask read the
   account's rows with `REWARDS` unset too: a started reward runs to its end.
4. `available` when the gate is open, the kind is enabled, the promo plan has a
   trial to start and no account took the kind with this address; else `none`.

Rows of `reward` are not cached: a start on one pod is seen by the next request
on any other.

`Offered(ctx, kind)` is the gate, the enabled row and the trial, for a page
whose visitor has no account yet.

`Start(ctx, tx, user, claims, kind, resourceID)` checks `Status` again and writes
the row, both in the caller's transaction. `ErrUnavailable` when the reward is
not available or a parallel start won.

`reward.Surfaces` is the closed list of places that offer a reward (`modal`,
`no-peers`); `SurfaceOf` turns any other client-supplied value into `other`.

## The Vault reward

An ordinary row of `vault.pledge` with `amount` = `required_vp`; nothing on it
says "reward": the pledge is the reward's when `reward` has a `vault` row of that
user with that `resource_id`.

**Where it can be taken.** One rule for every page, `vault.RewardOffer`: the
treatment arm, a torrent (`RewardTorrent`: no home-hosted file, no link), no
pledge of the viewer's on it, no finished copy, a known size of at most `max_gb`
GiB (`RewardFits`). Somebody else's unfinished transfer does not matter. On the
reward's own torrent both arms get its state: while it runs, only over the viewer's
pledge (one removed while the days run leaves the reward spent and nothing kept),
and once it is over in any case. An account on a paid plan gets nothing. The pledge
checks the copy and the size again under the resource's lock
(`CreateRewardPledge`, `docs/vault.md`).

**Taking it.** The Save to Vault modal (`docs/vault.md`, "The free copy") offers
it in place of the points form and posts `POST /vault/add` with `reward=1`. The
no-seeders card (`docs/warmup.md`, "Four no-peers reasons") offers it too, to a
guest by way of the sign-in, and links to `/<id>?pledge-form=true&surface=no-peers`:
that form keeps the offer in the control arm too, or says why there is none.
Its row on `/vault` says what the days are ("The free copy's row" there), by
`StateOf`.

**The transfer** runs at the Vault's low priority; a paid pledge on the same
torrent raises it. A trial the reward's own user starts meanwhile does not.

**Funding.** While the reward runs, `ends_at` `NULL` or ahead, its pledge is
funded and takes no points: `recalculatePledgeFunding`, `requireVP` and
`GetUserStats` leave it out (`rewardFunding`, `services/vault/reward.go`),
whatever `REWARDS` says. Once it is over the pledge is like any other: it needs
points, or a recalculation defunds it and the copy lives out the expire period.
`RewardKeptByTrial` answers, while the reward still runs, whether the points of a
trial would keep that pledge: older pledges come first, as in a recalculation.

**The days** run from `vaulted_at`, as many as the kind gives: `ends_at` is set
when `resource.vaulted` arrives, or by the next `vault reap`. A date once set
stays.

**The end.** The hourly `vault reap` takes the funding off a reward that is over
and whose pledge the balance does not cover; the copy is kept for the expire
period, and a trial started by then funds the same pledge again. In detail:
`docs/vault.md`, "Vault reward end (reaper)".

**The return.** A reward is spent once its copy is in the Vault. If the pledge is
removed before that, because the transfer timed out or by the user, who can do so
once the freeze is over, `RemovePledge` deletes the row in the same transaction:
the state is `available` again, on any torrent, any number of times. The log says
`vault reward returned`. A reward that lost its pledge some other way and never got
a date is returned by the next `vault reap`, with the same line.

**Letters.** The Vault's own letters (`docs/vault.md`, "Triggers"), with a line
about the free copy for the account whose reward it is:

| Letter | The line | When |
|---|---|---|
| saved, `vaulted.html` | `email.vaulted.rewardUntil`: until when the copy is free | `ends_at` is ahead (`rewardEnds`, `handlers/event/resource.go`) and `user.tier` is free |
| not transferred, `transfer-timeout.html` | `email.transfer_timeout.rewardReturned` instead of "points returned" | the removal of the pledge returned the reward, the kind is enabled, the account is free by its claims |
| about to be deleted, `expiring.html` | `email.expiring.reward`, under the list: the free days are over, the promo plan keeps the copy; with the button and the terms of "The end of a reward" | that copy is in this very letter, `vault.LoadRewardEnd` (below) has something to offer and the account is free by its claims |
| deleted, `expired.html` | `email.expired.rewardRemoved` instead of "pledge again" | the account took the resource as its reward (`GetVaultRewardsOf`) and is free by its claims |

What cannot be read makes the letter the ordinary one, with a Warn. A date set
late, by `vault reap`, sends no letter. `vault reap` does not know `REWARDS`: with
the flag off and the kind's row still enabled the second letter promises a copy
that is not offered, so stop the offers with the row (above).

## The end of a reward

The free days lead to the promo plan's trial. One partial draws the button, its
terms and a hint, `reward/end-cta` (`templates/partials/reward/end_cta.html`):

```
{{ template "reward/end-cta" (withContext $ (rewardEnd $.Claims "vault" "reward-end-vault")) }}
```

`rewardEnd` returns `reward.EndCTA`; the last argument is the surface in
`/trial?from=` (`offer.TrialFroms`, `docs/offers.md`), and an unknown one fails the
render.

| | The button | Under it |
|---|---|---|
| The trial is still ahead | "Keep the copy — <plan> free", to `/trial?from=<surface>` | the trial's length, the price a month after it |
| `EndCTA.Former`: free, and the account had its trial (`claims.HadTrial`) | "Keep the copy — <plan>", to `/donate`: Patreon gives no second trial | the price a month |

The price is `Offer.MonthlyUSD`, no line without one (an annual promo plan). The
hint says to use the same email on Patreon, or to link Patreon first where that
is possible (`EndCTA.LinkPatreon`, set in `serve.go` from `patreonlink.Enabled`).
Without a promo plan whose trial the checkout can start the partial renders
nothing. Its events are in `docs/analytics.md`, "Rewards".

The button promises that the copy stays: whoever draws it checks first that the
trial's points are enough for that copy.

**When the Vault reward's end is offered.** `vault.LoadRewardEnd`
(`services/vault/reward_end.go`) is the one rule for the strip and the letter:
the promo plan has a trial the checkout can start, the reward is `ended`, its copy
is in the Vault with a deletion date ahead, and the plan's points would keep that
copy (`RewardKeptByTrial`). The date appears when the next `vault reap` takes the
funding off, so within an hour after the free days. While somebody else's pledge
pays for the torrent the copy stays and there is nothing to offer. The gate does
not matter, nor does the arm: the reward is the account's.

**The strip** (`reward/strip`, `templates/partials/reward/strip.html`): whose copy
it is, until when it is kept, and the button. It stands on the home page, where the
promo banner is not rendered with it (both offer the same trial), and on `/vault`
under the heading, for a free account: `rewardEndStrip $.User $.Claims`
(`vault.Helper`), one read of `reward` for a page of a free account without one,
on `/vault` besides the one behind the table (`GetUserStats`). A failed read is a
Warn and no strip. The × hides it for good in that browser, on both pages
(`reward-end-vault-dismissed`).

**The letter** is the ordinary one about what is to be deleted (`docs/vault.md`,
"Triggers"), 7, 3 and 1 days ahead, with a block for this copy. `notification send`
reads the catalog once for the run and the claims, past the caches, only of the
accounts that have something to offer. Without the catalog or the claims provider
no letter has the block; `PATREON_CLIENT_ID` and `PATREON_CLIENT_SECRET` in the
job's environment decide whether its hint can link Patreon. The links carry
`utm_campaign=expiring`.

The texts are `reward.end.*`, under the same typographic rules as the Friends
Pass ones (`docs/i18n.md`, "Numbers and units").

## Measuring

Started, ended and converted are counted from the `reward` table, joined to
memberships by `user_id`, not from Umami.
