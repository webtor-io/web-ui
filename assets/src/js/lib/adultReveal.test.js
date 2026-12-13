import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

const dom = new JSDOM('<!doctype html><body></body>', { url: 'https://webtor.io/' });
global.window = dom.window;
global.document = dom.window.document;
global.localStorage = dom.window.localStorage;

const { apply } = await import('./adultReveal.js');

// A library row's slot (partials/library/torrent_list.html): the blurred
// picture and its 18+ inside the row's link.
function row(id) {
    document.body.innerHTML = `
        <a href="/${id}"><span class="relative size-10">
            <span class="size-5"><svg></svg></span>
            <img src="/lib/poster/${id}/96.jpg" alt="">
            <span class="w-adult-badge absolute inset-0 grid place-items-center pointer-events-none" data-resource-id="${id}"><span>18+</span></span>
        </span></a>`;
    return document.querySelector('img');
}

test('a reveal made on a card unblurs the row too', () => {
    localStorage.setItem('w-adult-revealed', JSON.stringify(['abc']));
    const img = row('abc');
    apply();
    assert.equal(new URL(img.src, 'https://webtor.io/').pathname, '/lib/poster/raw/abc/96.jpg');
    assert.equal(document.querySelector('.w-adult-badge'), null);
});

// A clip card's picture layer (partials/library/clip_list.html): the blurred
// backdrop and the contained picture, one URL, and the 18+ beside them.
test('a reveal on a clip card unblurs its backdrop too', () => {
    localStorage.setItem('w-adult-revealed', JSON.stringify(['abc']));
    document.body.innerHTML = `
        <figure><div class="absolute inset-0">
            <img src="/lib/poster/abc/240.jpg" alt="" aria-hidden="true">
            <img src="/lib/poster/abc/240.jpg" alt="Clip">
            <div class="w-adult-badge" data-resource-id="abc"><span>18+</span></div>
        </div></figure>`;
    apply();
    const srcs = [...document.querySelectorAll('img')].map((i) => new URL(i.src, 'https://webtor.io/').pathname);
    assert.deepEqual(srcs, ['/lib/poster/raw/abc/240.jpg', '/lib/poster/raw/abc/240.jpg']);
    assert.equal(document.querySelector('.w-adult-badge'), null);
});

test('a row not revealed stays blurred and labelled', () => {
    localStorage.setItem('w-adult-revealed', JSON.stringify(['abc']));
    const img = row('def');
    apply();
    assert.equal(new URL(img.src, 'https://webtor.io/').pathname, '/lib/poster/def/96.jpg');
    assert.ok(document.querySelector('.w-adult-badge'));
});
