# Next steps

The card after a download (`NEXT_STEP_DOWNLOAD`), the one at the end of a video
(`NEXT_STEP_VIDEO_END`), and the rule that keeps hints from piling up
(`ONE_HINT`). All three switches are off by default. The next-steps control
group (`docs/analytics.md`) sees the site without them.

## One hint per page

At most one hint (a banner, a strip, a card) is visible on a page, and after a
hint was shown nothing weaker comes in the same visit. `lib/hint.js` decides, in
the browser: some hints appear after the render, on a click or a status event,
and what the visit has already shown is known only to the tab. The server
renders each block by the block's own conditions, as without the arbiter.

### Kinds

| priority (1 is the strongest) | `data-hint` | what it is for |
|---|---|---|
| 1 | `next-step` | the card after a download: an answer to what the person has just done |
| 2 | `reward` | an offer that comes with the resource's live status |
| 3 | `release-sub` | the season subscription banner, while it is an offer |
| 4 | `strip` | the Friends Pass strips |
| 5 | `onboarding` | the checklist on the home page |

Between two of one kind, the first in the page wins.

Not candidates, so never hidden and never in the way:

- the card at the end of a video: it lies over the player, and hiding the banner
  above the player would make the player jump;
- offers of speed and of a paid plan: the promo banner, the sale strip, the
  download nudge, the status box, the limit window, the player's label;
- the guest library's banner on `/lib` and the strip after its move into the
  account;
- sections of the profile (the person came there for them) and the Vault window.

### Markup

- The root carries `data-hint="<kind>"`. A candidate inside a candidate is the
  same block drawn again by its own async answer, not a second one: the two are
  shown and hidden together, and the marks below are on the outer one.
- A block that can be closed carries `data-dismiss-key="<name>-dismissed"`, a
  `localStorage` key. While the key is there, the block is not picked and not
  offered. One that was closed in another tab stays where it already stands until
  another hint takes the place or the page is redrawn. If the key could not be
  written (full storage), the arbiter does not know that the block was closed: it
  is out of sight and still holds the place, for all but `next-step`, until it is
  redrawn.
- A dynamic candidate is rendered with the attribute `hidden` (not the class,
  not CSS) and asks for its place with `offerHint(el)`.
- A script that redraws a dynamic block inside its shown root offers the new
  element, or withdraws it; until then the old root holds the place with nothing
  visible.

The arbiter leaves its marks on the page, since async answers redraw it in parts
and several bundles carry a copy of the module:

| mark | meaning |
|---|---|
| `data-hint-shown` | the arbiter shows it |
| `hidden` and `data-hint-hidden` | the arbiter hid it. It stays so until its part of the page is redrawn; a dynamic one may also ask again |
| `hidden` alone | a dynamic candidate that has not asked, or was withdrawn |
| `sessionStorage['hint-visit']` | the strongest kind this visit has shown |
| `window.__hintSeen` | the impressions `offerHint` counted in this page load |

### Rules

`settleHints(document)` picks among the candidates rendered visible. Call it
before the body is shown and again on every `async` event of the window.

1. A closed one never wins.
2. The one already shown stays, whatever arrives later.
3. The one whose `id` is the fragment of the address wins: whoever opened a link
   to the block finds it.
4. Otherwise the strongest one, unless the visit has already shown a stronger
   kind.

`offerHint(el)` answers whether the candidate is shown. One that was closed, or
that a redraw has taken out of the page, never is.

- `next-step` always gets the place: it hides the visible hint and does not ask
  what the visit has shown.
- Any other kind is refused while another hint is visible, however weak, or when
  the visit has already shown a stronger kind.

`withdrawHint(el)` takes a shown candidate away.

**The visit** is the tab's `sessionStorage`, as for `data-impression-scope`
(`docs/analytics.md`): a new tab starts afresh, and a tab that is never closed
is one long visit. It remembers the strongest kind it has shown: a weaker one is
refused, an equal or a stronger one may still come, on the next page or once the
place is free. The strongest and not the first, because the checklist stands on
the home page: a visit that starts there would otherwise never see the season
banner or anything else above the checklist. A linked block that is weaker does
not lower the mark. `next-step` is the strongest, so after that card only another
such card or a linked block comes until the visit ends. Closing a hint does not
let a weaker one in. A value that is no kind counts as none, and where
`sessionStorage` is blocked, only the rule for the page holds. Switching the
checklist back on in the profile forgets the mark, so that the checklist can
come up on the home page.

