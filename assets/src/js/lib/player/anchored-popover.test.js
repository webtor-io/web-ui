import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { cssRules, findRule } from '../../test/css.mjs';
import { dockCard } from './useAnchoredPopover.js';

// The "next" card (Player.jsx) is docked above the control bar, its bottom
// 76 px over the player's, its right edge 12 px in. The sizes are the
// gallery's (headless Chrome, production build, ru, 2026-12-13): the card
// 272 x 165 px (two lines of "autoplay next"), a phone's top bar 56 px, a
// desktop's 72.
const CARD = { width: 272, height: 165.2 };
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
// card is inside the frame, clear of the controls.
test('a phone: the card inside the player, over neither the page above it nor the controls', () => {
    for (const [w, h] of [[302, 169.9], [342, 192.4], [372, 209.3]]) {
        const box = { top: 151, right: 9 + w, height: h };
        const d = dockCard(box, CARD, 56, w + 18);
        assert.equal(d.tall, true, `${w}: the top bar steps aside`);
        const bottom = box.top + Math.max(box.height, d.minHeight);
        assert.ok(d.minHeight > box.height, `${w}: the player grows`);
        assert.ok(d.top >= box.top + 8, `${w}: the card's top ${d.top} inside the player's ${box.top}`);
        assert.ok(d.top + CARD.height <= bottom - CONTROLS, `${w}: clear of the controls`);
        assert.ok(d.minHeight - box.height < CARD.height, `${w}: by what is missing, not the card's height`);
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

// `tall` is said to the player as data-docked-tall (useDockedPopover), and
// player.css draws no top bar under it.
test('player.css: no top bar under a card that took its place', () => {
    const rules = cssRules(new URL('../../../styles/player.css', import.meta.url));
    assert.equal((findRule(rules, '.wt-player[data-docked-tall] .wt-player-top-overlay') || {}).visibility, 'hidden');
    assert.match(readFileSync(new URL('./useAnchoredPopover.js', import.meta.url), 'utf8'), /setAttribute\('data-docked-tall'/);
});
