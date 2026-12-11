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

function page(headerHTML = '<h1 id="auth-title">Verifying</h1><p id="auth-subtitle">Please wait</p>') {
    const dom = new JSDOM(`<main>
        ${headerHTML}
        <div id="magic-link-confirm" class="hidden" data-title="Confirm sign-in" data-subtitle="Read the note">
            <p>other device</p><button type="button">Continue</button>
        </div>
    </main>`);
    return dom.window.document.querySelector('main');
}

const header = (el) => [el.querySelector('#auth-title').textContent, el.querySelector('#auth-subtitle').textContent];
const VERIFYING = ['Verifying', 'Please wait'];
const WAITING = ['Confirm sign-in', 'Read the note'];

test('a link requested here is consumed on load', async () => {
    const el = page();
    let consumed = 0;
    await verifyMagicLink(el, async () => true, () => { consumed++; });
    assert.equal(consumed, 1);
    assert.ok(el.querySelector('#magic-link-confirm').classList.contains('hidden'));
    assert.deepEqual(header(el), VERIFYING);
});

test('a link requested elsewhere waits for the click', async () => {
    const el = page();
    let consumed = 0;
    await verifyMagicLink(el, async () => false, () => { consumed++; });
    assert.equal(consumed, 0, 'consumed without a click');
    const box = el.querySelector('#magic-link-confirm');
    assert.ok(!box.classList.contains('hidden'), 'the explanation and button are not shown');
    // Nothing is being verified yet, so the header must not say so.
    assert.deepEqual(header(el), WAITING);
    box.querySelector('button').click();
    assert.equal(consumed, 1);
    assert.equal(el.querySelector('#magic-link-confirm'), null, 'the button stays after the click');
    // The click starts verifying: "Verifying, please wait" is true again.
    assert.deepEqual(header(el), VERIFYING);
});

test('a check that throws (storage blocked) waits for the click too', async () => {
    const el = page();
    let consumed = 0;
    await verifyMagicLink(el, async () => { throw new Error('SecurityError'); }, () => { consumed++; });
    assert.equal(consumed, 0);
    assert.deepEqual(header(el), WAITING);
    el.querySelector('#magic-link-confirm button').click();
    assert.equal(consumed, 1);
});

// An older template (rolling deploy) has no header ids, or only one of them:
// the header stays as it is, but the button must still be shown and work.
test('without both header elements the click still signs in', async () => {
    for (const headerHTML of ['', '<h1 id="auth-title">Verifying</h1>']) {
        const el = page(headerHTML);
        let consumed = 0;
        await verifyMagicLink(el, async () => false, () => { consumed++; });
        const box = el.querySelector('#magic-link-confirm');
        assert.ok(!box.classList.contains('hidden'), `box hidden with header ${JSON.stringify(headerHTML)}`);
        assert.equal(el.querySelector('#auth-title')?.textContent ?? null, headerHTML ? 'Verifying' : null);
        box.querySelector('button').click();
        assert.equal(consumed, 1);
        assert.equal(el.querySelector('#magic-link-confirm'), null);
    }
});
