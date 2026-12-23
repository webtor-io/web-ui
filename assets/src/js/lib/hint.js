import { trackImpressions } from './impression.js';

// One hint per page (docs/next_steps.md): of the blocks marked
// data-hint="<kind>" at most one is visible, and after a kind was shown nothing
// weaker comes in the same visit, except a block the address links to. The
// strongest kind counts, not the first: the checklist on the home page would
// otherwise shut out everything stronger for the whole visit.
//
// Decided here and not on the server: some candidates appear after the
// render, on a click or a status event, and the visit is this tab's
// sessionStorage; the server sees neither.
//
// All state is on the page, never in this module: several bundles carry their
// own copy of it, and async answers redraw the page in parts.
//   data-hint-shown             the arbiter shows this one
//   hidden + data-hint-hidden   the arbiter hid it: until its part of the page
//                               is redrawn, or a dynamic one asks again
//   hidden alone                a dynamic candidate that has not asked yet, or
//                               was withdrawn
//   sessionStorage hint-visit   the strongest kind this visit has shown
//   window.__hintSeen           what offerHint counted in this page load
// Storage that throws (blocked site data) reads as "no key".
//
// Impressions: offerHint counts what it shows; a static candidate counts
// itself, in its own script, so settleHints counts nothing.
//
// Works only with window._oneHint === true. In the next-steps control group it
// is false: settleHints does nothing and offerHint only shows and counts.

// 1 is the strongest. Comparisons below lean on undefined comparing false: a
// visit without a kind, or with an unknown one, refuses nobody.
export const PRIORITY = { 'next-step': 1, reward: 2, 'release-sub': 3, strip: 4, onboarding: 5 };

const VISIT_KEY = 'hint-visit';

// The candidate to show: its index, -1 for none. cands in DOM order:
// { kind, shown?, dismissed? }; visit: the strongest kind shown in it, if any.
export function pick(cands, visit) {
    const ranks = cands.map((c) => {
        if (c.dismissed) return Infinity;
        if (c.shown) return 0; // a later arrival does not push it out
        if (PRIORITY[c.kind] > PRIORITY[visit]) return Infinity;
        return PRIORITY[c.kind] ?? Infinity; // an unknown kind never wins
    });
    const best = Math.min(...ranks);
    return best === Infinity ? -1 : ranks.indexOf(best);
}

function read(win, area, key) {
    try {
        return win[area].getItem(key);
    } catch {
        return null;
    }
}

// A candidate inside a candidate is the same block drawn again (an async
// block's answer lands inside its old root), not a second hint.
function candidates(doc) {
    return [...doc.querySelectorAll('[data-hint]')].filter((el) => !el.parentElement.closest('[data-hint]'));
}

// el and the old roots around it, the outermost first. They are shown and hidden
// together; the marks are the outermost's, the one candidates() sees.
function roots(el) {
    const all = [el];
    for (let r = el; (r = r.parentElement?.closest('[data-hint]'));) all.unshift(r);
    return all;
}

function show(el) {
    const win = el.ownerDocument.defaultView;
    const all = roots(el);
    for (const r of all) r.hidden = false;
    all[0].removeAttribute('data-hint-hidden');
    all[0].setAttribute('data-hint-shown', '');
    // Raised, never lowered: a linked block may be weaker than the visit.
    const strongest = PRIORITY[read(win, 'sessionStorage', VISIT_KEY)] ?? Infinity;
    if (PRIORITY[el.dataset.hint] < strongest) {
        try {
            win.sessionStorage.setItem(VISIT_KEY, el.dataset.hint);
        } catch { /* no storage: one hint per page is all that holds */ }
    }
}

function hide(el) {
    withdrawHint(el);
    el.setAttribute('data-hint-hidden', '');
}

// The viewer closed it earlier: the block's own key in localStorage
// (data-dismiss-key, as lib/promoBanner.js writes it).
export function isDismissed(el) {
    const key = el.dataset.dismissKey;
    return !!key && read(el.ownerDocument.defaultView, 'localStorage', key) !== null;
}

// Takes a shown candidate away; it may be offered again.
export function withdrawHint(el) {
    const all = roots(el);
    for (const r of all) r.hidden = true;
    all[0].removeAttribute('data-hint-shown');
}

// Decides among the candidates the server rendered visible: before the first
// paint and after every async answer.
export function settleHints(doc) {
    const win = doc.defaultView;
    if (win._oneHint !== true) return;
    const els = candidates(doc).filter((el) => !el.hidden);
    const cands = els.map((el) => ({
        kind: el.dataset.hint,
        shown: el.hasAttribute('data-hint-shown'),
        dismissed: isDismissed(el),
    }));
    if (cands.every((c) => c.shown)) return; // nothing new
    let winner = pick(cands, read(win, 'sessionStorage', VISIT_KEY));
    // Someone who opened a link to this very block must find it, whatever its
    // kind; it still does not push out a hint that is already shown.
    const id = doc.location.hash.slice(1);
    const linked = cands.findIndex((c, i) => id && els[i].id === id && !c.dismissed);
    if (linked >= 0 && !cands[winner]?.shown) winner = linked;
    els.forEach((el, i) => (i === winner ? show : hide)(el));
}

// A dynamic candidate asks to be shown. True: it is visible, and its
// impression counted. next-step answers what the person has just done, so it
// takes the place of a visible hint, whatever the visit has shown; the others
// wait for a free place and are refused when the visit has shown a stronger one.
// A closed hint holds no place, but may still stand here when it was closed in
// another tab: it is hidden before the new one is shown.
export function offerHint(el) {
    if (!el.isConnected || isDismissed(el)) return false;
    const win = el.ownerDocument.defaultView;
    if (win._oneHint === true) {
        const others = candidates(el.ownerDocument).filter((c) => !c.contains(el) && !c.hidden);
        if (el.dataset.hint !== 'next-step') {
            const visit = read(win, 'sessionStorage', VISIT_KEY);
            if (PRIORITY[el.dataset.hint] > PRIORITY[visit] || others.some((c) => !isDismissed(c))) return false;
        }
        others.forEach(hide);
        show(el);
    } else {
        for (const r of roots(el)) r.hidden = false;
    }
    win.__hintSeen ??= new Set();
    trackImpressions(el, win.umami, win.__hintSeen);
    return true;
}
