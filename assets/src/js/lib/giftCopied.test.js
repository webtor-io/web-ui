import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { markCopied } from './giftCopied.js';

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
