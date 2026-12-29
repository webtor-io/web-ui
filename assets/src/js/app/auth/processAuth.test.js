// A sign-in page's address holds a code that works once: after a sign-in the
// page must not stay in the history, or Back sends the code again and a
// signed-in viewer reads that the sign-in failed. The real async navigation
// and Umami; the SuperTokens client is a stub, as Node cannot load it.
import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';
import { JSDOM } from 'jsdom';

const settle = async () => { for (let i = 0; i < 40; i++) await new Promise((r) => setTimeout(r, 2)); };
globalThis.requestAnimationFrame = (cb) => setTimeout(cb, 0);
globalThis.cancelAnimationFrame = (id) => clearTimeout(id);
globalThis.__SUPPORTED_LOCALES__ = ['en', 'ru']; // webpack's DefinePlugin, for lib/i18n.js

const ORIGIN = 'https://example.org';
const CALLBACK = '/auth/callback/google?code=once&state=s';
// partials/auth/form.html, what processAuth uses of it.
const form = (returnURL) => `<form class="progress-alert hidden closeable"><div class="log-target"></div>
    <div class="alert-close-wrapper hidden">${returnURL
        ? `<a data-async-target="main" id="return-url" class="close closeable-close" href="${returnURL}">Next</a>`
        : '<a data-async-target="main" id="library" class="close closeable-close" href="/lib/">Library</a>'}</div></form>`;

const codes = []; // sign-ins sent
let answer = async () => ({ status: 'OK' });
globalThis.sendCode = () => { codes.push(at()); return answer(); };
const STUB = 'data:text/javascript,export const handleCallback = () => globalThis.sendCode(), logout = handleCallback';
register('data:text/javascript,' + encodeURIComponent(`export const resolve = (s, c, next) =>
    s.endsWith('/lib/supertokens') ? { url: '${STUB}', shortCircuit: true } : next(s, c);`));

const dom = new JSDOM(`<!doctype html><html lang="en"><body><main id="main" data-async-layout="main">${form('/lib/?sort=name')}</main></body></html>`,
    { url: ORIGIN + CALLBACK });
const w = dom.window;
Object.defineProperty(w, 'crypto', { value: globalThis.crypto });
for (const k of ['window', 'document', 'history', 'location', 'DOMParser', 'HTMLElement', 'Event', 'CustomEvent', 'MouseEvent', 'FormData', 'MutationObserver']) {
    globalThis[k] = k === 'window' ? w : w[k];
}

const pages = []; // pages counted by Umami, 300 ms after the address changed
const counted = async (page) => {
    await new Promise((r) => setTimeout(r, 400));
    return pages.filter((p) => p === page).length;
};
globalThis.fetch = async (url, o) => {
    const { type, payload } = JSON.parse(o.body);
    if (type === 'event' && !payload.name) pages.push(payload.url);
    return new Response('{"cache":"t"}');
};
(await import('../../lib/umami.js')).init(w, { website_id: 'w', host_url: 'https://umami.example.org' });

const { processAuth } = await import('./processAuth.js');
const signOut = () => processAuth(w.document.querySelector('main'), 'logout', 'auth.progress.loggingOut', 'logout');
const signIn = () => processAuth(w.document.querySelector('main'), 'callback', 'auth.progress.checkingAuthCode', 'handleCallback');
const asked = []; // main asked for
(await import('../../lib/async.js')).bindAsync({
    async fetch(_f, url) {
        asked.push(url);
        const res = new Response('<template data-async-fragment="main"><section></section></template>');
        // As the server: the sign-in page's fragment runs the sign-in.
        if (url.startsWith('/auth/callback/')) setTimeout(signIn);
        return Object.defineProperty(res, 'url', { value: new URL(url, w.location.href).href });
    },
    update() {},
    fallback: { selector: 'main', layout: 'main' },
});
const at = () => w.location.pathname + w.location.search;
const go = async (href) => {
    const a = w.document.createElement('a');
    a.setAttribute('href', href);
    a.setAttribute('data-async-target', 'main');
    w.document.querySelector('main').append(a);
    w.dispatchEvent(new w.CustomEvent('async', { detail: { target: w.document.querySelector('main') } }));
    a.click();
    await settle();
};
// The sign-in page as the browser opens it at address.
const open = (returnURL, address = CALLBACK) => {
    w.document.querySelector('main').innerHTML = form(returnURL);
    w.history.replaceState({ ...w.history.state, url: address }, '', address);
    codes.length = 0;
};
const back = async () => { w.history.back(); await settle(); };

test('the page the viewer goes on to takes the place of the sign-in page', async () => {
    const heard = [];
    w.addEventListener('auth', () => heard.push(at()), { once: true });
    await signIn();
    await settle();
    assert.deepEqual(codes, [CALLBACK]);
    assert.deepEqual(heard, [CALLBACK], 'the navbar asks for itself at the old address');
    assert.equal(at(), '/lib/?sort=name');
    assert.equal(w.history.length, 1, 'no entry for the sign-in page');
    assert.deepEqual(asked, ['/lib/?sort=name'], 'asked for once');
    assert.equal(await counted('/lib/?sort=name'), 1, 'counted once');

    await go('/discover');
    await back();
    assert.equal(at(), '/lib/?sort=name');
    assert.equal(asked.at(-1), ORIGIN + '/lib/?sort=name');
    assert.equal(codes.length, 1, 'the code is not sent again');
});

test('with nowhere to go on to, Back opens the home page', async () => {
    open('');
    await signIn();
    await settle();
    assert.equal(codes.length, 1);
    assert.ok(w.document.getElementById('library'), 'the page stays, with its links');
    assert.equal(at(), '/', 'a reload does not send the code again');
    assert.equal(await counted('/'), 0, 'nobody saw the home page');

    await go('/lib/');
    await back();
    assert.equal(at(), '/');
    assert.equal(asked.at(-1), ORIGIN + '/');
    assert.equal(codes.length, 1);
});

test('home is the home page of the viewer\'s language', async () => {
    open('');
    w.document.documentElement.lang = 'ru';
    await signIn();
    w.document.documentElement.lang = 'en';
    assert.equal(at(), '/ru/');
});

test('a viewer who left before the answer keeps the address of the page they are on', async () => {
    for (const returnURL of ['/lib/', '']) {
        open(returnURL);
        let done;
        answer = () => new Promise((r) => { done = r; });
        const signingIn = signIn();
        await settle();
        await go('/discover');
        done({ status: 'OK' });
        await signingIn;
        await settle();
        answer = async () => ({ status: 'OK' });
        assert.equal(codes.length, 1);
        assert.equal(at(), '/discover');
        assert.equal(w.history.state.url, '/discover');
    }
});

test('a refused sign-in and a sign-out keep their address', async () => {
    open('/lib/');
    answer = async () => ({ status: 'NO_EMAIL_GIVEN_BY_PROVIDER' });
    await signIn();
    assert.equal(at(), CALLBACK);
    answer = async () => { throw new Error('refused'); };
    await signIn();
    assert.equal(at(), CALLBACK);
    answer = async () => ({ status: 'OK' });
    open('', '/logout');
    await signOut();
    assert.equal(at(), '/logout');
});
