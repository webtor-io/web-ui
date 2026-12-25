import test from 'node:test';
import assert from 'node:assert/strict';
import {computeFirstTouch, eventDefaults, firstTouch, sessionData} from './trackContext.js';

const now = new Date('2026-09-24T10:00:00Z');
const ft = (href, referrer) => computeFirstTouch(href, referrer, now);

test('the source is utm_source, else the referring host, else direct', () => {
    assert.deepEqual(ft('https://webtor.io/?utm_source=chrome-ext&utm_medium=popup', 'https://www.google.com/'),
        {ft_source: 'chrome-ext', ft_medium: 'popup', ft_path: '/', ft_day: '2026-09-24'});
    assert.equal(ft('https://webtor.io/torrent-player', 'https://www.google.com/').ft_source, 'google.com');
    assert.equal(ft('https://webtor.io/ru/', 'https://yandex.ru/search/?text=x').ft_source, 'yandex.ru');
    assert.equal(ft('https://webtor.io/', 'https://chatgpt.com/').ft_source, 'chatgpt.com');
    assert.equal(ft('https://webtor.io/', '').ft_source, 'direct');
    assert.equal(ft('https://webtor.io/', 'not a url').ft_source, 'direct');
});

// A Cloudflare challenge reloads the page it stood in front of, so the page
// becomes its own referrer: that is "self", not a channel.
test('webtor.io as the referrer is self', () => {
    for (const ref of ['https://webtor.io/abc', 'https://blog.webtor.io/', 'https://WEBTOR.IO./']) {
        assert.equal(ft('https://webtor.io/', ref).ft_source, 'self', ref);
    }
    assert.equal(ft('https://webtor.io/', 'https://webtor.io.evil.example/').ft_source, 'webtor.io.evil.example');
});

test('the landing path hides info hashes and every value is bounded', () => {
    assert.equal(ft('https://webtor.io/ru/13579bdf02468ace13579bdf02468ace13579bdf?file=a', '').ft_path, '/ru/:hash');
    const long = ft('https://webtor.io/?utm_source=' + 'x'.repeat(200), '');
    assert.equal(long.ft_source.length, 64);
    assert.equal(ft('::', ''), null);
});

// A gift link's code is the gift: the landing path keeps /gift, not the code.
test('the landing path hides gift codes', () => {
    assert.equal(ft('https://webtor.io/gift/ABCDEFGHIJKLMNOPQRSTUVWXYZ?x=1', '').ft_path, '/gift');
    assert.equal(ft('https://webtor.io/ru/gift/abcdefghijklmnopqrstuvwxyz', '').ft_path, '/ru/gift');
    assert.equal(ft('https://webtor.io/profile/gift/link', '').ft_path, '/profile/gift/link');
});

// tier_source rides along only when the page says where the tier comes from
// (nav.html: "pass" while a friend's gift gives it).
test('eventDefaults carries tier_source only when the page sets one', (t) => {
    t.after(() => { delete globalThis.window; delete globalThis.document; });
    globalThis.document = {documentElement: {lang: 'ru'}};
    globalThis.window = {_tier: 'silver', _tierSource: 'pass'};
    assert.equal(eventDefaults().tier_source, 'pass');
    for (const source of [undefined, '']) {
        globalThis.window = {_tier: 'silver', _tierSource: source};
        assert.equal(Object.hasOwn(eventDefaults(), 'tier_source'), false, String(source));
    }
});

// viewer is the page's word (nav.html), read at every event: the navbar
// swapped in after a sign-in changes it without a reload. A page that says
// nothing sends no viewer: undefined does not survive JSON.stringify.
test('eventDefaults carries the viewer the page says, as it is now', (t) => {
    t.after(() => { delete globalThis.window; delete globalThis.document; });
    globalThis.document = {documentElement: {lang: 'en'}};
    globalThis.window = {_viewer: 'guest'};
    assert.equal(eventDefaults().viewer, 'guest');
    window._viewer = 'trial';
    assert.equal(eventDefaults().viewer, 'trial');
    globalThis.window = {};
    assert.equal('viewer' in JSON.parse(JSON.stringify(eventDefaults())), false);
});

function fakeWindow(href, referrer, store = new Map()) {
    return {
        location: {href},
        document: {referrer},
        localStorage: {
            getItem: k => (store.has(k) ? store.get(k) : null),
            setItem: (k, v) => store.set(k, String(v)),
        },
        store,
    };
}

// The first touch is recorded once: a later visit from elsewhere does not
// overwrite where the browser first came from.
test('the first touch is kept across visits', () => {
    const first = fakeWindow('https://webtor.io/torrent-player', 'https://www.google.com/');
    assert.equal(firstTouch(first, now).ft_source, 'google.com');
    const later = fakeWindow('https://webtor.io/?utm_source=newsletter', '', first.store);
    assert.equal(firstTouch(later, new Date('2026-10-01T00:00:00Z')).ft_source, 'google.com');
    assert.equal(firstTouch(later).ft_day, '2026-09-24');
});

test('broken or missing storage never breaks the page', () => {
    const w = fakeWindow('https://webtor.io/', '');
    w.localStorage.getItem = () => { throw new Error('blocked'); };
    assert.deepEqual(firstTouch(w, now), {});
    const junk = fakeWindow('https://webtor.io/', 'https://www.bing.com/', new Map([['webtor.first_touch', '{not json']]));
    assert.equal(firstTouch(junk, now).ft_source, 'bing.com');
    const empty = fakeWindow('https://webtor.io/', 'https://www.bing.com/', new Map([['webtor.first_touch', '{}']]));
    assert.equal(firstTouch(empty, now).ft_source, 'bing.com');
});

test('the bucket rides with the first touch, when the browser has one', () => {
    for (const b of [0, 7, 99]) {
        const w = fakeWindow('https://webtor.io/torrent-player', 'https://www.google.com/');
        w._nxBucket = b;
        const d = sessionData(w, now);
        assert.equal(d.nx_bucket, b);
        assert.equal(d.ft_source, 'google.com');
    }
    for (const b of [-1, undefined, '7', NaN, 1.5]) {
        const w = fakeWindow('https://webtor.io/', '');
        w._nxBucket = b;
        assert.equal('nx_bucket' in sessionData(w, now), false, String(b));
    }
    const blocked = fakeWindow('https://webtor.io/', '');
    blocked.localStorage.getItem = () => { throw new Error('blocked'); };
    blocked._nxBucket = 3;
    assert.deepEqual(sessionData(blocked, now), {nx_bucket: 3});
});
