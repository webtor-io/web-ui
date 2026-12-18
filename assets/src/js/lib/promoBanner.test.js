import { test } from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { initPromoBanner } from './promoBanner.js';

// The banner as index.html and resource/get.html render it: the impression
// on the banner, its dismiss inside.
function banner() {
    const btn = { addEventListener() {} };
    return {
        dataset: { umamiImpression: 'promo-shown' },
        style: {},
        matches: () => true,
        querySelectorAll: () => [],
        querySelector: () => btn,
    };
}

function withPage(t, dismissedAt) {
    const calls = [];
    const store = dismissedAt === undefined ? {} : { 'promo-dismissed': String(dismissedAt) };
    globalThis.localStorage = { getItem: (k) => store[k] ?? null, setItem: (k, v) => { store[k] = v; } };
    globalThis.window = { umami: { track: (name, props) => calls.push([name, props]) } };
    t.after(() => { delete globalThis.localStorage; delete globalThis.window; });
    return calls;
}

test('a shown banner counts one impression', (t) => {
    const calls = withPage(t);
    const b = banner();
    initPromoBanner(b);
    assert.notEqual(b.style.display, 'none');
    assert.deepEqual(calls, [['promo-shown', {}]]);
});

test('a dismissed banner is hidden and is not an impression', (t) => {
    const calls = withPage(t, Date.now() - 60 * 1000);
    const b = banner();
    initPromoBanner(b);
    assert.equal(b.style.display, 'none');
    assert.deepEqual(calls, []);
});

// A Friends Pass strip (partials/gift/strips.html, app/gift/strip.js) is the
// same banner under its own key, hidden for good once dismissed.
test('a gift strip hides under its own key, for good, and leaves the promo alone', (t) => {
    const html = '<div data-umami-impression="gift-ending-shown"><button data-promo-dismiss></button></div>';
    const dom = new JSDOM(html, { url: 'https://webtor.io/' });
    const calls = [];
    globalThis.localStorage = dom.window.localStorage;
    globalThis.window = { umami: { track: (name) => calls.push(name) } };
    t.after(() => { delete globalThis.localStorage; delete globalThis.window; });

    const strip = dom.window.document.querySelector('div');
    initPromoBanner(strip, 'gift-ending-dismissed', Infinity);
    assert.notEqual(strip.style.display, 'none');
    strip.querySelector('button').click();
    assert.equal(strip.style.display, 'none');
    assert.ok(localStorage.getItem('gift-ending-dismissed'));
    assert.equal(localStorage.getItem('promo-dismissed'), null);

    localStorage.setItem('gift-ending-dismissed', String(Date.now() - 1000 * 24 * 60 * 60 * 1000));
    dom.window.document.body.innerHTML = html;
    const again = dom.window.document.querySelector('div');
    initPromoBanner(again, 'gift-ending-dismissed', Infinity);
    assert.equal(again.style.display, 'none');
    assert.deepEqual(calls, ['gift-ending-shown']);
});
