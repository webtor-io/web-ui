# Rewards

A reward is a paid feature an account tries free for a few days, on one content at
a time. What is tried is the kind:

| Kind | On what (`reward.Ref`) | Offered |
|---|---|---|
| `vault`: a torrent kept in the Vault | the torrent | yes |
| `film`: a file played | the torrent and the file | no |
| `stremio`: a title played in Stremio | the title | no |

`reward.Kinds` lists the kinds this build offers. How many tries, of how many days
and how large are the terms of the account's tier ("The terms"). `services/reward`
holds the gate, what an account's reward is now, and the start; the SQL is in
`models/reward.go` and, for what the Vault needs, `models/reward_vault.go`.

## The table

`reward`, migrations 88 and 89: one row per started reward. The row stays after the
end, so its try is spent; only a `pending` reward can go back ("The Vault reward").
Exported to the user (`docs/data_export.md`), deleted with the account.

`resource_id` and `content_id` are the two parts of the `Ref`, `NULL` for the part
the kind does not have.

`days` and `rate` (Mbit/s, `NULL` when the kind does not change the speed) are the
terms the reward was started on. It keeps them to its end, whatever the terms are by
then, none included.

No constraint limits how many rows of a kind an account has: `Start` counts them.

`ends_at`:

| `ends_at` | State | For `vault` |
|---|---|---|
| `NULL` | `pending` | started, the copy is not fetched yet: its days do not run |
| in the future | `active` | the free days are running |
| in the past | `used` | over |

Only a `vault` reward starts without a date. Any other kind's days run from the
start.

A torrent that is banned or in the stoplist spends the reward used on it:
`PurgeResourceByID` clears `resource_id` and `content_id` and ends the reward, the
row stays. Whoever reads them has to expect `NULL`.

`email_norm` is `reward.NormEmail`: trimmed, lowercased, without the `+tag` (when
something stands before it); for `gmail.com` and `googlemail.com` the dots go too,
and the domain becomes `gmail.com`. Other domains keep their dots. It is only the
key tries are counted by: no mail goes there, and it never goes to a log. The
rows keep the value they were written with, so a change of the rule needs a
backfill.

`nx_bucket` is the next-steps bucket (`docs/analytics.md`) of the browser that
started the reward, `NULL` without one. `Start` takes it from its `ctx`, so it
must get the request's context.

## The terms

`claims.TrialTerms(claims, kind)` is what the tier of the answer lets its account try
free, from `Claims.trials` of claims-provider:

| Term | In `Status` | |
|---|---|---|
| `resources` | `Resources` | how many tries |
| `days` | `Days` | the length of each |
| `max_gb` | `MaxGB` | the largest torrent; none set is 0, and the Vault then offers nothing |
| `rate` | `Rate` | Mbit/s; none set is 0: the kind does not change the speed |

A guest's claims have them too. `nil` means the kind is not offered: the tier has no
terms for it, or the provider is absent, older than the field or could not read it.

A text takes its numbers from `Status`: the tries with `tn` on `Resources`, the days
from `vault.reward.days` or a plural key like it, the size from `MaxGB`, the speed
from `Rate`. With `MaxGB` or `Rate` at 0 the phrase that names it is not shown.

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
| `rewards`, fields `on` (the kinds) and `off` (`kind: reasons`) | Info | once at start. By the configuration alone: whether there are terms is seen in the claims (`claims-client` of claims-provider) |
| `rewards: promo plan has no trial, offers hidden` | Info, once per process | a loaded catalog whose promo plan has no trial the checkout can start: the end of a reward leads to that trial, so nothing is offered without it |

## The switch

A kind is switched off where its terms are kept, in claims-provider's source
(`tier_trial`): without them neither an offer nor a start goes through, on any
instance with that provider. The terms are cached there and the claims here, a minute
each, so it takes up to two. `REWARDS` unset does the same for one instance, from its
restart. Neither touches what is started.

To end the rewards whose days already run as well. **This deletes the copies**: the
next hourly `vault reap` removes the pledges the balance does not cover and the copies
nobody else pledges for, and nothing brings them back:

```sql
UPDATE public.reward SET ends_at = now() WHERE ends_at > now();
```

Leave the rows with `ends_at` `NULL` alone: that copy is still being fetched, and
a date would make the reward `used`, spent without a copy.

## Status, Start

`Status(ctx, user, claims, kind, ref)`, in this order:

1. Paid (`claims.Paid`, so also "no claims to read"): `none`, no row is read.
2. A signed-in account: the rows of the kind that it took, or any account with its
   normalized address. Its own on this very `ref`: that row's state, days and rate,
   whatever the gate and the terms say. So the pages that ask read the rows with
   `REWARDS` unset too: a started reward runs to its end.
3. Not offered: `none`. Offered is the gate open, terms for the kind and a promo
   plan with a trial to start.
4. `available` while fewer rows are there than `Resources`, else `used`.

A guest goes the same way without step 2: `available` is what a new account gets.

`used` with `Reward` set: the try on this content is over. Without: no tries are
left. A row of another account with the same address is counted and never returned.
`Ref` is compared whole, both parts. The zero one matches nothing, or it would find a
banned row, which has neither.

`Status` does not know the next-steps arm: whoever offers asks it first. What is
started is the account's, in either arm.

