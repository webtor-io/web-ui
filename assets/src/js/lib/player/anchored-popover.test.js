import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { cssRules, findRule } from '../../test/css.mjs';
import { dockCard } from './useAnchoredPopover.js';

// The "next" card (Player.jsx) is docked above the control bar, its bottom
// 76 px over the player's, its right edge 12 px in. The sizes are the
// gallery's (headless Chrome, production build, ru, 2026-12-13): a desktop's
// card 272 x 165 px (two lines of "autoplay next"), a phone's 272 x 110 (no
// autoplay row there: owner, 2026-12-13, player.css), a phone's top bar 56 px,
// a desktop's 72.
const CARD = { width: 272, height: 165.2 };
const PHONE_CARD = { width: 272, height: 110.2 };
const CONTROLS = 76;

test('a card that fits between the top bar and the controls: docked above the controls, the player as it is', () => {
    const box = { top: 145, right: 1065, height: 478.1 }; // 1280 x 800, 16:9
    const d = dockCard(box, CARD, 72, 1280);
    assert.equal(d.tall, false, 'the top bar stays');
    assert.equal(d.minHeight, 0, 'the player keeps its size');
    assert.equal(d.top, box.top + box.height - CONTROLS - CARD.height);
    assert.equal(d.left, box.right - 12 - CARD.width);
});

// On a phone it stuck out of the player's top, 32-71 px over the page's own
// Watch and Download (320-390 px, 2026-12-12). Now it takes the top bar's
// place, and a player too short even then grows by what is missing: the
// card is inside the frame, clear of the controls. Without its autoplay row
// the 16:9 player grows by 25 px at 320, 3 at 360 and not at all at 390 (the
// row's card: 80 / 58 / 41).
test('a phone: the card inside the player, over neither the page above it nor the controls', () => {
    for (const [w, h, growth, rowGrowth] of [[302, 169.9, 25.1, 80.1], [342, 192.4, 2.6, 57.6], [372, 209.3, 0, 40.7]]) {
        const box = { top: 151, right: 9 + w, height: h };
        const d = dockCard(box, PHONE_CARD, 56, w + 18);
        assert.equal(d.tall, true, `${w}: the top bar steps aside`);
        const bottom = box.top + Math.max(box.height, d.minHeight);
        assert.equal(Math.round((Math.max(box.height, d.minHeight) - box.height) * 10) / 10, growth, `${w}: the player grows by ${growth}`);
        assert.ok(d.top >= box.top + 8, `${w}: the card's top ${d.top} inside the player's ${box.top}`);
        assert.ok(d.top + PHONE_CARD.height <= bottom - CONTROLS, `${w}: clear of the controls`);
        const r = dockCard(box, CARD, 56, w + 18);
        assert.equal(Math.round((r.minHeight - box.height) * 10) / 10, rowGrowth, `${w}: with the row it grew by ${rowGrowth}`);
    }
});

test('a player tall enough once the top bar steps aside does not grow', () => {
    const box = { top: 100, right: 400, height: 260 }; // 260 - 76 - 56 < 165, 260 - 76 - 8 >= 165
    const d = dockCard(box, CARD, 56, 412);
    assert.equal(d.tall, true);
    assert.equal(d.minHeight, 0);
    assert.equal(d.top, box.top + box.height - CONTROLS - CARD.height);
});

// The viewport's edges still hold: a player scrolled half out of the window
// keeps the card on screen, 12 px from its top and sides.
test('on screen whatever the scroll', () => {
    const d = dockCard({ top: -400, right: 1065, height: 478.1 }, CARD, 72, 1280);
    assert.equal(d.top, 12);
    assert.equal(dockCard({ top: 151, right: 300, height: 400 }, { width: 300, height: 100 }, 56, 320).left, 12);
});

