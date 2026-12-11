// app/support.js: the support form's own Turnstile widget asks for its click
// in the page's language, as the job-start widgets do (lib/turnstileLang.js).
// Left to 'auto' it followed the browser (demo audit, 2026-12).
import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

const dom = new JSDOM(`<!doctype html><html lang="zh"><body><div id="support">
    <form><select name="cause"><option value="1" selected>Question</option></select>
        <div data-support-actions><div class="cf-turnstile" data-sitekey="k"></div></div></form>
    <script src="/assets/support.js"></script></div></body></html>`, { url: 'https://webtor.io/' });
global.window = dom.window;
global.document = dom.window.document;

test('the support form\'s widget speaks the page\'s language, in Turnstile\'s code for it', async () => {
    const rendered = [];
    global.turnstile = { render: (el, opts) => rendered.push(opts) };
    Object.defineProperty(document, 'currentScript', { value: document.querySelector('script'), configurable: true });
    await import('../app/support.js');
    const [host, init] = window.av.at(-1); // lib/asyncView.js runs it on the script's parent
    await init.call(host);
    assert.equal(rendered.length, 1);
    assert.equal(rendered[0].sitekey, 'k');
    assert.equal(rendered[0].language, 'zh-cn');
});
