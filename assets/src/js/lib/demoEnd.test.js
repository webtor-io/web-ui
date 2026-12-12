import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { initDemoEnd } from './demoEnd.js';

const page = (demo) => new JSDOM(`<!doctype html><body><div id="file"><div><div id="log-1"><div><video class="player"></video></div></div>${demo ? '<div class="hidden" data-demo-end></div>' : ''}</div></div><video class="other"></video></body>`).window;
const fire = (w, el, type) => el.dispatchEvent(new w.Event(type));

test('a demo clip that ends brings the card; playing again takes it away', () => {
    const w = page(true);
    initDemoEnd(w.document);
    initDemoEnd(w.document); // a second view of the page: still one listener
    const video = w.document.querySelector('video.player');
    const box = w.document.querySelector('[data-demo-end]');
    fire(w, video, 'play');
    assert.equal(box.classList.contains('hidden'), true);
    fire(w, video, 'ended');
    assert.equal(box.classList.contains('hidden'), false);
    fire(w, video, 'play');
    assert.equal(box.classList.contains('hidden'), true);
});

test('another element\'s end, or a page without the card, changes nothing', () => {
    const w = page(true);
    initDemoEnd(w.document);
    fire(w, w.document.querySelector('video.other'), 'ended');
    assert.equal(w.document.querySelector('[data-demo-end]').classList.contains('hidden'), true);
    const plain = page(false);
    initDemoEnd(plain.document);
    assert.doesNotThrow(() => fire(plain, plain.document.querySelector('video.player'), 'ended'));
});