// Not over the page for a player that is out of sight: once the place the
// card is docked at is under the navbar's 72 px, what is left of the player is
// its control bar at most.
test('out: the place above the controls is under the navbar; a player half out is not', () => {
    const at = (bottom) => dockCard({ top: bottom - 478.1, right: 1065, width: 850, height: 478.1 }, CARD, 72, 1280).out;
    assert.deepEqual([500, 148.1, 148, 40, -1000].map(at), [false, false, true, true, true]);
    // The height the player grows to for the card counts.
    const phone = { top: -40, right: 311, width: 302, height: 169.9 };
    assert.equal(dockCard(phone, PHONE_CARD, 56, 320).out, false, 'grown to 195 px');
    assert.equal(dockCard({ ...phone, top: -60 }, PHONE_CARD, 56, 320).out, true);
});

// The big Play is drawn at the player's centre on a pause. Under a card over
// it, it showed as a dark rim 3-8 px below the card on a 320-390 px phone,
// and a 600 px desktop window's card covered two thirds of it (headless
// Chrome, 2026-12-14). A 1280 px desktop's card is beside the centre.
test('overPlay: the card over the player\'s centre, where the big Play is', () => {
    for (const [w, h] of [[302, 169.9], [342, 192.4], [372, 209.3]]) {
        assert.equal(dockCard({ top: 151, right: 9 + w, width: w, height: h }, PHONE_CARD, 56, w + 18).overPlay, true, `phone ${w}`);
    }
    assert.equal(dockCard({ top: 151, right: 571, width: 542, height: 304.9 }, CARD, 72, 600).overPlay, true, 'a 600 px desktop window');
    assert.equal(dockCard({ top: 145, right: 1065, width: 850, height: 478.1 }, CARD, 72, 1280).overPlay, false, 'a 1280 px desktop: beside the centre');
    assert.equal(dockCard({ top: 100, right: 378, width: 366, height: 650 }, PHONE_CARD, 56, 390).overPlay, false, 'a tall (9:16) player: under the centre');
    assert.equal(dockCard({ top: -400, right: 309, width: 300, height: 169 }, PHONE_CARD, 56, 320).overPlay, true, 'the window\'s edge does not move it off the centre');
});

