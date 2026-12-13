import av from '../lib/av';

// The library's tab rail (partials/library/menu.html): below sm the tabs are
// one line that scrolls sideways, and a tab can be past an edge. The open one
// is brought into view on load and on each render of main -- a tap on the
// last tab renders the rail anew, back at its start -- and again when the
// rail's size changes: a phone turned from landscape (from sm the row wraps)
// to portrait has a rail at its start. So is a tab that takes the keyboard's
// focus: Chrome does not scroll a partly visible one, and its ring was cut at
// the screen's edge. Only a focus that shows the ring: a tap can focus the
// link too, between its mousedown and its click, and a rail moved under the
// finger then could take the click away from the link.
//
// Just far enough to show the tab whole, clear of the edge fade (the rail's
// scroll-padding). scrollLeft, not scrollIntoView: that one also scrolls the
// page. Instant: the rail's scroll-behavior is auto (only <html> is
// scroll-smooth). From sm the row wraps and nothing is past an edge.
function reveal(rail, tab) {
    const pad = parseFloat(window.getComputedStyle(rail).scrollPaddingRight) || 0;
    const r = rail.getBoundingClientRect();
    const t = tab.getBoundingClientRect();
    if (t.right > r.right - pad) rail.scrollLeft += t.right - r.right + pad;
    else if (t.left < r.left + pad) rail.scrollLeft -= r.left + pad - t.left;
}

av(function () {
    const show = () => {
        const open = this.querySelector('[aria-current="page"]');
        if (open) reveal(this, open);
    };
    show();
    // Gone with the rail when main is rendered anew.
    new ResizeObserver(show).observe(this);
    this.addEventListener('focusin', (e) => {
        if (e.target.matches(':focus-visible')) reveal(this, e.target);
    });
});
