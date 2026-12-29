import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { init } from './umami.js';

// Umami keys the session by payload.id when it is present, else by
// ip+UA+month. Every send — the automatic pageview, track() and identify() —
// must therefore carry the same id, or session data (tier, ft_source…) and
// the events end up in two different sessions.

const SESSION = 'abc123sessioncookie';

function setup({ id, autoTrack = false, reply, url = 'https://webtor.io/', referrer } = {}) {
    const dom = new JSDOM('<!doctype html><title>t</title><body></body>', { url, referrer });
    const window = dom.window;
    Object.defineProperty(window, 'crypto', { value: globalThis.crypto });
    // The tracker uses the bare globals a browser has; jsdom keeps them on window.
    globalThis.MutationObserver = window.MutationObserver;
    const sent = [];
    const headers = [];
    // Umami 3 /api/send: { cache: token, sessionId, visitId }; a bot gets { beep }.
    let n = 0;
    globalThis.fetch = async (url, { body, headers: h }) => {
        sent.push(JSON.parse(body));
        headers.push(h);
        n++;
        return { json: async () => (reply ? reply(n) : { cache: 'tok' + n, sessionId: 's', visitId: 'v' }) };
    };
    const umami = init(window, {
        website_id: 'w',
        host_url: 'https://umami.example',
        auto_track: autoTrack,
        id,
    });
    return { umami, sent, headers, window };
}

const settle = () => new Promise(r => setTimeout(r, 20));

