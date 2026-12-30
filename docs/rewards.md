# Rewards

A reward is a paid feature an account tries free for a few days, on one content at
a time. What is tried is the kind:

| Number | Kind | On what (`reward.Ref`) | Offered |
|---|---|---|---|
| 1 | `vault`: a torrent kept in the Vault | the torrent | yes |
| 2 | `film`: a file played | the torrent and the file | yes |
| 3 | `stremio`: a movie or an episode played in Stremio | the title, `content_id` alone | yes |

The tables store the number: `reward.kind` here (`models.RewardKind`, the dictionary)
and `tier_trial.kind`, where the terms are kept. Both follow the enum `TrialKind` of
claims-provider, so a new kind gets its number there first, and a number is never
reused. Logs, events and the data export say the name (`RewardKind.String`).

`reward.Kinds` lists the kinds this build offers. How many tries, of how many days
and how large are the terms of the account's tier ("The terms"). `services/reward`
holds the gate, what an account's reward is now, and the start, and for a title in
Stremio the choice of it (`title.go`); the SQL is in `models/reward.go` and, for what
the Vault needs, `models/reward_vault.go`.

## The table

`reward`, migrations 88 to 90: one row per started reward. The row stays after the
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

A `stremio` reward has no `resource_id`: a title is played from any torrent. So a ban
does not touch it, and the banned torrent alone is refused.

Tries are counted by the account, and by nothing else: no address is kept here
(migration 90 dropped the one there was) and none is compared. A second address is a
second account with tries of its own, which is accepted; a guess at who is behind an
address would refuse a try to somebody who has one. The rows go with a deleted
account, so its address starts anew.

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
| `rate` | `Rate` | Mbit/s; none set is 0: the kind does not change the speed, and a film then offers nothing; a title in Stremio plays at the tier's own |

A guest's claims have them too. `nil` means the kind is not offered: the tier has no
terms for it, or the provider is absent, older than the field or could not read it.

A text takes its numbers from `Status`: the tries with `tn` on `Resources`, of a title in
Stremio in words, with `tnw` (`stremio.try.offer`, `docs/i18n.md`), the days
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
| The free window, for `film` | `GRACE_RULES_ENABLED` (`docs/grace_token.md`) | `GRACE_RULES_ENABLED` |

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
2. A signed-in account: the rows of the kind that it took. One on this very `ref`:
   that row's state, days and rate, whatever the gate and the terms say. So the pages
   that ask read the rows with `REWARDS` unset too: a started reward runs to its end.
3. Not offered: `none`. Offered is the gate open, terms for the kind (a film's with
   a `rate`) and a promo plan with a trial to start.
4. `available` while fewer rows are there than `Resources`, else `used`.

A guest goes the same way without step 2: `available` is what a new account gets.

`used` with `Reward` set: the try on this content is over. Without: no tries are
left. `Ref` is compared whole, both parts. The zero one matches nothing, or it would find a
banned row, which has neither.

`Status` does not know the next-steps arm: whoever offers asks it first. What is
started is the account's, in either arm.

Rows of `reward` are not cached: a start on one pod is seen by the next request
on any other.

`Start(ctx, tx, user, claims, kind, ref)` writes the row in the caller's transaction.
It locks the account's rewards (`AdvisoryXactLock`), and only then, in a statement of
its own, reads `Status` again: two windows wait for each other and take no more tries
than the terms give.
`ErrUnavailable` when the reward is not `available`; the transaction stays usable. The
lock lives as long as the transaction, so `tx` is a `*pg.Tx`.

`reward.Surfaces` is the closed list of places that offer a reward (`modal`,
`no-peers`, `slow-peers`, `grace`); `SurfaceOf` turns any other client-supplied value into `other`.

## A title in Stremio

One movie or one episode of a series, known by the id Stremio asks for its streams
with: `tt…`, or `tt…:season:episode`. The same title under another catalogue's id is
another title. It is chosen by a press of play in Stremio, and may be changed within
`TitleChange`, half an hour from the first press; the days do not start again. Which
request is such a press, and what it answers: `docs/stremio.md`, "The trial title". The
next-steps arm is not asked: a player has none.

