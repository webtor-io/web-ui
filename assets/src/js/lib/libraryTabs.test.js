// The library's tab rail (app/library_tabs.js): the open tab, and a tab the
// keyboard focuses, scrolled into view. jsdom lays nothing out, so each rail here is a 360px phone row with
// its 12px padding and 6px gaps, its tabs' boxes moved by scrollLeft, and
// scrollLeft clamped as a browser clamps it. Here and not next to the script:
// webpack builds every .js under app/ as an entry.
import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

const dom = new JSDOM('<!doctype html><html><body><div id="rail"><script src="/assets/library_tabs.js"></script></div></body></html>', { url: 'https://webtor.io/ru/lib/' });
global.window = dom.window;
global.document = dom.window.document;
const script = document.querySelector('script');
Object.defineProperty(document, 'currentScript', { configurable: true, get: () => script });
await import('../app/library_tabs.js');
const [target, init] = window.av[0];
assert.equal(target, document.getElementById('rail'));

// The fade's width, the rail's scroll-px-6 (jsdom computes no scroll-padding).
const realStyle = window.getComputedStyle;
window.getComputedStyle = (el) => (el.dataset.rail ? { scrollPaddingRight: '24px' } : realStyle(el));
// Scrolling the page is not the script's to do.
window.Element.prototype.scrollIntoView = () => { throw new Error('scrollIntoView'); };

const W = 360;
function rail(widths, open, start = 0) {
    const el = document.createElement('div');
    el.dataset.rail = '1';
    let x = 12;
    const tabs = widths.map((w, i) => {
        const a = document.createElement('a');
        if (i === open) a.setAttribute('aria-current', 'page');
        const left = x;
        a.getBoundingClientRect = () => ({ left: left - el.scrollLeft, right: left + w - el.scrollLeft });
        x += w + 6;
        el.append(a);
        return a;
    });
    const max = Math.max(0, x - 6 + 12 - W);
    let sl = start;
    Object.defineProperty(el, 'scrollLeft', { get: () => sl, set: (v) => { sl = Math.min(max, Math.max(0, v)); } });
    el.getBoundingClientRect = () => ({ left: 0, right: W });
    return { el, tabs, max };
}
// Media in ru with two-digit counts: the third tab ends at 344 of 360, the
// fourth starts at 350.
const MEDIA = [90, 100, 130, 80];

test('an open tab past the right edge is scrolled into view, clear of the fade', () => {
    const r = rail(MEDIA, 2);
    init.call(r.el);
    assert.equal(r.el.scrollLeft, 8);
    assert.equal(r.tabs[2].getBoundingClientRect().right, W - 24);
});

test('the last tab is shown whole, the rail at its end', () => {
    const r = rail(MEDIA, 3);
    init.call(r.el);
    assert.equal(r.el.scrollLeft, r.max);
    const box = r.tabs[3].getBoundingClientRect();
    assert.ok(box.left >= 0 && box.right <= W - 12, JSON.stringify(box));
});

test('an open tab already in view leaves the rail where it is', () => {
    for (const open of [0, 1]) {
        const r = rail(MEDIA, open);
        init.call(r.el);
        assert.equal(r.el.scrollLeft, 0);
    }
});

test('a row that fits does not move', () => {
    const r = rail([60, 70, 70, 60], 3);
    init.call(r.el);
    assert.equal(r.max, 0);
    assert.equal(r.el.scrollLeft, 0);
});

test('no open tab, nothing to do', () => {
    const r = rail(MEDIA, -1);
    init.call(r.el);
    assert.equal(r.el.scrollLeft, 0);
});

// jsdom never matches :focus-visible; a keyboard focus is one that does.
function focus(tab, keyboard) {
    tab.matches = (sel) => keyboard && sel === ':focus-visible';
    tab.dispatchEvent(new window.FocusEvent('focusin', { bubbles: true }));
}

test('a tab the keyboard focuses past the right edge is scrolled into view', () => {
    const r = rail(MEDIA, 0);
    init.call(r.el);
    focus(r.tabs[3], true);
    assert.equal(r.el.scrollLeft, r.max);
});

test('a tab the keyboard focuses past the left edge is scrolled into view, clear of the fade', () => {
    const r = rail([90, 100, 130, 130], 3, 132);
    init.call(r.el);
    assert.equal(r.el.scrollLeft, 132);
    focus(r.tabs[1], true);
    assert.equal(r.tabs[1].getBoundingClientRect().left, 24);
    focus(r.tabs[0], true);
    assert.equal(r.el.scrollLeft, 0);
});

test('a focus without the ring, a tap, leaves the rail where it is', () => {
    const r = rail(MEDIA, 0);
    init.call(r.el);
    focus(r.tabs[3], false);
    assert.equal(r.el.scrollLeft, 0);
});
