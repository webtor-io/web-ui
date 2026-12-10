import test from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';

const dom = new JSDOM('<!doctype html><body></body>', { url: 'https://webtor.io/' });
global.window = dom.window;
global.document = dom.window.document;
global.CustomEvent = dom.window.CustomEvent;

const { default: init } = await import('./asyncView.js');
init();

const SRC = 'https://webtor.io/assets/action/stream.js?abc';
function view(id) {
    const el = document.createElement('div');
    el.id = id;
    el.innerHTML = `<video></video><script src="${SRC}"></script>`;
    document.body.appendChild(el);
    return el;
}
let n = 0;
const fresh = () => `https://webtor.io/assets/v${++n}.js`;

test('a script whose element is in place starts its own view', () => {
    const src = fresh();
    const el = document.createElement('div');
    el.innerHTML = `<script src="${src}"></script>`;
    document.body.appendChild(el);
    const seen = [];
    window.av.push([el, function () { seen.push(this); }, null, src]);
    assert.deepEqual(seen, [el]);
});

// The player's view was rendered again while its script was still loading:
// the script runs with its element out of the document (no parent: av() used
// to throw on it, and executeScriptElements never runs the script again, so
// the player was never started on that page). It starts on the view now in
// the document instead.
test('a script that ran after its view was rendered again starts the new view', () => {
    const old = view('old');
    const script = old.querySelector('script');
    script.remove();
    const now = view('now');
    const seen = [];
    window.av.push([null, function () { seen.push(this.id); }, null, SRC]);
    assert.deepEqual(seen, ['now']);
    assert.equal(now.getAttribute('data-async-view'), '/assets/action/stream');
});

test('with no view of it in the document, the next render starts it', () => {
    const src = fresh();
    const seen = [];
    window.av.push([null, function () { seen.push(this.id); }, null, src]);
    assert.deepEqual(seen, []);
    const el = document.createElement('div');
    el.id = 'later';
    document.body.appendChild(el);
    window.dispatchEvent(new CustomEvent('async:' + new URL(src).pathname.replace(/\.js$/, ''), { detail: { target: el } }));
    assert.deepEqual(seen, ['later']);
});
