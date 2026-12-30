// Five links the 2026-12 audit found doing a full page load are async
// navigations of main (lib/async.js): the click is held, main is fetched
// with X-Requested-With and swapped, the document stays. Each is bound where
// its markup reaches the page: bindAsync at page load, loadAsyncView for a
// render that arrives later (the stream job's player, an async navigation),
// rebindAsync for what JS puts in itself (drop.js's sign-in card, the
// Discover addon drawer). The attribute on the server-rendered links is
// pinned by the Go tests next to their templates; this pins the binding and
// the click. Umami is the real tracker: a link it holds goes to
// location.href, a full load, unless the link navigates itself.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { JSDOM, VirtualConsole } from 'jsdom';

const ID = '0123456789abcdef0123456789abcdef01234567';
const settle = async () => { for (let i = 0; i < 25; i++) await new Promise((r) => setTimeout(r, 2)); };
globalThis.requestAnimationFrame = (cb) => setTimeout(cb, 0);
globalThis.cancelAnimationFrame = (id) => clearTimeout(id);
globalThis.__SUPPORTED_LOCALES__ = ['en']; // webpack's DefinePlugin, for lib/i18n.js

// page is a fresh document as layout.js leaves it: Umami's click tracker and
// bindAsync over body, async requests answered with a main of #arrived.
// jsdom does not navigate: a document load is reported on the virtual
// console, which is what nav counts. options are JSDOM's own.
let pages = 0;
async function page(body, options = {}) {
    const vc = new VirtualConsole();
    const nav = { count: 0 };
    vc.on('jsdomError', (e) => { if (/navigation/.test(e.message)) nav.count++; });
    const dom = new JSDOM(`<!doctype html><html lang="en"><body>${body}</body></html>`, { url: 'https://example.org/', virtualConsole: vc, ...options });
    const w = dom.window;
    Object.defineProperty(w, 'crypto', { value: globalThis.crypto });
    w.HTMLDialogElement.prototype.showModal = function () { this.open = true; };
    w.HTMLDialogElement.prototype.close = function () { this.open = false; };
    for (const k of ['window', 'document', 'history', 'DOMParser', 'HTMLElement', 'Event', 'CustomEvent', 'MouseEvent', 'FormData', 'MutationObserver']) {
        globalThis[k] = k === 'window' ? w : k === 'document' ? w.document : k === 'history' ? w.history : w[k];
    }
    const sent = [];
    globalThis.fetch = async (url, o) => { sent.push(JSON.parse(o.body)); return { json: async () => ({ cache: 't' }) }; };
    (await import('./umami.js')).init(w, { website_id: 'w', host_url: 'https://umami.example.org' });
    const asked = [];
    // A copy per page: bindAsync leaves its listeners on the window it ran in.
    (await import(`./async.js?page=${++pages}`)).bindAsync({
        fetch(_f, url, p) {
            asked.push({ url, xrw: p.headers['X-Requested-With'], layout: p.headers['X-Layout'], ...(p.method && { method: p.method, body: Object.fromEntries(p.body) }) });
            const res = new Response('<template data-async-fragment="main"><section id="arrived"></section></template>');
            return Promise.resolve(Object.defineProperty(res, 'url', { value: new URL(url, w.location.href).href }));
        },
        update() {},
        fallback: { selector: 'main', layout: 'main' },
    });
    await settle();
    const events = (name) => sent.filter((s) => s.type === 'event' && s.payload.name === name).length;
    return { w, doc: w.document, nav, asked, events };
}

async function follow(p, a) {
    assert.ok(a, 'the link is on the page');
    a.dispatchEvent(new p.w.MouseEvent('click', { bubbles: true, cancelable: true }));
    await settle();
}

// isAsync: the click fetched href as an async request and swapped main, and
// no document was loaded.
function isAsync(p, href) {
    assert.equal(p.nav.count, 0, 'no document load');
    assert.deepEqual(p.asked, [{ url: href, xrw: 'XMLHttpRequest', layout: 'main' }]);
    assert.ok(p.doc.getElementById('arrived'), 'main swapped');
    assert.equal(p.w.location.pathname + p.w.location.search, href, 'in the address bar');
}

const MAIN = (html) => `<main id="main" data-async-layout="main">${html}</main>`;

// Item 1: views/action/stream_video.html's dialog around
// partials/action/user_subtitles.html, as a guest gets it.
const SIGN_IN = `/login?return-url=%2f${ID}%3ffile%3d%2fa.mkv`;
const PANEL = `<button type="button" id="my-uploads-toggle">+ My Subtitles</button>
<div id="my-uploads-panel"><div class="py-6 text-center"><a class="btn btn-soft" href="${SIGN_IN}" data-async-target="main">Sign in</a></div></div>`;
const STREAM = `<div class="relative"><video class="player"></video>
<dialog class="modal" id="subtitles"><div class="modal-box"><div id="subtitle-tracks" role="radiogroup"></div>
<div id="my-subtitles" data-async-layout="user_subtitles_view">${PANEL}</div></div></dialog></div>`;

