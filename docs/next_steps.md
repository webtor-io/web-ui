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
| `save` | anyone whose library does not have the page's torrent | only while the library button still offers to add it: it may have been used since the page was drawn |
| `stremio` | a paying member who has not connected it, with nothing to save | always |

**Watch meanwhile.** The step is on every page with the card (`GetData.Watch`);
whether to show it is decided at the click (`watchButton` in `lib/nextStep.js`),
since picking another file redraws the file card and not this one. It is shown
when all of this holds, and the main step otherwise:

- the page's file is a video, and the link is of it or of an archive that has it:
  the archive of a folder the file is in, or of ticked entries with the file or
  its folder among them (`archived`: the file card's `data-file-path` against the
  listing's `data-dir` and its ticked `paths`). The listing may stand on another
  folder than the file's;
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

Under it, for a viewer without a plan, the plan button for every video: the one of
the popup at the end of the window (`partials/offer/speed-cta.html`,
docs/offers.md), an outline here, and with nothing on sale no button.

**A save.** For a member the step is the library button's own form, and once the
save went through the card closes. "Went through" means that the library button
has its "remove" form (`lib/libraryAdd.js`). The "add" form being gone proves
nothing: a refused save empties the button. After a failure the card stays, its
button works again, and the page's toast says that something went wrong (the
form's `data-failed`): the page itself toasts a save that went through and no
other (`app/layout.js`). A card closed before the answer says nothing. A save
with the page's own library button closes the card just the same. For a member
with collections the library button's menu may open by itself after a save from
the card, as it does after "Add to library".

**Without an account** a save goes through the sign-in, wherever "Add to library"
stands: the library button, this card, the one at the end of a video. It is a
link to `/login?from=library` with `data-save-at-sign-in="<resource id>"`. The
click leaves a note in `localStorage` (`lib/saveAtSignIn.js`), and once the
person is back on that torrent's page signed in, the script presses the page's
own "Add to library" for them and drops the note. Not on another torrent's page,
and not an hour after the click. Where the torrent is in the account's library
already, there is nothing to press and the note only goes. Without storage the
person presses again. The library button of the control group has no such
attribute: a plain link to the sign-in.

The no-seeders card's way to a trial copy (`docs/warmup.md`) is the same link with
`data-save-to="vault"`: the way back opens the Save to Vault window, and the script sends
that window's trial form. Only that one, and only for this torrent: when the window
shows anything else, the points form above all, it is left to the person, and the note
goes.

**The card's form answers into `#library-button`**, like the button's own. A
redraw of `main` would stop a playing video and make the status block forget that
a download is running.

**Closing is for good**, per step and place: "Not now", as
"I'll watch it later" and "Close", writes `next-step-download-<step>-dismissed` to `localStorage`. Where storage is
blocked, the card stays closed until the next download.

**On screen.** The card may stand above what the person sees, so it is brought
into view, unless it is there already. The focus does not move to the card; the
step's title is said by a live region next to the card
(`[data-next-step-announce]`, there and empty from the start), half a second
later, when the download dialog has closed. A card that closes sends the focus
nowhere.

**In control** there is no card. `Next` is asked all the same, and the page
carries empty markers with the names of the watch step and the main one; a
download only counts the one whose turn it is, as
`next-step-shown`. Decided by the same code, the marker says in how many visits,
and with which step, the card would have had its chance. The events are in
`docs/analytics.md`, "Next steps".

**Later.** The way out of the watch step is "I'll watch it later", and it leads to
a question in the same card, `where`: where will you watch it. Each answer is a
button (`WatchOffer.Answers`, texts `nextStep.where.<answer>`), and
`lib/nextStep.js` picks what comes after it:

| answer | then |
|---|---|
| `tv` | `tv`: a TV needs no download, the Webtor addon in Stremio shows the library there. For a paying member who has connected the addon there is no such step, and the save comes instead: what is saved is on the TV already |
| `device`, `here` | the main step, where it is a save that still holds and was not closed for good before |
| `own` | `bye`: a last word, and the card goes by itself after 4 s |

Where there is nothing to offer after an answer, it is `bye` too. "Close" ends
the question. Since "later" is for good, like any "Not now", the question comes
once in a browser, unless storage is blocked. The quiet links are out of sight
on these steps, and the focus goes to the first link or button of the step that
follows a press, past one that is disabled.

What the `tv` step offers (`stremioTitle`, `stremioCTA`; `docs/rewards.md`, "A title
in Stremio"):

| viewer | the line | the action | the plan button |
|---|---|---|---|
| no plan, titles left to try | how many (`stremio.try.offer`) | works | outlined: any title |
| no plan, one is running | until when it is open (`profile.stremio.tryActive`) | works | outlined: any title |
| no plan, nothing left or offered | a plan is needed (`stremio.needsPlan`) | disabled; works where nothing is on sale | filled: any title |
| a plan, no addon yet | — | works | none |

The plan button never says "Continue" here, as it does in the profile once a try is
over: under a download there is nothing to continue. The card's script is
`app/download_card.js`; the control group's marker keeps `app/after_download.js`.

The action leads to `/stremio/configure`: the Stremio block of the profile, a guest by
way of the sign-in (`docs/stremio.md`). One address for everybody, since a fragment
does not outlive a sign-in, and no `data-async-target`: `lib/umami.js` holds a plain
link until its click is sent, a second at most. The step does not promise the page's
torrent on the TV: Stremio shows what the library could match.

The `watch` and `tv` steps sell a plan to a viewer without one, so they carry
`data-upsell-surface`: the status box keeps its own button down meanwhile
(`docs/transfer_status.md`).

## At the end of a video

With `NEXT_STEP_VIDEO_END` a video offers to save its torrent, inside the player,
so in fullscreen too. By the end itself many have left, so the offer comes up at
the credits, at the moment and in the place of the next file's card
(`docs/player.md`, "Next episode / next track").

| place | when | what |
|---|---|---|
| `credits` | from the known start of the credits, or ten seconds before the end without it | a small card in the player's corner: the save and "Not now" |
| `end` | the file has ended | the same card in the middle, over the last frame, in the style of a demo clip's (`docs/player.md`, "The end of a file"): the save, "Watch again" and a line on what the library is for |
| `next` | the player has a next file: while its card is up | the save alone, a chip in that card |

**To whom** is decided on the server, by `Next` for this surface: `save` to
anyone whose library does not have the page's torrent, nothing to anyone else.
The page renders one template for all three places, `<template data-demo-end
data-step="save">` in the file card (`templates/partials/file.html`), and the
player draws a copy of it (`lib/player/Player.jsx`, `pageCard`): the save is the
library button's form, or without an account the link to the sign-in ("After a
download", "Without an account"); `player.css` hides the way out that belongs to
the other place. What the chip shows is the part marked `data-demo-save`.

The page renders the template for any video but a demo's, an episode with another
after it too (the file card's `data-end-kind` is `film`, `episode` or
`last-episode`), and the player decides. After a move to the next file in
fullscreen the page's file card is still the previous file's until fullscreen is
left, and whoever watches the last episode there gets the card of the episode
before it: the same torrent, the same offer. A demo clip's card has no step: it
comes up at the end only and asks none of this.

**There is none**

- once the library button no longer offers to add the torrent, as for the card
  after a download: it may have been used since the page was drawn, or an
  earlier save emptied it;
- after "Not now", for as long as this player is on the page, at the end either;
- where the stream broke off instead of ending: an `ended` before 90% of the
  duration;
- while an iPhone's own fullscreen player is up, over which nothing of the page
  can lie. The end of the file leaves that player for the card, the credits do
  not: the card is there once the viewer has left it.

**It goes** from the corner when the viewer is back before the credits, and from
the middle when the film plays or is wound back; it comes up again at the next
credits or end. A pause leaves the corner's card, and the big Play with it. At the
end the corner's card moves to the middle, and the focus with it, if it was in
the card. The chip lives and goes with the next file's card.

**Counted** as `demo-end-shown` with the card's `step` and `place`, once each time
it comes up (the move from the corner to the middle is not another), `demo-end`
for a click, and `next-step-done` for a save that went through
(`docs/analytics.md`, "Next steps").

**After a save**, from the card or from the page's own button, the card or the
chip closes. What counts as saved, and what a failure leaves, is as after a
download: the library button's "remove" form, and the card with its button. The
form answers into `#library-button`, so the film's page, the player and
fullscreen stay. That a save failed the player says itself, in fullscreen or not,
since the page does not. That it went through the page's toast says; in
fullscreen, where neither it nor the library button can be seen, the player says
it (the form's `data-failed` and `data-saved`).

**Outside the arbiter.** The card carries no `data-hint` and is never offered: it
lies over the picture, competes with nothing on the page, and hiding a banner
above the player for it would make the player jump. So it may be up together with
the card after a download. One save closes both, and each sends its own
`next-step-done`, with its `surface`; one that failed is said by both and counted
by neither.

**In control**, and with the switch off, the page has no template: a film ends on
its last frame, and the next file's card has no chip, as before. The file card's
`data-end-kind` is there for everyone, for `video-end` (`docs/analytics.md`,
"Next steps").

**Limits**

- The player's own next file decides, whatever the page calls the video. An
  episode whose next file the stream's start failed to look up gets the card.
- The start of the credits is a guess where the file has no chapters
  (`docs/player.md`, "Credits from subtitle timings"). A wrong one costs a card
  that comes early.
- "Not now" is not remembered: a reload, or a restart of the stream, which brings
  a new player, offers again.
- "Watch again" or Play while the save is on its way takes the card away, and the
  message with it: the player says neither that it failed nor, in fullscreen,
  that it went through, and sends no `next-step-done`. The chip pressed just
  before the move to the next file goes the same way, with its card.
- An answer that never reaches the library button (no network, a session that has
  ended) leaves the card as it is, and nothing in the player says so.
