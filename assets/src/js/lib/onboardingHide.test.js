// "Hide" in the checklist's modal, with the form and the inline script of the
// real partial behind lib/async.js: the modal and the navbar are drawn again,
// the card under the modal goes with the press, and the page the modal was
// opened on stays the same elements, a playing video among them. Closing the
// modal leaves the card.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { JSDOM } from 'jsdom';

const PARTIAL = readFileSync(new URL('../../../../templates/partials/onboarding_checklist.html', import.meta.url), 'utf8');
const [, MODAL] = PARTIAL.match(/{{ define "onboarding_checklist\/modal" }}([\s\S]*?){{ define /);
// The treatment arm's markup without a renderer: the paths as they are, every
// other action dropped and its branches kept.
const markup = MODAL.replace(/{{\/\*[\s\S]*?\*\/}}/g, '').replace(/{{ langPath \S+ "([^"]*)" }}/g, '$1').replace(/{{.*?}}/g, '');

const dom = new JSDOM('<!doctype html><body></body>', { url: 'https://webtor.io/', runScripts: 'outside-only' });
for (const k of ['document', 'history', 'DOMParser', 'HTMLElement', 'CustomEvent', 'FormData']) global[k] = dom.window[k];
global.window = dom.window;
// jsdom has no dialogs: opening and closing one is not what is tested here.
dom.window.HTMLDialogElement.prototype.showModal = function() { this.open = true; };
dom.window.HTMLDialogElement.prototype.close = function() { this.open = false; };

// What a listener throws does not fail a test, it is reported on the window.
let thrown = [];
dom.window.addEventListener('error', (e) => { thrown.push(e.message); e.preventDefault(); });

let sent = [];
const { bindAsync, rebindAsync } = await import('./async.js');
bindAsync({
    async fetch(f, url, params) {
        sent.push([new URL(url).pathname, Object.fromEntries(params.body)]);
        return new Response('<template data-async-fragment="main"></template><template data-async-fragment="nav">no counter</template>');
    },
    update(key, val) { if (key === 'nav') document.querySelector('nav').innerHTML = val; },
    history: { context: 'forms', wrap: (fetch) => fetch() },
    fallback: { selector: 'main', layout: '' },
});

function open() {
    sent = [];
    thrown = [];
    document.body.innerHTML = `<nav>1/3</nav>
        <main><video></video><div id="onboarding-checklist">the card</div></main>
        <div id="onboarding-modal" data-async-layout="modal" data-async-update-nav="nav">${markup}</div>`;
    const modal = document.getElementById('onboarding-modal');
    dom.window.eval(modal.querySelector('script').textContent);
    rebindAsync(modal);
    return modal;
}
const submit = (form) => form.dispatchEvent(new dom.window.Event('submit', { bubbles: true, cancelable: true }));
const settle = async () => { for (let i = 0; i < 10; i++) await new Promise((r) => setTimeout(r, 2)); };

test('Hide in the modal takes the card and the counter and leaves the page alone', async () => {
    const modal = open();
    const video = document.querySelector('main video');
    submit(modal.querySelector('form[action="/onboarding/visibility"]'));
    assert.equal(document.getElementById('onboarding-checklist'), null, 'the card goes with the press');
    await settle();
    assert.deepEqual(sent, [['/onboarding/visibility', { _csrf: '', show: 'false', surface: 'modal' }]]);
    assert.equal(modal.innerHTML, '', 'the modal is drawn empty');
    assert.equal(document.querySelector('nav').innerHTML, 'no counter');
    assert.equal(document.querySelector('main video'), video, 'the player is the same element');
});

test('Hide where the page has no card is not an error', async () => {
    const modal = open();
    document.getElementById('onboarding-checklist').remove();
    submit(modal.querySelector('form[action="/onboarding/visibility"]'));
    await settle();
    assert.deepEqual(thrown, []);
    assert.equal(sent.length, 1);
    assert.equal(modal.innerHTML, '');
});

test('closing the modal leaves the card', () => {
    const modal = open();
    for (const form of modal.querySelectorAll('form[method="dialog"]')) submit(form);
    assert.ok(document.getElementById('onboarding-checklist'));
    assert.deepEqual(sent, []);
});
