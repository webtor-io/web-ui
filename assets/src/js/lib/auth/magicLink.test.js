import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { linkRequestedHere, verifyMagicLink } from './magicLink.js';

test('a link is "requested here" only when its id matches the stored attempt', () => {
    assert.equal(linkRequestedHere({preAuthSessionId: 'abc'}, 'abc'), true);
    // Another browser or device, or a link someone else requested.
    assert.equal(linkRequestedHere({preAuthSessionId: 'abc'}, 'xyz'), false);
    // Nothing stored: sign-in was never started in this browser.
    assert.equal(linkRequestedHere(undefined, 'abc'), false);
    // getPreAuthSessionIdFromURL answers '' for a link without the id, and a
    // malformed stored attempt has none either: no id is never a match.
    assert.equal(linkRequestedHere({}, ''), false);
    assert.equal(linkRequestedHere({}, undefined), false);
});

function page() {
    const dom = new JSDOM(`<main>
        <div id="magic-link-confirm" class="hidden"><p>other device</p><button type="button">Continue</button></div>
    </main>`);
    return dom.window.document.querySelector('main');
}

test('a link requested here is consumed on load', async () => {
    const el = page();
    let consumed = 0;
    await verifyMagicLink(el, async () => true, () => { consumed++; });
    assert.equal(consumed, 1);
    assert.ok(el.querySelector('#magic-link-confirm').classList.contains('hidden'));
});

test('a link requested elsewhere waits for the click', async () => {
    const el = page();
    let consumed = 0;
    await verifyMagicLink(el, async () => false, () => { consumed++; });
    assert.equal(consumed, 0, 'consumed without a click');
    const box = el.querySelector('#magic-link-confirm');
    assert.ok(!box.classList.contains('hidden'), 'the explanation and button are not shown');
    box.querySelector('button').click();
    assert.equal(consumed, 1);
    assert.equal(el.querySelector('#magic-link-confirm'), null, 'the button stays after the click');
});

test('a check that throws (storage blocked) waits for the click too', async () => {
    const el = page();
    let consumed = 0;
    await verifyMagicLink(el, async () => { throw new Error('SecurityError'); }, () => { consumed++; });
    assert.equal(consumed, 0);
    el.querySelector('#magic-link-confirm button').click();
    assert.equal(consumed, 1);
});
