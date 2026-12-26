import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { formatLocalDate } from '../../lib/localDate.js';

// The Stremio block of the profile (partials/profile/stremio.html) as
// lib/asyncView.js starts it.
let init;
async function start({ path = '/ru/profile', arm = 'treatment', panel = '' } = {}) {
    const { window } = new JSDOM('<!doctype html><html lang="ru"><body><div id="stremio"><div data-stremio-block>' + panel
        + '<script src="https://webtor.example/assets/profile/stremio.js"></script></div></div></body></html>',
    { url: 'https://webtor.example' + path });
    const { document } = window;
    const block = document.querySelector('[data-stremio-block]');
    const frames = [];
    const scrolls = [];
    const events = [];
    window._nxArm = arm;
    window.umami = { track: (...e) => events.push(e) };
    window.Element.prototype.scrollIntoView = function() { scrolls.push(this); };
    globalThis.window = window;
    globalThis.document = document;
    globalThis.requestAnimationFrame = (fn) => frames.push(fn);
    if (!init) {
        Object.defineProperty(document, 'currentScript', { value: document.querySelector('script') });
        await import('./stremio.js');
        [[, init]] = window.av;
    }
    init.call(block);
    const early = scrolls.length;
    frames.forEach((fn) => fn());
    return { block, scrolls, early, events };
}

test('signed in on the way to connecting the addon: the page goes down to the block', async () => {
    for (const path of ['/ru/stremio/configure', '/stremio/configure']) {
        const { block, scrolls, early } = await start({ path });
        assert.equal(early, 0, 'not before the page has gone to its top');
        assert.deepEqual(scrolls, [block], path);
    }
    assert.deepEqual((await start()).scrolls, [], 'the profile itself');
    assert.deepEqual((await start({ path: '/ru/stremio/configure', arm: 'control' })).scrolls, [], 'control');
});

// The panel about a title to try (partials/profile/stremio_trial.html).
test('until when the title is open, in the viewer\'s zone, and that its plan button was seen', async () => {
    const at = '2026-12-28T11:20:00Z';
    const { block, events } = await start({
        panel: `<h3>до <time datetime="${at}" data-localize-date="datetime">2026-12-28 11:20 UTC</time></h3>`
            + '<a data-umami-impression="donate-stremio-shown" data-umami-impression-state="active" data-umami-impression-target="trial" data-impression-scope="visit"></a>',
    });
    assert.equal(block.querySelector('time').textContent, formatLocalDate(at, 'ru', true));
    assert.deepEqual(events, [['donate-stremio-shown', { state: 'active', target: 'trial' }]]);
});