### Impressions

`offerHint` counts what it shows (`trackImpressions`), so a dynamic candidate
never counts itself. Offering a shown card again counts the step it has moved on
to. A static candidate counts itself in its own script, and `settleHints` counts
nothing: `data-hint-hidden` marks a block that was not seen.

### Off

With `ONE_HINT=false`, and always in control, `window._oneHint` is not `true`:
`settleHints` does nothing, and `offerHint` shows the candidate unless it was
closed or has left the page, counts it and answers `true`. The markup stays,
except on the checklist: in control its card carries no `data-hint`, so that it
is byte for byte the card without the arbiter.

## After a download

With `NEXT_STEP_DOWNLOAD` the resource page carries a hidden card above the file
card (`templates/partials/next_step/download.html`). A click on the download link
(`a[data-transfer-download]`, in the dialog a finished job fills) shows it
(`lib/nextStep.js`). The click itself is never held or cancelled.

**What it offers.** First, to watch the video while it downloads (`watch`, below);
where that does not fit, the main step. The main step is decided on the server,
by `Next` (`docs/onboarding.md`, «Правила `Next`»), with at most two quiet links
under it. One step is in sight at a time.

| main step | who | shown at a download, unless closed before |
|---|---|---|
| `save` | anyone whose library does not have the page's torrent | only while the library button still has its "add" form: it may have been used since the page was drawn |
| `sign-in` | a guest with nothing to save here | not while the library button has its "add" form: the step begins with "Saved", and the torrent has been taken out of the library since |
| `stremio` | a paying member who has not connected it, with nothing to save | always |

**Watch meanwhile.** The step is on every page with the card (`GetData.Watch`);
whether to show it is decided at the click (`watchButton` in `lib/nextStep.js`),
since picking another file redraws the file card and not this one. It is shown
when all of this holds, and the main step otherwise:

- the link is of the page's file, a video: not of an archive, nor of a list's
  row;
- nobody has pressed Watch for it: the file card's log is empty. A player that
  is there needs no offer, and after a refusal the same offer would be refused
  again;
- it was not shown in this page load yet: someone who takes file after file
  would be scrolled up to the card each time;
- it was not closed with "Not now" before.

Its button presses the page's own Watch, so the captcha, the busy state, the
warnings about a slow or an empty swarm and the `stream` event are that button's.
Watch pressed, by either button, closes the card, and so does picking another
file. "Up to N Mbps" is the rate of the free window (`docs/grace_token.md`,
`scripts.GraceSettings.BoostMbps`): thp counts it apart from the plan's rate, at
which the download goes on. A paid plan and a link's page have no such window and
get the text without a speed. After the window the video and an unfinished
download share the plan's rate.

