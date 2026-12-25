import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

// The Stremio block of the profile (partials/profile/stremio.html) as
// lib/asyncView.js starts it.
let init;
async function start({ path = '/ru/profile', arm = 'treatment' } = {}) {
    const { window } = new JSDOM('<!doctype html><html lang="ru"><body><div id="stremio"><div data-stremio-block>'
        + '<script src="https://webtor.example/assets/profile/stremio.js"></script></div></div></body></html>',
    { url: 'https://webtor.example' + path });
    const { document } = window;
    const block = document.querySelector('[data-stremio-block]');
    const frames = [];
    const scrolls = [];
    window._nxArm = arm;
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
    return { block, scrolls, early };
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
