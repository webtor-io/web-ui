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

// fit(): jsdom lays nothing out, so the boxes are given. The card clips
// across, its content ends at 616 - 24 = 592; the panel is 288 wide.
function card(left) {
    document.body.innerHTML = `
        <div id="card" style="overflow-x: clip; padding-right: 24px">
            <details data-demo-menu data-menu-fit class="dropdown">
                <summary>In library</summary>
                <div class="dropdown-content">…</div>
            </details>
        </div>`;
    const d = document.querySelector('details');
    const panel = d.querySelector('.dropdown-content');
    document.getElementById('card').getBoundingClientRect = () => ({ right: 616 });
    d.getBoundingClientRect = () => ({ left });
    Object.defineProperty(panel, 'offsetParent', { configurable: true, get: () => (d.open ? d : null) });
    Object.defineProperty(panel, 'offsetWidth', { configurable: true, value: 288 });
    return { d, panel };
}
const toggled = () => new Promise((r) => setTimeout(r, 5));
Object.defineProperty(document.documentElement, 'clientWidth', { configurable: true, value: 640 });

test('a panel running past the card that clips it moves left by as much', async () => {
    const { d, panel } = card(396);
    d.open = true;
    await toggled();
    assert.equal(panel.style.transform, 'translateX(-92px)');
});

test('a menu that does not ask is left alone (the home page centres its own)', async () => {
    const { d, panel } = card(396);
    d.removeAttribute('data-menu-fit');
    d.open = true;
    await toggled();
    assert.equal(panel.style.transform, '');
});

test('one that fits stays at its button, and a fit of before is undone', async () => {
    const { d, panel } = card(200);
    panel.style.transform = 'translateX(-92px)';
    d.open = true;
    await toggled();
    assert.equal(panel.style.transform, '');
});

test('and inside the window when nothing clips it', async () => {
    const { d, panel } = card(396);
    document.getElementById('card').style.overflowX = 'visible';
    d.open = true;
    await toggled();
    assert.equal(panel.style.transform, 'translateX(-44px)');
});

// The library button's menu after a tick: #library-button swapped, the menu
// in it open again (lib/loadAsyncView.js then sends 'async').
const LIB = `
    <details data-demo-menu open>
        <summary>In library</summary>
        <div class="dropdown-content">
            <form data-async-target="#lb"><button type="submit" id="library-c-1">Kids</button></form>
            <form data-async-target="#lb"><button type="submit" id="library-c-2">Later</button></form>
            <form data-async-target="#lb"><input name="name" id="library-c-new"><button type="submit" id="library-c-create">Create</button></form>
        </div>
    </details>`;
function press(id, other = '') {
    document.body.innerHTML = `<div id="lb">${LIB}</div><main id="main">${other}</main>`;
    const b = document.getElementById(id);
    b.focus();
    b.form.dispatchEvent(new window.Event('submit', { bubbles: true, cancelable: true }));
}
function answer(html, target = 'lb') {
    const t = document.getElementById(target);
    t.innerHTML = html;
    window.dispatchEvent(new window.CustomEvent('async', { detail: { target: t } }));
}

test('after a tick the focus is on the same row of the menu come back', () => {
    press('library-c-2');
    answer(LIB);
    assert.equal(document.activeElement, document.getElementById('library-c-2'));
    assert.ok(document.activeElement.isConnected);
});

test('a control with no twin gives it to the menu\'s button', () => {
    press('library-c-create');
    answer(LIB.replace(' id="library-c-create"', ''));
    assert.equal(document.activeElement, document.querySelector('#lb summary'));
});

test('not after an answer that closes the menu', () => {
    press('library-c-1');
    answer('<form><button type="submit">Add to library</button></form>');
    assert.equal(document.activeElement, document.body);
});

test('only the answer to that press moves it', () => {
    press('library-c-1', '<details data-demo-menu open><summary>Other</summary></details>');
    document.getElementById('lb').innerHTML = LIB;
    answer('<details data-demo-menu open><summary>Other</summary></details>', 'main');
    assert.equal(document.activeElement, document.body);
    window.dispatchEvent(new window.CustomEvent('async', { detail: { target: document.getElementById('lb') } }));
    assert.equal(document.activeElement, document.getElementById('library-c-1'));
});

test('Enter in the new name\'s field: back in the field, refused or not', () => {
    press('library-c-new');
    answer(LIB);
    assert.equal(document.activeElement, document.getElementById('library-c-new'));
});

// Create (partials/library/button.html gives it an id): after a refused
// name the focus is back on it, next to the field that holds the name and
// the alert under it; after a created one, there for the next.
test('Create pressed: back on Create, refused or not', () => {
    press('library-c-create');
    answer(LIB.replace('</form>\n        </div>', '</form><p role="alert">refused</p>\n        </div>'));
    assert.equal(document.activeElement, document.getElementById('library-c-create'));
});

// #library-button (data-keep-focus): "Add to library" swaps in the menu,
// "Remove from library" swaps in "Add to library". Neither control is the
// other's twin, and the menu may come back closed.
const ADD = '<form data-async-target="#lb"><button type="submit">Add to library</button></form>';
function keep(html) {
    document.body.innerHTML = `<div id="lb" data-keep-focus>${html}</div>`;
}

test('after "Add to library" the focus is on the menu\'s button, closed or open', () => {
    for (const menu of [LIB.replace(' open', ''), LIB]) {
        keep(ADD);
        const b = document.querySelector('#lb button');
        b.focus();
        b.form.dispatchEvent(new window.Event('submit', { bubbles: true, cancelable: true }));
        answer(menu);
        assert.equal(document.activeElement, document.querySelector('#lb summary'));
    }
});

test('after "Remove from library" the focus is on "Add to library"', () => {
    keep(LIB.replace('</div>\n    </details>', '<form data-async-target="#lb"><button type="submit" id="rm">Remove</button></form></div>\n    </details>'));
    const rm = document.getElementById('rm');
    rm.focus();
    rm.form.dispatchEvent(new window.Event('submit', { bubbles: true, cancelable: true }));
    answer(ADD);
    assert.equal(document.activeElement, document.querySelector('#lb button'));
});

test('nor away from where the viewer went meanwhile', () => {
    press('library-c-1', '<input id="search">');
    document.getElementById('search').focus();
    answer(LIB);
    assert.equal(document.activeElement, document.getElementById('search'));
});

// layout.js is an async script: a page that arrives with the menu open (the
// redirect of a press made before it ran) had its 'toggle' before the wiring.
test('a menu already open when it is wired is fitted too', async () => {
    const w = new JSDOM(`<!doctype html><body><div id="card" style="overflow-x: clip; padding-right: 24px">
        <details data-demo-menu data-menu-fit class="dropdown" open><summary>In library</summary><div class="dropdown-content">…</div></details>
    </div></body>`).window;
    await toggled();
    const d = w.document.querySelector('details');
    const panel = d.querySelector('.dropdown-content');
    w.document.getElementById('card').getBoundingClientRect = () => ({ right: 616 });
    d.getBoundingClientRect = () => ({ left: 396 });
    Object.defineProperty(panel, 'offsetParent', { get: () => d });
    Object.defineProperty(panel, 'offsetWidth', { value: 288 });
    Object.defineProperty(w.document.documentElement, 'clientWidth', { value: 640 });
    initDemoMenu(w);
    assert.equal(panel.style.transform, 'translateX(-92px)');
});
