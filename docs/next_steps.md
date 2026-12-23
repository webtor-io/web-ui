# Next steps

The card after a download (`NEXT_STEP_DOWNLOAD`), the one at the end of a video
(`NEXT_STEP_VIDEO_END`), and the rule that keeps hints from piling up
(`ONE_HINT`). All three switches are off by default. The next-steps control
group (`docs/analytics.md`) sees the site without them.

## One hint per page

At most one hint (a banner, a strip, a card) is visible on a page, and a visit
keeps to one kind of hint. `lib/hint.js` decides, in the browser: some hints
appear after the render, on a click or a status event, and what the visit has
already shown is known only to the tab. The server renders each block by the
block's own conditions, as without the arbiter.

### Kinds

| priority | `data-hint` | what it is for |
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
  same block drawn again by its own async answer, not a second one.
- A block that can be closed carries `data-dismiss-key="<name>-dismissed"`, a
  `localStorage` key. While the key is there, the block is not shown.
- A dynamic candidate is rendered with the attribute `hidden` (not the class,
  not CSS) and asks for its place with `offerHint(el)`.

The arbiter leaves its marks on the page, since async answers redraw it in parts
and several bundles carry a copy of the module:

| mark | meaning |
|---|---|
| `data-hint-shown` | the arbiter shows it |
| `hidden` and `data-hint-hidden` | the arbiter hid it. It stays so until its part of the page is redrawn; a dynamic one may also ask again |
| `hidden` alone | a dynamic candidate that has not asked, or was withdrawn |
| `sessionStorage['hint-visit']` | the kind this visit showed first |
| `window.__hintSeen` | the impressions `offerHint` counted in this page load |

### Rules

`settleHints(document)` picks among the candidates rendered visible. Call it
before the body is shown and again on every `async` event of the window.

1. A closed one never wins.
2. The one already shown stays, whatever arrives later.
3. The one whose `id` is the fragment of the address wins: whoever opened a link
   to the block finds it.
4. Otherwise the kind of the visit, if there is one, and then the priority.

`offerHint(el)` answers whether the candidate is shown.

- `next-step` always gets the place, unless it was closed: it hides the visible
  hint and does not ask the kind of the visit.
- Any other kind is refused while another hint is visible, or when the visit has
  another kind.

`withdrawHint(el)` takes a shown candidate away.

**The visit** is the tab's `sessionStorage`, as for `data-impression-scope`
(`docs/analytics.md`): a new tab starts afresh, and a tab that is never closed
is one long visit. The first hint shown sets the kind, `next-step` too: after
that card the strips and the checklist stay away until the visit ends. Closing a
hint does not free the place for another kind. Two blocks of one kind can follow
each other in a visit. Where `sessionStorage` is blocked, only the rule for the
page holds.

### Impressions

`offerHint` counts what it shows (`trackImpressions`), so a dynamic candidate
never counts itself. Offering a shown card again counts the step it has moved on
to. A static candidate counts itself in its own script, and `settleHints` counts
nothing: `data-hint-hidden` marks a block that was not seen.

### Off

With `ONE_HINT=false`, and always in control, `window._oneHint` is not `true`:
`settleHints` does nothing, and `offerHint` shows the candidate unless it was
closed, counts it and answers `true`. The markup stays.
