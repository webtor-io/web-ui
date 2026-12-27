import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { seedInitialEntry, dropOwnToken, moveEntry } from './historySeed.js';

function page(html, url = 'https://webtor.io/ru/?x=1#action=stream') {
    const dom = new JSDOM(`<!doctype html><body>${html}</body>`, { url });
    return dom.window;
}

test('the entry the visit started on gets the state Back needs', () => {
    const w = page('<main id="main" data-async-layout="{{ template &quot;main&quot; . }}"></main>');
    assert.equal(w.history.state, null, 'fixture: a server-rendered page has none');
    assert.equal(seedInitialEntry(w, w.document), true);
    const s = w.history.state;
    // Exactly the fields the popstate handler in async.js demands.
    assert.equal(s.context, 'links');
    assert.equal(s.targetSelector, 'main');
    assert.equal(s.url, '/ru/?x=1', 'no hash: it is not part of what the server renders');
    assert.ok(s.layout);
    assert.equal(w.location.href, 'https://webtor.io/ru/?x=1#action=stream', 'the address itself is untouched');
});

test('an entry somebody already described is left alone', () => {
    const w = page('<main data-async-layout="x"></main>');
    w.history.replaceState({ mine: true }, '');
    assert.equal(seedInitialEntry(w, w.document), false);
    assert.deepEqual(w.history.state, { mine: true });
});

test('a page with nothing to restore into is not seeded', () => {
    const w = page('<div id="embed"></div>');
    assert.equal(seedInitialEntry(w, w.document), false);
    assert.equal(w.history.state, null);
});

test('a history that refuses writes does not break the page', () => {
    const w = page('<main data-async-layout="x"></main>');
    const fake = { history: { state: null, replaceState() { throw new Error('SecurityError'); } }, location: w.location };
    assert.equal(seedInitialEntry(fake, w.document), false);
});

test('the own-add token leaves the address, the query and the hash around it stay', () => {
    const w = page('<main data-async-layout="x"></main>', 'https://webtor.io/ru/0123456789abcdef0123456789abcdef01234567?own=tok.en.sig&file=%2Fa.mp4#action=stream');
    w.history.replaceState({ context: 'links', url: '/ru/0123456789abcdef0123456789abcdef01234567?own=tok.en.sig&file=%2Fa.mp4', targetSelector: 'main', layout: 'x' }, '');
    assert.equal(dropOwnToken(w), true);
    assert.equal(w.location.href, 'https://webtor.io/ru/0123456789abcdef0123456789abcdef01234567?file=%2Fa.mp4#action=stream');
    assert.equal(w.history.state.url, '/ru/0123456789abcdef0123456789abcdef01234567?file=%2Fa.mp4', 'Back re-fetches without it too');
    assert.equal(w.history.state.layout, 'x', 'the rest of the entry as it was');
    assert.equal(w.history.length, 1, 'replaced, not pushed');
});

test('an address without the token is left alone', () => {
    const w = page('<main data-async-layout="x"></main>', 'https://webtor.io/ru/0123456789abcdef0123456789abcdef01234567?own2=x#a');
    w.history.replaceState({ mine: true }, '');
    assert.equal(dropOwnToken(w), false);
    assert.equal(w.location.href, 'https://webtor.io/ru/0123456789abcdef0123456789abcdef01234567?own2=x#a');
    assert.deepEqual(w.history.state, { mine: true });
});

test('a moved entry opens the new address on Back and on a reload', () => {
    const w = page('<main data-async-layout="x"></main>', 'https://webtor.io/auth/callback/google?code=once&state=s');
    seedInitialEntry(w, w.document);
    assert.equal(moveEntry('/ru/lib/?sort=name#top', true, w), true);
    assert.equal(w.location.href, 'https://webtor.io/ru/lib/?sort=name#top');
    assert.equal(w.history.state.url, 'https://webtor.io/ru/lib/?sort=name#top', 'Back re-fetches the new address');
    assert.equal(w.history.state.layout, 'x', 'the rest of the entry as it was');
    assert.equal(w.history.length, 1, 'replaced, not pushed');
});

test('an entry nobody described yet stays so, for seedInitialEntry', () => {
    const w = page('<main data-async-layout="x"></main>', 'https://webtor.io/auth/verify?preAuthSessionId=p#code');
    assert.equal(moveEntry('/', false, w), true);
    assert.equal(w.history.state, null);
    assert.equal(seedInitialEntry(w, w.document), true);
    assert.equal(w.history.state.url, '/');
});

test('only a visit goes through the hook on replaceState that counts pages', () => {
    const w = page('<main data-async-layout="x"></main>');
    const seen = [];
    const orig = w.history.replaceState;
    w.history.replaceState = (...args) => { seen.push(args[2]); return orig.apply(w.history, args); };
    moveEntry('/', false, w);
    assert.deepEqual(seen, []);
    assert.equal(w.location.pathname, '/');
    moveEntry('/lib/', true, w);
    assert.deepEqual(seen, ['https://webtor.io/lib/']);
});

test('an address of another site is refused and the entry stays', () => {
    const w = page('<main data-async-layout="x"></main>');
    const before = w.location.href;
    assert.equal(moveEntry('https://example.org/', true, w), false);
    assert.equal(w.location.href, before);
});

// return-url comes from a link anybody can make: /login?return-url=/.//host/x.
test('Back from a moved entry never fetches another site', () => {
    for (const href of ['/.//example.org/x', '/a/..//example.org/x', '/%2e//example.org/x', '/./\\\\example.org/x']) {
        const w = page('<main data-async-layout="x"></main>');
        seedInitialEntry(w, w.document);
        moveEntry(href, true, w);
        assert.equal(new URL(w.history.state.url, w.location.href).origin, 'https://webtor.io', href);
    }
});
