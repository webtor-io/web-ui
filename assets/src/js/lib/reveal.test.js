// lib/stickyStatus.js reveal: what a job start produces is brought into view
// -- as little as possible, and never against the viewer.
import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

const dom = new JSDOM(`<!doctype html><body>
    <div id="torrent-status-sticky" hidden></div>
    <div id="log"></div>
    <dialog open><div id="in-dialog"></div></dialog>
    <div id="file"><div id="player"></div></div>
</body>`, { url: 'https://webtor.io/' });
const w = dom.window;
global.window = w;
global.document = w.document;

const { reveal, notePress, NAVBAR_H } = await import('./stickyStatus.js');

// jsdom has no layout: the box, the window and the scroll are given.
w.innerHeight = 844;
let reduced = false;
w.matchMedia = (q) => ({ matches: reduced && q.includes('reduce') });
const scrolls = [];
w.scrollTo = (opts) => scrolls.push(opts);
function box(el, top, height) {
    el.getBoundingClientRect = () => ({ top, bottom: top + height, height });
}
const log = w.document.getElementById('log');
function fresh() {
    scrolls.length = 0;
    reduced = false;
    notePress(w);
}

test('already wholly in view: nothing moves', () => {
    fresh();
    box(log, 700, 94);
    assert.equal(reveal(log), false);
    assert.deepEqual(scrolls, []);
});

test('below the fold: its bottom is brought to the fold, smoothly', () => {
    fresh();
    box(log, 775, 94); // the measured log on a 390x844 phone
    assert.equal(reveal(log), true);
    assert.deepEqual(scrolls, [{ top: 775 + 94 - (844 - 12), behavior: 'smooth' }]);
});

test('taller than the space: its top, not its bottom, under the navbar', () => {
    fresh();
    box(log, 692, 900); // taller than 844 - navbar
    reveal(log);
    assert.equal(scrolls[0].top, 692 - (NAVBAR_H + 12));
});

test('the status bar that will be up counts as covered space', () => {
    fresh();
    const bar = w.document.getElementById('torrent-status-sticky');
    bar.setAttribute('data-moving', '');
    Object.defineProperty(bar, 'offsetHeight', { value: 58, configurable: true });
    box(log, 692, 900);
    reveal(log);
    assert.equal(scrolls[0].top, 692 - (NAVBAR_H + 58 + 12));
    bar.removeAttribute('data-moving');
});

test('inside a dialog: its own box scrolls, the page does not', () => {
    fresh();
    const el = w.document.getElementById('in-dialog');
    box(el, 900, 100);
    assert.equal(reveal(el), false);
    assert.deepEqual(scrolls, []);
});

test('the viewer scrolled after the press: left where they went, until the next press', () => {
    fresh();
    box(log, 900, 94);
    w.dispatchEvent(new w.WheelEvent('wheel', { deltaY: 100 }));
    assert.equal(reveal(log), false, 'a wheel');
    notePress(w);
    w.dispatchEvent(new w.KeyboardEvent('keydown', { key: 'PageDown' }));
    assert.equal(reveal(log), false, 'a scroll key');
    notePress(w);
    assert.equal(reveal(log), true, 'a new press brings it back');
});

test('reduced motion: an instant scroll -- not auto, which follows html.scroll-smooth', () => {
    fresh();
    reduced = true;
    box(log, 900, 94);
    reveal(log);
    assert.equal(scrolls[0].behavior, 'instant');
});

// `card` (the player, the Turnstile step): the file's card from its top,
// under the bars -- the least scroll left the video at a phone's bottom edge
// and the cards above sliced under the navbar (2026-12-11 audit).
const player = w.document.getElementById('player');
const file = w.document.getElementById('file');

test('card: the file card\'s top under the navbar, when the card down to it fits', () => {
    fresh();
    box(file, 560, 340);
    box(player, 700, 187); // a 390x844 phone's player, its bottom past the fold
    assert.equal(reveal(player, w.document, { card: true }), true);
    assert.deepEqual(scrolls, [{ top: 560 - (NAVBAR_H + 12), behavior: 'smooth' }]);
    fresh();
    reveal(player);
    assert.equal(scrolls[0].top, 887 - (844 - 12), 'without it: the least scroll, as for a step of the log');
});

test('card: under the sticky status bar too, when that will be up', () => {
    fresh();
    const bar = w.document.getElementById('torrent-status-sticky');
    bar.setAttribute('data-moving', '');
    Object.defineProperty(bar, 'offsetHeight', { value: 58, configurable: true });
    box(file, 560, 340);
    box(player, 700, 187);
    reveal(player, w.document, { card: true });
    assert.equal(scrolls[0].top, 560 - (NAVBAR_H + 58 + 12));
    bar.removeAttribute('data-moving');
});

test('card: a card that does not fit down to it -- the least scroll', () => {
    fresh();
    box(file, 300, 1100);
    box(player, 700, 600);
    reveal(player, w.document, { card: true });
    assert.equal(scrolls[0].top, 1300 - (844 - 12));
});

test('card: already wholly in view -- nothing moves, though the card\'s top is under the navbar', () => {
    fresh();
    box(file, 20, 600);
    box(player, 300, 187);
    assert.equal(reveal(player, w.document, { card: true }), false);
    assert.deepEqual(scrolls, []);
});

test('card: outside a file card (an embed) -- the least scroll', () => {
    fresh();
    box(log, 775, 94);
    reveal(log, w.document, { card: true });
    assert.equal(scrolls[0].top, 775 + 94 - (844 - 12));
});

test('a touch scroll is the viewer going somewhere; Space on a button and keys in a field are not', () => {
    box(log, 900, 94);
    fresh();
    w.dispatchEvent(new w.Event('touchmove'));
    assert.equal(reveal(log), false, 'touch');
    fresh();
    const btn = w.document.createElement('button');
    w.document.body.appendChild(btn);
    btn.dispatchEvent(new w.KeyboardEvent('keydown', { key: ' ', bubbles: true }));
    assert.equal(reveal(log), true, 'Space presses a button, it does not scroll');
    fresh();
    const input = w.document.createElement('input');
    w.document.body.appendChild(input);
    input.dispatchEvent(new w.KeyboardEvent('keydown', { key: 'PageDown', bubbles: true }));
    assert.equal(reveal(log), true, 'keys in a field are typing');
    fresh();
    const link = w.document.createElement('a');
    link.href = '/legal/tos';
    w.document.body.appendChild(link);
    link.dispatchEvent(new w.KeyboardEvent('keydown', { key: ' ', bubbles: true }));
    assert.equal(reveal(log), false, 'Space on a link scrolls the page');
    link.remove();
    btn.remove();
    input.remove();
});
