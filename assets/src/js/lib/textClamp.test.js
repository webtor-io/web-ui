// lib/textClamp.js: where the clamped plot ends before its inline "…", and
// the toggle's tap target.
import test from 'node:test';
import assert from 'node:assert/strict';
import { trimTextCut, CUT_BACKOFF, CLAMP_TOGGLE_CLASS, CLAMP_LINE_HEIGHT } from './textClamp.js';

test('a cut inside a word goes back to the space before it', () => {
    const text = 'The two developers meet again';
    assert.equal(trimTextCut(text, 11), 'The two', 'not "The two dev"');
    assert.equal(trimTextCut('В мире. В мире', 11), 'В мире. В', 'the same on Cyrillic: not "В м"');
});

test('a cut between words is kept; trailing spaces and punctuation go', () => {
    assert.equal(trimTextCut('One, two three', 4), 'One');
    assert.equal(trimTextCut('One, two three', 8), 'One, two');
});

// Punctuation is not a letter: a cut before it is at the end of a word.
test('a cut before punctuation keeps the word before it', () => {
    assert.equal(trimTextCut('The end. Next one', 7), 'The end', 'not "The"');
    assert.equal(trimTextCut('Он сказал: «привет» и ушёл', 18), 'Он сказал: «привет', 'not "Он сказал"');
    assert.equal(trimTextCut('Он сказал: «привет» и ушёл', 15), 'Он сказал', 'inside the quoted word it still goes back');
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

// The smallest toggle: text-xs (12 px) leading-relaxed, a 19.5 px line, and
// "↑", the narrower glyph, 9.8 px wide in bold Inter (measured in Chrome).
// The equal negative margin keeps the line as findTextCut measured it --
// without it the toggle could wrap to a fourth, clipped line and the plot
// would have no way to open. Nothing pads the bottom: the clamped <p> is
// overflow-hidden and cuts it (py-0.5 left 21.5 px to tap at text-xs).
test('the toggle: at least 24x24 at text-xs, and it takes no room', () => {
    const cls = CLAMP_TOGGLE_CLASS.split(' ');
    const px = (re) => { const c = cls.find((c) => re.test(c)); return c ? 4 * Number(c.match(re)[1]) : 0; };
    const x = px(/^px-([\d.]+)$/), top = px(/^pt-([\d.]+)$/);
    assert.ok(9.8 + 2 * x >= 24, `width ${9.8 + 2 * x}`);
    assert.ok(12 * CLAMP_LINE_HEIGHT + top >= 24, `height ${12 * CLAMP_LINE_HEIGHT + top}`);
    assert.equal(px(/^-mx-([\d.]+)$/), x, 'the width takes no room');
    assert.equal(px(/^-mt-([\d.]+)$/), top, 'the height takes no room');
    assert.deepEqual(cls.filter((c) => /^-?(p|py|pb|my|mb)-/.test(c)), [], 'nothing below the line');
});