test('subtitles dialog: a guest\'s Sign in, in the stream job\'s render and after its reload', async (t) => {
    for (const reload of [false, true]) {
        await t.test(reload ? 'after #my-subtitles reloaded' : 'as rendered', async () => {
            const p = await page(MAIN(`<div id="log-item"></div>`));
            const { default: loadAsyncView } = await import('./loadAsyncView.js');
            // lib/progressLog.js rendertemplate: the job's render arrives after load.
            loadAsyncView(p.doc.getElementById('log-item'), STREAM);
            if (reload) loadAsyncView(p.doc.getElementById('my-subtitles'), PANEL);
            p.doc.getElementById('subtitles').showModal();
            await follow(p, p.doc.querySelector('#my-uploads-panel a'));
            isAsync(p, SIGN_IN);
            // The dialog and the player were main's: gone with it, nothing
            // left open over the new page, nothing playing under it.
            assert.equal(p.doc.querySelector('dialog'), null);
            assert.equal(p.doc.querySelector('video'), null);
        });
    }
});

// Item 2: views/index.html's slot and <template>, and the drop zone.
const HOME = MAIN(`<div class="upload-sign-in-slot"></div>
<template id="upload-sign-in"><div data-umami-impression="private-refused-shown" data-umami-impression-code="upload" data-umami-impression-reason="sign_in"><p>Sign in to upload your own files</p><a href="/login?return-url=%2f" class="btn btn-soft" data-async-target="main">Sign in</a></div></template>
<div><form class="dropzone" data-uploads><input class="dropzone-input" type="file" multiple></form>
<input type="file" class="dropzone-dir hidden" webkitdirectory multiple>
<button type="button" class="dropzone-folder">Upload a folder</button></div>`);

test('home: the guest\'s sign-in card that drop.js puts in', async () => {
    const p = await page(HOME);
    const { initDrop } = await import('./drop.js');
    initDrop(p.doc.querySelector('.dropzone'), () => assert.fail('a guest uploads nothing'));
    p.doc.querySelector('.dropzone-folder').click();
    await follow(p, p.doc.querySelector('.upload-sign-in-slot a'));
    isAsync(p, '/login?return-url=%2f');
});

// Item 3: Discover's addon health chip; its drawer is drawn on expand.
test('Discover: Manage addons in the addon drawer, drawn anew on every expand', async () => {
    const p = await page(MAIN('<div id="mount"></div>'));
    const { h, render } = await import('preact');
    await (await import('./discover/i18n.js')).init();
    const { AddonHealthChip } = await import('./discover/components/AddonHealthChip.jsx');
    const mount = p.doc.getElementById('mount');
    render(h(AddonHealthChip, { addons: [{ baseUrl: 'https://addon.example.org/manifest.json', name: 'Addon', host: 'addon.example.org', status: 'unreachable' }] }), mount);
    await settle();
    const toggle = () => mount.querySelector('button[aria-expanded]').click();
    toggle();
    await settle();
    assert.ok(mount.querySelector('a'), 'expanded');
    toggle();
    await settle();
    assert.equal(mount.querySelector('a'), null, 'collapsed');
    toggle();
    await settle();
    await follow(p, mount.querySelector('a'));
    isAsync(p, '/profile');
});

// Item 4: views/resource/get.html's two report buttons -- a torrent's, beside
// the magnet, and a link's -- on a page loaded as a document and on one an
// async navigation brought.
const REPORT = `/support?cause=2&infohash=${ID}&filename=a.mkv`;
const RESOURCE = {
    torrent: `<div class="flex"><button type="button" data-magnet-hash="${ID}">magnet</button><a href="${REPORT}" class="btn btn-sm" title="Report a problem" data-async-target="main" data-umami-event="report-problem"><svg></svg></a></div>`,
    link: `<div class="flex"><a href="${REPORT}" class="btn btn-sm" data-async-target="main" data-umami-event="report-problem">Report a problem with this file</a></div>`,
};

// Item 5: partials/resource/release_subscribe_banner.html, a guest's.
const SUBSCRIBE = `/login?return-url=%2f${ID}%3frelease_sub%3d1`;
const BANNER = `<div id="release-subscribe-banner" data-async-layout="resource/release_subscribe_banner"><a href="${SUBSCRIBE}" class="btn btn-sm btn-soft-cyan" data-umami-event="release-sub-login-click" data-umami-event-source="resource_banner" data-async-target="main">Notify me</a></div>`;

