import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { cssRules, findRule, hex, contrast } from '../test/css.mjs';

// The frame of a card that offers something and its plan button
// (docs/uikit.html §29), read from the stylesheet itself.
const STYLE = cssRules(new URL('../../styles/style.css', import.meta.url));
const W = createRequire(import.meta.url)('../../../../tailwind.config.js').theme.extend.colors.w;
const WINDOW = '@container (min-width: 26rem)';
const PAGE = '@container (min-width: 36rem)';
const TOUCH = '@media (pointer: coarse)';

const rule = (sel, at) => {
    const d = findRule(STYLE, sel, at);
    assert.ok(d, `a rule for ${sel}${at ? ' in ' + at.join(' ') : ''}`);
    return d;
};

test('the phone\'s buttons are the default: 44px, their words wrap and stay inside the card', () => {
    const btn = rule('.offer-card .btn');
    assert.equal(btn['min-height'], '2.75rem');
    assert.equal(btn.height, 'auto');
    assert.equal(btn['white-space'], 'normal');
    assert.equal(btn['max-width'], '100%');
    assert.equal(btn['text-wrap'], 'balance');
});

// The icon's column makes the title wrap on a phone. findRule splits at commas.
test('a title that wraps leaves no word alone', () => {
    const title = STYLE.find((r) => r.sel === '.offer-card-in > :is(h2, h3, h4)' && !r.at.length);
    assert.equal(title?.decls['text-wrap'], 'balance');
});

// Phone first: a browser without container queries keeps what is outside them.
test('the card only grows from the phone\'s layout, by its own width', () => {
    assert.equal(rule('.offer-card')['container-type'], 'inline-size');
    const wider = STYLE.filter((r) => r.sel.includes('.offer-card') && r.at.length);
    assert.deepEqual([...new Set(wider.map((r) => r.at.join(' ')))], [WINDOW, PAGE, TOUCH]);
    const framed = STYLE.filter((r) => r.sel === '.offer-card-in' && Object.keys(r.decls).some((p) => /^(border|background|padding)/.test(p)));
    assert.deepEqual(framed.map((r) => r.at), [[WINDOW]], 'the inner frame: from the window\'s width, once');
});

// A phone held sideways is as wide as a window: there the desktop's sizes would
// win. Last of the rules of a button's height, as strong as any of them.
test('on a touch screen every button is 44px high at any width', () => {
    const heights = STYLE.filter((r) => /^\.offer-card\S* \.btn$/.test(r.sel) && r.decls['min-height']);
    const last = heights.at(-1);
    assert.deepEqual([last.sel, last.at, last.decls], ['.offer-card .btn', [TOUCH], { 'min-height': '2.75rem' }]);
    assert.ok(heights.some((r) => r.at[0] === WINDOW && r.decls['min-height'] === '2.25rem'), 'fixture: lower with a mouse');
});

test('on a page the action stands beside the title', () => {
    assert.equal(rule('.offer-card-in > .offer-card-act', [PAGE])['grid-area'], '1 / 3');
});

test('the glint: only with motion allowed, never on a disabled or a busy button', () => {
    const glints = STYLE.filter((r) => /\bbtn-glint\b/.test(`${r.decls.animation} ${r.decls['animation-name']}`));
    assert.ok(glints.length, 'the glint');
    for (const { sel, at } of glints) {
        assert.deepEqual(at, ['@media (prefers-reduced-motion: no-preference)'], sel);
        assert.ok(sel.includes(':not(:disabled)') && sel.includes(':not(.btn-busy)'), sel);
    }
});

// The fill it takes off is !important in .btn-soft-cyan; the border and the
// colour stay that class's.
test('the outlined button: no fill until hover, and nothing else', () => {
    assert.deepEqual(rule('.btn-line:not(:hover)'), { 'background-color': 'transparent !important' });
});

test('the text and the small line read at 4.5:1', () => {
    for (const sel of ['.offer-card-text', '.offer-card-hint']) {
        const c = contrast(hex(rule(sel).color), hex(W.surface));
        assert.ok(c >= 4.5, `${sel}: ${c.toFixed(2)}:1`);
    }
});