Rows of `reward` are not cached: a start on one pod is seen by the next request
on any other.

`Start(ctx, tx, user, claims, kind, ref)` writes the row in the caller's transaction.
It locks the normalized address (`AdvisoryXactLock`), and only then, in a statement of
its own, reads `Status` again: two windows of an account, and two accounts of one
mailbox, wait for each other and take no more tries than the terms give.
`ErrUnavailable` when the reward is not `available`; the transaction stays usable. The
lock lives as long as the transaction, so `tx` is a `*pg.Tx`.

`reward.Surfaces` is the closed list of places that offer a reward (`modal`,
`no-peers`); `SurfaceOf` turns any other client-supplied value into `other`.

## The Vault reward

An ordinary row of `vault.pledge` with `amount` = `required_vp`; nothing on it
says "reward": the pledge is the reward's when `reward` has a `vault` row of that
user with that `resource_id`.

**Where it can be taken.** One rule for every page, `vault.RewardOffer`: the
treatment arm, a torrent (`RewardTorrent`: no home-hosted file, no link), no
pledge of the viewer's on it, no finished copy, a known size of at most `MaxGB`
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
whatever `REWARDS` says. Once it is over the pledge needs points. Several rewards of
an account run side by side, each paying for its own pledge.

Points go to the ordinary pledges first, by age, and to those started as a reward
after them, in the order their days end (`freeLast`): a trial never pushes out a copy
the account pays for. `RewardStays` answers whether the balance as it is keeps the
reward's copy once its days are over, by the same order; the letters and the row on
`/vault` ask it. A pledge made on the torrent after its reward was over is an ordinary
one (`rewardOf`).

**The days** run from `vaulted_at`, as many as the row has: `ends_at` is set
when `resource.vaulted` arrives, or by the next `vault reap`. A date once set
stays.

**The end.** The hourly `vault reap` deletes the pledge of a reward that is over and
that the balance does not cover, and the copy goes in the same run unless somebody
else pledges for it: no more days than promised. An account whose claims the run could
not read is left for the next one. A plan bought by then keeps the pledge, and when
that plan ends the copy lives out the expire period like the plan's others. In
detail: `docs/vault.md`, "Vault reward end (reaper)".

**The return.** A reward is spent once its copy is in the Vault. If the pledge is
removed before that, because the transfer timed out or by the user, who can do so
once the freeze is over, `RemovePledge` deletes the row in the same transaction:
the state is `available` again, on any torrent, any number of times. The log says
`vault reward returned`. A reward that lost its pledge some other way and never got
a date is returned by the next `vault reap`, with the same line.

**Letters**, to the account whose trial copy it is. The first two are the Vault's own
(`docs/vault.md`, "Triggers") with one line changed:

| Letter | What it says | When |
|---|---|---|
| saved, `vaulted.html` | `email.vaulted.rewardUntil`: when the copy is deleted | `ends_at` is ahead and the balance does not keep the copy (`rewardEnds`, `handlers/event/resource.go`) |
| not transferred, `transfer-timeout.html` | `email.transfer_timeout.rewardReturned` instead of "points returned" | the removal of the pledge returned the reward, the account is free by its claims and they have terms for `vault` (`VaultTry`) |
| about to be deleted, `reward-ending.html` | when the copy is deleted, and how to keep it (below) | the daily `notification send`, for an end between 24 and 48 hours ahead (`sendRewardEndings`), while the pledge and the copy are there and the balance does not keep it (`RewardStays`) |

What cannot be read makes the first two the ordinary letters, with a Warn. A date set
late, by `vault reap`, sends no "saved" letter. `vault reap` does not know `REWARDS`:
with the flag off and the terms still in the claims the second letter promises a copy
that is not offered, so stop the offers with the terms ("The switch").

The third goes once a copy: the key is `reward-ending-<resource_id>`, and the hour the
window is counted from leaves no gap between two daily runs. A reward of one day never
gets into the window: its "saved" letter has said the date. Under the date it says, by
the claims read past the caches:

| The account | The letter | Link |
|---|---|---|
| free | `email.rewardEnding.keep` and the plan button's words (`offer.VaultCTAOf`, `docs/offers.md`), then `email.rewardEnding.sameEmail`: a subscription is found by the account's email address, so not when the letter goes to a separate one for notifications | `/trial?from=email-reward-end`, or `/donate` after a trial |
| on a plan that would hold the copy, its points taken | `email.rewardEnding.room` | `/vault` |
| on a plan too small for it, or the claims failed (Warn), or no plan with Vault to sell | nothing more | |

Without a claims provider no such letter goes. The links carry
`utm_campaign=reward-ending`.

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
(`services/vault/reward_end.go`) is the rule for the strip:
the promo plan has a trial the checkout can start, the reward is `used`, its copy
is in the Vault with a deletion date ahead, and the plan's points would keep that
copy (`RewardKeptByTrial`). Of several such rewards it is the oldest. The date appears when the next `vault reap` takes the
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

The texts are `reward.end.*`, under the same typographic rules as the Friends
Pass ones (`docs/i18n.md`, "Numbers and units").

## Measuring

Started, ended and converted are counted from the `reward` table, joined to
memberships by `user_id`, not from Umami.
