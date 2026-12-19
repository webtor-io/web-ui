import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

// The /gift entry (views/gift/get.html) as lib/asyncView.js starts it: av()
// queues an init that runs with the script's parent, the page's <section>,
// as this. On a giver's own link its copy button must work: the template
// hides the address whenever JS is on.
test('the /gift page wires the copy button on a giver\'s own link', async () => {
    const link = 'https://webtor.example/gift/X';
    const { window } = new JSDOM('<!doctype html><html lang="en"><body><section>'
        + `<button type="button" data-gift-copy="${link}" data-copied-text="Copied"><svg></svg><svg class="hidden"></svg><span>Copy link</span></button>`
        + '<script src="https://webtor.example/assets/gift/page.js"></script></section></body></html>');
    const { document } = window;
    Object.defineProperty(document, 'currentScript', { value: document.querySelector('script') });
    globalThis.window = window;
    globalThis.document = document;
    const written = [];
    Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { clipboard: { writeText: async (s) => { written.push(s); } } } });

    await import('./page.js');
    const [[host, init]] = window.av;
    init.call(host);
    document.querySelector('button').click();
    await new Promise((r) => setTimeout(r, 0));

    assert.deepEqual(written, [link]);
});