`Title(ctx, user, claims, contentID)` is `Status` and the `Change` beside it: the
account's latest try, set when none is left for this title, that one still runs and is
younger than `TitleChange`. `Days` and `Rate` are then that try's.

| `Title` | A press of play |
|---|---|
| `active` | plays (`Plays`) |
| `available` | plays, and spends a try |
| `used` with `Change` | plays, and moves the latest try here |
| `used`, `none` | does not |

A title whose own try is over is never moved to. With `contentID` `""` it answers for no
title in particular: `available` while a try is left, for that is what a press on another
title spends; then the account's latest try while it runs, whatever closes the offers;
else what `Status` says of the zero `Ref`. So where the terms give more than one title,
the site shows the end date of the last one alone.

`ChooseTitle` is that press: `started`, `changed`, or `open` when the title is the
account's already, or `ErrUnavailable`. A try that is left is spent before the latest one
moves. It reads the title again after a refused `Start`: a player asks more than once for
one press, and what the other request has written is `open`, not a refusal. Of two titles
pressed at once the last to write stays, on one row (`models.MoveReward`). `nx_bucket`
stays `NULL`: a player keeps no session, so the bucket of its request is a random one.

Who asks `Title` besides the press:

| Where | About | What for |
|---|---|---|
| the addon's list of streams | the title of the list | the label `[WT trial]` while it `Plays` (`docs/stremio.md`, "Stream pipeline") |
| the addon's manifest | none in particular | the sentence with the offer, by `Resources` (`docs/stremio.md`, "Manifest text") |
| `Helper.StremioTitle` (`stremioTitle` in the templates), treatment only | none in particular | the panel in the profile, and one line on the pages about the addon while `Left` is more than 0 (`docs/stremio.md`, "The panel in the profile"). `nil` when there is nothing to say and, with a Warn, when the read failed |
| the "On a TV" step of the card after a download, by `stremioTitle` | none in particular | the line about the title and whether the action works (`docs/next_steps.md`) |
| the checklist, treatment only | none in particular | the Stremio row, open while `Left` is more than 0; its Vault row reads the Vault `Status` the same way (`docs/onboarding.md`) |

## The Vault reward

An ordinary row of `vault.pledge` with `amount` = `required_vp`; nothing on it
says "reward": the pledge is the reward's when `reward` has a `vault` row of that
user with that `resource_id` and with `started_at` equal to the pledge's `created_at`
(`rewardOf`). The two are written in one transaction and take its time. The same
torrent saved again on points, once the trial's pledge was removed, is an ordinary
pledge: it takes points, and the trial's date does not touch it. A row of either table
added or moved by hand has to keep the two equal.

**Where it can be taken.** One rule for every page, `vault.RewardReason`. It answers
what a page has to say to this account about this torrent, the first that holds:

| Reason | When |
|---|---|
| `own` | the trial copy is of this very torrent, on its way or in, and the viewer's pledge is there: without it the reward is spent and nothing is kept. In either arm |
| none | the control arm: nothing else is said there |
| `plan` | not a torrent (`RewardTorrent`: no home-hosted file, no link), no terms, an account on a paid plan |
| `used` | no tries left, or the try on this torrent is over |
| `plan` | the account already keeps the torrent (left from a plan), or the terms give no size |
| `try` | no torrent to look at (`/vault`) |
| `plan` | the size is not known |
| `too-big` | over `MaxGB` GiB (`RewardFits`) |
| `plan` | the copy is finished: there is nothing to fetch |
| `try` | the rest. Somebody else's unfinished transfer does not matter |

The pledge checks the copy and the size again under the resource's lock
(`CreateRewardPledge`, `docs/vault.md`).

