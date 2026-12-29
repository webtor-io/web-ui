import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { eventDefaults } from '../lib/trackContext.js';

// The navbar (partials/nav.html) as lib/asyncView.js starts it. A sign-in in
// the page (app/auth/processAuth.js dispatches 'auth') is identified by what
// the navbar drawn after it says, not by the guest's one still there.
test('a sign-in in the page is identified with the new navbar\'s viewer', async () => {
    const { window } = new JSDOM('<!doctype html><html lang="en"><body><nav>'
        + '<script src="https://webtor.example/assets/nav.js"></script></nav></body></html>',
    { url: 'https://webtor.example/login' });
    const { document } = window;
    Object.defineProperty(document, 'currentScript', { value: document.querySelector('script') });
    globalThis.window = window;
    globalThis.document = document;
    Object.assign(window, { _tier: 'free', _userId: null, _viewer: 'guest', _sessionID: 's' });
    const sent = [];
    window.umami = {
        track() {},
        identify(id) {
            const { viewer, is_authed, tier } = eventDefaults();
            sent.push([id, viewer, is_authed, tier]);
        },
    };

    await import('./nav.js');
    const [[nav, init]] = window.av;
    let swapped;
    nav.reload = () => new Promise((resolve) => {
        swapped = () => {
            Object.assign(window, { _tier: 'silver', _userId: 'u', _viewer: 'paid' });
            resolve();
        };
    });
    await init.call(nav);

    window.dispatchEvent(new window.CustomEvent('auth'));
    swapped();
    await new Promise((resolve) => setTimeout(resolve));
    assert.deepEqual(sent, [['s', 'paid', 1, 'silver']]);
});
