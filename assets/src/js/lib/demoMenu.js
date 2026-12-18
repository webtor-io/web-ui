// The demo menu (views/index.html) is a native <details>: without this it
// opens and closes by its own button only, and a click elsewhere left it
// hanging over the page. So did the rename/delete menus of /lib/collections
// (partials/library/collections.html), which carry data-demo-menu too. A
// click outside an open menu and Esc close it; Esc gives the focus back to
// its button. Wired once per window by app/layout.js (the flag lives on it:
// a module imported by two entries is two copies, CLAUDE.md), on the
// document, so menus rendered by later swaps of main are covered too. Two
// more for the resource page's library button (partials/library/button.html),
// a menu that the server renders again, open, after each of its presses: the
// focus kept, and, as it asks with data-menu-fit, fit() below.
export function initDemoMenu(win = window) {
    if (win._demoMenuWired) return;
    win._demoMenuWired = true;
    const doc = win.document;
    const open = () => doc.querySelectorAll('details[data-demo-menu][open]');
    doc.addEventListener('click', (e) => {
        for (const d of open()) {
            if (!d.contains(e.target)) d.open = false;
        }
    });
    doc.addEventListener('keydown', (e) => {
        if (e.key !== 'Escape') return;
        for (const d of open()) {
            d.open = false;
            const summary = d.querySelector('summary');
            if (summary) summary.focus();
        }
    });
    // 'toggle' comes for a menu rendered open into the page too; one open
    // before this ran (layout.js is async) had it already.
    // A menu that names an Umami event (data-umami-open, the home page's demo
    // menu: demo-menu-opened) sends it each time it opens; closing sends
    // nothing. Only for a menu rendered closed: one rendered open would count
    // its render.
    // Its button's aria-expanded follows it: set here only, so it is never
    // stale (without JS the summary's own state is all there is).
    const fits = 'details[data-menu-fit]';
    doc.addEventListener('toggle', (e) => {
        const d = e.target;
        if (!d.matches) return;
        if (d.matches('details[data-demo-menu]')) {
            const s = d.querySelector(':scope > summary');
            if (s) s.setAttribute('aria-expanded', String(d.open));
        }
        if (d.matches(fits)) fit(d);
        const name = d.open && d.getAttribute('data-umami-open');
        if (name && win.umami) win.umami.track(name);
    }, true);
    for (const d of doc.querySelectorAll(fits + '[open]')) fit(d);
    // A press inside an open menu whose answer swaps the menu in again, open
    // (a collection ticked), took the focused control away with the old
    // markup: the focus fell to <body> and the next Tab started over at the
    // top. It goes to the control with the same id in the new menu (a
    // collection's row), else to the menu's button. Not after an answer that
    // closes the menu: nothing of it is left to go back to.
    let back = null;
    doc.addEventListener('submit', (e) => {
        const form = e.target;
        const d = form.closest && form.closest('details[data-demo-menu][open]');
        const a = doc.activeElement;
        back = d && d.contains(a) ? { id: a.id, target: form.getAttribute('data-async-target') } : null;
    }, true);
    win.addEventListener('async', (e) => {
        const t = e.detail && e.detail.target;
        if (!back || !back.target || !t || !t.matches || !t.matches(back.target)) return;
        const { id } = back;
        back = null;
        if (doc.activeElement && doc.activeElement !== doc.body) return;
        const d = t.querySelector('details[data-demo-menu][open]');
        if (!d) return;
        const same = id && doc.getElementById(id);
        (same && d.contains(same) ? same : d.querySelector('summary')).focus();
    });
}

// An open menu's panel is kept inside the content box of the nearest
// ancestor that clips it across, and inside the window: one that would run
// past their right edge moves left by as much. The library button's panel is
// aligned to the button's start; last in the header card's row of actions at
// 640-710px it ran past the card, which clips across (a box inside it), and
// was cut.
// Aligned to its end instead, it would run past the card's left edge where
// the button comes first (no Vault): where the button lands in the wrapping
// row is known only here. The panel's layout box, not its client rect: it
// scales in as it opens (daisyUI's dropdown). Only where asked: the layout
// box leaves out a panel's own translate, which centres the home page's demo
// menu (views/index.html).
function fit(d) {
    const panel = d.querySelector(':scope > .dropdown-content');
    if (!d.open || !panel) return;
    panel.style.transform = '';
    const box = panel.offsetParent;
    if (!box) return;
    const doc = d.ownerDocument;
    const win = doc.defaultView;
    let limit = doc.documentElement.clientWidth;
    for (let el = d.parentElement; el; el = el.parentElement) {
        const s = win.getComputedStyle(el);
        if (!/clip|hidden|auto|scroll/.test(s.overflowX)) continue;
        const px = (v) => parseFloat(v) || 0;
        limit = Math.min(limit, el.getBoundingClientRect().right - px(s.borderRightWidth) - px(s.paddingRight));
        break;
    }
    const right = box.getBoundingClientRect().left + box.clientLeft + panel.offsetLeft + panel.offsetWidth;
    if (right - limit >= 1) panel.style.transform = `translateX(${Math.floor(limit - right)}px)`;
}
