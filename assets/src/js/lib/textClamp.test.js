// lib/textClamp.js: where the clamped plot ends before its inline "…", and
// the toggle's tap target.
import test from 'node:test';
import assert from 'node:assert/strict';
import { trimTextCut, CUT_BACKOFF, CLAMP_TOGGLE_CLASS } from './textClamp.js';

test('a cut inside a word goes back to the space before it', () => {
    const text = 'The two developers meet again';
    assert.equal(trimTextCut(text, 11), 'The two', 'not "The two dev"');
    assert.equal(trimTextCut('В мире. В мире', 11), 'В мире. В', 'the same on Cyrillic: not "В м"');
});

test('a cut between words is kept; trailing spaces and punctuation go', () => {
    assert.equal(trimTextCut('One, two three', 4), 'One');
    assert.equal(trimTextCut('One, two three', 8), 'One, two');
});

test('a word longer than the back-off is cut where it is', () => {
    const long = 'x'.repeat(CUT_BACKOFF + 5);
    assert.equal(trimTextCut(`see ${long} here`, 4 + CUT_BACKOFF + 1), `see ${'x'.repeat(CUT_BACKOFF + 1)}`);
    assert.equal(trimTextCut('a'.repeat(40), 30), 'a'.repeat(30), 'no space at all');
});

test('Han text: every character is a word, the cut stays', () => {
    const text = 'Nolan 讲述了一个关于时间的故事';
    assert.equal(trimTextCut(text, 9), 'Nolan 讲述了');
});

// The glyph alone was ~14 px wide. px-1.5 / py-0.5 grow it to 26x26.75 at
// text-sm leading-relaxed (14 px, 22.75 px line); the equal negative margin
// keeps the line as findTextCut measured it -- without it the toggle could
// wrap to a fourth, clipped line and the plot would have no way to open.
test('the toggle: a 24x24 tap target that takes no room', () => {
    const cls = ` ${CLAMP_TOGGLE_CLASS} `;
    for (const [pad, margin] of [['px-1.5', '-mx-1.5'], ['py-0.5', '-my-0.5']]) {
        assert.ok(cls.includes(` ${pad} `), `${pad}: the tap target grows`);
        assert.ok(cls.includes(` ${margin} `), `${margin}: the layout does not`);
    }
});