for (const [name, markup, href, event] of [
    ['resource page: a torrent\'s Report a problem', RESOURCE.torrent, REPORT, 'report-problem'],
    ['resource page: a link\'s Report a problem', RESOURCE.link, REPORT, 'report-problem'],
    ['resource page: the release banner\'s Notify me for a guest', BANNER, SUBSCRIBE, 'release-sub-login-click'],
]) {
    test(name, async (t) => {
        await t.test('the page loaded as a document', async () => {
            const p = await page(MAIN(markup));
            await follow(p, p.doc.querySelector(`a[data-umami-event="${event}"]`));
            isAsync(p, href);
            assert.equal(p.events(event), 1, 'counted, not held');
        });
        await t.test('the page brought by an async navigation', async () => {
            const p = await page(MAIN(''));
            const { default: loadAsyncView } = await import('./loadAsyncView.js');
            loadAsyncView(p.doc.querySelector('main'), markup);
            await follow(p, p.doc.querySelector(`a[data-umami-event="${event}"]`));
            isAsync(p, href);
            assert.equal(p.events(event), 1, 'counted, not held');
        });
    });
}

// partials/no_peers/card.html's buttons, as a signed-in viewer gets them in the
// download dialog. The link, for a private torrent's trial copy and on a plan,
// opens the Save to Vault window over the page. A page rendered before its
// viewer signed in, in another tab, has no such window: the browser follows the
// link then, to the page that opens it.
const card = readFileSync(new URL('../../../../templates/partials/no_peers/card.html', import.meta.url), 'utf8').replaceAll('{{ $from }}', 'no-peers');
const vaultLink = (free) => card.match(/<a [^\n]*data-async-target="#pledge-modal"[^\n]*<\/a>/)[0]
    .replace(/{{ if \$free }}(.*?)(?:{{ else }}(.*?))?{{ end }}/g, (_, yes, no = '') => (free ? yes : no))
    .replace(/{{ langPath .*?}}/, `/${ID}`)
    .replace(/{{ template .*?}}/, 'Save');

for (const [viewer, free, query, event] of [
    ['a private torrent\'s', true, '&surface=no-peers', 'reward-offer-click'],
    ['a plan\'s', false, '', 'vault-clicked'],
]) {
    test(`no seeders: ${viewer} button, with the window on the page and without`, async (t) => {
        const dialog = `<dialog open><div>${vaultLink(free)}</div></dialog>`;
        for (const [name, body, nav, asked] of [
            ['with it', `${dialog}<div id="pledge-modal" data-async-layout="modal"></div>`, 0, 1],
            ['without', dialog, 1, 0],
        ]) {
            await t.test(name, async () => {
                const p = await page(MAIN(body), { runScripts: 'dangerously' }); // the link's own onclick
                const a = p.doc.querySelector('dialog a');
                assert.equal(a.getAttribute('href'), `/${ID}?pledge-form=true${query}`);
                await follow(p, a);
                assert.equal(p.nav.count, nav, 'document loads');
                assert.equal(p.asked.length, asked, 'windows asked for');
                assert.equal(p.doc.querySelector('dialog').open, false, 'out of the dialog');
                assert.equal(p.events(event), 1, 'counted');
            });
        }
    });
}

