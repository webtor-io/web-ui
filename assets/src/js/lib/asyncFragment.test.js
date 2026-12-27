// lib/async.js and the 406 of a page that has no fragment by the name the
// block asked for (services/template HTML): nothing is swapped in, what the
// viewer asked for is loaded as a document, a background reload and an
// unredirected POST are left alone. And an answer without the fragments the
// block asked for (a bare error): what they would replace stays.
import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM, VirtualConsole } from 'jsdom';

// jsdom does not navigate: a location.assign() or reload() reports "Not
// implemented: navigation" on the virtual console instead, which is what
// counts the navigations here.
const vc = new VirtualConsole();
let navigations = 0;
vc.on('jsdomError', (e) => { if (/navigation/.test(e.message)) navigations++; });
const dom = new JSDOM('<!doctype html><body></body>', { url: 'https://webtor.io/', virtualConsole: vc });
global.window = dom.window;
global.document = dom.window.document;
global.history = dom.window.history;
global.DOMParser = dom.window.DOMParser;
global.HTMLElement = dom.window.HTMLElement;
global.CustomEvent = dom.window.CustomEvent;
global.FormData = dom.window.FormData;

document.body.innerHTML = `
    <main id="main" data-async-layout="{{ template &quot;main&quot; . }}" data-async-update-nav="{{ template &quot;nav&quot; . }}"><p>the page</p></main>
    <div id="status" data-async-layout="{{ template &quot;resource/status_inner&quot; $ }}"><p>the status</p></div>
    <a id="login" href="/login" data-async-target="#main">Sign in</a>
    <form id="post" action="/x" method="post" data-async-target="#main" data-async-push-state="false"><button type="submit">Go</button></form>`;
const MAIN = document.getElementById('main').innerHTML;
const STATUS = document.getElementById('status').innerHTML;

let answer = {};
let fetched = 0;
let updated = [];
let modes = [];
const { bindAsync } = await import('./async.js');
bindAsync({
    async fetch(f, url, params) {
        fetched++;
        modes.push(params.mode);
        const res = new Response(answer.body ?? 'Not Acceptable', { status: answer.status ?? 406, headers: answer.headers });
        Object.defineProperty(res, 'url', { value: answer.url || new URL(url, window.location.href).href });
        Object.defineProperty(res, 'redirected', { value: !!answer.redirected });
        return res;
    },
    update(key, val) { updated.push([key, val]); },
    fallback: { selector: 'main', layout: '' },
});

const settle = async () => { for (let i = 0; i < 10; i++) await new Promise((r) => setTimeout(r, 2)); };
const untouched = () => {
    assert.equal(document.getElementById('main').innerHTML, MAIN, 'nothing swapped into #main');
    assert.equal(document.getElementById('status').innerHTML, STATUS, 'nothing swapped into #status');
};

test('a link to a page without the fragment loads that page as a document', async () => {
    answer = {};
    const before = navigations;
    document.getElementById('login').click();
    await settle();
    untouched();
    assert.equal(navigations - before, 1, 'one document navigation');
    assert.equal(window.location.pathname, '/login', 'to the URL the link asked for');
});

test('a background reload answered 406 leaves the page where it is', async () => {
    answer = {};
    const before = navigations;
    await document.getElementById('status').reload();
    untouched();
    assert.equal(navigations, before, 'the tab is not taken away (a playing video)');
});

test('a POST answered 406 is not sent again', async () => {
    answer = {};
    const before = { navigations, fetched };
    document.getElementById('post').requestSubmit();
    await settle();
    untouched();
    assert.equal(fetched - before.fetched, 1);
    assert.equal(navigations, before.navigations, 'no navigation to the POST URL');
});

test('a POST redirected to a page without the fragment loads that page', async () => {
    answer = { redirected: true, url: 'https://webtor.io/ext/magnet?url=x' };
    const before = { navigations, fetched };
    document.getElementById('post').requestSubmit();
    await settle();
    untouched();
    assert.equal(fetched - before.fetched, 1, 'the POST went once');
    assert.equal(navigations - before.navigations, 1, 'the page it was redirected to, as a document');
});

test('a form turned away by a limiter keeps the page and says why; a GET is loaded as a document', async () => {
    const said = [];
    window.toast = { error: (m) => said.push(m) };
    answer = { status: 429, body: '{"error":"Wait a minute."}', headers: { 'Content-Type': 'application/json; charset=utf-8' } };
    const before = navigations;
    document.getElementById('post').requestSubmit();
    await settle();
    untouched();
    assert.deepEqual(said, ['Wait a minute.']);
    await document.getElementById('status').reload();
    untouched();
    assert.equal(navigations, before, 'neither takes the tab away');
    document.getElementById('login').click();
    await settle();
    untouched();
    assert.equal(navigations - before, 1, 'the server answers the document with the reason');
    assert.equal(said.length, 1, 'said once');
    // Under an open dialog a toast is not seen: a line by the form, one
    // however often it is pressed.
    const form = document.getElementById('post');
    const dialog = document.createElement('dialog');
    dialog.setAttribute('open', '');
    form.before(dialog);
    dialog.append(form);
    for (let i = 0; i < 2; i++) {
        form.requestSubmit();
        await settle();
    }
    assert.deepEqual([...dialog.querySelectorAll('[role=alert]')].map((el) => el.textContent), ['Wait a minute.']);
    assert.equal(said.length, 1, 'no toast under the dialog');
    dialog.replaceWith(form);
    delete window.toast;
});

// The answer goes into the page with its scripts: with mode same-origin the
// browser asks nobody else for it, a redirect to another site included.
test('every request for the page is held to this site', async () => {
    answer = {};
    modes = [];
    document.getElementById('login').click();
    await settle();
    document.getElementById('post').requestSubmit();
    await settle();
    await document.getElementById('status').reload();
    window.dispatchEvent(new window.PopStateEvent('popstate', { state: { context: 'links', url: '//example.org/x', targetSelector: 'main', layout: 'x' } }));
    await settle();
    untouched();
    assert.deepEqual(modes, ['same-origin', 'same-origin', 'same-origin', 'same-origin'], 'a link, a form, a reload of a block, Back');
});

test('an error without fragments leaves the navbar as it was', async () => {
    answer = { status: 403, body: 'Forbidden' };
    updated = [];
    document.getElementById('post').requestSubmit();
    await settle();
    assert.deepEqual(updated, [], 'nothing to replace the navbar with');
});

test('a fragment the answer carries is applied, an empty one too', async () => {
    for (const nav of ['<a>nav</a>', '']) {
        answer = { status: 200, body: `<template data-async-fragment="main"><form id="post" action="/x" method="post" data-async-target="#main" data-async-push-state="false"></form></template><template data-async-fragment="nav">${nav}</template>` };
        updated = [];
        await document.getElementById('main').reload();
        assert.deepEqual(updated, [['nav', nav]]);
    }
});