**Taking it.** The Save to Vault modal (`docs/vault.md`, "The framed window") offers
it with its terms and posts `POST /vault/add` with `reward=1`; where it cannot be taken
the modal says which of the reasons above it is, and that a subscription is the way. The
no-seeders card (`docs/warmup.md`, "Four no-peers reasons") posts the same itself, and
the modal opens with the result. For a private torrent it opens the modal first, which
says what the download does. A guest goes through the sign-in to
`/<id>?pledge-form=true&surface=no-peers` (`slow-peers` from a slow swarm's), where the modal's form is sent for them
(`docs/next_steps.md`, "Without an account"), not for a private torrent. By that link the
modal is the treatment's in the control arm too. An empty `/vault` says the terms while a
trial can be had, or that it is spent (`docs/vault.md`, "GET /vault").
Its row on `/vault` says what the days are ("The trial copy's row" there), by
`StateOf`.

**The transfer** runs at the Vault's low priority; a paid pledge on the same
torrent raises it. A trial the reward's own user starts meanwhile does not.

**Funding.** While the reward runs, `ends_at` `NULL` or ahead, its pledge is
funded and takes no points: `recalculatePledgeFunding`, `requireVP` and
`GetUserStats` leave it out (`onTrial`, `services/vault/reward.go`),
whatever `REWARDS` says. Once it is over the pledge needs points; one the balance
does not hold is about to go and takes none (`heldBy`). Several rewards of
an account run side by side, each paying for its own pledge.

Points go to the ordinary pledges first, by age, and to those started as a reward
after them, in the order their days end (`freeLast`): a trial never pushes out a copy
the account pays for. `RewardStays` answers whether the balance as it is keeps the
reward's copy once its days are over, by the same order; the letters and the row on
`/vault` ask it. Only funded pledges count there, as in the pass that ends the copy:
an ordinary pledge that waits for points takes none.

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
gets into the window: its "saved" letter has said the date. Nor does an account that
lost, inside the last day, the plan that kept its copy: by then the only word of the
date is the row on `/vault`. Under the date the letter says, by the claims read past
the caches:

| The account | The letter | Link |
|---|---|---|
| free | `email.rewardEnding.keep` and the plan button's words (`offer.VaultCTAOf`, `docs/offers.md`), then `email.rewardEnding.sameEmail`: a subscription is found by the account's email address, so not when the letter goes to a separate one for notifications | `/trial?from=email-reward-end`, or `/donate` after a trial |
| on a plan that would hold the copy, its points taken | `email.rewardEnding.room` | `/vault` |
| on a plan too small for it, or the claims failed (Warn), or no plan with Vault to sell | nothing more | |

Without a claims provider no such letter goes. The links carry
`utm_campaign=reward-ending`.

## The film reward

One file of a torrent plays at the reward's own `rate` to its end, any number of
times, until `ends_at`: `days` from the start, set at once, since there is nothing to
fetch. How a stream gets that speed: `docs/grace_token.md`, "The window of one start".

**Taking it.** `POST /stream-video/film`, form `resource-id` and `item-id`, is the only
place that writes the row (`handlers/action/film.go`). Starting a stream never does:
it reads the state. The page asks first and then starts the stream again, whatever the
answer: that start shows what is true.

| Answer, always without a body | When |
|---|---|
| 204 | the reward is started, one `reward started` in the log (`kind`, `surface` = `grace`, `user_id`). Or it already runs on this file: a double press, a second tab. Or the account is on a plan (`claims.Paid`, so also "no claims to read"): no row, its own speed is there |
| 400 | an id that is not 40 lower-case hex digits, which no start would ever ask about. Or the CSRF check of every page's POST, with the current token in the answer |
| 401 | a guest |
| 404 | no Postgres |
| 409 | not to be had: no tries left, the days on this file are over, no terms, the gate is closed |
| 500 | the start failed; nothing is spent |

The arm is not checked, as with `POST /vault/add`: only the treatment is offered it.

**Where it is offered.** In the popup at the end of the free window, to an account and
to a guest (docs/grace_token.md, "The popup"), and nowhere else.

**Spent once.** The row is written for the file it was asked for and never returned:
another file of the same torrent is another try. Presses at once wait for each other
(`Start`), and those that find the row there answer 204 without a second one, though
the terms may give more tries.

**The end.** After `ends_at` the next start of the file has the ordinary window. A
stream started before it plays on until its token expires.

## Measuring

Started, ended and converted are counted from the `reward` table, joined to
memberships by `user_id`, not from Umami.