// The trial copy starts from the card: one POST, its answer in the window,
// the dialog closed. Without the window the answer is the whole main, which
// brings one open.
test('no seeders: the trial copy\'s form, with the window on the page and without', async (t) => {
    const form = card.match(/<form [^\n]*#pledge-modal[\s\S]*?<\/form>/)[0]
        .replace(/{{ langPath .*?}}/, '/vault/add').replace(/{{ \$d.ResourceID }}/, ID).replace(/{{ template .*?}}/, 'Fetch');
    const dialog = `<dialog open><div>${form}</div></dialog>`;
    for (const [name, body, layout] of [
        ['with it', `${dialog}<div id="pledge-modal" data-async-layout="modal"></div>`, 'modal'],
        ['without', dialog, 'main'],
    ]) {
        await t.test(name, async () => {
            const p = await page(MAIN(body), { runScripts: 'dangerously' }); // the form's own onsubmit
            const box = p.doc.querySelector('dialog');
            p.doc.querySelector('dialog button').click();
            await settle();
            assert.deepEqual(p.asked, [{ url: 'https://example.org/vault/add', xrw: 'XMLHttpRequest', layout, method: 'post', body: { resource_id: ID, reward: '1', surface: 'no-peers' } }]);
            assert.equal(p.nav.count, 0, 'no document load');
            assert.equal(box.open, false, 'out of the dialog');
            assert.equal(p.w.location.pathname, '/', 'the address stays');
            assert.equal(p.events('reward-offer-click'), 1, 'counted');
            assert.ok(p.doc.querySelector(layout === 'modal' ? '#pledge-modal #arrived' : 'main > #arrived'), 'the answer is in its place');
        });
    }
});

// The profile's forms that replace a token ask first, in their own onsubmit.
// Until 2026-12-27 a "no" was not heard: the form was sent, and the address
// the viewer had installed stopped working.
test('a form whose own onsubmit says no is not sent', async (t) => {
    for (const name of ['api', 's3', 'stremio', 'webdav']) {
        const src = readFileSync(new URL(`../../../../templates/partials/profile/${name}.html`, import.meta.url), 'utf8');
        const form = src.match(/<form [^>]*?onsubmit="return confirm\({{.*?}}\)"/s)[0]
            .replace(/{{ langPath \S+ "(.*?)" }}/, '$1').replace(/confirm\({{.*?}}\)/s, 'window.answer');
        for (const [answer, asked] of [[false, 0], [true, 1]]) {
            await t.test(`${name}: ${answer ? 'yes' : 'no'}`, async () => {
                const p = await page(MAIN(`${form}><button type="submit">Regenerate</button></form>`), { runScripts: 'dangerously' });
                p.w.answer = answer;
                p.doc.querySelector('main form button').click();
                await settle();
                assert.equal(p.asked.length, asked, 'requests');
                assert.equal(p.nav.count, 0, 'no document load');
            });
        }
    }
});

// A click the browser carries out itself -- a new tab or window (Cmd, Ctrl,
// Shift, the middle button), a download (Alt, the attribute), another frame
// (target), one a listener before already cancelled -- is not taken: nothing
// fetched, not cancelled, this tab stays; Umami counts it without holding
// it. Until 2026-12-14 the async link loaded the page in this tab for each.
// The same for a link Umami holds that is not async (Alt was missing there).
// jsdom reports the browser's own follow in this window as a document load
// (it has no tabs: a modifier changes nothing for it) and opens nothing for
// target=_blank: navs is what it reports, the default action either way.
test('a new tab, a download, another frame: the browser\'s', async (t) => {
    const clicks = [
        ['Cmd', '', { metaKey: true }, 1],
        ['Ctrl', '', { ctrlKey: true }, 1],
        ['Shift', '', { shiftKey: true }, 1],
        ['Alt', '', { altKey: true }, 1],
        ['the middle button', '', { button: 1 }, 1],
        ['target=_blank', ' target="_blank"', {}, 0],
        ['download', ' download', {}, 1],
        ['cancelled before', '', {}, 0, true],
    ];
    for (const [kind, markup] of [['async', RESOURCE.link], ['held by Umami', RESOURCE.link.replace(' data-async-target="main"', '')]]) {
        for (const [name, attrs, init, navs, cancelled] of clicks) {
            await t.test(`${kind}: ${name}`, async () => {
                const p = await page(MAIN(markup.replace('<a ', `<a${attrs} `)));
                // On the window: before Umami's, which is on the document.
                if (cancelled) p.w.addEventListener('click', (e) => e.preventDefault(), true);
                const e = new p.w.MouseEvent('click', { bubbles: true, cancelable: true, ...init });
                p.doc.querySelector('main a').dispatchEvent(e);
                await settle();
                assert.deepEqual(p.asked, [], 'nothing fetched');
                assert.equal(p.w.location.pathname, '/', 'this tab stays');
                assert.equal(p.events('report-problem'), 1, 'counted');
                assert.equal(e.defaultPrevented, !!cancelled, 'not cancelled here, not held');
                assert.equal(p.nav.count, navs, 'the browser\'s own follow, nothing else');
            });
        }
    }
    await t.test('a plain click and target=_self are still async', async () => {
        for (const attrs of ['', ' target="_self"']) {
            const p = await page(MAIN(RESOURCE.link.replace('<a ', `<a${attrs} `)));
            const e = new p.w.MouseEvent('click', { bubbles: true, cancelable: true });
            p.doc.querySelector('main a').dispatchEvent(e);
            await settle();
            assert.equal(e.defaultPrevented, true, 'taken');
            isAsync(p, REPORT);
        }
    });
});

// The harness tells the two apart: without the attribute the same links were
// full loads -- Umami's held one through location.href, a plain one by the
// browser itself.
test('control: without data-async-target each is a document load', async (t) => {
    for (const [name, markup, event] of [
        ['held by Umami', RESOURCE.link, 'report-problem'],
        ['plain', `<a id="plain" href="${SIGN_IN}" data-async-target="main">Sign in</a>`, null],
    ]) {
        await t.test(name, async () => {
            const p = await page(MAIN(markup.replace(' data-async-target="main"', '')));
            await follow(p, p.doc.querySelector('main a'));
            assert.equal(p.nav.count, 1, 'one document load');
            assert.deepEqual(p.asked, []);
            if (event) assert.equal(p.events(event), 1);
        });
    }
});
