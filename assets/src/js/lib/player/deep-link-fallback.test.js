import { test, after } from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

// A passthrough that failed after the player moved on to the next file
// quietly (lib/player/passthrough.js fallbackToOldRoute) restarts it through
// this page's deep link, with why in the hash: the start carries the
// fallback's fields and no declaration for the file -- even in a browser
// whose storage keeps no memory of the failure.
const dom = new JSDOM(`<!doctype html><body><div id="host"><script id="s"></script></div>
    <form class="stream-video" action="/stream-video" method="post">
        <input type="hidden" name="resource-id" value="r"><input type="hidden" name="item-id" value="ep2">
    </form>
    <div id="library-button"><form action="/lib/add"><input type="hidden" name="resource_id" value="r"><button type="submit">Add</button></form></div>
    <a href="#" data-save-at-sign-in="other">Add</a></body>`, { url: 'https://webtor.io/r?file=ep2.mkv#action=stream&decode-fallback=no_frames&decode-class=hevc10-2160' });
const w = dom.window;
for (const k of ['window', 'document', 'navigator', 'HTMLElement', 'HTMLFormElement', 'Event', 'CustomEvent', 'FormData', 'Node', 'MutationObserver', 'URLSearchParams']) {
    Object.defineProperty(globalThis, k, { value: k === 'window' ? w : w[k], configurable: true, writable: true });
}
const nodeSetTimeout = globalThis.setTimeout;
const timers = new Set();
globalThis.setTimeout = (fn, ms, ...a) => { const t = nodeSetTimeout(fn, ms, ...a); timers.add(t); return t; };
Object.defineProperty(w.document, 'currentScript', { value: w.document.getElementById('s'), configurable: true });
after(() => {
    for (const t of timers) clearTimeout(t);
    w.close();
});

const { OPTIN_KEY, startProbe, installSubmitHook } = await import('./decode-declaration.js');

test('a deep link with a fallback\'s reason restarts the file with why and without a declaration', async () => {
    w.localStorage.setItem(OPTIN_KEY, 'on');
    // A probe that answers at once, with every token: without the note the
    // start would declare them all.
    startProbe(w, { load: async () => ({ declarationSupport: () => ({ path: 'mse', hevc: ['hevc8', 'hevc10', 'hevc8-2160', 'hevc10-2160'], pq: Promise.resolve(true) }), envFromWindow: () => ({}) }) });
    installSubmitHook(w.document, w);
    const sent = [];
    const form = w.document.querySelector('form');
    // The person left for the sign-in from this page's "Add to library".
    w.localStorage.setItem('save-at-sign-in', JSON.stringify({ id: 'r', at: Date.now() }));
    const saved = [];
    w.document.querySelector('#library-button form').addEventListener('submit', (e) => { e.preventDefault(); saved.push(e.target.elements.resource_id.value); });
    form.addEventListener('submit', (e) => {
        e.preventDefault();
        sent.push(Object.fromEntries(new w.FormData(form)));
    });
    await import('../../app/resource/get.js');
    const [, init] = w.av[0];
    await init.call(w.document.getElementById('host'));
    assert.equal(sent.length, 1);
    assert.equal(sent[0]['decode-fallback'], 'no_frames');
    assert.equal(sent[0]['decode-class'], 'hevc10-2160');
    assert.equal(sent[0].decode, undefined);
    // The page's own wiring of lib/saveAtSignIn.js, both ways.
    assert.deepEqual([saved, w.localStorage.getItem('save-at-sign-in')], [['r'], null]);
    w.document.querySelector('[data-save-at-sign-in]').click();
    assert.equal(JSON.parse(w.localStorage.getItem('save-at-sign-in')).id, 'other');
});

// The way back from the sign-in the grace popup sent a guest to
// (film-try.js): full speed is asked for first, and the start waits for the
// answer, whatever it is -- its token is what has the speed.
test('back from the sign-in: the file starts once the try is answered, refused or not', async () => {
    const [, init] = w.av[0];
    const form = w.document.querySelector('form.stream-video');
    let sent = 0;
    form.addEventListener('submit', () => sent++);
    for (const status of [204, 500]) {
        w.location.hash = 'action=stream';
        w.localStorage.setItem('wt-stream-restart', JSON.stringify({ resourceID: 'r', path: 'ep2.mkv', at: 1200, play: true, grace: '', until: Date.now() + 60000, film: 'ep2' }));
        let answer;
        const posts = [];
        w.fetch = (url) => { posts.push(url); return new Promise((r) => { answer = r; }); };
        sent = 0;
        const running = init.call(w.document.getElementById('host'));
        for (let i = 0; i < 200 && !posts.length; i++) await new Promise((r) => nodeSetTimeout(r, 5));
        await new Promise((r) => nodeSetTimeout(r, 20));
        assert.deepEqual([posts, sent], [['/stream-video/film'], 0], `${status}: asked, not started yet`);
        answer(new Response(null, { status }));
        await running;
        assert.equal(sent, 1, `${status}: started`);
        assert.equal(JSON.parse(w.localStorage.getItem('wt-stream-restart')).at, 1200, 'the place waits for the player');
    }
});
