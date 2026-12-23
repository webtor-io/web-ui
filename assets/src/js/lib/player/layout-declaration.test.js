import { test, after } from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

// The layout sets up the HEVC passthrough declaration before Turnstile and
// the async navigation (app/layout.js). In a browser whose localStorage
// throws on access (blocked site data, some private modes) the declaration
// must not take the other two down: without Turnstile an anonymous start is
// refused by the server, without the async binding nothing navigates.
const dom = new JSDOM(`<!doctype html><body>
    <div id="progress" class="hidden"></div>
    <div id="turnstile-action" data-sitekey="k" data-label="checking"></div>
    <div id="guest-library-merged"></div>
    <main data-async-layout="L" data-async-update-guestmerged="G">
        <div id="log-1" data-async-layout="L"></div>
        <form class="stream-video" action="/stream-video" method="post" data-async-target="#log-1" data-async-push-state="false">
            <input type="hidden" name="resource-id" value="r"><input type="hidden" name="item-id" value="i">
            <button type="submit">Watch</button>
        </form>
        <a id="nav" href="/about" data-async-target="main">about</a>
    </main>
</body>`, { url: 'https://webtor.io/?passthrough=on', pretendToBeVisual: true });
const w = dom.window;
Object.defineProperty(w, 'localStorage', { get() { throw new w.DOMException('denied', 'SecurityError'); }, configurable: true });
for (const k of ['window', 'document', 'navigator', 'HTMLElement', 'HTMLFormElement', 'Event', 'CustomEvent', 'FormData', 'DOMParser', 'Node', 'MutationObserver']) {
    Object.defineProperty(globalThis, k, { value: k === 'window' ? w : w[k], configurable: true, writable: true });
}
// Every timer the page starts is recorded and cleared at the end (Turnstile
// polls for its script for 15 s, a busy start button waits minutes for its
// job): the test process must be able to exit.
const nodeSetTimeout = globalThis.setTimeout;
const nodeSetInterval = globalThis.setInterval;
const timers = new Set();
globalThis.setTimeout = (fn, ms, ...a) => { const t = nodeSetTimeout(fn, ms, ...a); timers.add(t); return t; };
globalThis.setInterval = (fn, ms, ...a) => { const t = nodeSetInterval(fn, ms, ...a); timers.add(t); return t; };
const fetched = [];
let answer = '';
w.fetch = globalThis.fetch = async (url, opts) => { fetched.push({ url: String(url), opts }); return { ok: true, status: 200, url: 'https://webtor.io/x', text: async () => answer }; };

await import('../../app/layout.js');
after(() => {
    for (const t of timers) { clearTimeout(t); clearInterval(t); }
    w.close();
});

test('with a throwing localStorage the layout still binds the async navigation and Turnstile', async () => {
    const form = w.document.querySelector('form.stream-video');
    assert.equal(form._asyncBound, true, 'bindAsync ran: the start form is async');
    assert.equal(w.document.getElementById('nav')._asyncBound, true);
    // Turnstile's capture listener is in place: an anonymous start is held
    // for a token -- with no script here yet, its step is on screen and the
    // request waits for the script (it fails closed only SCRIPT_WAIT_MS after
    // the page loaded).
    form.requestSubmit();
    await new Promise((r) => setTimeout(r, 50));
    assert.ok(w.document.querySelector('#log-1 [data-turnstile-step]'), 'the submit went through Turnstile');
    assert.equal(fetched.filter((f) => f.url.includes('stream-video')).length, 0, 'held for the token');
    // And the declaration took part (the switch held for the page).
    assert.equal(w.__wtDecode.optin, 'on');
});

// The layout also closes an open <details data-demo-menu> on a click
// outside it (lib/demoMenu.js), on every page: the home page's demo menu and
// the rename/delete menus of /lib/collections, which no view script wires.
test('the layout closes an open menu on a click outside it', () => {
    const d = w.document.createElement('details');
    d.setAttribute('data-demo-menu', '');
    d.innerHTML = '<summary>Rename or delete</summary>';
    d.open = true;
    w.document.body.append(d);
    w.document.body.dispatchEvent(new w.MouseEvent('click', { bubbles: true }));
    assert.equal(d.open, false);
    d.remove();
});

// An ordinary sign-in ends in a click on a link to main (app/auth/
// processAuth.js), and the answer to it is the one that moved the guest
// library into the account. The strip saying so lives outside main, so the
// layout swaps it in from that answer, its script counts it once, and the next
// navigation takes it away.
test('the strip of a merged guest library comes with the answer that merged it and goes with the next', async () => {
    const slot = w.document.getElementById('guest-library-merged');
    const main = w.document.querySelector('main');
    const strip = (n) => `<div role="status" data-umami-impression="guest-library-merged" data-umami-impression-n="${n}"><p>Done: ${n}</p><script src="/assets/guest_library.js?1"></script></div>`;
    const go = async (guestmerged) => {
        answer = `<template data-async-fragment="main"><a href="/lib/" data-async-target="main">next</a></template><template data-async-fragment="guestmerged">${guestmerged}</template>`;
        main.querySelector('a').click();
        await new Promise((r) => setTimeout(r, 20));
        assert.equal(fetched.at(-1).opts.headers['X-Update-guestmerged'], 'G', 'main asks for the strip');
    };
    const calls = [];
    w.umami = { track: (name, props) => calls.push([name, props]) };

    await go(strip(3));
    assert.equal(slot.textContent, 'Done: 3');
    // jsdom loads no scripts: this is the swapped-in one running.
    Object.defineProperty(w.document, 'currentScript', { value: slot.querySelector('script'), configurable: true });
    await import('../../app/guest_library.js');
    assert.deepEqual(calls, [['guest-library-merged', { n: '3' }]]);

    await go('');
    assert.equal(slot.innerHTML, '');
    // The script is on the page by now (the guest's banner on /lib loads the
    // same one): the next strip is counted all the same, once.
    await go(strip(2));
    assert.deepEqual(calls.slice(1), [['guest-library-merged', { n: '2' }]]);
});