**Two steps for a guest.** Once the save went through, the card moves on to
`sign-in`; a member's card closes. "Went through" means that the library button
has its "remove" form (`lib/libraryAdd.js`). The "add" form being gone proves
nothing: a refused save empties the button. After a failure the card stays on
`save`, its button works again, and the page's toast says that something went
wrong (the form's `data-failed`): the page itself toasts a save that went
through and no other (`app/layout.js`). A card closed before the answer says
nothing. The page's own library button moves the card on just the same. For a
member with collections the library button's menu may open by itself after a
save from the card, as it does after "Add to library".

**The card's form answers into `#library-button`**, like the button's own. A
redraw of `main` would stop a playing video and make the status block forget that
a download is running.

**Closing is for good**, per step and place: "Not now" and "Later" write
`next-step-download-<step>-dismissed` to `localStorage`. A guest's second step has
a key of its own, so "Later" does not take away the next offer to save, and a
guest who has said it sees the card close after the save. Where storage is
blocked, the card stays closed until the next download.

**On screen.** The card may stand above what the person sees, so it is brought
into view, unless it is there already; the second step, taller than the first, is
brought into view too. The focus does not move to the card; the step's
title is said by a live region next to the card (`[data-next-step-announce]`,
there and empty from the start), half a second later, when the download dialog
has closed. Only when a save hides the button that has the focus does the focus
go on, to the sign-in link. A card that closes sends it nowhere.

**In control** there is no card. `Next` is asked all the same, and the page
carries empty markers with the names of the watch step and the main one; a
download only counts the one whose turn it is, as
`next-step-shown`. Decided by the same code, the marker says in how many visits,
and with which step, the card would have had its chance. The events are in
`docs/analytics.md`, "Next steps".

## At the end of a video

With `NEXT_STEP_VIDEO_END` a video that has played to its end offers a next step
inside the player, over the last frame, in the place and the style of a demo
clip's card (`docs/player.md`, "The end of a file"). In fullscreen too; an
iPhone's own fullscreen player, over which nothing of the page can lie, is left
for it.

**What it offers** is decided on the server, by `Next` for this surface: `save`
to anyone whose library does not have the page's torrent, `sign-in` to a guest
with nothing to save, nothing to anyone else. "Watch again" is always next to it.
There is no "Later": the card goes when the film plays or is wound back, and
comes up again at the next end, unless the torrent was saved since: after a
guest's save and "Watch again" there is none, the sign-in included.

**Counted** as `demo-end-shown` with the card's `step`, again when a guest's save
moves it on, `demo-end` for a click, and `next-step-done` for a save that went
through (`docs/analytics.md`, "Next steps").

The page renders it into the file card (`templates/partials/file.html`), and the
player draws a copy (`lib/player/Player.jsx`, `pageCard`):

| template | what it is |
|---|---|
| `<template data-demo-end data-step="save">` | the save, with the library button's own form; a guest also reads that this library lives in this browser only |
| `<template data-demo-end-sign-in>` | next to a guest's `save`: the step after it |
| `<template data-demo-end data-step="sign-in">` | that same step at once, where a guest has nothing to save |

**When it comes up:** at the player's `ended`. The page renders the templates for
any video but a demo's, an episode with another after it too (the file card's
`data-end-kind` is `film`, `episode` or `last-episode`), and the player decides.
After a move to the next file in fullscreen the page's file card is still the
previous file's until fullscreen is left, and whoever watches the last episode
there gets the card of the episode before it: the same torrent, the same offer.
There is no card

- where the player has a next file: the move to it is the next step;
- where the stream broke off instead: an `ended` before 90% of the duration;
- for `save` without the "add" form in the library button, for `sign-in` with
  it, as for the card after a download: the button may have been used since the
  page was drawn, or an earlier save emptied it.

A demo clip's card has no step and asks none of this.

**After a save**, from the card or from the page's own button, the card moves on
to `sign-in` for a guest and closes for a member. What counts as saved, and what
a failure leaves, is as after a download: the library button's "remove" form, and
the card with its button. The form answers into `#library-button`, so the film's
page, the player and fullscreen stay. That a save failed the player says itself,
in fullscreen or not, since the page does not. That it went through the page's
toast says; in fullscreen, where neither it nor the library button can be seen,
the player says "Added to library" to a member (the form's `data-failed` and
`data-saved`), and a guest's next step begins with "Saved" itself. If the save hid
the button that had the focus, the focus goes on to the sign-in link, and a
screen reader hears the step's title with it (`aria-describedby`).

**Outside the arbiter.** The card carries no `data-hint` and is never offered: it
lies over the picture, competes with nothing on the page, and hiding a banner
above the player for it would make the player jump. So it may be up together with
the card after a download. One save moves both on, and each sends its own
`next-step-done`, with its `surface`; one that failed is said by both and counted
by neither.

**In control**, and with the switch off, the page has neither template, and a
film ends on its last frame as before. The file card's `data-end-kind` is there
for everyone, for `video-end` (`docs/analytics.md`, "Next steps").

**Limits**

- The player's own next file decides, whatever the page calls the video. An
  episode whose next file the stream's start failed to look up gets the card.
- "Watch again" or Play while the save is on its way takes the card away, and the
  message with it: the player says neither that it failed nor, in fullscreen,
  that it went through, and sends no `next-step-done`.
- An answer that never reaches the library button (no network, a session that has
  ended) leaves the card as it is, and nothing in the player says so.
