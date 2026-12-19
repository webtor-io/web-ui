import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { markCopied, wireCopies } from './giftCopied.js';

// The button as partials/profile/gift.html renders it.
const html = '<button type="button" class="btn btn-soft btn-sm gap-1.5" data-gift-copy="https://webtor.example/gift/X" data-copied-text="Скопировано">'
    + '<svg class="w-3.5 h-3.5 shrink-0" data-icon="copy"></svg>'
    + '<svg class="w-3.5 h-3.5 hidden shrink-0" data-icon="check"></svg>'
    + '<span>Копировать</span></button>';

function button() {
    const { document } = new JSDOM(`<!doctype html><body>${html}</body>`).window;
    return document.querySelector('button');
}

test('a copy turns the button cyan with the check and "Copied"', () => {
    const btn = button();
    markCopied(btn);
    assert.equal(btn.textContent, 'Скопировано');
    assert.ok(btn.classList.contains('btn-soft-cyan'));
    assert.ok(!btn.classList.contains('btn-soft'));
    assert.ok(btn.querySelector('[data-icon="copy"]').classList.contains('hidden'), 'the copy icon still shown');
    assert.ok(!btn.querySelector('[data-icon="check"]').classList.contains('hidden'), 'the check not shown');
});

test('a second copy leaves it so', () => {
    const btn = button();
    markCopied(btn);
    markCopied(btn);
    assert.equal(btn.querySelectorAll('svg').length, 2);
    assert.ok(!btn.querySelector('[data-icon="check"]').classList.contains('hidden'));
    assert.equal(btn.textContent, 'Скопировано');
});

// wireCopies: the click on a copy button, the giver block's and the one on
// a giver's own /gift link.
function page(clipboard) {
    const { window } = new JSDOM(`<!doctype html><body><section>${html}</section></body>`);
    Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { clipboard } });
    return window.document.querySelector('section');
}

// The click handler is async: let its awaits settle.
const settle = () => new Promise((r) => setTimeout(r, 0));

test('a click copies the address, marks the button and reports it', async () => {
    const written = [];
    const root = page({ writeText: async (s) => { written.push(s); } });
    let copied = 0;
    wireCopies(root, () => copied++);
    root.querySelector('button').click();
    await settle();
    assert.deepEqual(written, ['https://webtor.example/gift/X']);
    assert.equal(root.querySelector('button').textContent, 'Скопировано');
    assert.equal(copied, 1);
});

test('without a callback a copy still marks the button', async () => {
    const root = page({ writeText: async () => {} });
    wireCopies(root);
    root.querySelector('button').click();
    await settle();
    assert.equal(root.querySelector('button').textContent, 'Скопировано');
});

test('no clipboard, or a refused copy: the button stays as it was', async () => {
    for (const clipboard of [undefined, { writeText: async () => { throw new Error('denied'); } }]) {
        const root = page(clipboard);
        let copied = 0;
        wireCopies(root, () => copied++);
        root.querySelector('button').click();
        await settle();
        assert.equal(root.querySelector('button').textContent, 'Копировать');
        assert.ok(root.querySelector('button').classList.contains('btn-soft'));
        assert.equal(copied, 0);
    }
});
