import { test } from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { noteSaveAtSignIn, saveAtSignIn } from './saveAtSignIn.js';
import { waitForElement } from './waitForElement.js';

const ID = '13579bdf02468ace13579bdf02468ace13579bdf';
const OTHER = 'fdb97531eca86420fdb97531eca86420fdb97531';
const HOUR = 60 * 60 * 1000;
// The library button as templates/partials/library/button.html renders it: a
// guest's link, a member's form, and what a saved torrent has in its menu.
const link = (id = ID) => `<a href="/login" data-save-at-sign-in="${id}"><span>Add to library</span></a>`;
const form = (path, id = ID) => `<form method="post" action="/en/lib/${path}"><input type="hidden" name="resource_id" value="${id}"><button type="submit">Go</button></form>`;
const saved = form('collections/add') + form('remove');

// The resource page: its storage outlives the sign-in, its library button does not.
function page(t, { blocked = false } = {}) {
    const win = new JSDOM('<!doctype html><div id="library-button"></div>', { url: 'https://webtor.example/en/page' }).window;
    if (blocked) Object.defineProperty(win, 'localStorage', { get() { throw new Error('SecurityError'); } });
    const calls = [];
    win.umami = { track: (name) => calls.push(name) };
    const posts = [];
    win.document.addEventListener('submit', (e) => { e.preventDefault(); posts.push(e.target.getAttribute('action')); });
    const prev = [globalThis.window, globalThis.document, globalThis.MutationObserver];
    Object.assign(globalThis, { window: win, document: win.document, MutationObserver: win.MutationObserver });
    t.after(() => { [globalThis.window, globalThis.document, globalThis.MutationObserver] = prev; });
    noteSaveAtSignIn(win.document);
    const draw = (html) => {
        const button = win.document.getElementById('library-button');
        button.innerHTML = html;
        // lib/async.js takes the link's click and stops it there.
        button.querySelector('a')?.addEventListener('click', (e) => { e.preventDefault(); e.stopPropagation(); });
    };
    return {
        win, calls, posts, draw,
        press: (sel = '#library-button a span') => win.document.querySelector(sel).click(),
        // The page's script starts on a page with this button.
        async back(html) {
            draw(html);
            await saveAtSignIn(async (find) => find());
        },
    };
}

test('"Add to library" without an account: saved once the person is back signed in, once', async (t) => {
    const p = page(t);
    p.draw(link());
    p.press();
    assert.deepEqual(p.posts, [], 'the click itself is the link\'s');
    await p.back(link());
    assert.deepEqual(p.posts, [], 'back without signing in: nothing to press yet');
    await p.back(form('add'));
    assert.deepEqual(p.posts, ['/en/lib/add']);
    assert.deepEqual(p.calls, ['add-to-library-at-sign-in']);
    assert.equal(p.win.localStorage.length, 0, 'the note is gone');
    await p.back(form('add'));
    assert.equal(p.posts.length, 1, 'taken out of the library since: not saved again');
});

test('the page that draws its library button later', async (t) => {
    const p = page(t);
    p.draw(link());
    p.press();
    p.draw('');
    const waits = saveAtSignIn(waitForElement);
    p.draw(form('add'));
    await waits;
    assert.deepEqual(p.posts, ['/en/lib/add']);
});

test('a visitor who pressed nothing, or another link: nothing is saved', async (t) => {
    const p = page(t);
    p.draw('<a href="/login"><span>Add to library</span></a>'); // the control group's
    p.press();
    assert.equal(p.win.localStorage.length, 0);
    await p.back(form('add'));
    assert.deepEqual([p.posts, p.calls], [[], []]);
});

test('another torrent\'s page saves nothing; the one it was pressed for still does', async (t) => {
    const p = page(t);
    p.draw(link());
    p.press();
    await p.back(form('add', OTHER));
    assert.deepEqual([p.posts, p.calls], [[], []]);
    await p.back(form('add'));
    assert.deepEqual(p.posts, ['/en/lib/add']);
});

test('not after an hour', async (t) => {
    t.mock.timers.enable({ apis: ['Date'], now: Date.UTC(2026, 0, 1) });
    for (const [ms, want] of [[HOUR - 1000, 1], [HOUR, 0]]) {
        const p = page(t);
        p.draw(link());
        p.press();
        t.mock.timers.tick(ms);
        await p.back(form('add'));
        assert.equal(p.posts.length, want, `${ms} ms`);
    }
});

test('no storage: the click and the page work, nothing is saved by itself', async (t) => {
    const p = page(t, { blocked: true });
    const thrown = [];
    p.win.addEventListener('error', (e) => { e.preventDefault(); thrown.push(e.message); });
    p.draw(link());
    p.press();
    await p.back(form('add'));
    assert.deepEqual([p.posts, p.calls, thrown], [[], [], []]);
});

test('in the library already: the note goes, and a removal stays a removal', async (t) => {
    const p = page(t);
    p.draw(link());
    p.press();
    p.draw(saved);
    const waits = saveAtSignIn(waitForElement);
    await new Promise((r) => setTimeout(r));
    p.draw(form('add')); // the person removes it: the answer draws the add form
    await waits;
    assert.deepEqual([p.posts, p.calls], [[], []]);
    assert.equal(p.win.localStorage.length, 0);
});
