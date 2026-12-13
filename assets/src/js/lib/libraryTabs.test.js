// The library's tab rail (app/library_tabs.js): the open tab, and a tab the
// keyboard focuses, scrolled into view; and its edge fade's rule (style.css,
// at the end). jsdom lays nothing out, so each rail here is a 360px phone row with
// its 12px padding and 6px gaps, its tabs' boxes moved by scrollLeft, and
// scrollLeft clamped as a browser clamps it. Here and not next to the script:
// webpack builds every .js under app/ as an entry.
import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { readFileSync } from 'node:fs';
import { cssRules, findRule } from '../test/css.mjs';

const dom = new JSDOM('<!doctype html><html><body><div id="rail"><script src="/assets/library_tabs.js"></script></div></body></html>', { url: 'https://webtor.io/ru/lib/' });
global.window = dom.window;
global.document = dom.window.document;
const script = document.querySelector('script');
Object.defineProperty(document, 'currentScript', { configurable: true, get: () => script });
// jsdom has no ResizeObserver: the last one made, its callback and the
// element it watches.
let ro;
global.ResizeObserver = class { constructor(cb) { this.cb = cb; ro = this; } observe(el) { this.el = el; } };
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

// A phone turned from landscape, where the row wraps (from sm) and the rail
// is at 0, to portrait: the rail's size changes, the open tab comes back.
test('a change of the rail\'s size brings the open tab back into view', () => {
    const r = rail(MEDIA, 3);
    init.call(r.el);
    assert.equal(ro.el, r.el);
    r.el.scrollLeft = 0;
    ro.cb();
    assert.equal(r.el.scrollLeft, r.max);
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

// The edge fade (style.css rail-fade). jsdom runs no CSS: these are the
// rule's own words, measured in Chrome (docs/library.md). Behind
// @supports (animation-timeline: scroll()): without scroll timelines the
// animations run once on the clock and stay at their last frame, a 24px
// fade over the first tab at rest, on rows that fit too. Each edge as wide
// as the pixels hidden past it, up to 24px: a single keyframe over the whole
// scroll gave 24px to a row that overflows by 2px, over a pill on screen.
// No animation shorthand and no duration: the build expands the shorthand
// with animation-duration: 0s, which jumps both fades to their end.
test('the edge fade: only with scroll timelines, as wide as what is hidden, up to 24px', () => {
    const file = new URL('../../styles/style.css', import.meta.url);
    const css = readFileSync(file, 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
    const u = css.match(/@utility rail-fade\s*\{\s*@supports \(animation-timeline: scroll\(\)\)\s*\{([^{}]*)\}\s*\}/);
    assert.ok(u, 'every declaration of rail-fade inside its @supports');
    const decls = u[1].split(';').map((d) => d.trim()).filter(Boolean).map((d) => [d.slice(0, d.indexOf(':')).trim(), d.slice(d.indexOf(':') + 1).trim()]);
    assert.deepEqual(decls.map(([p]) => p), ['mask-image', 'animation-name', 'animation-timing-function', 'animation-fill-mode', 'animation-timeline', 'animation-range']);
    const d = Object.fromEntries(decls);
    assert.match(d['mask-image'], /#000 var\(--rail-l\), #000 calc\(100% - var\(--rail-r\)\)/);
    assert.equal(d['animation-name'], 'rail-fade-l, rail-fade-r');
    assert.equal(d['animation-timing-function'], 'linear');
    assert.equal(d['animation-fill-mode'], 'both');
    assert.equal(d['animation-timeline'], 'scroll(self inline)');
    assert.equal(d['animation-range'], '0px 24px, calc(100% - 24px) 100%', 'the first and the last 24px of the scroll');
    const rules = cssRules(file);
    assert.deepEqual([findRule(rules, 'from', ['@keyframes rail-fade-l']), findRule(rules, 'to', ['@keyframes rail-fade-l'])],
        [{ '--rail-l': '0px' }, { '--rail-l': '24px' }]);
    assert.deepEqual([findRule(rules, 'from', ['@keyframes rail-fade-r']), findRule(rules, 'to', ['@keyframes rail-fade-r'])],
        [{ '--rail-r': '24px' }, { '--rail-r': '0px' }]);
});
