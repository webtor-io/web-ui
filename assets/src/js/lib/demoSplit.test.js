import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { JSDOM } from 'jsdom';
import { init } from './umami.js';
import { initDemoMenu } from './demoMenu.js';

// The home page's demo as a split button (views/index.html), in the markup Go
// renders (services/template TestDemoSplitFixtureIsCurrent): the main part
// plays the torrent example, the arrow opens the menu of every example.
// Driven through the real Umami tracker (lib/umami.js, its click handler
// reads the data-umami-event-* props) and lib/demoMenu.js.
const html = fs.readFileSync(new URL('./__fixtures__/demo-split.html', import.meta.url), 'utf8');

const dom = new JSDOM(`<!doctype html><title>t</title><body><p id="outside">elsewhere</p>${html}</body>`, { url: 'https://webtor.io/' });
const window = dom.window;
const document = window.document;
Object.defineProperty(window, 'crypto', { value: globalThis.crypto });
globalThis.MutationObserver = window.MutationObserver;
const sent = [];
globalThis.fetch = async (url, { body }) => {
    sent.push(JSON.parse(body));
    return { json: async () => ({ cache: 'c', sessionId: 's', visitId: 'v' }) };
};
window.umami = init(window, { website_id: 'w', host_url: 'https://umami.example' });
initDemoMenu(window);
// The forms post through lib/async.js on the page; here nothing leaves.
document.addEventListener('submit', (e) => e.preventDefault());

const settle = () => new Promise((r) => setTimeout(r, 20));
// Named events only: the page view has none.
const events = () => sent.filter((s) => s.type === 'event' && s.payload.name).map((s) => [s.payload.name, s.payload.data]);
const menu = document.querySelector('details[data-demo-menu]');
const arrow = menu.querySelector('summary');
const click = (el) => el.dispatchEvent(new window.MouseEvent('click', { bubbles: true, cancelable: true }));
const key = (k) => document.dispatchEvent(new window.KeyboardEvent('keydown', { key: k, bubbles: true }));
const reset = async () => {
    menu.open = false;
    await settle();
    sent.length = 0;
};

test('the main part plays the torrent example: its form is the torrent item\'s, via=button', async () => {
    await reset();
    const main = document.querySelector('div.flex.items-center > form button');
    const data = (form) => [...new window.FormData(form)];
    const item = [...menu.querySelectorAll('li form')].find((f) => f.elements.resource.value === main.form.elements.resource.value);
    assert.ok(item, 'the main part\'s example is in the menu too');
    assert.deepEqual(data(main.form), data(item));
    assert.equal(main.form.elements.resource.value, 'magnet:?xt=urn:btih:demo', 'the torrent, not the first item');
    click(main);
    await settle();
    assert.deepEqual(events(), [['try-demo', { kind: 'torrent', via: 'button' }]]);
    assert.equal(menu.open, false, 'the main part does not open the menu');
});

test('a choice in the menu is via=menu, with its kind and platform', async () => {
    await reset();
    const buttons = menu.querySelectorAll('li button');
    click(buttons[0]);
    click(buttons[2]);
    await settle();
    assert.deepEqual(events(), [
        ['try-demo', { kind: 'file', via: 'menu' }],
        ['try-demo', { kind: 'post', platform: 'example', via: 'menu' }],
    ]);
});

test('the arrow opens the menu: aria-expanded follows it, demo-menu-opened only on opening', async () => {
    await reset();
    assert.equal(arrow.getAttribute('aria-label'), 'home.demo.more');
    click(arrow);
    await settle();
    assert.equal(menu.open, true);
    assert.equal(arrow.getAttribute('aria-expanded'), 'true');
    assert.deepEqual(events(), [['demo-menu-opened', undefined]]);

    click(document.getElementById('outside'));
    await settle();
    assert.equal(menu.open, false, 'a click outside closes it');
    assert.equal(arrow.getAttribute('aria-expanded'), 'false');

    click(arrow);
    await settle();
    menu.querySelector('li button').focus();
    key('Escape');
    await settle();
    assert.equal(menu.open, false, 'Esc closes it');
    assert.equal(arrow.getAttribute('aria-expanded'), 'false');
    assert.equal(document.activeElement, arrow, 'Esc gives the focus back to the arrow');

    click(arrow);
    await settle();
    click(arrow);
    await settle();
    assert.equal(menu.open, false, 'the arrow closes it again');
    assert.deepEqual(events().map(([n]) => n), ['demo-menu-opened', 'demo-menu-opened', 'demo-menu-opened'],
        'three openings, three events; no closing counted, no try-demo');
});