// player.css hides the big Play under data-docked-over-play, and only there:
// with no card up the Play is drawn. The button, not its overlay: the
// transparent overlay takes a double click on the paused picture, and with
// it hidden a 600 px desktop window's double click beside the card went to
// the player and entered fullscreen (review, 2026-12-14).
test('player.css: no big Play under a card over the centre, and nowhere else', () => {
    const rules = cssRules(new URL('../../../styles/player.css', import.meta.url));
    assert.equal((findRule(rules, '.wt-player[data-docked-over-play] .wt-player-big-play') || {}).visibility, 'hidden');
    const hiding = rules.filter((r) => /wt-player-overlay--play|wt-player-big-play/.test(r.sel)
        && (r.decls.visibility === 'hidden' || r.decls.display === 'none' || r.decls.opacity === '0'));
    assert.deepEqual(hiding.map((r) => r.sel), ['.wt-player[data-docked-over-play] .wt-player-big-play']);
    assert.match(readFileSync(new URL('./useAnchoredPopover.js', import.meta.url), 'utf8'), /setAttribute\('data-docked-over-play'/);
});

// `tall` is said to the player as data-docked-tall (useDockedPopover), and
// player.css draws no top bar under it.
test('player.css: no top bar under a card that took its place', () => {
    const rules = cssRules(new URL('../../../styles/player.css', import.meta.url));
    assert.equal((findRule(rules, '.wt-player[data-docked-tall] .wt-player-top-overlay') || {}).visibility, 'hidden');
    assert.match(readFileSync(new URL('./useAnchoredPopover.js', import.meta.url), 'utf8'), /setAttribute\('data-docked-tall'/);
});

// The player's own toast ("saving failed") is in the player, and the card in
// the top layer covers it where they meet. The one strip no card is ever in is
// the controls': on a phone the card's top is 8-23 px under the player's.
test('player.css: the toast is clear of a docked card', () => {
    const rules = cssRules(new URL('../../../styles/player.css', import.meta.url));
    const rem = (v) => parseFloat(v) * 16;
    const base = findRule(rules, '.wt-player-toast');
    const under = { ...base, ...findRule(rules, '.wt-player:has(.wt-next-card) .wt-player-toast') };
    const height = (lines) => lines * rem(under['font-size']) * parseFloat(under['line-height']) + 2 * rem(under.padding);
    for (const [w, h] of [[302, 169.9], [342, 192.4], [372, 209.3]]) {
        const d = dockCard({ top: 151, right: 9 + w, width: w, height: h }, PHONE_CARD, 56, w + 18);
        const bottom = 151 + Math.max(h, d.minHeight);
        assert.ok(d.top - 151 < height(1), `${w}: no room for it over the card`);
        assert.ok(bottom - rem(under.bottom) - height(3) >= d.top + PHONE_CARD.height, `${w}: three lines of it under the card`);
    }
    assert.equal(rem(base.bottom), CONTROLS, 'without a card: above the controls, as before');
});

// The hook and the stage, in a DOM. jsdom lays nothing out, so the sizes are
// stubbed: a phone's player 302 x 170 px unless grown (its inline min-height),
// the card a phone's 272 x 110.2 as above.
const { JSDOM } = await import('jsdom');
const dom = new JSDOM('<!doctype html><html><body></body></html>', { url: 'https://webtor.io/' });
Object.assign(globalThis, { window: dom.window, document: dom.window.document, CustomEvent: dom.window.CustomEvent });
const { h, render } = await import('preact');
const { useRef } = await import('preact/hooks');
const { act } = await import('preact/test-utils');
const { useDockedPopover } = await import('./useAnchoredPopover.js');
const { replacePlayerOnStage } = await import('./player-stage.js');

const NATURAL = 170;
const GROWN = Math.ceil(PHONE_CARD.height + CONTROLS + 8); // dockCard's `need`
const playerHeight = (p) => Math.max(NATURAL, parseFloat(p.style.minHeight) || 0);

function phonePlayer(at) {
    document.body.innerHTML = '<div class="wt-player-stage"><div class="wt-player-mount"><div class="wt-player wt-player--video"><div class="wt-player-top-overlay"></div></div></div></div><div id="cards"></div>';
    const player = document.querySelector('.wt-player');
    Object.defineProperty(player.querySelector('.wt-player-top-overlay'), 'offsetHeight', { value: 56 });
    player.getBoundingClientRect = () => ({ top: at.top, left: 9, right: 311, width: 302, height: playerHeight(player), bottom: at.top + playerHeight(player) });
    return player;
}

function NextCard({ visible, anchor }) {
    const ref = useRef(null);
    useDockedPopover(visible, anchor, ref);
    return h('div', { ref, class: 'wt-next-card' });
}

function withPopover(t) {
    const proto = dom.window.HTMLElement.prototype;
    const saved = { showPopover: proto.showPopover, hidePopover: proto.hidePopover, rect: proto.getBoundingClientRect };
    proto.showPopover = function () {};
    proto.hidePopover = function () {};
    proto.getBoundingClientRect = function () { return { top: 0, left: 0, right: PHONE_CARD.width, bottom: PHONE_CARD.height, ...PHONE_CARD }; };
    t.after(() => Object.assign(proto, { showPopover: saved.showPopover, hidePopover: saved.hidePopover, getBoundingClientRect: saved.rect }));
}

// A scroll moves the player, not the room the card needs: the card follows,
// and the player's growth stays as it is. Released and set again on every
// scroll event, it cost two forced layouts each, and near the page's end a
// document 80 px shorter for a moment could pull the scroll position up.
test('scrolling moves the card with the player and leaves the growth alone', (t) => {
    withPopover(t);
    const at = { top: 151 };
    const player = phonePlayer(at);
    const root = document.getElementById('cards');
    act(() => render(h(NextCard, { visible: true, anchor: player }), root));
    const card = root.querySelector('.wt-next-card');
    assert.equal(player.style.minHeight, `${GROWN}px`, 'the player grows for the card');
    assert.ok(player.hasAttribute('data-docked-tall'));
    assert.equal(card.style.top, `${Math.round(at.top + GROWN - CONTROLS - PHONE_CARD.height)}px`);

    const seen = new dom.window.MutationObserver(() => {});
    seen.observe(player, { attributes: true });
    at.top = 51;
    window.dispatchEvent(new dom.window.Event('scroll'));
    assert.deepEqual(seen.takeRecords().map((r) => r.attributeName), [], 'the player is not released and grown again');
    assert.equal(card.style.top, `${Math.round(at.top + GROWN - CONTROLS - PHONE_CARD.height)}px`, 'the card follows');

    act(() => render(h(NextCard, { visible: false, anchor: player }), root));
    assert.equal(player.style.minHeight, '', 'gone with the card');
    assert.ok(!player.hasAttribute('data-docked-tall'));
    act(() => render(null, root));
});

// Scrolled down to the page under it, the card stood over the navbar for the
// whole credits.
test('a player scrolled out of the window takes its card with it, and brings it back', (t) => {
    withPopover(t);
    const at = { top: -400 };
    const player = phonePlayer(at);
    const root = document.getElementById('cards');
    act(() => render(h(NextCard, { visible: true, anchor: player }), root));
    const card = root.querySelector('.wt-next-card');
    assert.equal(card.style.visibility, 'hidden', 'it comes up out of sight');
    for (const [top, want] of [[151, ''], [-40, ''], [-400, 'hidden'], [20, '']]) {
        at.top = top;
        window.dispatchEvent(new dom.window.Event('scroll'));
        assert.equal(card.style.visibility, want, `the player at ${top}`);
    }
    act(() => render(null, root));
});

// The top layer is ordered by arrival. An element that goes fullscreen covers
// the card, so it arrives again; on the way out it would arrive over a dialog
// opened in between.
test('the card is shown again on the way into fullscreen, not on the way out', (t) => {
    withPopover(t);
    const player = phonePlayer({ top: 151 });
    const root = document.getElementById('cards');
    act(() => render(h(NextCard, { visible: true, anchor: player }), root));
    let shown = 0;
    dom.window.HTMLElement.prototype.showPopover = () => { shown += 1; };
    t.after(() => { delete document.fullscreenElement; });
    for (const [el, want] of [[player, 1], [null, 1]]) {
        Object.defineProperty(document, 'fullscreenElement', { value: el, configurable: true });
        document.dispatchEvent(new dom.window.Event('fullscreenchange'));
        assert.equal(shown, want, el ? 'in' : 'out');
    }
    act(() => render(null, root));
});

// The player is moved while the card is up, into the page rendered anew: by
// the sync after a move to the next file in fullscreen, and by an in-place
// toggle. A popover taken out of the document closes and stays closed. Both
// movers say 'async' on the window with the player back in the document.
test('a card the player\'s move has closed is shown again', async (t) => {
    withPopover(t);
    const proto = dom.window.Element.prototype;
    const { matches } = proto;
    const up = new Set();
    let shows = 0;
    dom.window.HTMLElement.prototype.showPopover = function () {
        assert.ok(this.isConnected, 'a browser throws');
        shows++;
        up.add(this);
    };
    dom.window.HTMLElement.prototype.hidePopover = function () { up.delete(this); };
    proto.matches = function (s) { return s === ':popover-open' ? up.has(this) : matches.call(this, s); };
    const saved = globalThis.DOMParser;
    globalThis.DOMParser = dom.window.DOMParser;
    t.after(() => { proto.matches = matches; globalThis.DOMParser = saved; });
    const { syncPage } = await import('./next-item-go.js');
    const { default: loadAsyncView } = await import('../loadAsyncView.js');
    const fresh = '<div id="file"><h2>fresh</h2><div id="log-i1"></div></div>';
    const movers = {
        syncPage: () => syncPage('/res', { fetchImpl: async () => ({ ok: true, text: async () => fresh }) }),
        keepJobs: () => loadAsyncView(document.getElementById('content'), fresh, { keepJobs: true }),
    };
    for (const [name, move] of Object.entries(movers)) {
        const player = phonePlayer({ top: 151 });
        const page = document.createElement('div');
        page.id = 'content';
        page.innerHTML = '<div id="file"><h2>old</h2><div id="log-i1"><div data-async-view="stream"></div></div></div>';
        page.querySelector('[data-async-view]').append(document.querySelector('.wt-player-stage'), document.getElementById('cards'));
        document.body.append(page);
        const root = document.getElementById('cards');
        act(() => render(h(NextCard, { visible: true, anchor: player }), root));
        const card = root.querySelector('.wt-next-card');
        assert.ok(up.has(card), name);
        shows = 0;
        window.dispatchEvent(new CustomEvent('async', { detail: { target: document.body } }));
        assert.equal(shows, 0, `${name}: another part of the page was redrawn, the card is up`);
        up.clear(); // what the browser does with a popover that leaves the document
        await move();
        assert.equal(document.querySelector('h2').textContent, 'fresh', `fixture: ${name} moved it`);
        assert.ok(card.isConnected && up.has(card), `${name}: up again`);
        assert.equal(player.style.minHeight, `${GROWN}px`, name);
        act(() => render(h(NextCard, { visible: false, anchor: player }), root));
        up.clear();
        window.dispatchEvent(new CustomEvent('async', { detail: { target: document.body } }));
        assert.equal(up.size, 0, `${name}: a card that is not up stays so`);
        act(() => render(null, root));
    }
});

// The big Play: gone while a card is over the centre, back with the card's
// going; a desktop's card beside the centre leaves it.
test('the player says when the card is over its big Play, and only while it is', (t) => {
    withPopover(t);
    const player = phonePlayer({ top: 151 });
    const root = document.getElementById('cards');
    assert.ok(!player.hasAttribute('data-docked-over-play'), 'no card: the Play is drawn');
    act(() => render(h(NextCard, { visible: true, anchor: player }), root));
    assert.ok(player.hasAttribute('data-docked-over-play'), 'a phone: the card is over it');
    act(() => render(h(NextCard, { visible: false, anchor: player }), root));
    assert.ok(!player.hasAttribute('data-docked-over-play'), 'the card gone: the Play is back');
    act(() => render(null, root));

    player.getBoundingClientRect = () => ({ top: 145, left: 215, right: 1065, width: 850, height: 478.1, bottom: 623.1 });
    act(() => render(h(NextCard, { visible: true, anchor: player }), root));
    assert.ok(!player.hasAttribute('data-docked-over-play'), 'a desktop: the card is beside it');
    act(() => render(null, root));
});

// The next file comes while the card is up ("Watch now", autoplay), and the
// stage holds its height until the new player is ready (player-stage.js).
// The height to hold is the player's own: the new one comes in at it, and a
// stage held at the growth left an empty strip of 41-80 px under the new
// player that collapsed at player_ready, up to 15 s later -- the jump the
// hold is there to prevent.
test('a switch under the card holds the player\'s own height, not its growth', async (t) => {
    withPopover(t);
    const player = phonePlayer({ top: 151 });
    const stage = document.querySelector('.wt-player-stage');
    Object.defineProperty(stage, 'offsetHeight', { get: () => (player.isConnected ? playerHeight(player) : 0) });
    const root = document.getElementById('cards');
    act(() => render(h(NextCard, { visible: true, anchor: player }), root));
    assert.equal(player.style.minHeight, `${GROWN}px`);

    const next = new dom.window.DOMParser().parseFromString('<div><video class="player"></video></div>', 'text/html');
    let held = null;
    await replacePlayerOnStage(next, {
        stage,
        destroyPlayer: () => { act(() => render(null, root)); stage.replaceChildren(); },
        initPlayer: async () => { held = stage.style.minHeight; },
    });
    window.dispatchEvent(new CustomEvent('player_ready'));
    assert.equal(held, `${NATURAL}px`);
});
