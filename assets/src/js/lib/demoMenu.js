// The demo menu (views/index.html) is a native <details>: without this it
// opens and closes by its own button only, and a click elsewhere left it
// hanging over the page. So did the rename/delete menus of /lib/collections
// (partials/library/collections.html), which carry data-demo-menu too. A
// click outside an open menu and Esc close it; Esc gives the focus back to
// its button. Wired once per window by app/layout.js (the flag lives on it:
// a module imported by two entries is two copies, CLAUDE.md), on the
// document, so menus rendered by later swaps of main are covered too.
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
}
