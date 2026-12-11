// player.css: the big Play button is at most 30% of the player's height. In a
// phone's 187 px player an 80 px one ran onto the seek bar (2026-12-11 audit).
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { cssRules } from '../../test/css.mjs';

const rules = cssRules(new URL('../../../styles/player.css', import.meta.url));

test('every rule that sizes the big Play caps it at 30% of the player\'s height', () => {
    const sized = rules.filter((r) => r.sel === '.wt-player-big-play' && (r.decls.width || r.decls.height));
    assert.ok(sized.length > 0, 'the button is sized somewhere');
    for (const r of sized) {
        for (const p of ['width', 'height']) {
            assert.match(r.decls[p] || '', /^min\(.+, 30cqh\)$/, `${p} under ${r.at.join(' ') || 'the top level'}`);
        }
    }
});

test('cqh is the player\'s: the overlay around the button is the size container', () => {
    const containers = rules.filter((r) => r.sel === '.wt-player-overlay--play' && r.decls['container-type']);
    assert.deepEqual(containers.map((r) => [r.at, r.decls['container-type']]), [[[], 'size']]);
    const jsx = readFileSync(new URL('./Player.jsx', import.meta.url), 'utf8');
    // The button is the overlay's only child (its onDblClick has a "=>").
    assert.match(jsx, /<div class="wt-player-overlay wt-player-overlay--play"[^\n]*\n\s*<button type="button" class="wt-player-big-play"/);
});