test('track() carries the same id as identify()', async () => {
    const { umami, sent } = setup({ id: SESSION });
    await umami.track('x');
    await umami.identify(SESSION, { ft_source: 'direct' });
    const [event, identify] = sent;
    assert.equal(event.type, 'event');
    assert.equal(identify.type, 'identify');
    assert.match(identify.payload.id, /^[0-9a-f]{8}-[0-9a-f]{4}-5[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
    assert.equal(event.payload.id, identify.payload.id);
});

test('without an id the payload has no id at all (ip+UA session, as before)', async () => {
    const { umami, sent } = setup();
    await umami.track('x');
    assert.equal(sent.length, 1);
    assert.equal(Object.hasOwn(sent[0].payload, 'id'), false);
});

test('the second send carries x-umami-cache equal to the first response\'s cache', async () => {
    const { umami, sent, headers } = setup({ id: SESSION });
    await umami.track('a');
    await umami.track('b');
    assert.equal(headers[0]['x-umami-cache'], undefined);
    assert.equal(headers[1]['x-umami-cache'], 'tok1');
    // identify with the same id keeps the token (same session, same visit)
    await umami.identify(SESSION);
    assert.equal(headers[2]['x-umami-cache'], 'tok2');
    assert.equal(sent.length, 3);
});

test('a reply without cache (bot) and an identify with another id drop the token', async () => {
    let bot = false;
    const { umami, headers } = setup({ id: SESSION, reply: n => (bot ? { beep: 'boop' } : { cache: 'tok' + n }) });
    await umami.track('a');
    await umami.identify('another-session', { ft_source: 'direct' });
    // the token named the previous session; the new one needs its own row
    assert.equal(headers[1]['x-umami-cache'], undefined);
    bot = true;
    await umami.track('b');
    await umami.track('c');
    assert.equal(headers[2]['x-umami-cache'], 'tok2');
    assert.equal(headers[3]['x-umami-cache'], undefined);
});

test('the first automatic pageview carries the id', async () => {
    const { sent } = setup({ id: SESSION, autoTrack: true });
    await settle();
    assert.equal(sent.length, 1);
    assert.equal(sent[0].type, 'event');
    assert.equal(sent[0].payload.name, undefined);
    assert.equal(typeof sent[0].payload.id, 'string');
});

// A magnet page's address is the magnet, trackers included, and a private
// tracker's passkey is part of a tracker URL. Umami gets such a page -- as the
// page and as the next page's referrer -- as its bare path; every other page
// keeps its query.
const HASH = '13579bdf02468ace13579bdf02468ace13579bdf';
const PASSKEY = '0123456789abcdef0123456789abcdef';
const MAGNET = `magnet:?xt=urn:btih:${HASH}&tr=http%3A%2F%2Ftracker.invalid%2Fannounce%3Fpasskey%3D${PASSKEY}`;

test('a magnet page reaches Umami without its magnet', async () => {
    for (const [page, want] of [
        [`https://webtor.io/${MAGNET}`, '/magnet:'],
        // The browser's magnet: handler (manifest "/%s"): the whole magnet
        // percent-encoded into the path, no query at all.
        [`https://webtor.io/${encodeURIComponent(MAGNET)}`, '/magnet:'],
        [`https://webtor.io/ru/${MAGNET}`, '/ru/magnet:'],
        [`https://webtor.io/ext/magnet?${new URLSearchParams({ url: MAGNET, utm_source: 'ext' })}`, '/ext/magnet'],
        // A magnet that asks to sign in first: the login page's return-url
        // is the magnet page.
        [`https://webtor.io/login?from=magnet&return-url=${encodeURIComponent('/' + MAGNET)}`, '/login?from=magnet'],
        [`https://webtor.io/ru/login?from=magnet&return-url=${encodeURIComponent('/ru/' + encodeURIComponent(MAGNET))}`, '/ru/login?from=magnet'],
        [`https://webtor.io/login?return-url=${encodeURIComponent('/ext/magnet?url=' + encodeURIComponent(MAGNET))}`, '/login'],
    ]) {
        const { umami, sent } = setup({ url: page });
        await umami.track('x');
        const { url } = sent.at(-1).payload;
        assert.equal(url, want, page);
        assert.ok(!url.includes(PASSKEY));
    }
});

test('the report confirmation page reaches Umami without its token', async () => {
    const TOKEN = 'q5Xh2wJ0-ZbLrT9e_KdM3pVn8sYa1cFgUoIiE7lN4Ow';
    for (const [page, want] of [
        [`https://webtor.io/support/confirm?t=${TOKEN}`, '/support/confirm'],
        [`https://webtor.io/ru/support/confirm?t=${TOKEN}`, '/ru/support/confirm'],
    ]) {
        const { umami, sent } = setup({ url: page });
        await umami.track('x');
        assert.equal(sent.at(-1).payload.url, want, page);
    }
    const { umami, sent } = setup({ url: 'https://webtor.io/', referrer: `https://webtor.io/support/confirm?t=${TOKEN}` });
    await umami.track('x');
    assert.equal(sent.at(-1).payload.referrer, 'https://webtor.io/support/confirm');
});

test('the page after a magnet page gets it as a bare referrer', async () => {
    const { umami, sent } = setup({ url: `https://webtor.io/${HASH}`, referrer: `https://webtor.io/ext/magnet?${new URLSearchParams({ url: MAGNET })}` });
    await umami.track('x');
    assert.equal(sent.at(-1).payload.referrer, 'https://webtor.io/ext/magnet');
    const h = setup({ url: `https://webtor.io/${HASH}`, referrer: `https://webtor.io/${MAGNET}` });
    await h.umami.track('x');
    assert.equal(h.sent.at(-1).payload.referrer, 'https://webtor.io/magnet:');
    const l = setup({ url: `https://webtor.io/${HASH}`, referrer: `https://webtor.io/ru/login?from=magnet&return-url=${encodeURIComponent('/ru/' + MAGNET)}` });
    await l.umami.track('x');
    assert.equal(l.sent.at(-1).payload.referrer, 'https://webtor.io/ru/login?from=magnet');
});

test('the login page after a magnet page drops it on the next async navigation too', async () => {
    const { window, sent } = setup({ url: `https://webtor.io/login?from=magnet&return-url=${encodeURIComponent('/' + MAGNET)}`, autoTrack: true });
    await settle();
    window.history.pushState({}, '', `/${HASH}`);
    await new Promise(r => setTimeout(r, 400));
    const { url, referrer } = sent.at(-1).payload;
    assert.equal(url, `/${HASH}`);
    assert.equal(referrer, '/login?from=magnet');
    assert.ok(!JSON.stringify(sent).includes(PASSKEY));
});

// A link's load lands on /<hash>?own=<token>; the async path pushes that
// address before the server's 302 drops the token. Umami gets the page, its
// referrer and the async navigation to it without own=, the rest of the query
// kept.
test('a link\'s resource page reaches Umami without its own token', async () => {
    const OWN = 'eyJhbGciOiJIUzI1NiJ9.eyJrZXkiOiJrIn0.c2lnbmF0dXJl';
    for (const [page, want] of [
        [`https://webtor.io/${HASH}?own=${OWN}`, `/${HASH}`],
        [`https://webtor.io/ru/${HASH}?utm_source=x&own=${OWN}`, `/ru/${HASH}?utm_source=x`],
    ]) {
        const { umami, sent } = setup({ url: page });
        await umami.track('x');
        assert.equal(sent.at(-1).payload.url, want, page);
    }
    const r = setup({ url: 'https://webtor.io/', referrer: `https://webtor.io/${HASH}?own=${OWN}` });
    await r.umami.track('x');
    assert.equal(r.sent.at(-1).payload.referrer, `https://webtor.io/${HASH}`);
    const { window, sent } = setup({ autoTrack: true });
    await settle();
    window.history.pushState({}, '', `/${HASH}?own=${OWN}`);
    await new Promise(res => setTimeout(res, 400));
    assert.equal(sent.at(-1).payload.url, `/${HASH}`);
    assert.ok(!JSON.stringify(sent).includes(OWN));
});

// The resource page then takes the token out of the address
// (historySeed.js dropOwnToken). That is the same page: no second pageview,
// with the fragment a demo item's start carries (#action=stream) too.
test('the own token taken out of the address counts no second pageview', async () => {
    const { dropOwnToken } = await import('./historySeed.js');
    const OWN = 'eyJhbGciOiJIUzI1NiJ9.eyJrZXkiOiJrIn0.c2lnbmF0dXJl';
    for (const hash of ['#action=stream', '']) {
        const { window, sent } = setup({ autoTrack: true });
        await settle();
        // As the async link pushes it: the whole href (progressLog.js redirectURL).
        window.history.pushState({ url: `/ru/${HASH}?own=${OWN}&file=%2Fa.mkv` }, '', `https://webtor.io/ru/${HASH}?own=${OWN}&file=%2Fa.mkv${hash}`);
        await new Promise(res => setTimeout(res, 400));
        const views = () => sent.filter((s) => s.type === 'event' && !s.payload.name).length;
        const before = views();
        assert.equal(decodeURI(sent.at(-1).payload.url), `/ru/${HASH}?file=%2Fa.mkv`, 'the push counted, without the token');
        assert.equal(dropOwnToken(window), true);
        await new Promise(res => setTimeout(res, 400));
        assert.equal(window.location.href, `https://webtor.io/ru/${HASH}?file=%2Fa.mkv${hash}`);
        assert.equal(views(), before, `no pageview for dropping the token (${hash || 'no hash'})`);
    }
});

// A gift link's code is the gift: whoever reads it can redeem it. Umami gets
// the gift page as its bare path, query dropped, as the page and as the next
// page's referrer; other gift paths are not a gift page.
test('a gift page reaches Umami without its code', async () => {
    const CODE = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ';
    for (const [page, want] of [
        [`https://webtor.io/gift/${CODE}`, '/gift'],
        [`https://webtor.io/ru/gift/${CODE.toLowerCase()}?sign-in=1`, '/ru/gift'],
        ['https://webtor.io/giftcards', '/giftcards'],
        ['https://webtor.io/profile/gift/link', '/profile/gift/link'],
    ]) {
        const { umami, sent } = setup({ url: page });
        await umami.track('x');
        assert.equal(sent.at(-1).payload.url, want, page);
    }
    const { umami, sent } = setup({ url: 'https://webtor.io/login?from=gift', referrer: `https://webtor.io/gift/${CODE}` });
    await umami.track('x');
    assert.equal(sent.at(-1).payload.referrer, 'https://webtor.io/gift');
    assert.ok(!JSON.stringify(sent).includes(CODE));
});

test('every other page keeps its query', async () => {
    for (const [page, want] of [
        ['https://webtor.io/?utm_source=reddit&utm_medium=post', '/?utm_source=reddit&utm_medium=post'],
        [`https://webtor.io/${HASH}?file=/a.mkv`, `/${HASH}?file=/a.mkv`],
        ['https://webtor.io/magnet-to-torrent?utm_source=x', '/magnet-to-torrent?utm_source=x'],
        ['https://webtor.io/ext/magnetic?x=1', '/ext/magnetic?x=1'],
        ['https://webtor.io/support?cause=2', '/support?cause=2'],
    ]) {
        const { umami, sent } = setup({ url: page });
        await umami.track('x');
        assert.equal(sent.at(-1).payload.url, want, page);
    }
    const { umami, sent } = setup({ url: `https://webtor.io/${HASH}`, referrer: 'https://search.example/?q=sample' });
    await umami.track('x');
    assert.equal(sent.at(-1).payload.referrer, 'https://search.example/?q=sample');
});

// A <summary> used as a button is neither a button nor a link, and Umami
// counts a click on such an element only when the click lands on the element
// itself.
test('a click on a text-only <summary> is counted with its props', async () => {
    const { sent, window } = setup({ autoTrack: true });
    await settle();
    window.document.body.innerHTML = '<div><details><summary data-umami-event="summary-click" data-umami-event-tier="free">Open</summary><p>Body</p></details></div>';
    window.document.querySelector('summary').click();
    await settle();
    const ev = sent.at(-1).payload;
    assert.equal(ev.name, 'summary-click');
    assert.equal(ev.data.tier, 'free');
});

// A link the page navigates async (lib/async.js: data-async-target; its own
// click handler cancels the browser's navigation, stops the click and
// fetches) is counted, and its click left to it. Held, as a plain link is,
// it ended in location.href -- a reload of the page after the event: the
// player cards' links until 2026-12-13.
test('a link that navigates async is counted, and not held', async () => {
    const { sent, window } = setup({ autoTrack: true });
    await settle();
    window.document.body.innerHTML = '<main><a href="/x" data-async-target="main" data-umami-event="demo-end" data-umami-event-action="own-link">Go</a></main>';
    const a = window.document.querySelector('a');
    let held = null;
    a.addEventListener('click', (e) => { held = e.defaultPrevented; e.preventDefault(); e.stopPropagation(); });
    a.dispatchEvent(new window.MouseEvent('click', { bubbles: true, cancelable: true }));
    assert.equal(held, false, 'the async handler gets the click as the browser gave it');
    await settle();
    const ev = sent.at(-1).payload;
    assert.equal(ev.name, 'demo-end');
    assert.equal(ev.data.action, 'own-link');
});

// A plain link leaves the page: the click is held until its event is sent, and
// the script goes there itself. The address is this page's with a fragment, the
// one kind of navigation jsdom carries out.
test('a plain link is held until its event is sent', async () => {
    const { sent, window } = setup({ autoTrack: true });
    await settle();
    window.document.body.innerHTML = '<a href="/#there" data-umami-event="next-step-click" data-umami-event-step="where" data-umami-event-action="tv">On a TV</a>';
    const before = sent.length;
    const click = new window.MouseEvent('click', { bubbles: true, cancelable: true });
    window.document.querySelector('a').dispatchEvent(click);
    assert.equal(click.defaultPrevented, true);
    assert.equal(window.location.hash, '', 'not before the event');
    await settle();
    assert.equal(sent.length, before + 1);
    const { name, data } = sent.at(-1).payload;
    assert.deepEqual([name, data.step, data.action], ['next-step-click', 'where', 'tv']);
    assert.equal(window.location.hash, '#there');
});
