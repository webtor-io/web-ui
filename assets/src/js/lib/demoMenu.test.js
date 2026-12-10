import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

const dom = new JSDOM('<!doctype html><body></body>', { url: 'https://webtor.io/' });
global.window = dom.window;
global.document = dom.window.document;

const { initDemoMenu } = await import('./demoMenu.js');

function menu() {
    document.body.innerHTML = `
        <p id="outside">elsewhere</p>
        <details data-demo-menu open>
            <summary>Try the demo</summary>
            <ul><li><form><button type="button" id="item">Item</button></form></li></ul>
        </details>
        <details id="other" open><summary>Other</summary></details>`;
    return document.querySelector('details[data-demo-menu]');
}

const click = (el) => el.dispatchEvent(new window.MouseEvent('click', { bubbles: true }));
const key = (k) => document.dispatchEvent(new window.KeyboardEvent('keydown', { key: k, bubbles: true }));

initDemoMenu(window);

test('a click outside closes the menu, and only the menu', () => {
    const d = menu();
    click(document.getElementById('outside'));
    assert.equal(d.open, false);
    assert.equal(document.getElementById('other').open, true);
});

test('a click on an item leaves it open: the item submits', () => {
    const d = menu();
    click(document.getElementById('item'));
    assert.equal(d.open, true);
});

test('Esc closes it and gives the focus back to its button', () => {
    const d = menu();
    document.getElementById('item').focus();
    key('Escape');
    assert.equal(d.open, false);
    assert.equal(document.activeElement, d.querySelector('summary'));
    const again = menu();
    key('Enter');
    assert.equal(again.open, true);
});

test('wired once: a second init adds no second listener', () => {
    let calls = 0;
    const add = document.addEventListener;
    document.addEventListener = function (...args) { calls++; return add.apply(this, args); };
    try {
        initDemoMenu(window);
    } finally {
        document.addEventListener = add;
    }
    assert.equal(calls, 0);
});

test('a menu rendered after the wiring closes too', () => {
    const d = menu();
    assert.ok(d.open);
    click(document.body);
    assert.equal(d.open, false);
});
