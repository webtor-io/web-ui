import { test } from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import { startFilm, startFilmAtReturn, filmPopup } from './film-try.js';
import { NOTE_KEY, SIGN_IN_TTL_MS, writeNote, takeNote } from './stream-restart.js';

const RES = '13579bdf02468ace13579bdf02468ace13579bdf';
const FILE = 'fdb97531eca86420fdb97531eca86420fdb97531';
const OTHER = '0123456789abcdef0123456789abcdef01234567';

// The page, answering POST /stream-video/film with `answers` in turn: a status,
// [status, the current CSRF token], an Error of the network, null for silence.
function page(...answers) {
    const win = new JSDOM(`<form action="/en/stream-video"><input type="hidden" name="resource-id" value="${RES}"><input type="hidden" name="item-id" value="${FILE}"></form>`,
        { url: `https://webtor.example/${RES}#action=stream` }).window;
    win._CSRF = 'stale';
    const posts = [];
    win.fetch = async (url, { method, body, headers }) => {
        posts.push([method, url, String(body), headers['X-CSRF-TOKEN']]);
        const a = answers[Math.min(posts.length, answers.length) - 1];
        if (a === null) return new Promise(() => {});
        if (a instanceof Error) throw a;
        const [status, token] = [a].flat();
        return new Response(null, { status, headers: token ? { 'X-CSRF-Token': token } : {} });
    };
    return { win, posts, form: win.document.querySelector('form') };
}

test('answers: the server has said how it stands, or the try is not known to run', async () => {
    for (const [answers, want] of [
        [[204], true], [[401], true], [[409], true],
        [[500], false], [[404], false], [[400], false], [[new TypeError('Failed to fetch')], false],
    ]) {
        const p = page(...answers);
        assert.equal(await startFilm({ resourceID: RES, itemID: FILE, win: p.win }), want, String(answers));
        assert.deepEqual(p.posts, [['POST', '/stream-video/film', `resource-id=${RES}&item-id=${FILE}`, 'stale']], String(answers));
    }
});

test('a stale CSRF token: the 400\'s own is taken, and the press goes once more, not twice', async () => {
    const p = page([400, 'fresh'], 204);
    assert.equal(await startFilm({ resourceID: RES, itemID: FILE, win: p.win }), true);
    assert.deepEqual(p.posts.map((c) => c[3]), ['stale', 'fresh']);
    const q = page([400, 'fresh'], [400, 'fresher']);
    assert.equal(await startFilm({ resourceID: RES, itemID: FILE, win: q.win }), false);
    assert.equal(q.posts.length, 2);
});

test('a silent server: given up at 10 s', async (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    const p = page(null);
    let got;
    const asked = startFilm({ resourceID: RES, itemID: FILE, win: p.win }).then((v) => { got = v; });
    t.mock.timers.tick(9999);
    await new Promise((r) => setImmediate(r));
    assert.equal(got, undefined);
    t.mock.timers.tick(1);
    await asked;
    assert.equal(got, false);
});

// The note as the popup leaves it on the way to the sign-in.
const leave = (p, over = {}) => writeNote(p.win.localStorage, { resourceID: RES, path: '/film.mkv', at: 1200, play: true, film: FILE, ...over }, Date.now(), SIGN_IN_TTL_MS);

test('back from the sign-in: asked for once, and the place stays for the player', async () => {
    const p = page(500);
    leave(p);
    await startFilmAtReturn(p.form, p.win);
    assert.deepEqual(p.posts.map((c) => c[2]), [`resource-id=${RES}&item-id=${FILE}`]);
    const note = JSON.parse(p.win.localStorage.getItem(NOTE_KEY));
    assert.equal('film' in note, false);
    await startFilmAtReturn(p.form, p.win);
    assert.equal(p.posts.length, 1, 'the page again: not asked again');
    assert.deepEqual(takeNote(p.win.localStorage, RES, '/film.mkv'), { at: 1200, play: true, grace: '' });
});

test('nothing to ask for: another file or torrent, an hour later, no note, a broken one, no storage', async (t) => {
    t.mock.timers.enable({ apis: ['Date'], now: Date.UTC(2026, 0, 1) });
    for (const [name, prepare] of [
        ['another file', (p) => leave(p, { film: OTHER })],
        ['another torrent', (p) => leave(p, { resourceID: OTHER })],
        ['a place without it', (p) => leave(p, { film: undefined })],
        ['an hour later', (p) => { leave(p); t.mock.timers.tick(SIGN_IN_TTL_MS + 1); }],
        ['no note', () => {}],
        ['a broken note', (p) => p.win.localStorage.setItem(NOTE_KEY, '{')],
        ['no storage', (p) => Object.defineProperty(p.win, 'localStorage', { get() { throw new Error('SecurityError'); } })],
    ]) {
        const p = page(204);
        prepare(p);
        await startFilmAtReturn(p.form, p.win);
        assert.deepEqual(p.posts, [], name);
    }
});

test('the popup\'s button: busy from the press, a second press swallowed, free again with the line when it failed', () => {
    const { document } = globalThis.document ? globalThis : new JSDOM('').window;
    globalThis.document = document;
    const el = document.createElement('div');
    assert.equal(filmPopup(el, {}), null, 'no try in this popup');
    el.innerHTML = '<a class="film-sign-in">Sign in</a>';
    let went = 0;
    assert.ok(filmPopup(el, { onSignIn: () => went++ }));
    el.querySelector('a').click();
    assert.equal(went, 1);
    el.innerHTML = '<button type="button" class="film-start">Watch</button><p class="film-failed" role="status" data-failed="No"></p>';
    const [btn, line] = el.children;
    let starts = 0;
    const film = filmPopup(el, { onStart: () => starts++ });
    btn.click();
    btn.click();
    assert.equal(starts, 1);
    assert.ok(btn.classList.contains('btn-busy') && btn.querySelector('.loading'));
    assert.equal(btn.getAttribute('aria-busy'), 'true');
    assert.equal(line.textContent, '');
    film.failed();
    assert.equal(btn.outerHTML.includes('loading'), false);
    assert.equal(btn.classList.contains('btn-busy'), false);
    assert.equal(btn.getAttribute('aria-busy'), 'false');
    assert.equal(line.textContent, 'No');
    btn.click();
    assert.equal(starts, 2);
    assert.equal(line.textContent, '', 'said again only if it fails again');
    assert.equal(line, el.lastChild, 'the same live region all along, never hidden: its words are read out as they come');
    assert.equal(line.hidden, false);
});
