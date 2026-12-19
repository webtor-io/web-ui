import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

// The sale strip (partials/sale_banner.html) as lib/asyncView.js starts it.
// The sign-in pages render it while the viewer is still anonymous and sign in
// in the page (app/auth/processAuth.js dispatches 'auth'): a paying member
// must not keep it until the next answer re-renders it.
test('a sign-in in the page hides the strip drawn before it', async () => {
    const { window } = new JSDOM('<!doctype html><html lang="en"><body><div id="sale-strip">'
        + '<div id="sale-banner" data-dismiss-key="sale-dismissed-1799517600">'
        + '<a href="/donate">Get 40% off your first year — until <time datetime="2027-01-09T18:00:00Z" data-localize-date="datetime">2027-01-09 18:00 UTC</time></a>'
        + '<button type="button" data-promo-dismiss></button>'
        + '<script src="https://webtor.example/assets/sale/banner.js"></script></div></div></body></html>',
    { url: 'https://webtor.example/' });
    const { document } = window;
    Object.defineProperty(document, 'currentScript', { value: document.querySelector('script') });
    globalThis.window = window;
    globalThis.document = document;
    Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: window.localStorage });

    await import('./banner.js');
    const [[host, init]] = window.av;
    init.call(host);
    const banner = document.getElementById('sale-banner');
    assert.notEqual(banner.style.display, 'none', 'shown before the sign-in');

    window.dispatchEvent(new window.CustomEvent('auth'));
    assert.equal(banner.style.display, 'none');
});
