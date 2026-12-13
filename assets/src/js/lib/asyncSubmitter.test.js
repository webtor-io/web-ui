// lib/async.js sends the pressed submit button's name and value, as a plain
// submit does: select mode's "To collection" is one form with a button per
// collection, name="c" (partials/library/collections.html), and without the
// button's value the selection went to no collection.
import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

const dom = new JSDOM('<!doctype html><body></body>', { url: 'https://webtor.io/' });
global.window = dom.window;
global.document = dom.window.document;
global.DOMParser = dom.window.DOMParser;
global.HTMLElement = dom.window.HTMLElement;
global.CustomEvent = dom.window.CustomEvent;
global.FormData = dom.window.FormData;

document.body.innerHTML = `
    <form id="f" action="/lib/collections/add" method="post" data-async-target="#out" data-async-push-state="false">
        <input type="hidden" name="resource_ids" value="a,b" />
        <button type="submit" name="c" value="one" formnovalidate>One</button>
        <button type="submit" name="c" value="two" formnovalidate>Two</button>
        <input type="text" name="name" />
        <button type="submit" id="create">Create</button>
    </form>
    <div id="out" data-async-layout=""></div>`;

const sent = [];
const { bindAsync } = await import('./async.js');
bindAsync({
    async fetch(f, url, fetchParams) {
        sent.push(fetchParams.body);
        const res = new Response('', { status: 200 });
        Object.defineProperty(res, 'url', { value: 'https://webtor.io/lib/' });
        return res;
    },
    update() {},
    fallback: { selector: 'main', layout: '' },
});

const settle = async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 2)); };

test('the pressed button goes with the form', async () => {
    document.querySelector('button[value="two"]').click();
    await settle();
    const body = sent.pop();
    assert.equal(body.get('c'), 'two');
    assert.equal(body.get('resource_ids'), 'a,b');
});

test('a button with no name adds nothing', async () => {
    document.querySelector('input[name="name"]').value = 'Kids';
    document.getElementById('create').click();
    await settle();
    const body = sent.pop();
    assert.equal(body.get('c'), null);
    assert.equal(body.get('name'), 'Kids');
});
